"""Security helpers for input validation, tenant isolation, and gateway auth."""

from __future__ import annotations

import hmac
import re
from pathlib import Path

from fastapi import HTTPException, Request

from src.core.config import get_settings

# Allow alphanumerics, CJK characters, and safe identifier punctuation only.
_MILVUS_SAFE_ID_RE = re.compile(r"^[A-Za-z0-9_.\-:@\u4e00-\u9fff ]{1,128}$")
_ZIP_MAGIC = b"PK\x03\x04"
_DOC_OLE_MAGIC = b"\xd0\xcf\x11\xe0\xa1\xb1\x1a\xe1"


def sanitize_milvus_value(value: str, *, for_like: bool = False) -> str:
    """Validate and escape a filter literal before interpolating into a Milvus expr."""
    if not isinstance(value, str) or not _MILVUS_SAFE_ID_RE.fullmatch(value):
        raise ValueError("Invalid filter identifier")
    escaped = value.replace("\\", "\\\\").replace('"', '\\"')
    if for_like:
        escaped = escaped.replace("%", "\\%").replace("_", "\\_")
    return escaped


def validate_ingest_path(file_path: str, allowed_dir: Path) -> Path:
    """Resolve an ingest file path and ensure it stays inside ``allowed_dir``."""
    if not file_path or "\x00" in file_path:
        raise HTTPException(status_code=400, detail="Invalid file path")

    base_dir = allowed_dir.resolve()
    raw = Path(file_path)
    candidate = raw.resolve() if raw.is_absolute() else (base_dir / raw).resolve()

    if not candidate.is_relative_to(base_dir):
        raise HTTPException(status_code=403, detail="Access denied: path outside allowed ingest directory")
    if candidate.suffix.lower() not in {".docx", ".doc"}:
        raise HTTPException(status_code=400, detail="Only .docx/.doc files are supported")
    if not candidate.is_file():
        raise HTTPException(status_code=404, detail="File not found")
    return candidate


def validate_docx_bytes(content: bytes, max_bytes: int, filename: str = "") -> None:
    """Validate uploaded DOCX/DOC payload size, extension, and magic header."""
    if not content:
        raise HTTPException(status_code=400, detail="Uploaded file is empty")
    if len(content) > max_bytes:
        raise HTTPException(status_code=413, detail=f"Uploaded file exceeds {max_bytes} byte limit")
    suffix = Path(filename).suffix.lower() if filename else ".docx"
    if suffix not in {".docx", ".doc"}:
        raise HTTPException(status_code=400, detail="Only .docx/.doc files are supported")
    if suffix == ".docx" and not content.startswith(_ZIP_MAGIC):
        raise HTTPException(status_code=400, detail="Invalid DOCX file signature")
    if suffix == ".doc" and not (content.startswith(_DOC_OLE_MAGIC) or content.startswith(_ZIP_MAGIC)):
        raise HTTPException(status_code=400, detail="Invalid DOC file signature")


def _verify_gateway_secret(request: Request, expected_secret: str) -> bool:
    provided = request.headers.get("X-Gateway-Secret", "")
    return bool(provided) and hmac.compare_digest(provided, expected_secret)


def resolve_request_user(request: Request, fallback_user_id: str) -> str:
    """Return trusted gateway ``X-User-Id`` when gateway auth is active."""
    settings = get_settings()
    if settings.internal_gateway_secret:
        if not _verify_gateway_secret(request, settings.internal_gateway_secret):
            raise HTTPException(status_code=401, detail="Unauthorized: invalid gateway credentials")
        gw_user = request.headers.get("X-User-Id", "").strip()
        return gw_user or fallback_user_id
    return fallback_user_id


def require_admin(request: Request) -> None:
    """Enforce admin authorization via trusted gateway role or ``X-Admin-Token``."""
    settings = get_settings()

    if settings.internal_gateway_secret and _verify_gateway_secret(request, settings.internal_gateway_secret):
        role = request.headers.get("X-User-Role", "").strip().lower()
        if role == "admin":
            return
        raise HTTPException(status_code=403, detail="Forbidden: admin role required")

    if settings.admin_api_token:
        provided = request.headers.get("X-Admin-Token", "")
        if provided and hmac.compare_digest(provided, settings.admin_api_token):
            return
        raise HTTPException(status_code=401, detail="Unauthorized: invalid admin token")

    raise HTTPException(status_code=401, detail="Unauthorized: admin authentication is not configured")
