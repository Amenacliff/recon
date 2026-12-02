"""A person's reconciliation decisions survive re-extracting a statement."""

import os
import uuid
from datetime import date
from decimal import Decimal

import psycopg
import pytest

from extraction.checks import Check
from extraction.decisions import Line, pair_lines
from extraction.llm import Usage
from extraction.save import save_extraction
from extraction.schemas import ExtractionResult

D = date(2026, 3, 10)


def line(id, amount, narration, d=D, direction="debit"):
    return Line(id, d, Decimal(amount), direction, narration)


def test_pairing_ignores_case_spacing_and_order():
    old = [line("o1", "100", "ACME  Supplies"), line("o2", "5", "FEE")]
    new = [line("n2", "5.0000", "fee"), line("n1", "100", "acme supplies")]
    assert pair_lines(old, new) == {"o1": "n1", "o2": "n2"}


def test_identical_lines_pair_in_order_and_a_vanished_line_is_unpaired():
    old = [line("o1", "9", "COFFEE"), line("o2", "9", "COFFEE"), line("o3", "9", "COFFEE")]
    new = [line("n1", "9", "COFFEE"), line("n2", "9", "COFFEE")]
    assert pair_lines(old, new) == {"o1": "n1", "o2": "n2"}


def test_narration_read_differently_pairs_only_when_unique():
    old = [line("o1", "100", "ACME SUPPLES"), line("o2", "7", "X"), line("o3", "7", "Y")]
    new = [line("n1", "100", "ACME SUPPLIES"), line("n2", "7", "X2"), line("n3", "7", "Y2")]
    assert pair_lines(old, new) == {"o1": "n1"}  # the two 7s are ambiguous


# --- through save_extraction, against Postgres ------------------------------

db = pytest.mark.skipif(not os.environ.get("TEST_DATABASE_URL"),
                        reason="TEST_DATABASE_URL not set")


@pytest.fixture
def conn():
    with psycopg.connect(os.environ["TEST_DATABASE_URL"], autocommit=True) as c:
        yield c


def statement(*lines):
    return ExtractionResult.model_validate({
        "doc_type": "bank_statement", "invoice": None, "credit_note": None, "receipt": None,
        "card_statement": None, "instructions_to_ai": [],
        "bank_statement": {
            "bank_name": "Bank", "account_name": None, "account_last4": "1234",
            "currency": "USD", "period_start": None, "period_end": None,
            "opening_balance": None, "closing_balance": None, "extra_fields": [],
            "transactions": [{"txn_date": d, "description": n, "counterparty": None,
                              "amount": a, "direction": dr, "balance": None}
                             for d, n, a, dr in lines]}})


USAGE = Usage(input_tokens=1, output_tokens=1, latency_ms=1, cost_usd=Decimal(0))


def save(conn, user, doc, result, prompt="p1"):
    return save_extraction(conn, document_id=doc, user_id=user, result=result, model="m",
                           prompt_version=prompt, usage=USAGE,
                           checks=[Check("x", True, "")])


