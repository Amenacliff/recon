"""What the worker does for each kind of job."""

from __future__ import annotations

import hashlib
import logging
from collections.abc import Callable
from dataclasses import dataclass
from typing import Protocol

import openai
import psycopg

from extraction.checks import run_checks
from extraction.files import UnsupportedFile, to_input_parts
from extraction.llm import Extractor, ModelRefused
from extraction.prompts import PROMPT_VERSION
from extraction.save import save_extraction
from rag.embed import Embedder
from rag.index import index_document
from recon.agent import AgentBusy, RunResult
from worker import queue
from worker.queue import Job

log = logging.getLogger(__name__)


class Storage(Protocol):
    def download(self, key: str) -> bytes: ...


Reconciler = Callable[[psycopg.Connection, str], RunResult]


@dataclass(frozen=True)
class Deps:
    storage: Storage
    extractor: Extractor
    reconcile: Reconciler | None = None  # runs the agent for one user
    embedder: Embedder | None = None  # makes documents searchable (Ask)


class PermanentJobError(Exception):
    """Retrying won't help, so the job fails immediately."""


# Errors that mean the worker itself is misconfigured (wrong or revoked API
# key). The job goes back untouched and the worker stops, rather than failing
# good documents.
CONFIG_ERRORS: tuple[type[BaseException], ...] = (
    openai.AuthenticationError,
    openai.PermissionDeniedError,
)

# Errors that mean "this input will never work": fail now, don't burn retries.
PERMANENT_ERRORS: tuple[type[BaseException], ...] = (
    PermanentJobError,
    UnsupportedFile,
    ModelRefused,
    openai.BadRequestError,
)


def handle_extract(conn: psycopg.Connection, deps: Deps, job: Job) -> None:
    row = conn.execute(
        """SELECT storage_key, content_type, content_hash, user_id::text, original_filename
           FROM documents WHERE id = %s""",
        (job.document_id,),
    ).fetchone()
    if row is None:
        raise PermanentJobError(f"document {job.document_id} not found")
    storage_key, content_type, content_hash, user_id, filename = row

    data = deps.storage.download(storage_key)
    if hashlib.sha256(data).hexdigest() != content_hash:
        raise PermanentJobError("downloaded file does not match its stored hash")

    llm = deps.extractor.extract(to_input_parts(data, content_type, filename))
    checks = run_checks(llm.result)
    save_extraction(
        conn,
        document_id=job.document_id,
        user_id=user_id,
        result=llm.result,
        model=llm.model,
        prompt_version=PROMPT_VERSION,
        usage=llm.usage,
        checks=checks,
    )

    failed = [c.name for c in checks if not c.passed]
    log.info(
        "document %s: %s via %s, %d+%d tokens, $%s, %dms, checks %s",
        job.document_id, llm.result.doc_type, llm.model,
        llm.usage.input_tokens, llm.usage.output_tokens,
        f"{llm.usage.cost_usd:.5f}" if llm.usage.cost_usd is not None else "?",
        llm.usage.latency_ms, f"FAILED {failed}" if failed else "passed",
    )
    # Make it searchable (its own job, so a failed embedding is retried alone),
    # and since a new document can explain (or add) statement lines, reconcile
    # the user once their uploads go quiet.
    queue.enqueue_index(conn, job.document_id)
    queue.schedule_reconcile(conn, user_id)


def handle_index(conn: psycopg.Connection, deps: Deps, job: Job) -> None:
    """Chunk and embed a document's latest extraction for search."""
    if deps.embedder is None:
        raise PermanentJobError("this worker has no embedder configured")
    n = index_document(conn, job.document_id, deps.embedder)
    log.info("document %s: indexed %d chunks", job.document_id, n)


def handle_reconcile(conn: psycopg.Connection, deps: Deps, job: Job) -> None:
    user_id = job.user_id
    if deps.reconcile is None:
        raise PermanentJobError("this worker has no reconciler configured")
    if _extractions_pending(conn, user_id):
        # Don't reconcile half the data: try again once the rest is extracted.
        queue.schedule_reconcile(conn, user_id)
        log.info("user %s: documents still extracting; reconcile rescheduled", user_id)
        return
    if not _has_statement_lines(conn, user_id):
        log.info("user %s: no statement lines yet; nothing to reconcile", user_id)
        return
    try:
        r = deps.reconcile(conn, user_id)
    except AgentBusy:
        queue.schedule_reconcile(conn, user_id)
        log.info("user %s: already being reconciled; rescheduled", user_id)
        return
    u = r.usage
    log.info("user %s reconciled: %s in %d turns, %d tool calls, %d+%d tokens, $%s, %dms",
             user_id, r.status, u.turns, u.tool_calls, u.input_tokens, u.output_tokens,
             f"{u.cost_usd:.4f}" if u.cost_usd is not None else "?", r.latency_ms)


def _extractions_pending(conn: psycopg.Connection, user_id: str) -> bool:
    return conn.execute(
        """SELECT 1 FROM jobs j JOIN documents d ON d.id = j.document_id
           WHERE d.user_id = %s AND j.kind = 'extract' AND j.status IN ('queued', 'running')
           LIMIT 1""", (user_id,)).fetchone() is not None


def _has_statement_lines(conn: psycopg.Connection, user_id: str) -> bool:
    return conn.execute("SELECT 1 FROM transactions WHERE user_id = %s LIMIT 1",
                        (user_id,)).fetchone() is not None


Handler = Callable[[psycopg.Connection, Deps, Job], None]

HANDLERS: dict[str, Handler] = {
    "extract": handle_extract,
    "reconcile": handle_reconcile,
    "index": handle_index,
}
