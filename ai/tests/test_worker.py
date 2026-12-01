import hashlib
import os
import time
import uuid
from datetime import date
from decimal import Decimal
from types import SimpleNamespace

import psycopg
import pytest

from extraction.llm import LLMResult, Usage
from extraction.schemas import ExtractionResult, ExtraField, Invoice, LineItem
from recon.agent import AgentBusy
from worker import queue
from worker.handlers import Deps, PermanentJobError, handle_extract, handle_reconcile
from worker.heartbeat import Heartbeat
from worker.queue import Job


def test_backoff_grows_then_caps() -> None:
    assert [queue.backoff_seconds(n) for n in range(1, 7)] == [30, 120, 480, 1920, 3600, 3600]


# --- integration: needs a throwaway, migrated Postgres in TEST_DATABASE_URL ---

needs_db = pytest.mark.skipif(
    not os.environ.get("TEST_DATABASE_URL"), reason="TEST_DATABASE_URL not set"
)


@pytest.fixture
def conn():
    with psycopg.connect(os.environ["TEST_DATABASE_URL"], autocommit=True) as c:
        c.execute("DELETE FROM jobs")  # isolated queue for each test
        yield c


@pytest.fixture
def document(conn):
    """A user with one uploaded document and its queued extract job."""
    user_id = conn.execute(
        "INSERT INTO users (email, password_hash) VALUES (%s, 'x') RETURNING id::text",
        (f"worker-{uuid.uuid4()}@example.com",),
    ).fetchone()[0]
    content = b"%PDF-1.7 test"
    doc_id = conn.execute(
        """INSERT INTO documents (user_id, storage_key, original_filename, content_hash,
               content_type, size_bytes)
           VALUES (%s, 'k/doc.pdf', 'doc.pdf', %s, 'application/pdf', %s) RETURNING id::text""",
        (user_id, hashlib.sha256(content).hexdigest(), len(content)),
    ).fetchone()[0]
    conn.execute("INSERT INTO jobs (document_id, kind) VALUES (%s, 'extract')", (doc_id,))
    yield doc_id, content
    conn.execute("DELETE FROM users WHERE id = %s", (user_id,))


def status(conn, doc_id):
    return conn.execute(
        """SELECT j.status, j.attempts, d.status, j.run_after > now(), j.last_error
           FROM jobs j JOIN documents d ON d.id = j.document_id WHERE d.id = %s""",
        (doc_id,),
    ).fetchone()


@needs_db
def test_claim_complete(conn, document):
    doc_id, _ = document
    job = queue.claim(conn)
    assert job is not None and job.document_id == doc_id and job.attempts == 1
    assert status(conn, doc_id)[:3] == ("running", 1, "extracting")
    assert queue.claim(conn) is None, "a running job must not be claimed twice"

    queue.complete(conn, job)
    assert status(conn, doc_id)[:3] == ("done", 1, "extracted")


@needs_db
def test_fail_retries_with_backoff_then_gives_up(conn, document):
    doc_id, _ = document
    conn.execute("UPDATE jobs SET max_attempts = 2")

    job = queue.claim(conn)
    assert queue.fail(conn, job, "boom") is True
    assert status(conn, doc_id) == ("queued", 1, "uploaded", True, "boom")
    assert queue.claim(conn) is None, "must wait for run_after"

    conn.execute("UPDATE jobs SET run_after = now()")
    job = queue.claim(conn)
    assert job.attempts == 2
    assert queue.fail(conn, job, "boom again") is False
    assert status(conn, doc_id)[:3] == ("failed", 2, "failed")


@needs_db
def test_requeue_stale(conn, document):
    doc_id, _ = document
    queue.claim(conn)
    assert queue.requeue_stale(conn) == 0, "a fresh lock is not stale"

    conn.execute("UPDATE jobs SET locked_at = now() - interval '1 hour', "
                 "heartbeat_at = now() - interval '1 hour'")
    assert queue.requeue_stale(conn) == 1
    assert status(conn, doc_id)[:3] == ("queued", 1, "uploaded")


class FakeStorage:
    def __init__(self, data: bytes) -> None:
        self.data = data

    def download(self, key: str) -> bytes:
        assert key == "k/doc.pdf"
        return self.data


class FakeExtractor:
    """Returns a fixed, internally consistent invoice instead of calling OpenAI."""

    def __init__(self) -> None:
        self.calls = 0

    def extract(self, parts):
        self.calls += 1
        assert parts[0]["type"] == "input_file"
        result = ExtractionResult(
            doc_type="invoice", receipt=None, bank_statement=None, credit_note=None,
            card_statement=None, instructions_to_ai=[],
            invoice=Invoice(
                vendor_name="Acme Supplies", invoice_number="A-221",
                invoice_date=date(2026, 3, 10), due_date=None, currency="NGN",
                subtotal=None, tax_amount=None, total_amount=450000.0,
                line_items=[
                    LineItem(description="Paper bags", quantity=20, unit_price=8000.0,
                             amount=160000.0),
                    LineItem(description="Boxes", quantity=50, unit_price=5000.0,
                             amount=250000.0),
                    LineItem(description="Delivery", quantity=1, unit_price=40000.0,
                             amount=40000.0),
                ],
                notes=None,
                extra_fields=[ExtraField(name="PO Number", value="PO-77")],
            ),
        )
        usage = Usage(input_tokens=1200, output_tokens=300, latency_ms=900,
                      cost_usd=Decimal("0.00027"))
        return LLMResult(result=result, model="fake-model", usage=usage)


