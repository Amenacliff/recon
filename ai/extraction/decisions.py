"""Keep a person's reconciliation decisions when a statement is re-extracted.

Matches point at statement lines (transactions rows), and re-extracting a
statement replaces its lines: the old extraction is deleted (its lines and
their matches cascade away) or, with a new prompt version, left behind while
the new lines take over. Either way a person's confirmed or rejected decisions
would be lost. So save_extraction, in the same transaction:

    saved = detach(conn, document_id)        # before the delete
    ... delete and insert as usual ...
    reattach(conn, saved, new_lines)         # after the new lines exist

detach takes every match off the old lines; reattach pairs each old line with
its new self and puts a person's decisions back. The agent's proposals are not
carried over (a reconcile job follows every extraction and proposes afresh),
so none are left on old lines to count against invoice balances.
"""

from __future__ import annotations

import logging
from collections import defaultdict
from dataclasses import dataclass
from datetime import date
from decimal import Decimal

import psycopg

log = logging.getLogger(__name__)

_COLUMNS = ("id", "user_id", "transaction_id", "document_id", "applied_to_document_id",
            "related_transaction_id", "kind", "amount", "method", "rule", "confidence",
            "reason", "status", "run_id", "note", "reviewed_at", "created_at")

# The document's lines, from every extraction of it (old prompt versions too).
_DOC_LINES = """SELECT t.id FROM transactions t JOIN extractions e ON e.id = t.extraction_id
                WHERE e.document_id = %(doc)s"""


@dataclass(frozen=True)
class Line:
    id: str
    txn_date: date
    amount: Decimal
    direction: str
    narration: str | None
    extraction_id: str = ""


@dataclass
class Saved:
    matches: list[dict]  # a person's decisions on (or pointing at) the document's lines
    old_lines: list[Line]


def detach(conn: psycopg.Connection, document_id: str) -> Saved:
    """Remove every match on this statement's lines (and on the other side of
    transfers recorded on other statements), returning a person's decisions
    among them."""
    # Lock the lines (and transfer partners on other statements) as the review
    # API and the agent do, so neither can add a match to a line mid-replacement.
    conn.execute(
        f"""SELECT 1 FROM transactions
            WHERE id IN ({_DOC_LINES})
               OR id IN (SELECT transaction_id FROM matches
                         WHERE related_transaction_id IN ({_DOC_LINES}))
            ORDER BY id FOR UPDATE""", {"doc": document_id})
    cols = ", ".join(_COLUMNS)
    cur = conn.execute(
        f"""DELETE FROM matches
            WHERE transaction_id IN ({_DOC_LINES}) OR related_transaction_id IN ({_DOC_LINES})
            RETURNING {cols}""",
        {"doc": document_id})
    matches = [dict(zip(_COLUMNS, row, strict=True)) for row in cur
               if row[_COLUMNS.index("status")] != "proposed"]
    if not matches:
        return Saved([], [])
    old_lines = [Line(*row) for row in conn.execute(
        """SELECT t.id::text, t.txn_date, t.amount, t.direction, t.narration, t.extraction_id::text
           FROM transactions t JOIN extractions e ON e.id = t.extraction_id
           WHERE e.document_id = %s ORDER BY e.created_at, t.id""", (document_id,))]
    for m in matches:
        for k in ("id", "user_id", "transaction_id", "document_id", "applied_to_document_id",
                  "related_transaction_id", "run_id"):
            m[k] = str(m[k]) if m[k] is not None else None
    return Saved(matches, old_lines)


def reattach(conn: psycopg.Connection, saved: Saved, new_lines: list[Line]) -> tuple[int, int]:
    """Put the saved decisions back, on the new lines. Returns (kept, dropped):
    a decision is dropped when its line is no longer on the statement."""
    if not saved.matches:
        return 0, 0
    old_ids = {line.id for line in saved.old_lines}
    mapping: dict[str, str] = {}
    by_extraction: dict[str, list[Line]] = defaultdict(list)
    for line in saved.old_lines:
        by_extraction[line.extraction_id].append(line)
    for lines in by_extraction.values():  # each old extraction maps on its own
        mapping.update(pair_lines(lines, new_lines))

    def moved(tid: str | None) -> str | None:
        return mapping.get(tid) if tid in old_ids else tid

    kept = dropped = 0
    cols = ", ".join(_COLUMNS)
    marks = ", ".join(["%s"] * len(_COLUMNS))
    for m in saved.matches:
        tid, related = moved(m["transaction_id"]), moved(m["related_transaction_id"])
        if tid is None or (m["related_transaction_id"] and related is None):
            dropped += 1
            continue
        row = {**m, "transaction_id": tid, "related_transaction_id": related}
        conn.execute(f"INSERT INTO matches ({cols}) VALUES ({marks})",
                     [row[c] for c in _COLUMNS])
        kept += 1
    if dropped:
        log.warning("re-extraction dropped %d reviewed match rows whose statement line "
                    "is gone", dropped)
    return kept, dropped


def pair_lines(old: list[Line], new: list[Line]) -> dict[str, str]:
    """Pair each old line with the same line in the new extraction: same date,
    direction, amount and narration (ignoring case and spacing). Identical lines
    are interchangeable, so they pair in order. A line whose narration was read
    differently still pairs on date, direction and amount when that is unique."""
    free: dict[tuple, list[Line]] = defaultdict(list)
    for n in new:
        free[_key(n)].append(n)
    used: set[str] = set()
    mapping: dict[str, str] = {}
    unpaired = []
    for o in old:
        candidates = free.get(_key(o))
        if candidates:
            n = candidates.pop(0)
            mapping[o.id] = n.id
            used.add(n.id)
        else:
            unpaired.append(o)

    left_old: dict[tuple, list[Line]] = defaultdict(list)
    for o in unpaired:
        left_old[_loose(o)].append(o)
    left_new: dict[tuple, list[Line]] = defaultdict(list)
    for n in new:
        if n.id not in used:
            left_new[_loose(n)].append(n)
    for k, olds in left_old.items():
        news = left_new.get(k, [])
        if len(olds) == 1 and len(news) == 1:
            mapping[olds[0].id] = news[0].id
    return mapping


def _loose(line: Line) -> tuple:
    return (line.txn_date, line.direction, Decimal(line.amount))


def _key(line: Line) -> tuple:
    return (*_loose(line), " ".join((line.narration or "").lower().split()))
