"""Background worker: python -m worker

Polls the jobs table, runs each job, and records success or failure. Run as
many copies as you like; SKIP LOCKED keeps them from taking the same job.
Stops cleanly on Ctrl+C / SIGTERM after finishing the current job.
"""

from __future__ import annotations

import logging
import os
import signal
import time
from functools import partial

import psycopg
from openai import OpenAI

from extraction.llm import OpenAIExtractor
from rag.embed import OpenAIEmbedder
from recon.agent import run_agent
from worker import queue
from worker.handlers import CONFIG_ERRORS, HANDLERS, PERMANENT_ERRORS, Deps
from worker.heartbeat import Heartbeat
from worker.storage import SupabaseStorage

POLL_SECONDS = 1.0
SWEEP_EVERY_SECONDS = 60.0

log = logging.getLogger("worker")


class Worker:
    def __init__(self, database_url: str, deps: Deps) -> None:
        self.database_url = database_url
        self.deps = deps
        self.stopping = False

    def stop(self, *_: object) -> None:
        log.info("stopping after the current job")
        self.stopping = True

    def run(self) -> None:
        while not self.stopping:
            try:
                with psycopg.connect(self.database_url, autocommit=True) as conn:
                    log.info("connected; waiting for jobs")
                    self._loop(conn)
            except psycopg.OperationalError:
                log.exception("database connection lost; reconnecting in 5s")
                time.sleep(5)

    def _loop(self, conn: psycopg.Connection) -> None:
        last_sweep = 0.0
        while not self.stopping:
            if time.monotonic() - last_sweep > SWEEP_EVERY_SECONDS:
                if n := queue.requeue_stale(conn):
                    log.warning("requeued %d stale job(s)", n)
                last_sweep = time.monotonic()

            job = queue.claim(conn)
            if job is None:
                time.sleep(POLL_SECONDS)
                continue
            self._run_job(conn, job)

    def _run_job(self, conn: psycopg.Connection, job: queue.Job) -> None:
        target = f"document {job.document_id}" if job.document_id else f"user {job.user_id}"
        log.info("job %s: %s %s (attempt %d/%d)",
                 job.id, job.kind, target, job.attempts, job.max_attempts)
        try:
            handler = HANDLERS.get(job.kind)
            if handler is None:
                raise ValueError(f"no handler for job kind {job.kind!r}")
            with Heartbeat(self.database_url, job):
                handler(conn, self.deps, job)
        except psycopg.OperationalError:
            raise  # connection trouble: reconnect; the stale sweep recovers the job
        except CONFIG_ERRORS as exc:
            queue.release(conn, job)
            log.critical("stopping: the worker is misconfigured (%s: %s). "
                         "Job %s was put back untouched.", type(exc).__name__, exc, job.id)
            raise SystemExit(1) from exc
        except PERMANENT_ERRORS as exc:
            log.error("job %s failed permanently: %s: %s", job.id, type(exc).__name__, exc)
            queue.fail(conn, job, f"{type(exc).__name__}: {exc}", permanent=True)
        except Exception as exc:
            log.exception("job %s failed", job.id)
            retrying = queue.fail(conn, job, f"{type(exc).__name__}: {exc}")
            log.info("job %s %s", job.id, "will retry" if retrying else "gave up")
        else:
            if queue.complete(conn, job):
                log.info("job %s done", job.id)
            else:
                log.warning("job %s finished, but it had been handed to another worker; "
                            "left as it is", job.id)


def main() -> None:
    logging.basicConfig(level=logging.INFO, format="%(asctime)s %(levelname)s %(message)s")
    logging.getLogger("httpx").setLevel(logging.WARNING)  # per-request lines are noise
    model = os.environ.get("OPENAI_MODEL", "gpt-6-luna")
    recon_model = os.environ.get("RECON_MODEL") or model
    client = OpenAI()  # reads OPENAI_API_KEY
    worker = Worker(
        database_url=os.environ["DATABASE_URL"],
        deps=Deps(
            storage=SupabaseStorage(
                os.environ["SUPABASE_URL"],
                os.environ.get("SUPABASE_SECRET_KEY") or os.environ["SUPABASE_SERVICE_ROLE_KEY"],
                os.environ.get("SUPABASE_STORAGE_BUCKET", "documents"),
            ),
            extractor=OpenAIExtractor(
                model=model,
                reasoning_effort=os.environ.get("OPENAI_REASONING_EFFORT", "low"),
                client=client,
            ),
            embedder=OpenAIEmbedder(client=client),
            reconcile=partial(
                run_agent,
                model=recon_model,
                reasoning_effort=os.environ.get("RECON_REASONING_EFFORT", "medium"),
                client=client,
            ),
        ),
    )
    log.info("extracting with %s, reconciling with %s", model, recon_model)
    signal.signal(signal.SIGINT, worker.stop)
    signal.signal(signal.SIGTERM, worker.stop)
    worker.run()


if __name__ == "__main__":
    main()
