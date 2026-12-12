"""Read-only SQL over one user's books, for questions with a number as the answer.

The model writes a query against the ledger views (migration 00017); run()
checks it, then runs it so it can only ever read that user's rows:

    1. check()   parse with sqlglot: exactly one SELECT, only ledger views (or
                 its own CTEs), and only allowlisted functions. That rules out
                 writes, SET/RESET, set_config() (which could change whose rows
                 the views show), pg_sleep(), catalog tables, SELECT INTO...
    2. run it    in a READ ONLY transaction, with a statement timeout, the
                 user's id in recon.user_id, and the role switched to
                 recon_reader, which can read the ledger views and nothing else
    3. roll back, return at most MAX_ROWS rows

Each layer would stop most mistakes on its own; together they have to all fail
before anything leaks. Errors go back to the model so it can fix its query.
"""

from __future__ import annotations

import datetime as dt
import logging
from dataclasses import dataclass
from decimal import Decimal

import psycopg
import sqlglot
from sqlglot import exp

# sqlglot logs a warning for statements it falls back on; check() refuses them anyway.
logging.getLogger("sqlglot").setLevel(logging.ERROR)

MAX_ROWS = 200
TIMEOUT = "3s"

VIEWS = {"documents", "bills", "line_items", "statement_lines", "matches", "flags"}

# Functions sqlglot knows by name. Aggregates (sum, count, avg, string_agg...)
# are allowed as a class.
_SAFE = (
    exp.Round, exp.Abs, exp.Floor, exp.Ceil, exp.Sign, exp.Coalesce, exp.Nullif,
    exp.Greatest, exp.Least, exp.Lower, exp.Upper, exp.Trim, exp.Length, exp.Substring,
    exp.Concat, exp.ConcatWs, exp.Cast, exp.TryCast, exp.Extract, exp.TimestampTrunc,
    exp.DateTrunc, exp.TimeToStr, exp.CurrentDate, exp.CurrentTimestamp, exp.Case, exp.If,
    exp.RowNumber, exp.Window, exp.StrPosition, exp.DateAdd, exp.DateSub, exp.DateDiff,
    exp.Left, exp.Right, exp.Initcap, exp.Pow, exp.Sqrt, exp.Mod,
)
# Functions sqlglot doesn't model, checked one by one.
_SAFE_NAMES = {"date_part", "split_part", "to_char", "to_date", "age", "rank", "dense_rank",
               "lag", "lead", "first_value", "last_value", "ntile", "percent_rank",
               "date", "trunc", "regexp_replace", "position"}
# Never allowed anywhere in a query.
_FORBIDDEN = (exp.Into, exp.Lock, exp.Command, exp.Set, exp.Insert, exp.Update, exp.Delete,
              exp.Merge, exp.Create, exp.Drop, exp.Alter, exp.Transaction, exp.Commit,
              exp.Rollback, exp.Copy)


class QueryRefused(ValueError):
    """The query broke a rule; the message says which, for the model."""


@dataclass(frozen=True)
class Result:
    sql: str
    columns: list[str]
    rows: list[list]
    truncated: bool

    def as_dict(self) -> dict:
        return {"columns": self.columns, "rows": self.rows, "row_count": len(self.rows),
                "truncated": self.truncated}


def check(sql: str) -> str:
    """Return the query, normalised, or raise QueryRefused."""
    try:
        statements = [s for s in sqlglot.parse(sql, read="postgres") if s is not None]
    except sqlglot.errors.ParseError as e:
        raise QueryRefused(f"couldn't parse that SQL: {str(e).splitlines()[0]}") from None
    if len(statements) != 1:
        raise QueryRefused("send exactly one SELECT statement")
    tree = statements[0]
    if not isinstance(tree, exp.Select | exp.Union | exp.Intersect | exp.Except):
        raise QueryRefused("only SELECT queries are allowed (read-only)")

    ctes = {c.alias_or_name.lower() for c in tree.find_all(exp.CTE)}
    for node in tree.walk():
        if isinstance(node, _FORBIDDEN):
            raise QueryRefused(f"{type(node).__name__.upper()} isn't allowed: queries are "
                               "read-only")
        if isinstance(node, exp.Table):
            name, schema = node.name.lower(), (node.db or "").lower()
            if schema and schema != "ledger":
                raise QueryRefused(f"only the ledger views can be queried, not {schema}.{name}")
            if not schema and name not in VIEWS | ctes:
                raise QueryRefused(f"unknown table {name}; use ledger.<view>: "
                                   f"{', '.join(sorted(VIEWS))}")
            if schema == "ledger" and name not in VIEWS:
                raise QueryRefused(f"no view ledger.{name}; views: {', '.join(sorted(VIEWS))}")
        if isinstance(node, exp.Func) and not _function_ok(node):
            name = node.name if isinstance(node, exp.Anonymous) else node.sql_name().lower()
            raise QueryRefused(f"function {name}() isn't allowed")
    return tree.sql(dialect="postgres")


