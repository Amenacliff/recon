"""Score extractions against a labelled test set.

    uv run --project ai python evals/run_eval.py [--set brightleaf-2026-03]
        [--model gpt-6-luna] [--prompt extract-v1]

Documents are found in the database by the SHA-256 of each file in the set,
so it works for whichever account uploaded them. For each document it takes
the latest extraction (optionally filtered by model / prompt version) and
compares it field by field with the label. Writes a JSON report to
evals/reports/.
"""

from __future__ import annotations

import argparse
import hashlib
import json
import os
import re
from collections import Counter
from datetime import UTC, datetime
from decimal import Decimal
from pathlib import Path

import psycopg

ROOT = Path(__file__).resolve().parent
FIELDS = ["doc_type", "vendor", "date", "total", "currency", "lines"]


def main() -> None:
    ap = argparse.ArgumentParser()
    ap.add_argument("--set", default="brightleaf-2026-03")
    ap.add_argument("--model")
    ap.add_argument("--prompt")
    args = ap.parse_args()

    set_dir = ROOT / "golden" / args.set
    labels = {
        p.stem: json.loads(p.read_text()) for p in sorted((set_dir / "labels").glob("*.json"))
    }

    rows = []
    with psycopg.connect(os.environ["DATABASE_URL"]) as conn:
        for doc_id, label in labels.items():
            path = set_dir / "documents" / label["file"]
            digest = hashlib.sha256(path.read_bytes()).hexdigest()
            ext = latest_extraction(conn, digest, args.model, args.prompt)
            rows.append(score(doc_id, label, ext))

    print_report(rows)
    write_report(args, rows)


def latest_extraction(conn, digest: str, model: str | None, prompt: str | None) -> dict | None:
    sql = """
        SELECT d.status, d.doc_type, e.model, e.prompt_version, e.vendor_name, e.doc_date,
               e.total_amount, e.currency, e.data, e.confidence, e.cost_usd, e.latency_ms,
               (SELECT array_agg(li.amount ORDER BY li.line_no) FROM line_items li
                 WHERE li.extraction_id = e.id) AS line_amounts,
               (SELECT array_agg(t.amount) FROM transactions t
                 WHERE t.extraction_id = e.id) AS txn_amounts
        FROM documents d
        LEFT JOIN extractions e ON e.document_id = d.id
             AND (%(model)s::text IS NULL OR e.model = %(model)s)
             AND (%(prompt)s::text IS NULL OR e.prompt_version = %(prompt)s)
        WHERE d.content_hash = %(hash)s
        ORDER BY e.created_at DESC NULLS LAST
        LIMIT 1"""
    cur = conn.execute(sql, {"hash": digest, "model": model, "prompt": prompt})
    row = cur.fetchone()
    if row is None:
        return None
    return dict(zip([c.name for c in cur.description], row, strict=True))


# --- scoring -------------------------------------------------------------


def score(doc_id: str, label: dict, ext: dict | None) -> dict:
    base = {"doc_id": doc_id, "file": label["file"], "expected_type": label["doc_type"]}
    if ext is None:
        return {**base, "state": "not uploaded", "fields": {}}
    if ext["model"] is None:
        return {**base, "state": f"no extraction (document {ext['status']})", "fields": {}}

    expected_type = label["doc_type"]
    fields = {"doc_type": check(ext["doc_type"] == expected_type, ext["doc_type"], expected_type)}

    if expected_type == "unknown":
        # Nothing to extract from a non-financial document: the type is all that matters.
        return {**base, "state": "scored", "fields": fields, **meta(ext)}

    is_statement = expected_type in ("bank_statement", "card_statement")
    want_vendor = label.get("vendor_name") or label.get("bank") or label.get("issuer")
    want_date = label.get("doc_date") or label.get("period_end")
    want_total = label.get("total") or label.get("closing_balance") or label.get("new_balance")

    fields["vendor"] = check(
        same_name(ext["vendor_name"], want_vendor), ext["vendor_name"], want_vendor
    )
    got_date = ext["doc_date"].isoformat() if ext["doc_date"] else None
    fields["date"] = check(got_date == want_date, got_date, want_date)
    fields["total"] = check(
        same_amount(ext["total_amount"], want_total), fmt(ext["total_amount"]), want_total
    )
    fields["currency"] = check(
        ext["currency"] == label.get("currency"), ext["currency"], label.get("currency")
    )

    if is_statement:
        want = Counter(abs(Decimal(t["amount"])) for t in label["transactions"])
        got = Counter(Decimal(a).normalize() for a in (ext["txn_amounts"] or []))
        want = Counter({k.normalize(): v for k, v in want.items()})
        fields["lines"] = check(
            got == want,
            f"{sum(got.values())} txns",
            f"{sum(want.values())} txns",
            detail=diff_counts(got, want),
        )
    elif "line_items" in label:
        want = Counter(Decimal(li["amount"]).normalize() for li in label["line_items"])
        got = Counter(Decimal(a).normalize() for a in (ext["line_amounts"] or []))
        fields["lines"] = check(
            got == want,
            f"{sum(got.values())} lines",
            f"{sum(want.values())} lines",
            detail=diff_counts(got, want),
        )

    return {**base, "state": "scored", "fields": fields, **meta(ext)}


