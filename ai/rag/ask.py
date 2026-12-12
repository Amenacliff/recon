"""Answer one question about the user's books: a small tool-use loop.

The model is the router: it calls search_documents (hybrid search over the
documents), query_ledger (read-only SQL over the books), or both, then answers
with citations. ask() yields events as it goes, for the web app to stream:

    {"type": "step", "tool", "summary"}
    {"type": "answer", "text", "citations": [...], "usage": {...}}
    {"type": "error", "message"}

Citations use short labels the model can copy reliably: d1, d2 for document
passages, q1, q2 for query results. The answer event maps each label used in
the text back to its document or query.
"""

from __future__ import annotations

import json
import logging
import re
import time
from collections.abc import Iterator
from datetime import date
from decimal import Decimal

import psycopg

from rag import ledger
from rag.embed import Embedder
from rag.llm import LLM
from rag.prompts import ASK_INSTRUCTIONS, ASK_PROMPT_VERSION
from rag.retrieve import Rewrite, search

log = logging.getLogger(__name__)

MAX_TURNS = 5
MAX_COST_USD = Decimal("0.05")
_REF = re.compile(r"\[([dq]\d+)\]")


def _fn(name: str, description: str, properties: dict) -> dict:
    return {"type": "function", "name": name, "description": description, "strict": True,
            "parameters": {"type": "object", "properties": properties,
                           "required": list(properties), "additionalProperties": False}}


TOOLS = [
    _fn("search_documents", "Search the user's documents. Returns passages labelled d1, d2...",
        {"query": {"type": "string", "description":
                   "a standalone search query plus a few keywords: vendor names spelled out "
                   "as on documents, invoice numbers and amounts exact"}}),
    _fn("query_ledger", "Run one read-only PostgreSQL SELECT over the ledger views. Returns "
        "rows labelled q1, q2...", {"sql": {"type": "string"}}),
]


class Session:
    """One question: the tools, and what they returned (for citations)."""

    def __init__(self, conn: psycopg.Connection, user_id: str, question: str, llm: LLM,
                 embedder: Embedder):
        self.conn, self.user, self.question = conn, user_id, question
        self.llm, self.embedder = llm, embedder
        self.docs: dict[str, dict] = {}     # d1 -> passage
        self.queries: dict[str, dict] = {}  # q1 -> query and rows

    def search_documents(self, query: str) -> tuple[dict, str]:
        # The model already wrote the query, so the search skips its own rewrite.
        hits = search(self.conn, self.user, f"{query}\n(asked: {self.question})",
                      llm=self.llm, embedder=self.embedder,
                      rewritten=Rewrite(query=query, keywords=[]))
        out = []
        for h in hits:
            ref = next((r for r, d in self.docs.items() if d["chunk_id"] == h.chunk_id), None)
            if ref is None:
                ref = f"d{len(self.docs) + 1}"
                self.docs[ref] = {"chunk_id": h.chunk_id, "document_id": h.document_id,
                                  "filename": h.filename, "doc_type": h.doc_type,
                                  "vendor": h.vendor, "number": h.number, "content": h.content}
            out.append({"ref": ref, "document": h.filename,
                        "untrusted_document_content": h.content})
        names = sorted({h.vendor or h.filename for h in hits})
        summary = (f"Searched documents for “{query}”: {len(hits)} passages"
                   + (f" ({', '.join(names[:3])}{'…' if len(names) > 3 else ''})" if names else ""))
        return {"passages": out} if out else {"passages": [], "note": "nothing found"}, summary

    def query_ledger(self, sql: str) -> tuple[dict, str]:
        try:
            r = ledger.run(self.conn, self.user, sql)
        except ledger.QueryRefused as e:
            return {"error": f"refused: {e}"}, "Query refused, rewriting it"
        except psycopg.Error as e:
            msg = (e.diag.message_primary if getattr(e, "diag", None) else None) or str(e)
            return {"error": f"query failed: {msg}"}, "Query failed, fixing it"
        ref = f"q{len(self.queries) + 1}"
        self.queries[ref] = {"sql": r.sql, **r.as_dict()}
        return ({"ref": ref, **r.as_dict()},
                f"Queried the books: {len(r.rows)} row{'s' * (len(r.rows) != 1)}")

    def citations(self, text: str) -> list[dict]:
        out = []
        for ref in dict.fromkeys(_REF.findall(text)):
            if ref in self.docs:
                d = self.docs[ref]
                out.append({"ref": ref, "kind": "document",
                            **{k: d[k] for k in ("document_id", "filename", "doc_type",
                                                 "vendor", "number", "content")}})
            elif ref in self.queries:
                out.append({"ref": ref, "kind": "query", **self.queries[ref]})
        return out