def _function_ok(node: exp.Func) -> bool:
    # sqlglot models operators (AND, NOT, LIKE, IN, BETWEEN...) as functions too.
    if isinstance(node, exp.Binary | exp.Unary | exp.Predicate | exp.Connector):
        return True
    if isinstance(node, exp.Anonymous):
        return node.name.lower() in _SAFE_NAMES
    return isinstance(node, (exp.AggFunc, *_SAFE))


def run(conn: psycopg.Connection, user_id: str, sql: str) -> Result:
    """Check, then run the query as recon_reader over this user's rows only.
    Raises QueryRefused (bad query) or psycopg.Error (it failed in Postgres)."""
    checked = check(sql)
    try:
        # Pipeline mode sends the setup and the query together instead of
        # waiting for each reply: one round trip to the database, not eight.
        with conn.pipeline(), conn.transaction():
            conn.execute("SET TRANSACTION READ ONLY")
            conn.execute(f"SET LOCAL statement_timeout = '{TIMEOUT}'")
            conn.execute("SELECT set_config('recon.user_id', %s, true)", (user_id,))
            conn.execute("SET LOCAL ROLE recon_reader")
            conn.execute("SET LOCAL search_path = ledger")
            cur = conn.execute(checked)
            columns = [c.name for c in cur.description or []]
            rows = cur.fetchmany(MAX_ROWS + 1)
            raise _Done(columns, rows)
    except _Done as d:
        return Result(checked, d.columns, [[_plain(v) for v in r] for r in d.rows[:MAX_ROWS]],
                      len(d.rows) > MAX_ROWS)


class _Done(Exception):
    """Leaves the transaction block, which rolls it back: nothing to keep."""

    def __init__(self, columns, rows):
        self.columns, self.rows = columns, rows


def _plain(v):
    """JSON-friendly values: money stays exact as a string."""
    if isinstance(v, Decimal):
        if v == v.to_integral():
            return str(int(v))
        v = v.normalize()
        return str(v.quantize(Decimal("0.01"))) if v.as_tuple().exponent > -2 else format(v, "f")
    if isinstance(v, dt.date | dt.datetime):
        return v.isoformat()
    return v


SCHEMA = """\
Views (schema ledger), one small business's books; every view shows only this
user's data. Amounts are numeric (exact), dates are date.

ledger.documents        id, filename, doc_type (invoice | receipt | credit_note |
                        bank_statement | card_statement | unknown), vendor, number,
                        doc_date, due_date, currency, total, tax, applies_to_invoice,
                        uploaded_at
ledger.bills            id, doc_type (invoice | receipt | credit_note), vendor,
                        number, doc_date, due_date, currency, total, open_balance (what
                        is still owed after payments and credit notes recorded),
                        duplicate (true: a second upload of another bill; leave it
                        out of totals)
ledger.line_items       document_id, vendor, number, line_no, description, quantity,
                        unit_price, amount
ledger.statement_lines  id, statement_id, account (bank | card), date, amount
                        (negative = money out, positive = money in), currency,
                        description (as printed by the bank), counterparty, state
                        (confirmed | proposed | unmatched)
ledger.matches          line_id, document_id, applied_to_document_id, related_line_id,
                        kind (payment | partial_payment | duplicate_payment |
                        credit_applied | income | bank_fee | payroll | transfer |
                        missing_document), amount, status (proposed | confirmed),
                        method, confidence, reason, note, created_at
ledger.flags            document_id, kind, detail, status (open | dismissed), created_at

Tips: bank descriptions are upper case and truncated, so match vendors with
ILIKE '%name%' on description, or join matches to documents. Card purchases
are negative amounts on account 'card'. Paying off the card from the bank
shows up on both accounts (kind transfer): it is money out of the bank
account, but not spending, so leave transfers out of spending totals only.
Matches with status proposed (by the agent) and confirmed (by a person) both
describe the books as they stand; filter on status only when asked what a
person has confirmed. To find payroll, fees, income and the like, use
matches.kind or the line description, not vendors on documents.
"""
