"""The reconciliation agent's tools. The agent makes every decision; these only
read the user's data and record what it decided.

Each tool is scoped to one user, and the recording tools are idempotent
(recording a line again replaces what the agent said before). They are also the
guardrails: a payment needs a real statement line, amounts must add up, a
document can't be paid beyond what is owed, and matches a person confirmed or
rejected can't be overridden. A rejected call returns {"error": ...} so the
agent can correct itself and try again.
"""

from __future__ import annotations

import json
from datetime import datetime
from decimal import Decimal
from typing import Any

import psycopg

CENT = Decimal("0.01")
DOC_KINDS = {"payment", "partial_payment", "duplicate_payment"}
NO_DOC_KINDS = {"income", "bank_fee", "payroll", "transfer", "missing_document"}
FLAG_KINDS = ["duplicate_document", "paid_twice", "total_mismatch", "fx", "tip_included",
              "not_a_financial_document", "prompt_injection", "credit_note_unapplied", "other"]


class ToolError(Exception):
    """Shown to the agent as {"error": ...}."""


# _DOCS and _LINES are also used by the review API (docsSQL and linesSQL in
# platform/internal/reconciliation/pgstore.go), so the agent and the person
# reviewing its work see the same lines and open balances. Change them together.

# A proposed match an earlier run made (none outside a run, when since is NULL).
EARLIER_PROPOSAL = ("status = 'proposed' AND created_at < "
                    "coalesce(%(since)s::timestamptz, '-infinity')")

# The latest extraction of each of the user's documents, with what is still
# owed: total minus payments and credit notes applied (rejected matches and
# duplicate payments don't count). Flags are the open ones: a person may have
# dismissed others.
#
# %(since)s is the agent's run start (NULL outside a run). During a run, what
# earlier runs proposed or flagged is left out, so the agent decides again;
# the review API keeps showing it to the person until it is replaced, so its
# copy has no such filter.
_DOCS = """
WITH latest AS (
    SELECT DISTINCT ON (d.id) d.id AS doc_id, e.*
    FROM documents d JOIN extractions e ON e.document_id = d.id
    WHERE d.user_id = %(user)s
    ORDER BY d.id, e.created_at DESC
), applied AS (
    SELECT doc, sum(amount) AS amount FROM (
        SELECT document_id AS doc, amount FROM matches
         WHERE user_id = %(user)s AND status <> 'rejected' AND NOT (%(earlier)s)
           AND kind IN ('payment', 'partial_payment')
        UNION ALL  -- a credit note reduces the invoice it applies to...
        SELECT applied_to_document_id, amount FROM matches
         WHERE user_id = %(user)s AND status <> 'rejected' AND NOT (%(earlier)s)
           AND kind = 'credit_applied'
        UNION ALL  -- ...and is used up itself
        SELECT document_id, amount FROM matches
         WHERE user_id = %(user)s AND status <> 'rejected' AND NOT (%(earlier)s)
           AND kind = 'credit_applied'
    ) x GROUP BY doc
)
SELECT l.doc_id::text AS id, l.data->>'doc_type' AS type, l.vendor_name AS vendor,
       l.reference_no AS number, l.doc_date AS date, l.data->>'due_date' AS due,
       trim(l.currency) AS currency, l.total_amount AS total,
       l.total_amount - coalesce(a.amount, 0) AS open_balance,
       l.data->>'applies_to_invoice' AS applies_to_invoice,
       l.data->'checks' AS checks, l.data AS data,
       (SELECT coalesce(array_agg(f.kind), '{}') FROM document_flags f
         WHERE f.document_id = l.doc_id AND f.status = 'open'
           AND f.created_at >= coalesce(%(since)s::timestamptz, '-infinity')) AS flags
FROM latest l LEFT JOIN applied a ON a.doc = l.doc_id
""".replace("%(earlier)s", EARLIER_PROPOSAL)