@db
@pytest.mark.parametrize("prompt", ["p1", "p2"])  # same prompt replaces; a new one adds
def test_reviewed_matches_survive_reextraction(conn, prompt):
    user = conn.execute("INSERT INTO users (email, password_hash) VALUES (%s, 'x') "
                        "RETURNING id::text", (f"dec-{uuid.uuid4()}@example.com",)).fetchone()[0]
    try:
        def doc(name):
            return conn.execute(
                """INSERT INTO documents (user_id, storage_key, original_filename, content_hash)
                   VALUES (%s, %s, %s, %s) RETURNING id::text""",
                (user, f"k/{name}", name, uuid.uuid4().hex)).fetchone()[0]

        bank, card = doc("bank.pdf"), doc("card.pdf")
        lines = [("2026-03-01", "ACME", 100, "debit"), ("2026-03-02", "FEE", 5, "debit"),
                 ("2026-03-03", "VISA PAYMENT", 50, "debit"), ("2026-03-04", "GONE", 9, "debit")]
        save(conn, user, bank, statement(*lines))
        card_ext = conn.execute(
            """INSERT INTO extractions (document_id, model, prompt_version, data)
               VALUES (%s, 'm', 'p1', '{"doc_type": "card_statement"}') RETURNING id""",
            (card,)).fetchone()[0]
        card_in = conn.execute(
            """INSERT INTO transactions (extraction_id, user_id, txn_date, amount, direction)
               VALUES (%s, %s, '2026-03-03', 50, 'credit') RETURNING id::text""",
            (card_ext, user)).fetchone()[0]

        def tid(narration):
            return conn.execute(
                """SELECT t.id::text FROM transactions t
                   JOIN extractions e ON e.id = t.extraction_id
                   WHERE e.document_id = %s AND t.narration = %s
                   ORDER BY e.created_at DESC LIMIT 1""", (bank, narration)).fetchone()[0]

        def match(t, kind, status, related=None, note=None):
            conn.execute(
                """INSERT INTO matches (user_id, transaction_id, related_transaction_id, kind,
                       method, reason, status, note)
                   VALUES (%s, %s, %s, %s, 'agent', 'r', %s, %s)""",
                (user, t, related, kind, status, note))

        match(tid("ACME"), "missing_document", "confirmed", note="asked the client")
        match(tid("FEE"), "income", "rejected", note="it's a fee")
        match(tid("FEE"), "bank_fee", "proposed")
        match(tid("VISA PAYMENT"), "transfer", "confirmed", related=card_in)
        match(card_in, "transfer", "confirmed", related=tid("VISA PAYMENT"))
        match(tid("GONE"), "bank_fee", "confirmed")

        # Re-extracted: lines in another order, a narration in different case,
        # and the 9.00 line no longer there.
        save(conn, user, bank, statement(lines[2], ("2026-03-02", "fee", 5, "debit"), lines[0]),
             prompt=prompt)

        rows = conn.execute(
            """SELECT coalesce(t.narration, 'card'), m.kind, m.status, m.note,
                      r.narration, (t.extraction_id = latest.id OR t.id = %s) AS on_latest
               FROM matches m JOIN transactions t ON t.id = m.transaction_id
               LEFT JOIN transactions r ON r.id = m.related_transaction_id,
               LATERAL (SELECT id FROM extractions WHERE document_id = %s
                        ORDER BY created_at DESC LIMIT 1) latest
               WHERE m.user_id = %s""", (card_in, bank, user)).fetchall()
        assert sorted(rows) == [
            ("ACME", "missing_document", "confirmed", "asked the client", None, True),
            ("VISA PAYMENT", "transfer", "confirmed", None, None, True),  # partner: card line
            ("card", "transfer", "confirmed", None, "VISA PAYMENT", True),
            ("fee", "income", "rejected", "it's a fee", None, True),
        ]  # the proposal is gone (a new run will propose), and so is the vanished line's
    finally:
        conn.execute("DELETE FROM users WHERE id = %s", (user,))


@db
def test_reextraction_waits_for_a_locked_line(conn):
    """A person (or the agent) holding a line's lock blocks re-extraction."""
    user = conn.execute("INSERT INTO users (email, password_hash) VALUES (%s, 'x') "
                        "RETURNING id::text", (f"dec-{uuid.uuid4()}@example.com",)).fetchone()[0]
    try:
        bank = conn.execute(
            """INSERT INTO documents (user_id, storage_key, original_filename, content_hash)
               VALUES (%s, 'k/b', 'b.pdf', %s) RETURNING id::text""",
            (user, uuid.uuid4().hex)).fetchone()[0]
        lines = [("2026-03-01", "ACME", 100, "debit")]
        save(conn, user, bank, statement(*lines))
        with psycopg.connect(os.environ["TEST_DATABASE_URL"]) as other:  # holds the lock
            other.execute("SELECT 1 FROM transactions t JOIN extractions e "
                          "ON e.id = t.extraction_id WHERE e.document_id = %s FOR UPDATE",
                          (bank,))
            conn.execute("SET lock_timeout = '200ms'")
            with pytest.raises(psycopg.errors.LockNotAvailable):
                # A new prompt version leaves the old lines in place, so only
                # detach's own lock makes it wait.
                save(conn, user, bank, statement(*lines), prompt="p2")
            conn.execute("RESET lock_timeout")
    finally:
        conn.execute("DELETE FROM users WHERE id = %s", (user,))