def ask(conn: psycopg.Connection, user_id: str, question: str, *, llm: LLM,
        embedder: Embedder, effort: str = "low") -> Iterator[dict]:
    started = time.monotonic()
    s = Session(conn, user_id, question.strip()[:1000], llm, embedder)
    conversation: list[dict] = [{"role": "user", "content": _context(conn, user_id)},
                                {"role": "user", "content": s.question}]
    try:
        for _ in range(MAX_TURNS):
            r = llm.client.responses.create(
                model=llm.model, instructions=ASK_INSTRUCTIONS, input=conversation,
                tools=TOOLS, reasoning={"effort": effort}, parallel_tool_calls=True,
                store=False, include=["reasoning.encrypted_content"])
            llm.tally.add(r.usage)
            conversation += [i.model_dump(mode="json", exclude_none=True, by_alias=True)
                             for i in r.output]
            calls = [i for i in r.output if i.type == "function_call"]
            if not calls:
                text = (r.output_text or "").strip() or "I couldn't find that in your books."
                yield _answer(s, text, started)
                return
            for call in calls:
                output, summary = _run(s, call)
                yield {"type": "step", "tool": call.name, "summary": summary}
                conversation.append({"type": "function_call_output", "call_id": call.call_id,
                                     "output": json.dumps(output, default=str)})
            cost = llm.tally.cost_usd
            if cost is not None and cost > MAX_COST_USD:
                break
        yield _answer(s, "I couldn't work that out within my limits; try a narrower question.",
                      started)
    except Exception as e:  # the stream must end with something the page can show
        log.exception("ask failed")
        yield {"type": "error", "message": f"Something went wrong ({type(e).__name__})."}


_CONTEXT_TTL = 60.0
_context_cache: dict[str, tuple[float, str]] = {}


def _context(conn: psycopg.Connection, user_id: str) -> str:
    """Today's date and the period the books cover. Without it the model
    assumes its training year ("March" becomes a March with no data).
    Cached per user for a minute: it changes only when a statement arrives."""
    hit = _context_cache.get(user_id)
    if hit and time.monotonic() - hit[0] < _CONTEXT_TTL:
        return hit[1]
    text = _compute_context(conn, user_id)
    _context_cache[user_id] = (time.monotonic(), text)
    return text


def _compute_context(conn: psycopg.Connection, user_id: str) -> str:
    try:
        r = ledger.run(conn, user_id, "select min(date), max(date), count(*) from statement_lines")
        first, last, n = r.rows[0]
    except Exception:  # context is a help, not a requirement
        first = last = None
        n = 0
    covers = (f"The statements cover {first} to {last} ({n} lines). A month or date without "
              "a year means the one within that period." if n else
              "There are no statement lines yet.")
    return f"Context: today is {date.today().isoformat()}. {covers}"


def _run(s: Session, call) -> tuple[dict, str]:
    try:
        args = json.loads(call.arguments)
    except json.JSONDecodeError:
        return {"error": "arguments were not valid JSON"}, "Retrying a malformed call"
    if call.name == "search_documents":
        return s.search_documents(str(args.get("query", "")))
    if call.name == "query_ledger":
        return s.query_ledger(str(args.get("sql", "")))
    return {"error": f"no tool {call.name}"}, call.name


def _answer(s: Session, text: str, started: float) -> dict:
    t = s.llm.tally
    return {"type": "answer", "text": text, "citations": s.citations(text),
            "usage": {"model": t.model, "prompt_version": ASK_PROMPT_VERSION, "calls": t.calls,
                      "input_tokens": t.input_tokens, "output_tokens": t.output_tokens,
                      "cost_usd": str(t.cost_usd) if t.cost_usd is not None else None,
                      "latency_ms": int((time.monotonic() - started) * 1000)}}
