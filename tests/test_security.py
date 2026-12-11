"""Security regression tests for Milvus filter injection, path traversal, auth, and error handling."""

from __future__ import annotations

import io
from unittest.mock import AsyncMock, MagicMock

import pytest
from fastapi import HTTPException
from fastapi.testclient import TestClient

from src.core.config import reload_settings
from src.core.security import sanitize_milvus_value, validate_docx_bytes, validate_ingest_path


def test_sanitize_milvus_value_rejects_injection_payloads():
    assert sanitize_milvus_value("user_001") == "user_001"
    assert sanitize_milvus_value("心理学") == "心理学"
    assert sanitize_milvus_value("domain_v1", for_like=True) == "domain\\_v1"

    for payload in [
        'alice" or user_id != "',
        "alice' OR '1'='1",
        "100%_real",
        "user; drop",
        "bad\x00byte",
        "",
    ]:
        with pytest.raises(ValueError):
            sanitize_milvus_value(payload)


def test_validate_ingest_path_blocks_traversal_and_non_docx(tmp_path):
    allowed = tmp_path / "allowed"
    allowed.mkdir()
    valid_doc = allowed / "notes.docx"
    valid_doc.write_bytes(b"PK\x03\x04dummy")

    outside = tmp_path / "secret.docx"
    outside.write_bytes(b"PK\x03\x04secret")

    assert validate_ingest_path("notes.docx", allowed) == valid_doc.resolve()

    with pytest.raises(HTTPException) as exc_traversal:
        validate_ingest_path("../secret.docx", allowed)
    assert exc_traversal.value.status_code == 403

    txt_inside = allowed / "readme.txt"
    txt_inside.write_text("hello", encoding="utf-8")
    with pytest.raises(HTTPException) as exc_ext:
        validate_ingest_path("readme.txt", allowed)
    assert exc_ext.value.status_code == 400


def test_validate_docx_bytes_checks_size_and_magic():
    validate_docx_bytes(b"PK\x03\x04valid-zip-content", 1024, "doc.docx")

    with pytest.raises(HTTPException) as exc_empty:
        validate_docx_bytes(b"", 1024, "doc.docx")
    assert exc_empty.value.status_code == 400

    with pytest.raises(HTTPException) as exc_big:
        validate_docx_bytes(b"PK\x03\x04" + b"a" * 100, 16, "doc.docx")
    assert exc_big.value.status_code == 413

    with pytest.raises(HTTPException) as exc_sig:
        validate_docx_bytes(b"not-a-zip", 1024, "evil.docx")
    assert exc_sig.value.status_code == 400


def test_admin_endpoints_fail_closed_and_enforce_rbac(monkeypatch):
    monkeypatch.setenv("INTERNAL_GATEWAY_SECRET", "gw-secret-test")
    monkeypatch.setenv("ADMIN_API_TOKEN", "admin-token-test")
    reload_settings()

    from src.api.main import app

    client = TestClient(app, raise_server_exceptions=False)

    # Unauthenticated -> 401
    r1 = client.delete("/milvus/collection")
    assert r1.status_code == 401

    # Regular gateway user -> 403
    r2 = client.delete(
        "/milvus/collection",
        headers={"X-Gateway-Secret": "gw-secret-test", "X-User-Id": "alice", "X-User-Role": "user"},
    )
    assert r2.status_code == 403

    # Fake gateway secret -> 401
    r3 = client.get(
        "/mongo/list",
        headers={"X-Gateway-Secret": "wrong", "X-User-Role": "admin"},
    )
    assert r3.status_code == 401

    # Valid admin token passes auth and hits mocked MongoDB cleanly with escaped regex
    fake_cursor = MagicMock()
    fake_cursor.limit.return_value = fake_cursor
    fake_cursor.to_list = AsyncMock(return_value=[{"_id": "rag_payload:a.b:1"}])
    fake_coll = MagicMock()
    fake_coll.find.return_value = fake_cursor
    fake_client = {"db": {"chunks": fake_coll}}

    monkeypatch.setattr("src.core.db_client.MongoDBClientManager.get_client", lambda sync=False: fake_client)
    r4 = client.get("/mongo/list?user_id=a.b*", headers={"X-Admin-Token": "admin-token-test"})
    assert r4.status_code == 200
    query_filter = fake_coll.find.call_args[0][0]
    assert query_filter["_id"]["$regex"] == r"^rag_payload:a\.b\*:"


def test_chat_rejects_untrusted_caller_when_gateway_secret_set_and_uses_gateway_user(monkeypatch):
    monkeypatch.setenv("INTERNAL_GATEWAY_SECRET", "gw-secret-test")
    reload_settings()

    from src.api.main import app, app_state

    captured = {}

    class FakeAgentApp:
        async def ainvoke(self, inputs, config=None):
            captured["user_id"] = config["configurable"]["user_id"]
            return {"generation": "ok", "retrieval_grade": "yes", "documents": []}

    monkeypatch.setattr(app_state, "agent_app", FakeAgentApp())
    client = TestClient(app, raise_server_exceptions=False)

    r_unauth = client.post("/chat", json={"question": "hi", "user_id": "spoofed"})
    assert r_unauth.status_code == 401

    r_ok = client.post(
        "/chat",
        json={"question": "hi", "user_id": "spoofed"},
        headers={"X-Gateway-Secret": "gw-secret-test", "X-User-Id": "verified_alice", "X-User-Role": "user"},
    )
    assert r_ok.status_code == 200
    assert captured["user_id"] == "verified_alice"


def test_upload_endpoint_validates_docx_signature(monkeypatch):
    from src.api.main import app, app_state

    monkeypatch.setattr(app_state, "pipeline", MagicMock())
    monkeypatch.setattr(app_state, "indexer", MagicMock())
    client = TestClient(app, raise_server_exceptions=False)

    r_bad = client.post(
        "/ingest/upload",
        files={"file": ("evil.docx", io.BytesIO(b"not-a-docx"), "application/vnd.openxmlformats-officedocument.wordprocessingml.document")},
    )
    assert r_bad.status_code == 400
