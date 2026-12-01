"""Turn a stored file into input parts the model accepts.

PDFs go in as-is. JPEG and PNG go in as images, shrunk if huge. HEIC (iPhone
photos) isn't accepted by the API, so it's converted to JPEG first.
"""

from __future__ import annotations

import base64
import io

from PIL import Image, ImageOps
from pillow_heif import register_heif_opener

register_heif_opener()  # lets Pillow open .heic files

MAX_IMAGE_SIDE = 2048  # plenty for receipts; keeps cost and size down


class UnsupportedFile(ValueError):
    """The file can't be sent to the model. Retrying won't help."""


def to_input_parts(data: bytes, content_type: str, filename: str) -> list[dict]:
    if content_type == "application/pdf":
        b64 = base64.b64encode(data).decode()
        return [{
            "type": "input_file",
            "filename": filename,
            "file_data": f"data:application/pdf;base64,{b64}",
        }]

    if content_type in ("image/jpeg", "image/png", "image/heic"):
        jpeg = _normalise_image(data)
        b64 = base64.b64encode(jpeg).decode()
        return [{"type": "input_image", "image_url": f"data:image/jpeg;base64,{b64}"}]

    raise UnsupportedFile(f"cannot send {content_type} to the model")


def _normalise_image(data: bytes) -> bytes:
    """Decode any supported image, apply its EXIF rotation (phone photos are
    often stored sideways), shrink it to MAX_IMAGE_SIDE, and re-encode as JPEG."""
    try:
        img = Image.open(io.BytesIO(data))
        img = ImageOps.exif_transpose(img)
    except Exception as exc:
        raise UnsupportedFile(f"unreadable image: {exc}") from exc

    img.thumbnail((MAX_IMAGE_SIDE, MAX_IMAGE_SIDE))
    if img.mode not in ("RGB", "L"):
        img = img.convert("RGB")
    out = io.BytesIO()
    img.save(out, format="JPEG", quality=90)
    return out.getvalue()