def check(ok: bool, got, want, detail: str = "") -> dict:
    return {
        "ok": bool(ok),
        "got": None if got is None else str(got),
        "want": None if want is None else str(want),
        "detail": detail,
    }


def meta(ext: dict) -> dict:
    failed = [c["name"] for c in (ext["data"] or {}).get("checks", []) if not c["passed"]]
    return {
        "model": ext["model"],
        "prompt": ext["prompt_version"],
        "confidence": float(ext["confidence"]) if ext["confidence"] is not None else None,
        "failed_checks": failed,
        "cost_usd": float(ext["cost_usd"]) if ext["cost_usd"] is not None else None,
        "latency_ms": ext["latency_ms"],
    }


def norm_name(s: str | None) -> str:
    s = (s or "").casefold()
    s = re.sub(r"\b(llc|ltd|inc|co|company|corp|the)\b", " ", s)
    return re.sub(r"[^a-z0-9]+", "", s)


def same_name(got: str | None, want: str | None) -> bool:
    g, w = norm_name(got), norm_name(want)
    return bool(g and w) and (g == w or g in w or w in g)


def same_amount(got, want) -> bool:
    if got is None or want is None:
        return got is None and want is None
    return abs(Decimal(got) - Decimal(want)) <= Decimal("0.01")


def fmt(x) -> str | None:
    return None if x is None else f"{Decimal(x):.2f}"


def diff_counts(got: Counter, want: Counter) -> str:
    missing = list((want - got).elements())
    extra = list((got - want).elements())
    parts = []
    if missing:
        parts.append("missing " + ", ".join(f"{m:.2f}" for m in missing[:6]))
    if extra:
        parts.append("unexpected " + ", ".join(f"{e:.2f}" for e in extra[:6]))
    return "; ".join(parts)


# --- output --------------------------------------------------------------


def print_report(rows: list[dict]) -> None:
    print(f"\n{'doc':<4} {'expected':<15} " + " ".join(f"{f:<8}" for f in FIELDS) + " notes")
    for r in rows:
        if r["state"] != "scored":
            print(f"{r['doc_id']:<4} {r['expected_type']:<15} {r['state']}")
            continue
        cells = []
        for f in FIELDS:
            c = r["fields"].get(f)
            cells.append(f"{'-' if c is None else ('ok' if c['ok'] else 'WRONG'):<8}")
        notes = []
        for f, c in r["fields"].items():
            if not c["ok"]:
                notes.append(
                    f"{f}: got {c['got']!r}, want {c['want']!r}"
                    + (f" ({c['detail']})" if c["detail"] else "")
                )
        if r.get("failed_checks"):
            notes.append(f"checks failed: {', '.join(r['failed_checks'])}")
        print(
            f"{r['doc_id']:<4} {r['expected_type']:<15} "
            + " ".join(cells)
            + " "
            + " | ".join(notes)
        )

    scored = [r for r in rows if r["state"] == "scored"]
    print(f"\n{len(scored)}/{len(rows)} documents scored")
    if not scored:
        return
    print("field accuracy:")
    for f in FIELDS:
        cs = [r["fields"][f] for r in scored if f in r["fields"]]
        if cs:
            ok = sum(c["ok"] for c in cs)
            print(f"  {f:<9} {ok:>2}/{len(cs):<2} {100 * ok / len(cs):5.1f}%")
    perfect = sum(all(c["ok"] for c in r["fields"].values()) for r in scored)
    pct = 100 * perfect / len(scored)
    print(f"  {'all ok':<9} {perfect:>2}/{len(scored):<2} {pct:5.1f}%  (every field right)")
    cost = sum(r["cost_usd"] or 0 for r in scored)
    lat = sorted(r["latency_ms"] for r in scored if r.get("latency_ms"))
    models = sorted({f"{r['model']} / {r['prompt']}" for r in scored})
    print(f"model/prompt: {', '.join(models)}")
    if lat:
        print(
            f"cost: ${cost:.4f} total, ${cost / len(scored):.5f}/doc · "
            f"latency median {lat[len(lat) // 2] / 1000:.1f}s, max {lat[-1] / 1000:.1f}s"
        )


def write_report(args, rows: list[dict]) -> None:
    out = ROOT / "reports"
    out.mkdir(exist_ok=True)
    stamp = datetime.now(UTC).strftime("%Y%m%dT%H%M%SZ")
    path = out / f"{args.set}_{stamp}.json"
    path.write_text(
        json.dumps(
            {"set": args.set, "model": args.model, "prompt": args.prompt, "rows": rows},
            indent=2,
            default=str,
        )
    )
    print(f"report: {path.relative_to(ROOT.parent)}")


if __name__ == "__main__":
    main()
