"""Keep a running job's heartbeat fresh while it works.

    with Heartbeat(database_url, job):
        handler(conn, deps, job)

A background thread updates the job's heartbeat_at every HEARTBEAT_SECONDS on
its own connection (the job's connection is busy doing the work, and psycopg
connections aren't shared between threads). If the job turns out to be no
longer ours (it was requeued), the thread stops and says so; the worker's
final complete/fail is then a no-op.
"""

from __future__ import annotations

import logging
import threading

import psycopg

from worker import queue
from worker.queue import Job

log = logging.getLogger(__name__)


class Heartbeat:
    def __init__(self, database_url: str, job: Job, every: float = queue.HEARTBEAT_SECONDS):
        self.database_url = database_url
        self.job = job
        self.every = every
        self._stop = threading.Event()
        self._thread = threading.Thread(target=self._run, name=f"heartbeat-{job.id}",
                                        daemon=True)

    def __enter__(self) -> Heartbeat:
        self._thread.start()
        return self

    def __exit__(self, *_: object) -> None:
        self._stop.set()
        self._thread.join()

    def _run(self) -> None:
        conn: psycopg.Connection | None = None
        try:
            while not self._stop.wait(self.every):
                try:
                    conn = conn or psycopg.connect(self.database_url, autocommit=True)
                    if not queue.heartbeat(conn, self.job):
                        log.warning("job %s is no longer ours (requeued?); "
                                    "stopping its heartbeat", self.job.id)
                        return
                except psycopg.Error:
                    log.warning("heartbeat for job %s failed; retrying", self.job.id,
                                exc_info=True)
                    if conn is not None:
                        conn.close()
                    conn = None
        finally:
            if conn is not None:
                conn.close()
