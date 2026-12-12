"""The jobs table as a work queue.

Every function takes a psycopg connection in autocommit mode and does its
writes inside one transaction, so a job's status and its document's status
always change together.

Liveness: while a job runs, its worker sends a heartbeat (worker/heartbeat.py).
A running job is only treated as abandoned once its heartbeat has been quiet
for its kind's limit, however long the job itself takes. And a worker that
lost its job that way can no longer finish or fail it: every update below is
checked against the attempt that claimed it.
"""

from __future__ import annotations

from dataclasses import dataclass

import psycopg

HEARTBEAT_SECONDS = 30
# How long a running job's heartbeat may be quiet before its worker is presumed
# dead and the job goes back to the queue.
STALE_AFTER_MINUTES = {"extract": 10, "reconcile": 30}  # index jobs use extract's
RECONCILE_DELAY_SECONDS = 60     # wait for uploads to go quiet...
RECONCILE_MAX_WAIT_SECONDS = 600  # ...but never longer than this


@dataclass(frozen=True)
class Job:
    id: str
    document_id: str | None  # extract and index jobs
    kind: str
    attempts: int  # including the current one
    max_attempts: int
    user_id: str | None = None  # reconcile jobs


# Pick the oldest due job. SKIP LOCKED makes concurrent workers pass over rows
# another worker is claiming, instead of waiting or taking the same job.
_CLAIM = """
UPDATE jobs
SET status = 'running', attempts = attempts + 1, locked_at = now(), heartbeat_at = now()
WHERE id = (
    SELECT id FROM jobs
    WHERE status = 'queued' AND run_after <= now()
    ORDER BY run_after
    LIMIT 1
    FOR UPDATE SKIP LOCKED
)
RETURNING id::text, document_id::text, kind, attempts, max_attempts, user_id::text
"""

# Only the attempt that claimed the job may change it.
_OURS = "id = %(id)s AND status = 'running' AND attempts = %(attempts)s"


def claim(conn: psycopg.Connection) -> Job | None:
    """Claim the next due job (and mark its document, if any, as extracting)."""
    with conn.transaction():
        row = conn.execute(_CLAIM).fetchone()
        if row is None:
            return None
        job = Job(*row)
        _set_document_status(conn, job, "extracting")
        return job


def heartbeat(conn: psycopg.Connection, job: Job) -> bool:
    """Show the job is still alive. False if it is no longer ours."""
    cur = conn.execute(f"UPDATE jobs SET heartbeat_at = now() WHERE {_OURS}", _ids(job))
    return cur.rowcount == 1


def complete(conn: psycopg.Connection, job: Job) -> bool:
    """Mark the job done. False if it was no longer ours (nothing changed)."""
    with conn.transaction():
        if not _update(conn, job, "status = 'done', finished_at = now(), last_error = NULL"):
            return False
        _set_document_status(conn, job, "extracted")
        return True


def fail(conn: psycopg.Connection, job: Job, error: str, *, permanent: bool = False) -> bool:
    """Record a failed attempt. Retries later with backoff, or marks the job
    and document failed once attempts run out (or at once if permanent).
    Returns True if it will retry."""
    error = error[:2000]
    with conn.transaction():
        if permanent or job.attempts >= job.max_attempts:
            if _update(conn, job, "status = 'failed', finished_at = now(), last_error = %(error)s",
                       error=error):
                _set_document_status(conn, job, "failed")
            return False
        if _superseded(conn, job, error):
            return False
        if _update(conn, job, """status = 'queued', last_error = %(error)s,
                       run_after = now() + make_interval(secs => %(backoff)s)""",
                   error=error, backoff=backoff_seconds(job.attempts)):
            _set_document_status(conn, job, "uploaded")
        return True


def release(conn: psycopg.Connection, job: Job) -> None:
    """Put a claimed job back without counting the attempt: the failure was
    the worker's (e.g. a bad API key), not the document's."""
    with conn.transaction():
        if _superseded(conn, job, "released by the worker"):
            return
        if _update(conn, job, """status = 'queued', attempts = greatest(attempts - 1, 0),
                       run_after = now()"""):
            _set_document_status(conn, job, "uploaded")


