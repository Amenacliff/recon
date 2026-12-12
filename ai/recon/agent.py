"""The reconciliation agent: the model works through the user's statement lines
in a loop, choosing which tool to call next, until it calls finish.

    run_agent()      one run for one user: lock, start the run, loop, record it
    Agent            the loop itself: ask the model, run its tool calls, repeat
    Usage            turns, tool calls and tokens, and what they cost

Each run decides every line again, but the last run's proposals and open flags
stay visible until it does: a line changes on screen only when this run records
its new decision. Once finish is accepted, what the run didn't raise again is
removed; a run that stopped early leaves it for the next one. What a person
confirmed, rejected or dismissed is never touched. Turns and cost are capped.
"""

from __future__ import annotations

import json
import logging
import time
from collections.abc import Iterator
from contextlib import contextmanager
from dataclasses import dataclass
from datetime import datetime
from decimal import Decimal

import psycopg
from openai import OpenAI

from extraction.llm import estimate_cost
from recon import live
from recon.prompts import INSTRUCTIONS, PROMPT_VERSION
from recon.tools import EARLIER_PROPOSAL, SCHEMAS, Tools, as_json

log = logging.getLogger(__name__)

MAX_TURNS = 40
MAX_COST_USD = Decimal("0.50")
FIRST_MESSAGE = {"role": "user", "content": "Reconcile this user's statements."}


class AgentBusy(RuntimeError):
    """Another run is already reconciling this user."""


@dataclass
class Usage:
    model: str
    turns: int = 0
    tool_calls: int = 0
    input_tokens: int = 0
    output_tokens: int = 0

    def add_turn(self, response) -> None:
        self.turns += 1
        self.input_tokens += response.usage.input_tokens
        self.output_tokens += response.usage.output_tokens

    @property
    def cost_usd(self) -> Decimal | None:
        return estimate_cost(self.model, self.input_tokens, self.output_tokens)


@dataclass(frozen=True)
class RunResult:
    run_id: str
    status: str  # finished, gave_up, failed
    summary: str
    usage: Usage
    latency_ms: int
    error: Exception | None = None  # why it failed, when status is failed


def run_agent(conn: psycopg.Connection, user_id: str, *, model: str,
              reasoning_effort: str = "medium", client: OpenAI | None = None) -> RunResult:
    """conn must be in autocommit mode: each tool call commits on its own, so a
    run that crashes halfway keeps the decisions it made. A failed run is
    recorded, then its error is raised so the caller can retry."""
    with _user_lock(conn, user_id):
        run_id, started_at = _start_run(conn, user_id, model)
        tools = Tools(conn, user_id, run_id, since=started_at)
        result = Agent(client or OpenAI(), tools, model, reasoning_effort).run(run_id)
        # Only a run whose finish was accepted has decided every line.
        _record_run(conn, user_id, started_at, result,
                    decided_all=tools.finished is not None)
    if result.error is not None:
        raise result.error
    return result


