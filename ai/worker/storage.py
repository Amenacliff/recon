"""Download uploaded files from Supabase Storage."""

from __future__ import annotations

from urllib.parse import quote

import httpx


class SupabaseStorage:
    def __init__(self, base_url: str, secret_key: str, bucket: str) -> None:
        self._base = base_url.rstrip("/")
        self._bucket = bucket
        # New-style keys (sb_secret_...) go in the apikey header only; legacy
        # service_role keys are JWTs and also go in Authorization.
        headers = {"apikey": secret_key}
        if not secret_key.startswith("sb_"):
            headers["Authorization"] = f"Bearer {secret_key}"
        self._client = httpx.Client(timeout=120, headers=headers)

    def download(self, key: str) -> bytes:
        url = f"{self._base}/storage/v1/object/{quote(self._bucket)}/{quote(key)}"
        resp = self._client.get(url)
        resp.raise_for_status()
        return resp.content
