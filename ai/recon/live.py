"""Tell the web app what the agent is doing, one step at a time.

After every tool call the agent sends a NOTIFY on recon_events (the channel
the database's change triggers use too, see migration 00016). The Go API
streams it to the user's browser, which shows it in the agent's live feed:

    {"user_id", "type": "agent_step", "run_id", "tool", "summary",
     "line_id"?, "document_ids"?, "error"?}

A step is a nicety: if sending it fails, the run carries on.
"""

from __future__ import annotations

import json
import logging
from decimal import Decimal
from typing import Any

import psycopg

log = logging.getLogger(__name__)

CHANNEL = "recon_events"
MAX_SUMMARY = 300  # characters; NOTIFY payloads must stay under 8000 bytes

_KIND_WORDS = {
    "payment": "payment", "partial_payment": "part payment",
    "duplicate_payment": "duplicate payment", "income": "income", "bank_fee": "bank fee",
    "payroll": "payroll", "transfer": "transfer between accounts",
    "missing_document": "missing document",
}


def describe_step(name: str, args: dict[str, Any], output: dict,
                  lines: dict[str, dict], docs: dict[str, dict]) -> dict:
    """A short, readable line for one tool call. lines and docs are the
    agent's own views (Tools._lines/_docs), used to name things."""
    step: dict[str, Any] = {"tool": name}
    error = output.get("error")
    if error:
        step["error"] = True

    def doc_label(doc_id: str | None) -> str:
        d = docs.get(doc_id or "")
        if not d:
            return "a document"
        kind = d.get("type") or "unknown"
        kind = "document" if kind == "unknown" else kind.replace("_", " ")
        name = d.get("number") or d.get("vendor")
        return f"{kind} {name}" if name else f"a {kind}"

    def line_label(line_id: str | None) -> str:
        line = lines.get(line_id or "")
        if not line:
            return "a statement line"
        who = line.get("counterparty") or line.get("description") or ""
        return f"{line['date']:%d %b} {who} {_money(line['amount'])}".replace("  ", " ")

    if name == "list_statement_lines":
        which = "unresolved statement lines" if args.get("only_unresolved") else "statement lines"
        summary = f"Read {output.get('count', 0)} {which}"
    elif name == "find_documents":
        what = [f"“{args['text']}”"] if args.get("text") else []
        if args.get("amount") is not None:
            what.append(f"near {_money(args['amount'])}")
        if args.get("doc_type"):
            what.append(f"({args['doc_type'].replace('_', ' ')}s)")
        found = output.get("count", 0)
        summary = (f"Searched documents {' '.join(what)}".strip()
                   + f": {found} found" if not error else "Searched documents")
    elif name == "get_document":
        step["document_ids"] = [args.get("document_id")]
        summary = f"Opened {doc_label(args.get('document_id'))}"
    elif name == "record_match":
        tid = args.get("transaction_id")
        step["line_id"] = tid
        allocations = args.get("allocations") or []
        step["document_ids"] = [a.get("document_id") for a in allocations]
        kind = _KIND_WORDS.get(args.get("kind", ""), args.get("kind", "match"))
        if error:
            summary = f"Couldn't record {kind} for {line_label(tid)}"
        else:
            target = ""
            if allocations:
                target = " → " + ", ".join(doc_label(a.get("document_id")) for a in allocations)
            elif args.get("related_transaction_id"):
                target = " → " + line_label(args["related_transaction_id"])
            conf = args.get("confidence")
            pct = f" ({float(conf):.0%})" if isinstance(conf, int | float) else ""
            summary = f"Proposed {kind} for {line_label(tid)}{target}{pct}"
    elif name == "flag_document":
        step["document_ids"] = [args.get("document_id")]
        label = doc_label(args.get("document_id"))
        flag = (args.get("kind") or "other").replace("_", " ")
        if output.get("skipped"):
            summary = f"Left {label} unflagged: a person dismissed “{flag}” before"
        elif error:
            summary = f"Couldn't flag {label}"
        else:
            summary = f"Flagged {label}: {flag}. {args.get('detail') or ''}".strip()
    elif name == "finish":
        summary = ("Not finished yet: lines still need a decision" if error
                   else f"Finished. {args.get('summary') or ''}".strip())
    else:
        summary = name.replace("_", " ")

    if error and name not in ("finish",):
        summary += f": {error}"
    step["summary"] = _clip(summary)
    return step


def notify_step(conn: psycopg.Connection, user_id: str, run_id: str | None, step: dict) -> None:
    """Send one step. Never raises: the feed must not break a run."""
    payload = {"user_id": user_id, "type": "agent_step", "run_id": run_id, **step}
    try:
        text = json.dumps(payload, default=str)
        if len(text.encode()) > 7000:  # ids lists can't realistically get here, but be safe
            payload.pop("document_ids", None)
            text = json.dumps(payload, default=str)
        conn.execute("SELECT pg_notify(%s, %s)", (CHANNEL, text))
    except Exception:
        log.warning("could not send an agent step to the live feed", exc_info=True)


def _money(v: Any) -> str:
    try:
        d = Decimal(str(v))
    except Exception:
        return str(v)
    sign = "−" if d < 0 else ""
    return f"{sign}{abs(d):,.2f}"


def _clip(s: str) -> str:
    s = " ".join(s.split())
    return s if len(s) <= MAX_SUMMARY else s[: MAX_SUMMARY - 1] + "…"
