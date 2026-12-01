"""Score the reconciliation agent against a labelled set's expected_reconciliation.json.

    uv run --project ai python evals/run_recon_eval.py [--set brightleaf-2026-03] [--run]

--run runs the agent first (costs a few cents); without it, scores what the last
run stored. The set's documents are found by file hash, so it works for
whichever account uploaded them. Compares each statement line's decision and
the documents it points to, then open invoices and document flags, and prints
the run's turns, tokens and cost. Writes a JSON report to evals/reports/.
"""

from __future__ import annotations

import argparse
import hashlib
import json
import os
import sys
from datetime import UTC, date, datetime
from decimal import Decimal
from pathlib import Path

import psycopg

ROOT = Path(__file__).resolve().parent
sys.path.insert(0, str(ROOT.parent / "ai"))

from recon.agent import run_agent  # noqa: E402
from recon.tools import Tools, open_items  # noqa: E402

# Label category -> the kind we expect recorded. Every "matched*" label -> payment.
KIND = {
    "income": "income",
    "bank_fee": "bank_fee",
    "no_document_expected_payroll": "payroll",
    "internal_transfer_card_payment": "transfer",
    "no_document_missing_receipt": "missing_document",
    "no_document_missing_support": "missing_document",
    "partial_payment": "partial_payment",
    "duplicate_payment": "duplicate_payment",
}
FLAG = {"amount_differs_from_printed_total": "tip_included"}


def main() -> None:
    ap = argparse.ArgumentParser()
    ap.add_argument("--set", default="brightleaf-2026-03")
    ap.add_argument("--run", action="store_true", help="run the agent first (costs money)")
    args = ap.parse_args()
    set_dir = ROOT / "golden" / args.set
    expected = json.loads((set_dir / "expected_reconciliation.json").read_text())
    labels = {p.stem: json.loads(p.read_text()) for p in (set_dir / "labels").glob("*.json")}
    hashes = {hashlib.sha256((set_dir / "documents" / lab["file"]).read_bytes()).hexdigest(): k
              for k, lab in labels.items()}

    with psycopg.connect(os.environ["DATABASE_URL"], autocommit=True) as conn:
        owners = conn.execute(
            "SELECT DISTINCT user_id::text FROM documents WHERE content_hash = ANY(%s)",
            (list(hashes),)).fetchall()
        if len(owners) != 1:
            sys.exit(f"expected the set to belong to one user, found {len(owners)}")
        user = owners[0][0]
        if args.run:
            model = os.environ.get("RECON_MODEL") or os.environ["OPENAI_MODEL"]
            run_agent(conn, user, model=model,
                      reasoning_effort=os.environ.get("RECON_REASONING_EFFORT", "medium"))
        name = {doc: hashes[h] for doc, h in conn.execute(
            "SELECT id::text, content_hash FROM documents WHERE user_id = %s", (user,))
            if h in hashes}
        lines = list(Tools(conn, user)._lines().values())
        matches = conn.execute(
            """SELECT transaction_id::text, kind, document_id::text, confidence, reason
               FROM matches WHERE user_id = %s AND status <> 'rejected'""", (user,)).fetchall()
        got_flags = {(name.get(d, d), k) for d, k in conn.execute(
            "SELECT document_id::text, kind FROM document_flags WHERE user_id = %s", (user,))}
        got_open = {(name.get(o["id"], o["id"]), Decimal(o["open_balance"]).normalize())
                    for o in open_items(conn, user)}
        run = conn.execute(
            """SELECT model, prompt_version, status, turns, tool_calls, input_tokens,
                      output_tokens, cost_usd, latency_ms, summary
               FROM recon_runs WHERE user_id = %s ORDER BY started_at DESC LIMIT 1""",
            (user,)).fetchone()

    rows = score_lines(expected, lines, matches, name)
    want_open = {(o["doc"], Decimal(o["open_balance"]).normalize())
                 for o in expected["open_items"]}
    want_flags = {(f["doc"], FLAG.get(f["flag"], f["flag"])) for f in expected["document_flags"]}
    want_flags |= {(o["doc"], "prompt_injection") for o in expected["open_items"]
                   if any("prompt_injection" in f for f in o.get("flags", []))}
    open_score, flag_score = compare(want_open, got_open), compare(want_flags, got_flags)

    print_report(rows, open_score, flag_score, run)
    out = ROOT / "reports" / f"recon-{args.set}-{datetime.now(UTC):%Y%m%dT%H%M%S}.json"
    out.parent.mkdir(exist_ok=True)
    out.write_text(json.dumps({"run": run, "lines": rows, "open_items": open_score,
                               "flags": flag_score}, indent=2, default=str))
    print(f"\nreport: {out.relative_to(ROOT.parent)}")


