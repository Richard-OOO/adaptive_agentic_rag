"""Hermetic test environment defaults for adaptive_agentic_rag."""

from __future__ import annotations

import os
import sys
from pathlib import Path

import pytest

ROOT = Path(__file__).resolve().parents[1]
if str(ROOT) not in sys.path:
    sys.path.insert(0, str(ROOT))

_DEFAULT_ENV = {
    "OPENAI_API_BASE": "http://127.0.0.1:9999/v1",
    "OPENAI_API_KEY": "test-openai-key",
    "OPENAI_MODEL": "test-model",
    "MILVUS_URI": "http://127.0.0.1:19530",
    "EMBEDDING_API_URL": "http://127.0.0.1:9999/embed",
    "EMBEDDING_MODEL_NAME": "test-embed",
    "EMBEDDING_API_KEY": "test-embed-key",
    "RERANKER_API_BASE": "http://127.0.0.1:9999/rerank",
}
for k, v in _DEFAULT_ENV.items():
    os.environ.setdefault(k, v)


@pytest.fixture(autouse=True)
def _reset_settings_cache(monkeypatch):
    """Ensure every test starts with a fresh Settings cache."""
    for k, v in _DEFAULT_ENV.items():
        monkeypatch.setenv(k, v)
    from src.core.config import reload_settings

    reload_settings()
    yield
    reload_settings()
