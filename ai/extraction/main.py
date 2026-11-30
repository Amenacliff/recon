"""HTTP entrypoint for the extraction service. The Go worker calls this."""

from fastapi import FastAPI

app = FastAPI(title="Recon extraction")


@app.get("/healthz")
def healthz() -> dict[str, str]:
    return {"status": "ok"}
