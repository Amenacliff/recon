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
from worker.queue import Job

log = logging.getLogger(__name__)


class Storage(Protocol):
    def download(self, key: str) -> bytes: ...


@dataclass(frozen=True)
class Deps:
    storage: Storage
    extractor: Extractor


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


Handler = Callable[[psycopg.Connection, Deps, Job], None]

HANDLERS: dict[str, Handler] = {
    "extract": handle_extract,
}