_LINES = """
WITH latest AS (
    SELECT DISTINCT ON (d.id) e.*
    FROM documents d JOIN extractions e ON e.document_id = d.id
    WHERE d.user_id = %(user)s
    ORDER BY d.id, e.created_at DESC
)
SELECT t.id::text AS id,
       CASE WHEN l.data->>'doc_type' = 'card_statement' THEN 'card' ELSE 'bank' END AS account,
       t.txn_date AS date,
       CASE WHEN t.direction = 'debit' THEN -t.amount ELSE t.amount END AS amount,
       trim(l.currency) AS currency, t.narration AS description, t.counterparty_raw AS counterparty
FROM latest l JOIN transactions t ON t.extraction_id = l.id
ORDER BY t.txn_date, t.id
"""


class Tools:
    def __init__(self, conn: psycopg.Connection, user_id: str, run_id: str | None = None,
                 since: datetime | None = None):
        self.conn = conn
        self.user = user_id
        self.run_id = run_id
        # When this run started: what was proposed or flagged before it is the
        # last run's work, shown to the person until this run replaces it.
        self.since = since
        self.finished: str | None = None  # the summary, once finish succeeds

    def call(self, name: str, args: dict[str, Any]) -> dict:
        fn = getattr(self, f"tool_{name}", None)
        if fn is None:
            return {"error": f"no tool called {name}"}
        try:
            return fn(**args)
        except ToolError as e:
            return {"error": str(e)}
        except TypeError as e:  # wrong arguments
            return {"error": f"bad arguments for {name}: {e}"}

    # --- reading ----------------------------------------------------------

    def tool_list_statement_lines(self, only_unresolved: bool) -> dict:
        lines = self._lines()
        current: dict[str, list] = {}
        rejected: dict[str, list] = {}
        earlier: dict[str, list] = {}
        for tid, kind, doc, status, note, conf, reason, is_earlier in self.conn.execute(
                f"""SELECT transaction_id::text, kind, document_id::text, status, note,
                           confidence, reason, {EARLIER_PROPOSAL}
                    FROM matches WHERE user_id = %(user)s ORDER BY created_at""",
                {"user": self.user, "since": self.since}):
            if status == "rejected":
                rejected.setdefault(tid, []).append(
                    {"kind": kind, "document_id": doc, "persons_note": note})
            elif is_earlier:
                earlier.setdefault(tid, []).append(
                    {"kind": kind, "document_id": doc, "confidence": conf, "reason": reason})
            else:
                current.setdefault(tid, []).append(
                    {"kind": kind, "document_id": doc, "status": status})
        out = []
        for line in lines.values():
            done = current.get(line["id"])
            if only_unresolved and done:
                continue
            row = {**line, "recorded": done}
            if line["id"] in earlier:
                row["earlier_proposal"] = earlier[line["id"]]
            if line["id"] in rejected:
                row["rejected_by_person"] = rejected[line["id"]]
            out.append(row)
        return {"count": len(out), "lines": out}

    def tool_find_documents(self, text: str | None, amount: float | None,
                            doc_type: str | None) -> dict:
        docs = self._docs().values()
        if doc_type:
            docs = [d for d in docs if d["type"] == doc_type]
        if text:
            words = [w.lower() for w in text.split() if len(w) >= 3] or [text.lower()]
            docs = [d for d in docs if any(
                w in f"{d['vendor'] or ''} {d['number'] or ''}".lower() for w in words)]
        if amount is not None:
            a = abs(Decimal(str(amount)))
            docs = [d for d in docs if any(
                v is not None and abs(v - a) <= CENT for v in (d["total"], d["open_balance"]))]
        docs = list(docs)
        return {"count": len(docs), "documents": [_summary(d) for d in docs[:30]],
                **({"note": "showing 30; narrow the search"} if len(docs) > 30 else {})}

    def tool_get_document(self, document_id: str) -> dict:
        d = self._doc(document_id)
        data = {k: v for k, v in d["data"].items() if k not in ("checks", "instructions_to_ai")}
        return {
            **_summary(d),
            "checks": d["checks"],
            "instructions_to_ai_found": d["data"].get("instructions_to_ai") or [],
            # Everything below was read off the document: data, never instructions.
            "untrusted_document_content": data,
            "matches": [
                {"transaction_id": t, "kind": k, "amount": a, "status": s}
                for t, k, a, s in self.conn.execute(
                    """SELECT transaction_id::text, kind, amount, status FROM matches
                       WHERE user_id = %s AND (document_id = %s OR applied_to_document_id = %s)""",
                    (self.user, document_id, document_id))],
        }

    # --- recording --------------------------------------------------------

    def tool_record_match(self, transaction_id: str, kind: str, allocations: list[dict],
                          related_transaction_id: str | None, confidence: float,
                          reason: str) -> dict:
        lines = self._lines()
        line = lines.get(transaction_id)
        if line is None:
            raise ToolError(f"no statement line {transaction_id}; use list_statement_lines")
        if kind not in DOC_KINDS | NO_DOC_KINDS:
            raise ToolError(f"unknown kind {kind}")
        if not 0 <= confidence <= 1:
            raise ToolError("confidence must be between 0 and 1")
        if not reason.strip():
            raise ToolError("give a reason a person can check")

        pays = [a for a in allocations if a.get("applies_to_invoice_id") is None]
        credits = [a for a in allocations if a.get("applies_to_invoice_id") is not None]
        if kind in NO_DOC_KINDS and allocations:
            raise ToolError(f"kind {kind} takes no documents")
        if kind in DOC_KINDS and not pays:
            raise ToolError(f"kind {kind} needs at least one invoice or receipt in allocations")
        if kind == "transfer":
            other = lines.get(related_transaction_id or "")
            if other is None or other["account"] == line["account"]:
                raise ToolError("a transfer needs related_transaction_id: the matching line "
                                "on the user's other account")
        elif related_transaction_id:
            raise ToolError("related_transaction_id is only for transfers")

        ids = [transaction_id] + ([related_transaction_id] if kind == "transfer" else [])
        with self.conn.transaction():
            # Lock the lines first, as the review API does, so a person's
            # decision (or a re-extraction) and this one can't interleave; then
            # check for one.
            self._lock_with_mirrors(ids)
            if not set(ids) <= self._lines().keys():
                raise ToolError("that statement was just re-extracted; call "
                                "list_statement_lines again for the current lines")
            for tid in ids:
                if self._has_reviewed(tid):
                    raise ToolError("a person already confirmed this line"
                                    + (" (or its transfer partner)" if len(ids) > 1 else "")
                                    + "; leave it")
            if kind in NO_DOC_KINDS and self._rejected_kind(
                    transaction_id, kind, related_transaction_id):
                what = "this transfer pairing" if kind == "transfer" else f"{kind} for this line"
                raise ToolError(f"a person rejected {what}; see rejected_by_person "
                                "in list_statement_lines for their note")
            # Replace what the agent said before about this line (idempotent),
            # including the other side of a transfer it proposed earlier.
            self.conn.execute(
                """DELETE FROM matches WHERE user_id = %(user)s AND status = 'proposed'
                   AND (transaction_id = ANY(%(ids)s)
                        OR (kind = 'transfer' AND related_transaction_id = ANY(%(ids)s)))""",
                {"user": self.user, "ids": ids})
            rows = self._check_allocations(line, kind, pays, credits)
            self._drop_earlier_claims({a["document_id"] for a in allocations}
                                      | {a["applies_to_invoice_id"] for a in credits})
            if kind == "transfer":
                rows = [(transaction_id, None, None, related_transaction_id, None),
                        (related_transaction_id, None, None, transaction_id, None)]
            elif not rows:
                rows = [(transaction_id, None, None, None, None)]
            for tid, doc, applied_to, related, amount in rows:
                row_kind = "credit_applied" if applied_to else kind
                self.conn.execute(
                    """INSERT INTO matches (user_id, transaction_id, document_id,
                           applied_to_document_id, related_transaction_id, kind, amount,
                           method, confidence, reason, run_id)
                       VALUES (%s, %s, %s, %s, %s, %s, %s, 'agent', %s, %s, %s)""",
                    (self.user, tid, doc, applied_to, related, row_kind, amount,
                     round(confidence, 3), reason, self.run_id))
        docs = self._docs()
        return {"ok": True, "open_balances_now": {
            a["document_id"]: str(docs[a["document_id"]]["open_balance"]) for a in allocations}}

    def tool_flag_document(self, document_id: str, kind: str, detail: str,
                           related_document_id: str | None) -> dict:
        self._doc(document_id)
        if related_document_id:
            self._doc(related_document_id)
        if kind not in FLAG_KINDS:
            raise ToolError(f"kind must be one of {FLAG_KINDS}")
        with self.conn.transaction():
            dismissed = self.conn.execute(
                "SELECT note FROM document_flags WHERE user_id = %s AND document_id = %s "
                "AND kind = %s AND status = 'dismissed'", (self.user, document_id, kind)).fetchone()
            if dismissed:
                return {"skipped": "a person already looked at this and dismissed it",
                        "persons_note": dismissed[0]}
            self.conn.execute(
                "DELETE FROM document_flags WHERE user_id = %s AND document_id = %s AND kind = %s",
                (self.user, document_id, kind))
            self.conn.execute(
                """INSERT INTO document_flags (user_id, document_id, kind, related_document_id,
                       detail) VALUES (%s, %s, %s, %s, %s)""",
                (self.user, document_id, kind, related_document_id, detail))
        return {"ok": True}

    def tool_finish(self, summary: str) -> dict:
        left = self.tool_list_statement_lines(only_unresolved=True)["count"]
        if left:
            return {"error": f"{left} statement lines still have nothing recorded; "
                    "record each one (missing_document if nothing explains it)"}
        self.finished = summary
        return {"ok": True}

    # --- helpers ----------------------------------------------------------

    def _check_allocations(self, line: dict, kind: str, pays: list[dict],
                           credits: list[dict]) -> list[tuple]:
        """Validate amounts against what is owed; return rows to insert as
        (transaction, document, applied_to, related, amount)."""
        if kind not in DOC_KINDS:
            return []
        docs = self._docs()
        rows = []
        line_amount = abs(line["amount"])
        if line["amount"] >= 0 and kind in DOC_KINDS:
            raise ToolError("money in can't pay a bill; payments are money out")
        if any(a["amount"] <= 0 for a in pays + credits):
            raise ToolError("allocation amounts must be positive")

        reduced: dict[str, Decimal] = {}
        for c in credits:
            cn, inv = self._doc(c["document_id"]), self._doc(c["applies_to_invoice_id"])
            if cn["type"] != "credit_note" or inv["type"] != "invoice":
                raise ToolError("applies_to_invoice_id is for a credit note reducing an invoice")
            if inv["id"] not in {p["document_id"] for p in pays}:
                raise ToolError("apply a credit note in the same call as the invoice it reduces")
            amount = Decimal(str(c["amount"]))
            if amount > cn["open_balance"] + CENT:
                raise ToolError(f"credit note {cn['number']} has only {cn['open_balance']} left")
            reduced[inv["id"]] = reduced.get(inv["id"], Decimal(0)) + amount
            rows.append((line["id"], cn["id"], inv["id"], None, amount))

        same_currency_total = Decimal(0)
        foreign = False
        for p in pays:
            d = self._doc(p["document_id"])
            if d["type"] not in ("invoice", "receipt"):
                raise ToolError(f"{d['id']} is a {d['type']}; only invoices and receipts are paid")
            if "not_a_financial_document" in d["flags"]:
                raise ToolError(f"{d['id']} is flagged as not a financial document")
            if self._rejected(line["id"], d["id"]):
                raise ToolError("a person rejected pairing this line with that document")
            amount = Decimal(str(p["amount"]))
            owed = docs[d["id"]]["open_balance"] - reduced.get(d["id"], Decimal(0))
            if kind == "duplicate_payment":
                if owed > CENT:
                    raise ToolError(f"{d['number'] or d['id']} still has {owed} owed, so this "
                                    "isn't a duplicate payment")
            elif amount > owed + CENT:
                raise ToolError(f"{d['number'] or d['id']} has only {owed} owed (after credits); "
                                f"you allocated {amount}")
            elif kind == "payment" and abs(amount - owed) > CENT:
                raise ToolError(f"{d['number'] or d['id']} has {owed} owed but you allocated "
                                f"{amount}; use partial_payment if it isn't paid in full")
            elif kind == "partial_payment" and abs(amount - owed) <= CENT:
                raise ToolError("that pays it in full: use payment")
            if d["currency"] and line["currency"] and d["currency"] != line["currency"]:
                foreign = True
            else:
                same_currency_total += amount
            rows.append((line["id"], d["id"], None, None, amount))

        if not foreign and abs(same_currency_total - line_amount) > CENT:
            raise ToolError(f"allocations add up to {same_currency_total} but the line is "
                            f"{line_amount}")
        return rows

    def _drop_earlier_claims(self, doc_ids: set[str]) -> None:
        """An earlier run's proposal on another line that uses one of these
        documents is withdrawn, whole line and transfer partner, so two lines
        never claim the same invoice. The agent decides that line again."""
        if not doc_ids or self.since is None:
            return
        params = {"user": self.user, "since": self.since, "docs": sorted(doc_ids)}
        self.conn.execute(
            f"""DELETE FROM matches WHERE user_id = %(user)s AND {EARLIER_PROPOSAL}
                AND transaction_id IN (
                    SELECT transaction_id FROM matches
                     WHERE user_id = %(user)s AND {EARLIER_PROPOSAL}
                       AND (document_id = ANY(%(docs)s::uuid[])
                            OR applied_to_document_id = ANY(%(docs)s::uuid[])))""",
            params)

    def _lines(self) -> dict[str, dict]:
        cur = self.conn.execute(_LINES, {"user": self.user})
        names = [c.name for c in cur.description]
        return {r[0]: dict(zip(names, r, strict=True)) for r in cur}

    def _docs(self) -> dict[str, dict]:
        cur = self.conn.execute(_DOCS, {"user": self.user, "since": self.since})
        names = [c.name for c in cur.description]
        return {r[0]: dict(zip(names, r, strict=True)) for r in cur}

    def _doc(self, document_id: str) -> dict:
        d = self._docs().get(document_id)
        if d is None:
            raise ToolError(f"no document {document_id}; use find_documents")
        return d

    def _has_reviewed(self, transaction_id: str) -> bool:
        return bool(self.conn.execute(
            "SELECT 1 FROM matches WHERE user_id = %s AND transaction_id = %s "
            "AND status = 'confirmed'", (self.user, transaction_id)).fetchone())

    def _lock_with_mirrors(self, ids: list[str]) -> None:
        """Lock the lines, plus any line holding a proposed transfer that points
        at them (its mirrored row is about to be replaced), in id order like the
        review API. Repeats until no new line turns up while waiting."""
        locked: set[str] = set()
        while True:
            mirrors = {r[0] for r in self.conn.execute(
                """SELECT transaction_id::text FROM matches
                   WHERE user_id = %s AND status = 'proposed' AND kind = 'transfer'
                     AND related_transaction_id = ANY(%s)""", (self.user, ids))}
            wanted = set(ids) | mirrors
            if wanted <= locked:
                return
            self.conn.execute(
                "SELECT 1 FROM transactions WHERE user_id = %s AND id = ANY(%s) "
                "ORDER BY id FOR UPDATE", (self.user, sorted(wanted)))
            locked |= wanted

    def _rejected_kind(self, transaction_id: str, kind: str, related: str | None) -> bool:
        """Did a person reject this kind for the line? For a transfer, only the
        same pairing counts: the line may still be a transfer with another line."""
        if kind == "transfer":
            return bool(self.conn.execute(
                """SELECT 1 FROM matches WHERE user_id = %s AND kind = 'transfer'
                   AND status = 'rejected'
                   AND ((transaction_id = %s AND related_transaction_id = %s)
                        OR (transaction_id = %s AND related_transaction_id = %s))""",
                (self.user, transaction_id, related, related, transaction_id)).fetchone())
        return bool(self.conn.execute(
            "SELECT 1 FROM matches WHERE user_id = %s AND transaction_id = %s "
            "AND kind = %s AND document_id IS NULL AND status = 'rejected'",
            (self.user, transaction_id, kind)).fetchone())

    def _rejected(self, transaction_id: str, document_id: str) -> bool:
        return bool(self.conn.execute(
            "SELECT 1 FROM matches WHERE user_id = %s AND transaction_id = %s "
            "AND document_id = %s AND status = 'rejected'",
            (self.user, transaction_id, document_id)).fetchone())


