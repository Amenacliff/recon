"""Run the reconciliation agent for one user, or every user with statement lines:

    uv run python -m recon [--user <uuid>]

Uses RECON_MODEL (default: OPENAI_MODEL) and RECON_REASONING_EFFORT (default:
medium). Costs a few cents per run.
"""

from __future__ import annotations

import argparse
import logging
import os

import psycopg

from recon.agent import run_agent


def main() -> None:
    ap = argparse.ArgumentParser()
    ap.add_argument("--user", help="user id (default: every user with statement lines)")
    ap.add_argument("-v", "--verbose", action="store_true", help="log every tool call")
    args = ap.parse_args()
    logging.basicConfig(level=logging.DEBUG if args.verbose else logging.INFO,
                        format="%(asctime)s %(levelname)s %(name)s: %(message)s")
    for noisy in ("httpx", "httpcore", "openai"):
        logging.getLogger(noisy).setLevel(logging.WARNING)

    model = os.environ.get("RECON_MODEL") or os.environ["OPENAI_MODEL"]
    effort = os.environ.get("RECON_REASONING_EFFORT", "medium")
    with psycopg.connect(os.environ["DATABASE_URL"], autocommit=True) as conn:
        users = [args.user] if args.user else [r[0] for r in conn.execute(
            "SELECT DISTINCT user_id::text FROM transactions")]
        for user in users:
            r = run_agent(conn, user, model=model, reasoning_effort=effort)
            u = r.usage
            print(f"user {user}: {r.status} in {u.turns} turns, {u.tool_calls} tool calls, "
                  f"{u.input_tokens}+{u.output_tokens} tokens, ${u.cost_usd or 0:.4f}, "
                  f"{r.latency_ms / 1000:.0f}s\n{r.summary}")


if __name__ == "__main__":
    main()
