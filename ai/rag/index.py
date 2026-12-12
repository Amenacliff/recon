"""Write a document's search chunks (with embeddings) to document_chunks.

    index_document(conn, document_id, embedder)   one document, replacing its chunks

The worker runs this as an 'index' job after each extraction. To backfill:

    uv run python -m rag.index --user <id>     every document of one user
    uv run python -m rag.index --all           every user (skips up-to-date ones)
"""

from __future__ import annotations

import argparse
import logging
import os

import psycopg

from rag.chunks import build_chunks
from rag.embed import Embedder, OpenAIEmbedder, as_vector

log = logging.getLogger(__name__)


def index_document(conn: psycopg.Connection, document_id: str, embedder: Embedder) -> int:
    """Chunk and embed the document's latest extraction. Returns the number of
    chunks written (0 if it has no extraction yet)."""
    row = conn.execute(
        """SELECT d.user_id::text, d.original_filename, e.id::text, e.data
           FROM documents d
           JOIN LATERAL (SELECT id, data FROM extractions WHERE document_id = d.id
                         ORDER BY created_at DESC LIMIT 1) e ON true
           WHERE d.id = %s""", (document_id,)).fetchone()
    if row is None:
        return 0
    user_id, filename, extraction_id, data = row
    chunks = build_chunks(data, filename)
    vectors = embedder.embed([c.content for c in chunks])  # before the transaction: slow
    with conn.transaction():
        conn.execute("DELETE FROM document_chunks WHERE document_id = %s", (document_id,))
        for c, v in zip(chunks, vectors, strict=True):
            conn.execute(
                """INSERT INTO document_chunks (user_id, document_id, extraction_id, kind,
                       position, content, embedding, model)
                   VALUES (%s, %s, %s, %s, %s, %s, %s::vector, %s)""",
                (user_id, document_id, extraction_id, c.kind, c.position, c.content,
                 as_vector(v), embedder.model))
    return len(chunks)


def documents_to_index(conn: psycopg.Connection, user_id: str | None) -> list[str]:
    """Extracted documents whose chunks are missing or older than their
    latest extraction."""
    return [r[0] for r in conn.execute(
        """SELECT d.id::text FROM documents d
           JOIN LATERAL (SELECT id FROM extractions WHERE document_id = d.id
                         ORDER BY created_at DESC LIMIT 1) e ON true
           WHERE (%(user)s::uuid IS NULL OR d.user_id = %(user)s::uuid)
             AND NOT EXISTS (SELECT 1 FROM document_chunks c
                             WHERE c.document_id = d.id AND c.extraction_id = e.id)
           ORDER BY d.created_at""", {"user": user_id})]


def main() -> None:
    ap = argparse.ArgumentParser(description=__doc__.split("\n")[0])
    who = ap.add_mutually_exclusive_group(required=True)
    who.add_argument("--user")
    who.add_argument("--all", action="store_true")
    args = ap.parse_args()
    logging.basicConfig(level=logging.INFO, format="%(message)s")
    logging.getLogger("httpx").setLevel(logging.WARNING)

    embedder = OpenAIEmbedder()
    with psycopg.connect(os.environ["DATABASE_URL"], autocommit=True) as conn:
        docs = documents_to_index(conn, args.user)
        total = 0
        for doc in docs:
            total += index_document(conn, doc, embedder)
        log.info("indexed %d documents, %d chunks, %d tokens, $%s", len(docs), total,
                 embedder.tokens, embedder.cost_usd)


if __name__ == "__main__":
    main()
