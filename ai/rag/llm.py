"""Model calls for Ask: structured-output helper plus a running tally of what
one question cost (rewriting, reranking, answering, judging all add to it)."""

from __future__ import annotations

import os
from dataclasses import dataclass, field
from decimal import Decimal
from typing import TypeVar

from openai import OpenAI
from pydantic import BaseModel

from extraction.llm import estimate_cost

T = TypeVar("T", bound=BaseModel)


@dataclass
class Tally:
    model: str
    calls: int = 0
    input_tokens: int = 0
    output_tokens: int = 0

    def add(self, usage) -> None:
        self.calls += 1
        self.input_tokens += usage.input_tokens
        self.output_tokens += usage.output_tokens

    @property
    def cost_usd(self) -> Decimal | None:
        return estimate_cost(self.model, self.input_tokens, self.output_tokens)


@dataclass
class LLM:
    client: OpenAI | None = None
    model: str = field(default_factory=lambda: os.environ.get("ASK_MODEL")
                       or os.environ.get("OPENAI_MODEL", "gpt-6-luna"))
    tally: Tally | None = None

    def __post_init__(self) -> None:
        self.client = self.client or OpenAI()
        self.tally = self.tally or Tally(self.model)

    def parse(self, instructions: str, text: str, schema: type[T], effort: str = "low") -> T:
        """One call whose answer must fit schema."""
        r = self.client.responses.parse(
            model=self.model, instructions=instructions,
            input=[{"role": "user", "content": text}], text_format=schema,
            reasoning={"effort": effort}, store=False)
        self.tally.add(r.usage)
        if r.output_parsed is None:
            raise RuntimeError(f"model response {r.status}")
        return r.output_parsed
