"""Queue a fresh extract job for documents that are already uploaded, e.g.
after a prompt or model change:

    uv run python -m worker.requeue <folder>

Documents are matched by the SHA-256 of each file in the folder, so this
works whichever account uploaded them. Documents with a job still queued or
running are skipped.
"""

from __future__ import annotations

import hashlib
import os
import sys
from pathlib import Path

import psycopg


def main() -> None:
    if len(sys.argv) != 2:
        sys.exit("usage: python -m worker.requeue <folder>")
    folder = Path(sys.argv[1])
    hashes = [hashlib.sha256(p.read_bytes()).hexdigest()
              for p in sorted(folder.iterdir()) if p.is_file() and not p.name.startswith(".")]

    with psycopg.connect(os.environ["DATABASE_URL"]) as conn, conn.transaction():
        rows = conn.execute(
            """INSERT INTO jobs (document_id, kind)
               SELECT d.id, 'extract' FROM documents d
               WHERE d.content_hash = ANY(%s)
                 AND NOT EXISTS (SELECT 1 FROM jobs j WHERE j.document_id = d.id
                                 AND j.status IN ('queued', 'running'))
               RETURNING document_id""",
            (hashes,),
        ).fetchall()
        conn.execute(
            "UPDATE documents SET status = 'uploaded', updated_at = now() WHERE id = ANY(%s)",
            ([r[0] for r in rows],),
        )
    print(f"{len(hashes)} files, {len(rows)} documents queued for extraction")


if __name__ == "__main__":
    main()