def job_for(doc_id: str) -> Job:
    return Job(id="j", document_id=doc_id, kind="extract", attempts=1, max_attempts=5)


@needs_db
def test_handle_extract_saves_result(conn, document):
    doc_id, content = document
    extractor = FakeExtractor()
    deps = Deps(storage=FakeStorage(content), extractor=extractor)

    handle_extract(conn, deps, job_for(doc_id))
    handle_extract(conn, deps, job_for(doc_id))  # a job that runs twice

    rows = conn.execute(
        """SELECT e.vendor_name, e.total_amount, e.reference_no, e.confidence,
                  e.input_tokens, e.cost_usd, e.data->'extra_fields'->0->>'value', d.doc_type
           FROM extractions e JOIN documents d ON d.id = e.document_id
           WHERE e.document_id = %s""",
        (doc_id,),
    ).fetchall()
    assert extractor.calls == 2
    assert len(rows) == 1, "a re-run must replace the result, not add a second one"
    assert rows[0] == ("Acme Supplies", Decimal("450000.0000"), "A-221", Decimal("1.000"),
                       1200, Decimal("0.000270"), "PO-77", "invoice")

    lines = conn.execute(
        """SELECT line_no, description, amount FROM line_items li
           JOIN extractions e ON e.id = li.extraction_id
           WHERE e.document_id = %s ORDER BY line_no""",
        (doc_id,),
    ).fetchall()
    assert [(n, d) for n, d, _ in lines] == [(1, "Paper bags"), (2, "Boxes"), (3, "Delivery")]


@needs_db
def test_handle_extract_rejects_tampered_file(conn, document):
    doc_id, _ = document
    deps = Deps(storage=FakeStorage(b"tampered"), extractor=FakeExtractor())
    with pytest.raises(PermanentJobError, match="hash"):
        handle_extract(conn, deps, job_for(doc_id))


@needs_db
def test_permanent_failure_skips_retries(conn, document):
    doc_id, _ = document
    job = queue.claim(conn)
    assert queue.fail(conn, job, "unsupported", permanent=True) is False
    assert status(conn, doc_id)[:3] == ("failed", 1, "failed")


@needs_db
def test_release_does_not_count_the_attempt(conn, document):
    doc_id, _ = document
    job = queue.claim(conn)
    queue.release(conn, job)
    assert status(conn, doc_id)[:4] == ("queued", 0, "uploaded", False)
    assert queue.claim(conn).attempts == 1


# --- reconcile jobs ---------------------------------------------------------


def user_of(conn, doc_id):
    return conn.execute("SELECT user_id::text FROM documents WHERE id = %s",
                        (doc_id,)).fetchone()[0]


def reconcile_jobs(conn, user_id):
    return conn.execute(
        """SELECT status, run_after - now() > interval '30 seconds' FROM jobs
           WHERE kind = 'reconcile' AND user_id = %s ORDER BY created_at""",
        (user_id,)).fetchall()


@needs_db
def test_schedule_reconcile_waits_for_quiet_then_caps(conn, document):
    user_id = user_of(conn, document[0])
    queue.schedule_reconcile(conn, user_id)
    queue.schedule_reconcile(conn, user_id)  # another upload: same job, pushed back
    assert reconcile_jobs(conn, user_id) == [("queued", True)]

    # Uploads that never stop can't delay it past the cap.
    conn.execute("UPDATE jobs SET created_at = now() - interval '1 hour' "
                 "WHERE kind = 'reconcile'")
    queue.schedule_reconcile(conn, user_id)
    assert reconcile_jobs(conn, user_id) == [("queued", False)]


@needs_db
def test_reconcile_job_is_claimed_without_a_document(conn, document):
    doc_id, _ = document
    user_id = user_of(conn, doc_id)
    conn.execute("DELETE FROM jobs")
    queue.schedule_reconcile(conn, user_id)
    conn.execute("UPDATE jobs SET run_after = now()")
    job = queue.claim(conn)
    assert (job.kind, job.user_id, job.document_id, job.max_attempts) == (
        "reconcile", user_id, None, 3)
    queue.complete(conn, job)
    assert conn.execute("SELECT status FROM documents WHERE id = %s",
                        (doc_id,)).fetchone()[0] == "uploaded"  # untouched


@needs_db
def test_extraction_schedules_a_reconcile(conn, document):
    doc_id, content = document
    handle_extract(conn, Deps(FakeStorage(content), FakeExtractor()), job_for(doc_id))
    assert reconcile_jobs(conn, user_of(conn, doc_id)) == [("queued", True)]


