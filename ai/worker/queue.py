"""The jobs table as a work queue.

Every function takes a psycopg connection in autocommit mode and does its
writes inside one transaction, so a job's status and its document's status
always change together.
"""

from __future__ import annotations

from dataclasses import dataclass

import psycopg

STALE_AFTER_MINUTES = 10  # a running job untouched this long belongs to a dead worker


@dataclass(frozen=True)
class Job:
    id: str
    document_id: str
    kind: str
    attempts: int  # including the current one
    max_attempts: int


# Pick the oldest due job. SKIP LOCKED makes concurrent workers pass over rows
# another worker is claiming, instead of waiting or taking the same job.
_CLAIM = """
UPDATE jobs
SET status = 'running', attempts = attempts + 1, locked_at = now()
WHERE id = (
    SELECT id FROM jobs
    WHERE status = 'queued' AND run_after <= now()
    ORDER BY run_after
    LIMIT 1
    FOR UPDATE SKIP LOCKED
)
RETURNING id::text, document_id::text, kind, attempts, max_attempts
"""


def claim(conn: psycopg.Connection) -> Job | None:
    """Claim the next due job and mark its document as extracting."""
    with conn.transaction():
        row = conn.execute(_CLAIM).fetchone()
        if row is None:
            return None
        job = Job(*row)
        _set_document_status(conn, job.document_id, "extracting")
        return job


def complete(conn: psycopg.Connection, job: Job) -> None:
    with conn.transaction():
        conn.execute(
            """UPDATE jobs SET status = 'done', finished_at = now(), locked_at = NULL,
                   last_error = NULL
               WHERE id = %s""",
            (job.id,),
        )
        _set_document_status(conn, job.document_id, "extracted")


def fail(conn: psycopg.Connection, job: Job, error: str, *, permanent: bool = False) -> bool:
    """Record a failed attempt. Retries later with backoff, or marks the job
    and document failed once attempts run out (or at once if permanent).
    Returns True if it will retry."""
    error = error[:2000]
    with conn.transaction():
        if permanent or job.attempts >= job.max_attempts:
            conn.execute(
                """UPDATE jobs SET status = 'failed', finished_at = now(), locked_at = NULL,
                       last_error = %s
                   WHERE id = %s""",
                (error, job.id),
            )
            _set_document_status(conn, job.document_id, "failed")
            return False

        conn.execute(
            """UPDATE jobs SET status = 'queued', locked_at = NULL, last_error = %s,
                   run_after = now() + make_interval(secs => %s)
               WHERE id = %s""",
            (error, backoff_seconds(job.attempts), job.id),
        )
        _set_document_status(conn, job.document_id, "uploaded")
        return True


def release(conn: psycopg.Connection, job: Job) -> None:
    """Put a claimed job back without counting the attempt: the failure was
    the worker's (e.g. a bad API key), not the document's."""
    with conn.transaction():
        conn.execute(
            """UPDATE jobs SET status = 'queued', attempts = greatest(attempts - 1, 0),
                   locked_at = NULL, run_after = now()
               WHERE id = %s""",
            (job.id,),
        )
        _set_document_status(conn, job.document_id, "uploaded")


def requeue_stale(conn: psycopg.Connection) -> int:
    """Return jobs stuck in 'running' (their worker died) to the queue, or fail
    them if they're out of attempts. Returns how many it touched."""
    with conn.transaction():
        rows = conn.execute(
            """UPDATE jobs
               SET status = CASE WHEN attempts >= max_attempts THEN 'failed' ELSE 'queued' END,
                   finished_at = CASE WHEN attempts >= max_attempts THEN now() END,
                   locked_at = NULL,
                   last_error = 'worker stopped responding'
               WHERE status = 'running'
                 AND locked_at < now() - make_interval(mins => %s)
               RETURNING document_id::text, status""",
            (STALE_AFTER_MINUTES,),
        ).fetchall()
        for document_id, status in rows:
            _set_document_status(
                conn, document_id, "failed" if status == "failed" else "uploaded"
            )
        return len(rows)


def backoff_seconds(attempts: int) -> int:
    """Wait before retry: 30s, 2m, 8m, 32m, then capped at 1h."""
    return min(30 * 4 ** (attempts - 1), 3600)


def _set_document_status(conn: psycopg.Connection, document_id: str, status: str) -> None:
    conn.execute(
        "UPDATE documents SET status = %s, updated_at = now() WHERE id = %s",
        (status, document_id),
    )
