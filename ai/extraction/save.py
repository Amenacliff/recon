"""Write an extraction to the database.

Re-running the same model and prompt version on a document replaces its
previous result (the delete cascades to line_items and transactions), so a
job that runs twice leaves exactly one result. A person's reconciliation
decisions on a statement's lines are moved onto the new lines (decisions.py).
"""

from __future__ import annotations

from dataclasses import dataclass
from datetime import date
from decimal import Decimal

import psycopg
from psycopg.types.json import Jsonb

from extraction import decisions
from extraction.checks import Check, checks_as_dicts, confidence
from extraction.llm import Usage
from extraction.schemas import (
    BankStatement,
    CardStatement,
    CreditNote,
    ExtractionResult,
    Invoice,
    Receipt,
)


@dataclass(frozen=True)
class CoreFields:
    """The promoted columns on extractions: what matching and SQL use."""

    vendor_name: str | None
    doc_date: date | None
    total_amount: Decimal | None
    currency: str | None
    reference_no: str | None


def core_fields(r: ExtractionResult) -> CoreFields:
    d = r.document()
    if isinstance(d, Invoice):
        return CoreFields(d.vendor_name, d.invoice_date, money(d.total_amount),
                          currency(d.currency), d.invoice_number)
    if isinstance(d, CreditNote):
        return CoreFields(d.vendor_name, d.credit_note_date, money(d.total_amount),
                          currency(d.currency), d.credit_note_number)
    if isinstance(d, Receipt):
        return CoreFields(d.vendor_name, d.receipt_date, money(d.total_amount),
                          currency(d.currency), None)
    if isinstance(d, BankStatement):
        # For a statement: the bank is the "vendor", the period end is the
        # date, the closing balance is the headline figure.
        return CoreFields(d.bank_name, d.period_end, money(d.closing_balance),
                          currency(d.currency), d.account_last4)
    if isinstance(d, CardStatement):
        return CoreFields(d.issuer, d.period_end, money(d.new_balance),
                          currency(d.currency), d.account_last4)
    return CoreFields(None, None, None, None, None)


def save_extraction(
    conn: psycopg.Connection,
    *,
    document_id: str,
    user_id: str,
    result: ExtractionResult,
    model: str,
    prompt_version: str,
    usage: Usage,
    checks: list[Check],
) -> str:
    core = core_fields(result)
    doc = result.document()
    # data holds the document's own fields at the top level (so queries read
    # data->>'due_date', not data->'invoice'->>'due_date'), plus the checks.
    data = {"doc_type": result.doc_type,
            **(doc.model_dump(mode="json") if doc else {}),
            "instructions_to_ai": result.instructions_to_ai,
            "checks": checks_as_dicts(checks)}

    with conn.transaction():
        saved = decisions.detach(conn, document_id)
        conn.execute(
            "DELETE FROM extractions WHERE document_id = %s AND model = %s AND prompt_version = %s",
            (document_id, model, prompt_version),
        )
        extraction_id = conn.execute(
            """INSERT INTO extractions (document_id, model, prompt_version,
                   vendor_name, doc_date, total_amount, currency, reference_no,
                   data, confidence, input_tokens, output_tokens, cost_usd, latency_ms)
               VALUES (%s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s)
               RETURNING id::text""",
            (document_id, model, prompt_version,
             core.vendor_name, core.doc_date, core.total_amount, core.currency, core.reference_no,
             Jsonb(data), round(confidence(checks), 3),
             usage.input_tokens, usage.output_tokens, usage.cost_usd, usage.latency_ms),
        ).fetchone()[0]

        if isinstance(doc, Invoice | CreditNote | Receipt):
            for n, li in enumerate(doc.line_items, start=1):
                conn.execute(
                    """INSERT INTO line_items (extraction_id, line_no, description,
                           quantity, unit_price, amount)
                       VALUES (%s, %s, %s, %s, %s, %s)""",
                    (extraction_id, n, li.description, money(li.quantity),
                     money(li.unit_price), money(li.amount)),
                )

        new_lines = []
        for t in _statement_lines(doc):
            txn_id = conn.execute(
                """INSERT INTO transactions (extraction_id, user_id, txn_date, amount,
                       direction, counterparty_raw, narration)
                   VALUES (%s, %s, %s, %s, %s, %s, %s) RETURNING id::text""",
                (extraction_id, user_id, *t),
            ).fetchone()[0]
            date_, amount, direction, _counterparty, narration = t
            new_lines.append(decisions.Line(txn_id, date_, amount, direction, narration))
        decisions.reattach(conn, saved, new_lines)

        conn.execute(
            "UPDATE documents SET doc_type = %s, updated_at = now() WHERE id = %s",
            (result.doc_type, document_id),
        )
    return extraction_id


def _statement_lines(doc) -> list[tuple]:
    """Bank and card lines as (date, amount, direction, counterparty, narration).
    From the account holder's side a card charge is money spent (debit) and a
    card payment or refund is a credit. Incomplete lines are skipped here (they
    stay in the data JSON and fail the lines_complete check)."""
    rows = []
    if isinstance(doc, BankStatement):
        for t in doc.transactions:
            if t.txn_date and t.amount is not None and t.direction:
                rows.append((t.txn_date, money(abs(t.amount)), t.direction,
                             t.counterparty, t.description))
    elif isinstance(doc, CardStatement):
        for t in doc.transactions:
            if t.txn_date and t.amount is not None and t.kind:
                rows.append((t.txn_date, money(abs(t.amount)),
                             "debit" if t.kind == "charge" else "credit",
                             t.counterparty, t.description))
    return rows


def money(x: float | None) -> Decimal | None:
    """Float from the model -> Decimal for numeric(19,4) columns. Goes via str()
    so 0.1 stays 0.1 rather than 0.1000000000000000055..."""
    return None if x is None else round(Decimal(str(x)), 4)


def currency(code: str | None) -> str | None:
    if code is None:
        return None
    code = code.strip().upper()
    return code if len(code) == 3 and code.isalpha() else None
