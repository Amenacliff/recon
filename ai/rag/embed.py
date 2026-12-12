"""Text embeddings for search. One small interface, so tests can use a fake."""

from __future__ import annotations

import os
from dataclasses import dataclass, field
from decimal import Decimal
from typing import Protocol

from openai import OpenAI

DEFAULT_MODEL = "text-embedding-3-small"
DIMENSIONS = 1536  # must match document_chunks.embedding
# USD per million input tokens.
PRICES = {"text-embedding-3-small": Decimal("0.02"), "text-embedding-3-large": Decimal("0.13")}


class Embedder(Protocol):
    model: str

    def embed(self, texts: list[str]) -> list[list[float]]: ...


@dataclass
class OpenAIEmbedder:
    client: OpenAI | None = None
    model: str = field(default_factory=lambda: os.environ.get("EMBEDDING_MODEL", DEFAULT_MODEL))
    tokens: int = 0  # used so far, for cost reporting

    def embed(self, texts: list[str]) -> list[list[float]]:
        if not texts:
            return []
        self.client = self.client or OpenAI()
        out: list[list[float]] = []
        for start in range(0, len(texts), 256):  # well under the API's per-request cap
            r = self.client.embeddings.create(model=self.model, input=texts[start:start + 256],
                                              dimensions=DIMENSIONS)
            self.tokens += r.usage.total_tokens
            out += [d.embedding for d in sorted(r.data, key=lambda d: d.index)]
        return out

    @property
    def cost_usd(self) -> Decimal | None:
        price = PRICES.get(self.model)
        return None if price is None else price * self.tokens / 1_000_000


def as_vector(v: list[float]) -> str:
    """pgvector's text form, so no extra driver is needed: '[0.1,0.2,...]'."""
    return "[" + ",".join(f"{x:.7g}" for x in v) + "]"