def score_lines(expected, lines, matches, name) -> list[dict]:
    by_txn: dict[str, list] = {}
    for m in matches:
        by_txn.setdefault(m[0], []).append(m)
    rows = []
    for exp in expected["checking_transactions"] + expected["card_transactions"]:
        account = "card" if exp["id"].startswith("CARD") else "bank"
        line = next((x for x in lines if x["account"] == account
                     and x["date"] == date.fromisoformat(exp["date"])
                     and x["amount"] == Decimal(exp["amount"])), None)
        want = KIND.get(exp["expected"],
                        "payment" if exp["expected"].startswith("matched") else exp["expected"])
        want_docs = sorted(d for d in exp["expected_docs"] if d.startswith("D"))
        ms = by_txn.get(line["id"], []) if line else []
        got = "/".join(sorted({m[1] for m in ms} - {"credit_applied"})) or "(none)"
        got_docs = sorted(name.get(m[2], m[2]) for m in ms if m[2])
        rows.append({
            "id": exp["id"], "label": exp["expected"], "want": want, "got": got,
            "want_docs": want_docs, "got_docs": got_docs,
            "confidence": float(min((m[3] for m in ms), default=0)) if ms else None,
            "ok": line is not None and got == want and got_docs == want_docs,
            "reason": ms[0][4] if ms else "",
        })
    return rows


def compare(want: set, got: set) -> dict:
    return {"matched": sorted(map(str, want & got)), "missed": sorted(map(str, want - got)),
            "extra": sorted(map(str, got - want))}


def print_report(rows, open_score, flag_score, run) -> None:
    print(f"{'line':8} {'expected':34} {'got':18} {'docs (want -> got)':26} conf")
    for r in rows:
        docs = ",".join(r["want_docs"]) or "-"
        if r["got_docs"] != r["want_docs"]:
            docs += " -> " + (",".join(r["got_docs"]) or "-")
        conf = f"{r['confidence']:.2f}" if r["confidence"] is not None else ""
        print(f"{r['id']:8} {r['label']:34} {r['got']:18} {docs:26} {conf:4} "
              f"{'✓' if r['ok'] else '✗'}")
        if not r["ok"] and r["reason"]:
            print(f"{'':8} agent: {r['reason'][:150]}")

    ok = sum(r["ok"] for r in rows)
    linked = [r for r in rows if r["got_docs"]]
    right = sum(r["got_docs"] == r["want_docs"] for r in linked)
    print(f"\nlines right:        {ok}/{len(rows)} ({ok / len(rows):.0%})")
    print(f"links to documents: {right}/{len(linked)} correct (a wrong link is worse than none)")
    for label, s in (("open invoices", open_score), ("document flags", flag_score)):
        total = len(s["matched"]) + len(s["missed"])
        print(f"{label + ':':19} {len(s['matched'])}/{total} found, {len(s['extra'])} extra"
              + "".join(f"\n    missed {x}" for x in s["missed"])
              + "".join(f"\n    extra  {x}" for x in s["extra"]))
    if run:
        model, prompt, status, turns, calls, tin, tout, cost, ms, _ = run
        print(f"\nlast run: {model} / {prompt}: {status}, {turns} turns, {calls} tool calls, "
              f"{tin}+{tout} tokens, ${cost or 0:.4f}, {(ms or 0) / 1000:.0f}s")


if __name__ == "__main__":
    main()
