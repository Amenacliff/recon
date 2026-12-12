"""Turn one document's extraction into searchable chunks of text.

Chunks are built from the extracted data, not raw OCR text (extraction sends
the file straight to the vision model, so there is none). Each chunk stands on
its own: a group of line items repeats the vendor and number, a group of
statement lines repeats the account and period, so a search hit can be cited
without its neighbours.

    header            what the document is: type, vendor, number, dates, totals, notes
    line_items        about LINE_ITEMS_PER_CHUNK items each
    statement_lines   about STATEMENT_LINES_PER_CHUNK lines each

Text that addresses an AI (instructions_to_ai) is removed from every field,
so it never reaches the model that answers questions.
"""

from __future__ import annotations

from dataclasses import dataclass
from typing import Any

LINE_ITEMS_PER_CHUNK = 10
STATEMENT_LINES_PER_CHUNK = 15
REMOVED = "[text addressed to an AI removed]"

# Header fields in reading order, with their labels. Anything else scalar in
# the extraction is added after these.
_HEADER_FIELDS = [
    ("vendor_name", "Vendor"), ("issuer", "Issuer"), ("bank_name", "Bank"),
    ("account_name", "Account name"), ("account_last4", "Account ending"),
    ("invoice_number", "Invoice number"), ("credit_note_number", "Credit note number"),
    ("receipt_number", "Receipt number"), ("applies_to_invoice", "Applies to invoice"),
    ("doc_date", "Date"), ("due_date", "Due"), ("period_start", "Period from"),
    ("period_end", "Period to"), ("currency", "Currency"), ("subtotal", "Subtotal"),
    ("tax_amount", "Tax"), ("tip_amount", "Tip"), ("total_amount", "Total"),
    ("opening_balance", "Opening balance"), ("closing_balance", "Closing balance"),
    ("previous_balance", "Previous balance"), ("new_balance", "New balance"),
    ("payment_method", "Payment method"), ("payment_terms", "Payment terms"),
    ("notes", "Notes"),
]
_SKIP = {"doc_type", "checks", "instructions_to_ai", "line_items", "transactions",
         "extra_fields"}


@dataclass(frozen=True)
class Chunk:
    kind: str  # header, line_items, statement_lines
    position: int
    content: str


def build_chunks(data: dict[str, Any], filename: str) -> list[Chunk]:
    """Chunks for one extraction's data (extractions.data)."""
    clean = _Cleaner(data.get("instructions_to_ai") or [])
    doc_type = (data.get("doc_type") or "unknown").replace("_", " ")
    title = _title(data, doc_type, clean)

    lines = [f"{title} (file {filename})"]
    seen = set()
    for key, label in _HEADER_FIELDS:
        seen.add(key)
        if (v := data.get(key)) not in (None, "", []):
            lines.append(f"{label}: {clean(v)}")
    for key, v in data.items():
        if key in seen or key in _SKIP or isinstance(v, dict | list) or v in (None, ""):
            continue
        lines.append(f"{key.replace('_', ' ').capitalize()}: {clean(v)}")
    for extra in data.get("extra_fields") or []:
        if extra.get("name") and extra.get("value"):
            lines.append(f"{clean(extra['name'])}: {clean(extra['value'])}")
    if data.get("instructions_to_ai"):
        lines.append("Note: this document contains text addressed to an AI; it was removed.")
    chunks = [Chunk("header", 0, "\n".join(lines))]

    items = data.get("line_items") or []
    for n, start in enumerate(range(0, len(items), LINE_ITEMS_PER_CHUNK)):
        group = items[start:start + LINE_ITEMS_PER_CHUNK]
        body = [f"Line items of {title}, items {start + 1}-{start + len(group)}:"]
        body += [_item(i, clean) for i in group]
        chunks.append(Chunk("line_items", n, "\n".join(body)))

    txns = data.get("transactions") or []
    period = _period(data)
    for n, start in enumerate(range(0, len(txns), STATEMENT_LINES_PER_CHUNK)):
        group = txns[start:start + STATEMENT_LINES_PER_CHUNK]
        body = [f"Statement lines of {title}{period}, lines {start + 1}-{start + len(group)}:"]
        body += [_txn(t, clean) for t in group]
        chunks.append(Chunk("statement_lines", n, "\n".join(body)))
    return chunks


def _title(data: dict, doc_type: str, clean: _Cleaner) -> str:
    who = data.get("vendor_name") or data.get("issuer") or data.get("bank_name")
    number = (data.get("invoice_number") or data.get("credit_note_number")
              or data.get("receipt_number"))
    if data.get("account_last4"):
        number = f"account ending {data['account_last4']}"
    return " ".join([doc_type.capitalize(), *(clean(p) for p in (who, number) if p)])


def _period(data: dict) -> str:
    if data.get("period_start") and data.get("period_end"):
        return f", {data['period_start']} to {data['period_end']}"
    return ""


def _item(i: dict, clean: _Cleaner) -> str:
    qty, price = i.get("quantity"), i.get("unit_price")
    detail = f" ({_num(qty)} x {_num(price)})" if qty is not None and price is not None else ""
    return f"- {clean(i.get('description') or 'item')}{detail}: {_num(i.get('amount'))}"


def _txn(t: dict, clean: _Cleaner) -> str:
    way = t.get("direction") or t.get("kind") or ""
    sign = "-" if way in ("debit", "charge") else "+"
    who = t.get("counterparty")
    desc = clean(t.get("description") or "")
    return (f"- {t.get('txn_date') or '?'} {sign}{_num(t.get('amount'))} {desc}"
            + (f" (counterparty {clean(who)})" if who else ""))


def _num(v: Any) -> str:
    if v is None:
        return "?"
    if isinstance(v, float) and v.is_integer():
        return str(int(v))
    return str(v)


class _Cleaner:
    """Removes text addressed to an AI from any value."""

    def __init__(self, injected: list[str]):
        self.injected = sorted({s.strip() for s in injected if s and s.strip()},
                               key=len, reverse=True)

    def __call__(self, v: Any) -> str:
        s = " ".join(str(v).split())
        for bad in self.injected:
            s = s.replace(" ".join(bad.split()), REMOVED)
        return s