def requeue_stale(conn: psycopg.Connection) -> int:
    """Return jobs whose heartbeat went quiet (their worker died) to the queue,
    or fail them if they're out of attempts. A stale reconcile job is closed
    instead when a newer one for the same user is already waiting. Returns how
    many it touched."""
    with conn.transaction():
        rows = conn.execute(
            """UPDATE jobs j
               SET status = CASE
                       WHEN attempts >= max_attempts THEN 'failed'
                       WHEN kind = 'reconcile' AND EXISTS (
                           SELECT 1 FROM jobs q WHERE q.kind = 'reconcile'
                              AND q.status = 'queued' AND q.user_id = j.user_id) THEN 'done'
                       ELSE 'queued' END,
                   finished_at = CASE WHEN attempts >= max_attempts THEN now() END,
                   locked_at = NULL,
                   last_error = 'worker stopped responding'
               WHERE status = 'running'
                 AND coalesce(heartbeat_at, locked_at) < now() - make_interval(mins =>
                         CASE kind WHEN 'reconcile' THEN %(reconcile)s ELSE %(extract)s END)
               RETURNING document_id::text, status, kind""",
            STALE_AFTER_MINUTES,
        ).fetchall()
        for document_id, status, kind in rows:
            if kind == "extract":
                _set_document_status(
                    conn, document_id, "failed" if status == "failed" else "uploaded"
                )
        return len(rows)


def enqueue_index(conn: psycopg.Connection, document_id: str) -> None:
    """Make a document searchable once it's extracted."""
    conn.execute("INSERT INTO jobs (kind, document_id) VALUES ('index', %s)", (document_id,))


def schedule_reconcile(conn: psycopg.Connection, user_id: str) -> None:
    """Reconcile the user once their uploads go quiet. Each call pushes the
    waiting job's start back by RECONCILE_DELAY_SECONDS, so a batch of uploads
    leads to one run, but never later than RECONCILE_MAX_WAIT_SECONDS after the
    job was first scheduled. Agent runs cost money, so 3 attempts, not 5."""
    conn.execute(
        """INSERT INTO jobs (kind, user_id, max_attempts, run_after)
           VALUES ('reconcile', %(user)s, 3, now() + make_interval(secs => %(delay)s))
           ON CONFLICT (user_id) WHERE kind = 'reconcile' AND status = 'queued'
           DO UPDATE SET run_after = least(now() + make_interval(secs => %(delay)s),
                                           jobs.created_at + make_interval(secs => %(max)s))""",
        {"user": user_id, "delay": RECONCILE_DELAY_SECONDS, "max": RECONCILE_MAX_WAIT_SECONDS},
    )


def backoff_seconds(attempts: int) -> int:
    """Wait before retry: 30s, 2m, 8m, 32m, then capped at 1h."""
    return min(30 * 4 ** (attempts - 1), 3600)


def _update(conn: psycopg.Connection, job: Job, set_sql: str, **params) -> bool:
    """Apply SET set_sql to the job (clearing its lock) if it is still ours."""
    cur = conn.execute(f"UPDATE jobs SET {set_sql}, locked_at = NULL WHERE {_OURS}",
                       {**_ids(job), **params})
    return cur.rowcount == 1


def _superseded(conn: psycopg.Connection, job: Job, error: str) -> bool:
    """A reconcile job can't go back to the queue while a newer one for the same
    user is waiting (one waiting job per user); that newer job will do the work,
    so close this one."""
    if job.kind != "reconcile":
        return False
    newer = conn.execute(
        "SELECT 1 FROM jobs WHERE kind = 'reconcile' AND status = 'queued' AND user_id = %s",
        (job.user_id,)).fetchone()
    if newer is None:
        return False
    _update(conn, job, "status = 'done', finished_at = now(), last_error = %(error)s",
            error=f"superseded by a newer reconcile job ({error})")
    return True


def _ids(job: Job) -> dict:
    return {"id": job.id, "attempts": job.attempts}


def _set_document_status(conn: psycopg.Connection, job_or_id: Job | str | None,
                         status: str) -> None:
    """Only extract jobs move a document through uploaded → extracting →
    extracted; an index job leaves its document's status alone."""
    if isinstance(job_or_id, Job):
        if job_or_id.kind != "extract":
            return
        job_or_id = job_or_id.document_id
    document_id = job_or_id
    if document_id is None:
        return
    conn.execute(
        "UPDATE documents SET status = %s, updated_at = now() WHERE id = %s",
        (status, document_id),
    )
