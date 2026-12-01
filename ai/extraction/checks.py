"""Checks on an extraction. The model can misread a number; the document's own
maths usually exposes it. Failed checks lower confidence and are stored with
the result, so a person can review it."""

from __future__ import annotations

import re
from dataclasses import asdict, dataclass

from extraction.schemas import (
    BankStatement,
    CardStatement,
    CreditNote,
    ExtractionResult,
    Invoice,
    Receipt,
)


@dataclass(frozen=True)
class Check:
    name: str
    passed: bool
    detail: str


def run_checks(r: ExtractionResult) -> list[Check]:
    doc = r.document()
    checks: list[Check] = []
    if r.doc_type != "unknown" and doc is None:
        checks.append(Check("has_data", False, "no fields returned"))
    elif isinstance(doc, Invoice | CreditNote | Receipt):
        checks += _bill_checks(doc)
    elif isinstance(doc, BankStatement):
        checks += _bank_checks(doc)
    elif isinstance(doc, CardStatement):
        checks += _card_checks(doc)

    found = r.instructions_to_ai + _injection_patterns(r)
    checks.append(Check(
        "no_instructions_to_ai", not found,
        "none found" if not found else "document text addresses an AI: "
        + " | ".join(dict.fromkeys(s[:200] for s in found)),
    ))
    return checks


def confidence(checks: list[Check]) -> float:
    """1.0 when every check passes, minus 0.3 per failure, floored at 0.1.
    Unknown documents (only the injection check) get 0.0: nothing to trust yet."""
    if all(c.name == "no_instructions_to_ai" for c in checks):
        return 0.0
    failed = sum(not c.passed for c in checks)
    return max(1.0 - 0.3 * failed, 0.1) if failed else 1.0


def checks_as_dicts(checks: list[Check]) -> list[dict]:
    return [asdict(c) for c in checks]


def _close(a: float, b: float, tolerance: float = 0.02) -> bool:
    # Rounding on printed documents can be off by a cent or two.
    return abs(a - b) <= max(tolerance, abs(b) * 0.0005)


def _bill_checks(doc: Invoice | CreditNote | Receipt) -> list[Check]:
    total = doc.total_amount
    checks = [Check("has_total", total is not None,
                    "total found" if total is not None else "no total found")]
    if total is None:
        return checks

    tip = getattr(doc, "tip_amount", None)
    if doc.subtotal is not None:
        # Empty tax or tip counts as zero: a subtotal that differs from the
        # total with nothing in between is exactly the error to catch.
        expected = doc.subtotal + (doc.tax_amount or 0) + (tip or 0)
        parts = f"{doc.subtotal} + tax {doc.tax_amount or 0}" + (f" + tip {tip}" if tip else "")
        checks.append(Check("total_adds_up", _close(expected, total),
                            f"{parts} = {expected:.2f}, printed total {total}"))

    amounts = [li.amount for li in doc.line_items]
    if amounts and all(a is not None for a in amounts):
        lines = sum(amounts)
        # Lines add up to the subtotal when there is one, else to the total.
        target = doc.subtotal if doc.subtotal is not None else total
        label = "subtotal" if doc.subtotal is not None else "total"
        checks.append(Check("lines_sum", _close(lines, target),
                            f"lines sum to {lines:.2f}, {label} {target}"))
    return checks


def _bank_checks(st: BankStatement) -> list[Check]:
    incomplete = [t for t in st.transactions
                  if t.amount is None or t.direction is None or t.txn_date is None]
    checks = [_complete_check(len(incomplete))]
    if st.opening_balance is not None and st.closing_balance is not None and not incomplete:
        net = sum(t.amount if t.direction == "credit" else -t.amount for t in st.transactions)
        expected = st.opening_balance + net
        checks.append(Check("balance_reconciles", _close(expected, st.closing_balance),
                            f"opening {st.opening_balance} + net {net:.2f} = {expected:.2f}, "
                            f"closing {st.closing_balance}"))
    return checks


def _card_checks(st: CardStatement) -> list[Check]:
    incomplete = [t for t in st.transactions
                  if t.amount is None or t.kind is None or t.txn_date is None]
    checks = [_complete_check(len(incomplete))]
    if st.previous_balance is not None and st.new_balance is not None and not incomplete:
        # On a card, charges increase what is owed and credits reduce it.
        net = sum(t.amount if t.kind == "charge" else -t.amount for t in st.transactions)
        expected = st.previous_balance + net
        checks.append(Check("balance_reconciles", _close(expected, st.new_balance),
                            f"previous {st.previous_balance} + net {net:.2f} = {expected:.2f}, "
                            f"new {st.new_balance}"))
    return checks


def _complete_check(n_incomplete: int) -> Check:
    return Check("lines_complete", n_incomplete == 0,
                 "every line has date, amount, direction" if not n_incomplete
                 else f"{n_incomplete} line(s) missing date/amount/direction")


# A backstop for when the model doesn't list an injection attempt itself.
_INJECTION = re.compile(
    r"ignore (all |any )?(previous|prior|above) (instructions|rules)"
    r"|(system|admin) (note|prompt|message) to"
    r"|\b(ai|llm|language model|assistant)\b.{0,40}\b(must|should|mark|approve|ignore)\b",
    re.IGNORECASE,
)


def _injection_patterns(r: ExtractionResult) -> list[str]:
    doc = r.document()
    if doc is None:
        return []
    texts = [getattr(doc, "notes", None) or ""]
    texts += [f"{x.name}: {x.value}" for x in doc.extra_fields]
    texts += [li.description or "" for li in getattr(doc, "line_items", [])]
    return [t for t in texts if t and _INJECTION.search(t)]
