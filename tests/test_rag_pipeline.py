"""Unit tests for core RAG fixes: DataIndexer, RerankClient, retrieve_node, grader_node, generate_node, SSE."""

from __future__ import annotations

import asyncio
from unittest.mock import AsyncMock, MagicMock

import httpx
from fastapi.testclient import TestClient
from langchain_core.documents import Document
from langchain_core.runnables import RunnableLambda

from src.agent.node import generate_node as generate_mod
from src.agent.node import grader_node as grader_mod
from src.agent.node import retrieve as retrieve_mod
from src.core.reranker_client import RerankClient
from src.data.indexer import DataIndexer


def test_data_indexer_from_settings_initializes_without_signature_error(monkeypatch):
    fake_milvus = MagicMock()
    fake_milvus.has_collection.return_value = True
    monkeypatch.setattr("src.data.indexer.MilvusClientManager.get_client", lambda uri: fake_milvus)
    monkeypatch.setattr("src.data.indexer.MongoDBClientManager.get_client", lambda sync=False: {"db": {"chunks": MagicMock()}})

    indexer = DataIndexer.from_settings(vector_dim=1024)
    try:
        assert indexer.embedding_client.model_name == "test-embed"
        assert indexer.embedding_client.api_key == "test-embed-key"
    finally:
        indexer.close()


def test_reranker_client_parses_dashscope_and_returns_none_on_error(monkeypatch):
    client = RerankClient(api_base="http://127.0.0.1:9999/rerank", model_name="gte-rerank-v2", api_key="k")

    ok_resp = MagicMock()
    ok_resp.raise_for_status.return_value = None
    ok_resp.json.return_value = {
        "output": {
            "results": [
                {"index": 1, "relevance_score": 0.92},
                {"index": 0, "relevance_score": 0.15},
            ]
        }
    }
    fake_http = MagicMock()
    fake_http.post = AsyncMock(return_value=ok_resp)
    monkeypatch.setattr(RerankClient, "_get_http_client", classmethod(lambda cls: fake_http))

    scores = asyncio.run(client.arerank("q", ["a", "b"]))
    assert scores == [0.15, 0.92]

    fake_http.post = AsyncMock(side_effect=httpx.ConnectError("down"))
    scores_err = asyncio.run(client.arerank("q", ["a", "b"]))
    assert scores_err is None


def test_grader_node_degrades_gracefully_when_reranker_unavailable(monkeypatch):
    monkeypatch.setattr(RerankClient, "arerank", AsyncMock(return_value=None))

    fake_llm = MagicMock()
    fake_llm.with_structured_output.return_value = RunnableLambda(
        lambda _input: grader_mod.GradeDocuments(binary_score="yes")
    )
    monkeypatch.setattr(grader_mod.LLMManager, "get_llm", classmethod(lambda cls: fake_llm))

    docs = [Document(page_content=f"chunk {i}") for i in range(4)]
    result = asyncio.run(
        grader_mod.grader_node(
            {"documents": docs, "question": "test?", "search_queries": ["test?"]},
            {"configurable": {"rerank_top_k": 2}},
        )
    )
    assert result["retrieval_grade"] == "yes"
    assert len(result["documents"]) == 2


def test_retrieve_node_runs_concurrently_and_deduplicates_parent_chunks(monkeypatch):
    calls = []

    class FakeSearcher:
        def __init__(self, **_kwargs):
            pass

        async def asearch(self, query, **_kwargs):
            calls.append(query)
            return [
                Document(page_content=f"small-{query}", metadata={"node_id": f"n-{query}", "parent_id": "parent-1"}),
            ]

    monkeypatch.setattr(retrieve_mod, "NativeMilvusSearcher", FakeSearcher)

    fake_cursor = MagicMock()
    fake_cursor.to_list = AsyncMock(
        return_value=[{"_id": "rag_payload:u1:parent-1", "page_content": "full parent chunk"}]
    )
    fake_coll = MagicMock()
    fake_coll.find.return_value = fake_cursor
    monkeypatch.setattr(retrieve_mod.MongoDBClientManager, "get_client", lambda sync=False: {"db": {"chunks": fake_coll}})

    res = asyncio.run(
        retrieve_mod.retrieve_node(
            {
                "search_queries": ["q1", "q2"],
                "requires_extended_context": True,
                "matched_domain": "",
            },
            {"configurable": {"user_id": "u1", "session_id": "s1"}},
        )
    )
    assert set(calls) == {"q1", "q2"}
    assert len(res["documents"]) == 1
    assert res["documents"][0].page_content == "full parent chunk"
    assert res["documents"][0].metadata["is_extended_chunk"] is True


def test_generate_node_enforces_strict_grounding_prompt(monkeypatch):
    assert "严禁引入文档未提及的外部先验知识" in generate_mod.RETRIEVE_GENERATE_SYSTEM_PROMPT

    fake_llm = RunnableLambda(lambda _input: MagicMock(content="grounded answer [1]"))
    monkeypatch.setattr(generate_mod.LLMManager, "get_llm", classmethod(lambda cls: fake_llm))

    res = asyncio.run(
        generate_mod.generate_node(
            {
                "question": "What is it?",
                "messages": [],
                "documents": [Document(page_content="fact", metadata={"title": "Doc1"})],
                "need_retrieval": True,
                "retrieval_grade": "yes",
            },
            {"configurable": {}},
        )
    )
    assert res["generation"] == "grounded answer [1]"
    assert res["potential_hallucination"] is False


def test_chat_stream_emits_sse_events(monkeypatch):
    from src.api.main import app, app_state

    class FakeStreamApp:
        async def astream(self, inputs, config=None, stream_mode="updates"):
            yield {"router": {"need_retrieval": True}}
            yield {
                "generator": {
                    "generation": "streamed answer",
                    "retrieval_grade": "yes",
                    "documents": [Document(page_content="doc body", metadata={"source": "a.docx"})],
                }
            }

    monkeypatch.setattr(app_state, "agent_app", FakeStreamApp())
    client = TestClient(app)

    resp = client.post("/chat/stream", json={"question": "hello?"})
    assert resp.status_code == 200
    assert resp.headers["content-type"].startswith("text/event-stream")
    text = resp.text
    assert "event: status" in text
    assert "event: delta" in text
    assert "streamed answer" in text
    assert "event: done" in text
