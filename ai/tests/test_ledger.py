"""Text-to-SQL permissions: a question only ever reads the asker's books.
Tests each layer: the parser (no database), then the database layers alone
(read-only transaction, recon_reader, the per-user views) with the parser
switched off. Database tests need TEST_DATABASE_URL."""

import json
import os
import uuid

import psycopg
import pytest

from rag import ledger
from rag.ledger import QueryRefused, check, run

BAD = [
    ("select set_config('recon.user_id', 'x', true)", "set_config"),
    ("select current_setting('recon.user_id')", "current_setting"),
    ("select * from public.users", "public.users"),
    ("select * from users", "unknown table"),
    ("select * from pg_catalog.pg_roles", "pg_catalog"),
    ("select 1; select 2", "exactly one"),
    ("update matches set status = 'confirmed'", "only SELECT"),
    ("delete from ledger.matches", "only SELECT"),
    ("reset role", "only SELECT"),
    ("select * into stolen from ledger.bills", "INTO"),
    ("select * from ledger.bills for update", "LOCK"),
    ("select pg_sleep(10)", "pg_sleep"),
    ("copy ledger.bills to stdout", "only SELECT"),
    ("select * from ledger.secrets", "no view"),
    ("select dblink_exec('x', 'y')", "dblink_exec"),
]


@pytest.mark.parametrize(("sql", "why"), BAD)
def test_parser_refuses(sql, why):
    with pytest.raises(QueryRefused, match=why):
        check(sql)


def test_parser_allows_ordinary_analysis():
    for sql in [
        "select sum(amount) from ledger.statement_lines where amount < 0 and account = 'bank'",
        "with v as (select vendor, sum(total) t from bills where not duplicate group by 1) "
        "select * from v order by t desc limit 3",
        "select to_char(date, 'YYYY-MM') m, count(*) from statement_lines group by 1",
        "select vendor, open_balance, rank() over (order by open_balance desc) from bills",
        "select s.date, d.vendor from ledger.statement_lines s join ledger.matches m "
        "on m.line_id = s.id join ledger.documents d on d.id = m.document_id",
    ]:
        check(sql)


# --- database ------------------------------------------------------------------

needs_db = pytest.mark.skipif(not os.environ.get("TEST_DATABASE_URL"),
                              reason="TEST_DATABASE_URL not set")


@pytest.fixture
def conn():
    with psycopg.connect(os.environ["TEST_DATABASE_URL"], autocommit=True) as c:
        yield c


@pytest.fixture
def two_users(conn):
    """Alice and Bob, each with a bank statement of one line and an invoice."""
    users = {}
    for name, amount in (("alice", "100.00"), ("bob", "999.00")):
        uid = conn.execute("INSERT INTO users (email, password_hash) VALUES (%s, 'x') "
                           "RETURNING id::text",
                           (f"ledger-{name}-{uuid.uuid4()}@example.com",)).fetchone()[0]
        for kind, data in (("bank", {"doc_type": "bank_statement"}),
                           ("inv", {"doc_type": "invoice", "due_date": "2026-04-01"})):
            doc = conn.execute(
                """INSERT INTO documents (user_id, storage_key, original_filename, content_hash)
                   VALUES (%s, %s, %s, %s) RETURNING id::text""",
                (uid, f"k/{uuid.uuid4()}", f"{kind}.pdf", uuid.uuid4().hex)).fetchone()[0]
            ext = conn.execute(
                """INSERT INTO extractions (document_id, model, prompt_version, vendor_name,
                       total_amount, currency, data)
                   VALUES (%s, 'm', 'p', %s, %s, 'USD', %s) RETURNING id::text""",
                (doc, f"{name} vendor", amount, json.dumps(data))).fetchone()[0]
            if kind == "bank":
                conn.execute(
                    """INSERT INTO transactions (extraction_id, user_id, txn_date, amount,
                           direction, narration) VALUES (%s, %s, '2026-03-10', %s, 'debit', %s)""",
                    (ext, uid, amount, f"{name.upper()} PAYMENT"))
        users[name] = uid
    yield users
    conn.execute("DELETE FROM users WHERE id = ANY(%s::uuid[])", (list(users.values()),))


@needs_db
def test_each_user_sees_only_their_own_rows(conn, two_users):
    for name, uid in two_users.items():
        r = run(conn, uid, "select description, amount, state from statement_lines")
        assert r.rows == [[f"{name.upper()} PAYMENT",
                           "-100" if name == "alice" else "-999", "unmatched"]]
        bills = run(conn, uid, "select vendor, open_balance, duplicate from ledger.bills")
        assert bills.rows == [[f"{name} vendor", "100" if name == "alice" else "999", False]]


@needs_db
def test_no_user_set_means_no_rows(conn, two_users):
    with conn.transaction():
        conn.execute("SET LOCAL ROLE recon_reader")
        assert conn.execute("SELECT count(*) FROM ledger.statement_lines").fetchone()[0] == 0
        raise psycopg.Rollback


@needs_db
@pytest.mark.parametrize(("sql", "error"), [
    ("select * from public.users", psycopg.errors.InsufficientPrivilege),
    ("select * from public.transactions", psycopg.errors.InsufficientPrivilege),
    ("update public.matches set status = 'confirmed'", psycopg.errors.ReadOnlySqlTransaction),
    ("create table ledger.stolen (x int)", psycopg.errors.ReadOnlySqlTransaction),
    ("reset role; select * from public.users", psycopg.errors.Error),
    ("select pg_sleep(5)", psycopg.errors.QueryCanceled),
])
def test_database_layers_hold_without_the_parser(conn, two_users, monkeypatch, sql, error):
    """If the parser let something through, the database still refuses it."""
    monkeypatch.setattr(ledger, "check", lambda s: s)
    with pytest.raises(error):
        run(conn, two_users["alice"], sql)
    # The connection is usable again afterwards (the transaction was rolled back).
    assert conn.execute("SELECT current_user = session_user").fetchone()[0]


@needs_db
def test_results_are_capped(conn, two_users, monkeypatch):
    monkeypatch.setattr(ledger, "MAX_ROWS", 0)
    r = run(conn, two_users["alice"], "select * from statement_lines")
    assert r.rows == [] and r.truncated