class Agent:
    def __init__(self, client: OpenAI, tools: Tools, model: str, reasoning_effort: str):
        self.client = client
        self.tools = tools
        self.model = model
        self.reasoning_effort = reasoning_effort
        self.usage = Usage(model)

    def run(self, run_id: str) -> RunResult:
        started = time.monotonic()
        error = None
        try:
            status, summary = self._loop()
        except Exception as e:
            status, summary, error = "failed", f"{type(e).__name__}: {e}", e
        latency_ms = int((time.monotonic() - started) * 1000)
        return RunResult(run_id, status, summary, self.usage, latency_ms, error)

    def _loop(self) -> tuple[str, str]:
        conversation: list[dict] = [FIRST_MESSAGE]
        for _ in range(MAX_TURNS):
            response = self._ask(conversation)
            conversation += [_as_input(item) for item in response.output]

            calls = [item for item in response.output if item.type == "function_call"]
            if not calls:  # stopped talking without calling finish
                return "finished", response.output_text or "(no summary)"
            conversation += [self._run_tool(call) for call in calls]

            if self.tools.finished is not None:
                return "finished", self.tools.finished
            cost = self.usage.cost_usd
            if cost is not None and cost > MAX_COST_USD:
                return "gave_up", f"stopped: cost passed ${MAX_COST_USD}"
        return "gave_up", f"stopped after {MAX_TURNS} turns"

    def _ask(self, conversation: list[dict]):
        response = self.client.responses.create(
            model=self.model,
            instructions=INSTRUCTIONS,
            input=conversation,
            tools=SCHEMAS,
            reasoning={"effort": self.reasoning_effort},
            parallel_tool_calls=True,
            # Nothing is kept on OpenAI's side; the reasoning comes back
            # encrypted so it can be passed into the next turn.
            store=False,
            include=["reasoning.encrypted_content"],
        )
        self.usage.add_turn(response)
        return response

    def _run_tool(self, call) -> dict:
        self.usage.tool_calls += 1
        args: dict = {}
        try:
            args = json.loads(call.arguments)
            output = self.tools.call(call.name, args)
        except json.JSONDecodeError:
            output = {"error": "arguments were not valid JSON"}
        log.debug("%s(%s) -> %s", call.name, call.arguments[:200], str(output)[:200])
        self._tell_the_web_app(call.name, args, output)
        return {"type": "function_call_output", "call_id": call.call_id,
                "output": as_json(output)}

    def _tell_the_web_app(self, name: str, args: dict, output: dict) -> None:
        """One line in the web app's live feed. Failures are logged, never raised."""
        try:
            t = self.tools
            lines = t._lines() if name == "record_match" else {}
            docs = t._docs() if name in ("record_match", "get_document", "flag_document") else {}
            step = live.describe_step(name, args if isinstance(args, dict) else {}, output,
                                      lines, docs)
        except Exception:
            log.warning("could not describe step %s", name, exc_info=True)
            step = {"tool": name, "summary": name.replace("_", " ")}
        live.notify_step(self.tools.conn, self.tools.user, self.tools.run_id, step)


# --- the run's bookkeeping -------------------------------------------------


@contextmanager
def _user_lock(conn: psycopg.Connection, user_id: str) -> Iterator[None]:
    """One run per user at a time, across every worker."""
    key = f"recon:{user_id}"
    if not conn.execute("SELECT pg_try_advisory_lock(hashtext(%s))", (key,)).fetchone()[0]:
        raise AgentBusy(f"user {user_id} is already being reconciled")
    try:
        yield
    finally:
        conn.execute("SELECT pg_advisory_unlock(hashtext(%s))", (key,))


def _start_run(conn: psycopg.Connection, user_id: str, model: str) -> tuple[str, datetime]:
    """Record the run. Returns its id and start time: proposals and flags made
    before then are the last run's, kept on screen until this run replaces them."""
    row = conn.execute(
        "INSERT INTO recon_runs (user_id, model, prompt_version) VALUES (%s, %s, %s) "
        "RETURNING id::text, started_at", (user_id, model, PROMPT_VERSION)).fetchone()
    return row[0], row[1]


def _record_run(conn: psycopg.Connection, user_id: str, since: datetime, r: RunResult,
                *, decided_all: bool) -> None:
    """Record how the run went. Once every line is decided, the last run's
    leftovers go: open flags it didn't raise again and (as a safety net)
    proposals it didn't replace. A run that stopped early keeps them."""
    u = r.usage
    with conn.transaction():
        if decided_all:
            params = {"user": user_id, "since": since}
            conn.execute(f"DELETE FROM matches WHERE user_id = %(user)s AND {EARLIER_PROPOSAL}",
                         params)
            # Dismissed flags stay: a person decided about them.
            conn.execute("DELETE FROM document_flags WHERE user_id = %(user)s "
                         "AND status = 'open' AND created_at < %(since)s", params)
        conn.execute(
            """UPDATE recon_runs SET status = %s, summary = %s, turns = %s, tool_calls = %s,
                   input_tokens = %s, output_tokens = %s, cost_usd = %s, latency_ms = %s,
                   finished_at = now()
               WHERE id = %s""",
            (r.status, r.summary, u.turns, u.tool_calls, u.input_tokens, u.output_tokens,
             u.cost_usd, r.latency_ms, r.run_id))


def _as_input(item) -> dict:
    """A response output item, in the shape the next request's input takes."""
    return item.model_dump(mode="json", exclude_none=True, by_alias=True)
