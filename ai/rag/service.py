"""The Ask service: the Go API forwards questions here and streams the answer
back to the browser.

    POST /ask   {"question": "..."}   headers X-Internal-Token, X-User-Id
                -> application/x-ndjson, one event per line (see rag/ask.py)

Only the Go API calls it: it listens on localhost and refuses requests without
the shared INTERNAL_TOKEN. The Go API has already authenticated the user and
passes their id; this service trusts that id only alongside the token.

    uv run uvicorn rag.service:app --host 127.0.0.1 --port 8001     (make ask)
"""

from __future__ import annotations

import hmac
import json
import logging
import os
import uuid
from collections.abc import Iterator

import psycopg
from fastapi import FastAPI, Header, HTTPException
from fastapi.responses import StreamingResponse
from openai import OpenAI
from pydantic import BaseModel, Field

from rag.ask import ask
from rag.embed import OpenAIEmbedder
from rag.llm import LLM

log = logging.getLogger(__name__)
app = FastAPI(title="Recon ask")
_client: OpenAI | None = None


class Question(BaseModel):
    question: str = Field(min_length=1, max_length=1000)


@app.get("/healthz")
def healthz() -> dict[str, str]:
    return {"status": "ok"}


@app.post("/ask")
def post_ask(q: Question, x_internal_token: str = Header(default=""),
             x_user_id: str = Header(default="")) -> StreamingResponse:
    expected = os.environ.get("INTERNAL_TOKEN", "")
    if not expected or not hmac.compare_digest(x_internal_token, expected):
        raise HTTPException(status_code=401, detail="unauthorized")
    try:
        user_id = str(uuid.UUID(x_user_id))
    except ValueError:
        raise HTTPException(status_code=400, detail="bad user id") from None
    return StreamingResponse(_stream(user_id, q.question), media_type="application/x-ndjson")


def _stream(user_id: str, question: str) -> Iterator[str]:
    global _client
    _client = _client or OpenAI()
    llm = LLM(client=_client)
    with psycopg.connect(os.environ["DATABASE_URL"], autocommit=True) as conn:
        for event in ask(conn, user_id, question, llm=llm,
                         embedder=OpenAIEmbedder(client=_client)):
            if event["type"] == "answer":
                u = event["usage"]
                log.info("ask user=%s calls=%s cost=$%s %sms cites=%d", user_id, u["calls"],
                         u["cost_usd"], u["latency_ms"], len(event["citations"]))
            yield json.dumps(event, default=str) + "\n"
