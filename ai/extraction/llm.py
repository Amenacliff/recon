"""The one place that calls the model. Swapping models or providers, or routing
through the Go gateway later, only touches this file."""

from __future__ import annotations

import time
from dataclasses import dataclass
from decimal import Decimal
from typing import Protocol

from openai import OpenAI

from extraction.prompts import INSTRUCTIONS
from extraction.schemas import ExtractionResult

# USD per 1M tokens (input, output), from OpenAI's model page. Used for cost
# estimates only; unknown models are recorded with cost None.
PRICES: dict[str, tuple[Decimal, Decimal]] = {
    "gpt-6-luna": (Decimal("0.10"), Decimal("0.50")),
    "gpt-6.1-terra": (Decimal("1"), Decimal("5")),
    "gpt-6.2-sol": (Decimal("2"), Decimal("10")),
    "gpt-6.2-astra": (Decimal("8"), Decimal("40")),
}


class ModelRefused(RuntimeError):
    """The model declined to answer. Retrying the same input won't help."""


@dataclass(frozen=True)
class Usage:
    input_tokens: int
    output_tokens: int
    latency_ms: int
    cost_usd: Decimal | None


@dataclass(frozen=True)
class LLMResult:
    result: ExtractionResult
    model: str
    usage: Usage


class Extractor(Protocol):
    def extract(self, parts: list[dict]) -> LLMResult: ...


class OpenAIExtractor:
    def __init__(self, model: str, reasoning_effort: str = "low", client: OpenAI | None = None):
        self.model = model
        self.reasoning_effort = reasoning_effort
        self.client = client or OpenAI()  # reads OPENAI_API_KEY

    def extract(self, parts: list[dict]) -> LLMResult:
        started = time.monotonic()
        response = self.client.responses.parse(
            model=self.model,
            instructions=INSTRUCTIONS,
            input=[{
                "role": "user",
                "content": [*parts, {"type": "input_text", "text": "Extract this document."}],
            }],
            text_format=ExtractionResult,
            reasoning={"effort": self.reasoning_effort},
            store=False,  # don't keep client documents on OpenAI's side
        )
        latency_ms = int((time.monotonic() - started) * 1000)

        for item in response.output:
            for part in getattr(item, "content", None) or []:
                if getattr(part, "type", None) == "refusal":
                    raise ModelRefused(part.refusal)
        if response.status != "completed" or response.output_parsed is None:
            reason = getattr(response.incomplete_details, "reason", None)
            raise RuntimeError(f"model response {response.status} ({reason})")

        u = response.usage
        return LLMResult(
            result=response.output_parsed,
            model=self.model,
            usage=Usage(
                input_tokens=u.input_tokens,
                output_tokens=u.output_tokens,
                latency_ms=latency_ms,
                cost_usd=estimate_cost(self.model, u.input_tokens, u.output_tokens),
            ),
        )


def estimate_cost(model: str, input_tokens: int, output_tokens: int) -> Decimal | None:
    prices = PRICES.get(model)
    if prices is None:
        return None
    per_in, per_out = prices
    return (per_in * input_tokens + per_out * output_tokens) / Decimal(1_000_000)