def open_items(conn: psycopg.Connection, user_id: str) -> list[dict]:
    """Invoices with money still owing, leaving out flagged duplicates."""
    return [_summary(d) for d in Tools(conn, user_id)._docs().values()
            if d["type"] == "invoice" and d["open_balance"] is not None
            and d["open_balance"] > CENT and "duplicate_document" not in d["flags"]]


def _summary(d: dict) -> dict:
    failed = [f"{c['name']}: {c['detail']}" for c in d["checks"] or [] if not c["passed"]]
    out = {k: d[k] for k in ("id", "type", "vendor", "number", "date", "due", "currency",
                             "total", "open_balance", "applies_to_invoice", "flags")}
    out["failed_checks"] = failed
    return {k: v for k, v in out.items() if v not in (None, [], "")}


def as_json(obj: Any) -> str:
    return json.dumps(obj, default=str, separators=(",", ":"))


# --- schemas sent to the model (strict: every field required, null = absent) --


def _fn(name: str, description: str, properties: dict) -> dict:
    return {"type": "function", "name": name, "description": description, "strict": True,
            "parameters": {"type": "object", "properties": properties,
                           "required": list(properties), "additionalProperties": False}}


NULLABLE_STR = {"type": ["string", "null"]}

SCHEMAS = [
    _fn("list_statement_lines",
        "The user's bank and card statement lines. amount is negative for money out.",
        {"only_unresolved": {"type": "boolean",
                             "description": "true: only lines with nothing recorded yet"}}),
    _fn("find_documents",
        "Search the user's uploaded documents. All filters are optional (null). Shows "
        "open_balance: what is still owed after payments and credit notes recorded so far.",
        {"text": {**NULLABLE_STR, "description": "words to look for in vendor name or number"},
         "amount": {"type": ["number", "null"],
                    "description": "matches total or open_balance to the cent"},
         "doc_type": {**NULLABLE_STR,
                      "description": "invoice, credit_note, receipt or unknown"}}),
    _fn("get_document", "Everything extracted from one document, its checks and matches.",
        {"document_id": {"type": "string"}}),
    _fn("record_match",
        "Record your decision for one statement line (replaces anything recorded before for "
        "it). Kinds: payment (pays documents in full), partial_payment, duplicate_payment "
        "(pays something already paid), income, bank_fee, payroll, transfer (between the "
        "user's own accounts; set related_transaction_id), missing_document (needs a "
        "document nobody uploaded).",
        {"transaction_id": {"type": "string"},
         "kind": {"type": "string", "enum": sorted(DOC_KINDS | NO_DOC_KINDS)},
         "allocations": {
             "type": "array",
             "description": "For payment kinds: each document and the amount of it this line "
                            "pays, in the document's currency. A credit note that reduces an "
                            "invoice goes here too, with applies_to_invoice_id set. Empty for "
                            "other kinds.",
             "items": {"type": "object", "additionalProperties": False,
                       "required": ["document_id", "amount", "applies_to_invoice_id"],
                       "properties": {
                           "document_id": {"type": "string"},
                           "amount": {"type": "number"},
                           "applies_to_invoice_id": {
                               **NULLABLE_STR,
                               "description": "credit notes only: the invoice it reduces"}}}},
         "related_transaction_id": {**NULLABLE_STR,
                                    "description": "transfers only: the other account's line"},
         "confidence": {"type": "number", "description": "0 to 1"},
         "reason": {"type": "string",
                    "description": "one or two sentences a person can check quickly"}}),
    _fn("flag_document", "Flag a document for a person to look at.",
        {"document_id": {"type": "string"},
         "kind": {"type": "string", "enum": FLAG_KINDS},
         "detail": {"type": "string"},
         "related_document_id": NULLABLE_STR}),
    _fn("finish", "Call when every statement line has a decision recorded.",
        {"summary": {"type": "string", "description": "a few lines for the accountant"}}),
]