class FakeReconciler:
    def __init__(self, error=None):
        self.calls, self.error = [], error

    def __call__(self, conn, user_id):
        self.calls.append(user_id)
        if self.error:
            raise self.error
        return SimpleNamespace(status="finished", latency_ms=1, usage=SimpleNamespace(
            turns=1, tool_calls=1, input_tokens=1, output_tokens=1, cost_usd=None))


def reconcile_job(user_id):
    return Job(id="r", document_id=None, kind="reconcile", attempts=1, max_attempts=3,
               user_id=user_id)


def add_statement_line(conn, doc_id, user_id):
    e = conn.execute("""INSERT INTO extractions (document_id, model, prompt_version)
                        VALUES (%s, 'm', 'p') RETURNING id""", (doc_id,)).fetchone()[0]
    conn.execute("""INSERT INTO transactions (extraction_id, user_id, txn_date, amount, direction)
                    VALUES (%s, %s, '2026-03-01', 10, 'debit')""", (e, user_id))


@needs_db
def test_handle_reconcile(conn, document):
    doc_id, _ = document
    user_id = user_of(conn, doc_id)
    fake = FakeReconciler()
    deps = Deps(FakeStorage(b""), FakeExtractor(), reconcile=fake)

    # The document's extract job is still queued: wait for it, don't run.
    handle_reconcile(conn, deps, reconcile_job(user_id))
    assert fake.calls == [] and reconcile_jobs(conn, user_id) == [("queued", True)]

    # Extracted, but no statement lines: nothing to reconcile, no model call.
    conn.execute("DELETE FROM jobs")
    handle_reconcile(conn, deps, reconcile_job(user_id))
    assert fake.calls == []

    add_statement_line(conn, doc_id, user_id)
    handle_reconcile(conn, deps, reconcile_job(user_id))
    assert fake.calls == [user_id]


@needs_db
def test_handle_reconcile_when_busy_reschedules(conn, document):
    doc_id, _ = document
    user_id = user_of(conn, doc_id)
    conn.execute("DELETE FROM jobs")
    add_statement_line(conn, doc_id, user_id)
    deps = Deps(FakeStorage(b""), FakeExtractor(), reconcile=FakeReconciler(AgentBusy("x")))
    handle_reconcile(conn, deps, reconcile_job(user_id))
    assert reconcile_jobs(conn, user_id) == [("queued", True)]



# --- liveness ---------------------------------------------------------------


def quiet_for(conn, minutes):
    conn.execute("UPDATE jobs SET locked_at = now() - interval '2 hours', "
                 "heartbeat_at = now() - make_interval(mins => %s) WHERE status = 'running'",
                 (minutes,))


@needs_db
def test_a_job_with_a_heartbeat_is_never_stale(conn, document):
    queue.claim(conn)
    quiet_for(conn, 1)  # running for 2 hours, but alive a minute ago
    assert queue.requeue_stale(conn) == 0


@needs_db
def test_reconcile_jobs_get_a_longer_limit(conn, document):
    user_id = user_of(conn, document[0])
    conn.execute("DELETE FROM jobs")
    queue.schedule_reconcile(conn, user_id)
    conn.execute("UPDATE jobs SET run_after = now()")
    queue.claim(conn)
    quiet_for(conn, 15)  # would be stale for an extract job (10 min)
    assert queue.requeue_stale(conn) == 0
    quiet_for(conn, 31)
    assert queue.requeue_stale(conn) == 1


@needs_db
def test_a_worker_that_lost_its_job_cannot_finish_it(conn, document):
    old = queue.claim(conn)
    quiet_for(conn, 60)
    queue.requeue_stale(conn)
    new = queue.claim(conn)  # another worker takes it over
    assert new.attempts == 2

    assert queue.complete(conn, old) is False
    assert queue.heartbeat(conn, old) is False
    assert queue.fail(conn, old, "late") is True  # (would retry) but changes nothing
    assert status(conn, document[0])[:2] == ("running", 2)
    assert queue.complete(conn, new) is True


@needs_db
def test_failed_reconcile_job_gives_way_to_a_newer_one(conn, document):
    user_id = user_of(conn, document[0])
    conn.execute("DELETE FROM jobs")
    queue.schedule_reconcile(conn, user_id)
    conn.execute("UPDATE jobs SET run_after = now()")
    running = queue.claim(conn)
    queue.schedule_reconcile(conn, user_id)  # a document finished meanwhile

    assert queue.fail(conn, running, "openai timeout") is False  # no unique-index error
    rows = conn.execute("SELECT status, last_error FROM jobs WHERE kind = 'reconcile' "
                        "ORDER BY created_at").fetchall()
    assert rows[0][0] == "done" and "superseded" in rows[0][1]
    assert rows[1] == ("queued", None)


@needs_db
def test_heartbeat_thread_keeps_the_job_fresh(conn, document):
    job = queue.claim(conn)
    quiet_for(conn, 60)
    with Heartbeat(os.environ["TEST_DATABASE_URL"], job, every=0.05):
        time.sleep(0.3)
    assert queue.requeue_stale(conn) == 0
