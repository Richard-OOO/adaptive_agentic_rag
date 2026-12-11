<div align="right">
  <a href="README.md">中文</a> / English
</div>

# Adaptive Agentic RAG

---

<div align="center">

  <div style="margin: 20px 0;">
    <img src="src/sources/9qc6xt9qc6xt9qc6.png" width="150" height="150" alt="Adaptive RAG Logo" style="border-radius: 20px; box-shadow: 0 8px 32px rgba(0, 120, 255, 0.3);">
  </div>

**Enterprise-Ready Adaptive Agentic RAG with a Go API Gateway, LangGraph, and Hybrid Retrieval**

  <div style="width: 100%; height: 2px; margin: 20px 0; background: linear-gradient(90deg, transparent, #007DFF, transparent);"></div>

  <div style="display: flex; justify-content: center; align-items: center;">
    <div style="margin: 0 10px;">
    <p align="center">
    <a href="https://go.dev/" target="_blank">
        <img src="https://img.shields.io/badge/Go-1.25_Gateway-00ADD8?logo=go&logoColor=white" alt="Go 1.25 Gateway">
    </a>
    <a href="https://www.python.org/" target="_blank">
        <img src="https://img.shields.io/badge/Python-3.12-3776AB?logo=python&logoColor=white" alt="Python 3.12">
    </a>
    <a href="https://fastapi.tiangolo.com/" target="_blank">
        <img src="https://img.shields.io/badge/FastAPI-009688?logo=fastapi&logoColor=white" alt="FastAPI">
    </a>
    <a href="https://python.langchain.com/" target="_blank">
        <img src="https://img.shields.io/badge/LangChain-1.2-1C3C3C?logo=langchain&logoColor=white" alt="LangChain">
    </a>
    <a href="https://python.langchain.com/docs/langgraph/" target="_blank">
        <img src="https://img.shields.io/badge/LangGraph-1.1-1C3C3C?logo=langchain&logoColor=white" alt="LangGraph">
    </a>
    <a href="https://milvus.io/" target="_blank">
        <img src="https://img.shields.io/badge/Milvus-Vector_DB-0C82E8?logo=milvus&logoColor=white" alt="Milvus">
    </a>
    <a href="https://www.mongodb.com/" target="_blank">
        <img src="https://img.shields.io/badge/MongoDB-Database-47A248?logo=mongodb&logoColor=white" alt="MongoDB">
    </a>
    <a href="https://redis.io/" target="_blank">
        <img src="https://img.shields.io/badge/Redis-Cache-DC382D?logo=redis&logoColor=white" alt="Redis">
    </a>
    <a href="https://docs.ragas.io/en/latest/" target="_blank">
        <img src="https://img.shields.io/badge/Ragas-Evaluation-FF9900?logo=testcafe&logoColor=white" alt="Ragas">
    </a>
</p>
  </div>
</div>
</div>

> This project implements precise knowledge retrieval and hallucination-resistant answers for vertical domains (e.g., Psychology) through dynamic intent routing, pronoun resolution, and multi-hop question decomposition.

## 🏗️ Core Architecture

```mermaid
graph TD
    Client([Client / OpenAI SDK]) --> Gateway

    subgraph GatewayLayer["Go API Gateway (:8080)"]
        Gateway[Auth / RBAC / Anti-Spoofing] --> RateLimit[Redis + Memory Token Bucket]
        RateLimit --> Breaker[Circuit Breaker + SSE Proxy + /v1/chat/completions]
        Gateway -.-> Metrics["Prometheus /metrics & /ready"]
    end

    Breaker -->|"X-Gateway-Secret + X-User-Id"| Router{Router: Intent Routing}

    Router -- Chat / No Retrieval Needed --> Generator[Generator: Generate Answer]
    Router -- Retrieval Needed --> Rewriter[Rewriter: Query Rewrite / Multi-hop Split]

    Rewriter -- In-Domain Question --> LocalRetrieve[(Local Retrieve: Concurrent Hybrid Retrieval)]
    Rewriter -- Out-of-Domain Question --> WebSearch[Web Search: Web Fallback]

    LocalRetrieve --> Detection{Detection: Rerank + LLM Grader}
    WebSearch --> Detection

    Detection -- Failed, Rewrites Again --> Rewriter
    Detection -- Passed --> Generator

    Generator --> Output([Output: Final Answer / SSE Stream])

    classDef highlight fill:#e1f5fe,stroke:#01579b,stroke-width:2px;
    class Router,Detection,Gateway highlight;
```

## ✨ Key Features

- **🛡️ Production Go API Gateway (`:8080`)**:
  - **Zero-Trust Auth & RBAC**: Constant-time API key authentication, strips spoofable client `X-User-Id`/`X-User-Role` headers and injects trusted `X-Gateway-Secret`; enforces `admin` role on `/milvus/collection` and `/mongo/*`.
  - **Distributed Rate Limiting & Circuit Breaking**: Redis Lua token-bucket limiter with automatic in-memory fallback + Closed/Open/Half-Open circuit breaker protecting the Python RAG backend.
  - **OpenAI Compatibility & SSE Streaming**: Built-in `POST /v1/chat/completions` (unary + streaming) and zero-buffer `POST /chat/stream` SSE forwarding.
  - **Observability**: `X-Request-Id` propagation, structured JSON `slog` logs, Prometheus `/metrics`, and `/ready` upstream probe.
- **🔒 Defense-in-Depth Hardening**: Milvus filter expression validation/escaping, MongoDB `$regex` escaping, DOCX ingestion path-traversal defense and upload signature/size checks, explicit CORS allowlists, and sanitized 500 error responses.
- **📥 Upload & Go**: Supports directory-scoped ingestion (`POST /ingest/docx`) and multipart uploads (`POST /ingest/upload`) with smart chunking and dual-writes to Milvus + MongoDB.
- **🔀 Concurrent Multi-Hop Retrieval & Quality Loop**: `asyncio.gather` concurrent hybrid search, parent-chunk deduplicated expansion, resilient Rerank + LLM Grader loop, and strict context grounding with `[1]`/`[2]` citations.

## 🚀 One-Click Startup

### Docker Compose (Recommended: Go Gateway + RAG API Full Stack)

```bash
# 1. Copy env template and fill in your secrets
cp .env.docker.example .env.docker

# 2. Start Milvus + MongoDB + Redis + RAG API + Go Gateway
docker compose up -d --build

# 3. Verify readiness and query via the OpenAI-compatible gateway endpoint
curl http://localhost:8080/ready
curl http://localhost:8080/v1/chat/completions \
  -H "Authorization: Bearer sk-user-demo" \
  -H "Content-Type: application/json" \
  -d '{"model":"adaptive-agentic-rag","messages":[{"role":"user","content":"What is social loafing?"}]}'
```

> Databases and `rag_api` stay on the internal Docker network; only the Go Gateway (`:8080`) is exposed publicly. Prometheus metrics are served at `GET http://localhost:8080/metrics`.

### Local Development & Tests

```bash
# Start Python RAG API
pip install -r requirements.txt
uvicorn src.api.main:app --host 0.0.0.0 --port 8000 --reload

# Start Go Gateway (in another terminal)
cd gateway && go run ./cmd/gateway

# Run test suites
pytest tests/ -v
cd gateway && go test -race -v ./...
```

---

## 🛠️ Core Technical Details

### 1. Hybrid Retrieval & Large Document Persistence

Adopts a **"small chunk for retrieval, large chunk for generation"** separation architecture:

- **Milvus (Vector Retrieval Zone)**: Stores Dense + Sparse bi-vectors (BGE-M3 encoding, 1024-dim) for 250-token sub-chunks, fused via WeightedRanker (0.7/0.3) for precision.
- **MongoDB (Document Storage Zone)**: Stores 1000-token parent chunk full context. When Milvus hits, `parent_id` pulls the large chunk to avoid context truncation. When Router determines macro summarization is needed, large chunk replacement is automatically triggered.

### 2. LangGraph State Machine Self-Correction

Built on LangGraph StateGraph — not a fixed pipeline, but a conditional edge-driven state machine:

- **Reranker + Grader Closed-Loop Retry**: Retrieval results are first re-ranked by `gte-rerank-v2` and low-scored documents (< 0.05) are filtered, then LLM Grader evaluates whether facts needed for the answer are present. Failures carry feedback back to Rewriter for reflection and rewrite, up to 3 retries max.
- **Multi-hop Split**: Rewriter decomposes complex questions into independent sub-queries, parallel retrieval then merge-deduplication, improving recall for complex logic.
- **Three-Level Checkpoint Fallback**: Session persistence tries MongoDB → Redis → MemorySaver in order, balancing production reliability and local debugging convenience.

### 3. Hallucination Resistance & Fallback

- **Dynamic Boundary Detection**: Router pre-judges whether the query exceeds the preset knowledge domain — in-domain uses local retrieval, out-of-domain goes directly to web search, chitchat skips retrieval entirely.
- **Web Fallback**: When local knowledge base can't cover, MCP protocol connects to locally deployed `bing-cn-mcp` (`npx -y bing-cn-mcp`, must run on host first), `asyncio.gather` concurrently searches all sub-queries, auto-adds domain prefix to boost relevance.
- **Precise Refusal**: When multiple retrievals + web search all fail, marks `potential_hallucination` and tells the user it cannot answer rather than fabricating.

### 4. Domain Modality Push-Down

At ingestion, `inject_knowledge_domains_batch()` injects domain tags into documents. At retrieval, Router's `matched_domain` is converted into a Milvus filter expression, precisely scoping the search within the same Collection and avoiding cross-domain noise. Meanwhile, web search automatically adds domain prefixes to boost relevance and search accuracy.

## 📡 API Reference

> Full Swagger docs：http://localhost:8000/docs

### Document Ingestion

| Method | Path             | Description                                                    |
| ------ | ---------------- | -------------------------------------------------------------- |
| `POST` | `/ingest/docx`   | Ingest DOCX from allowed directory, auto-chunk & dual-index    |
| `POST` | `/ingest/upload` | Multipart DOCX upload with signature/size validation & indexing |

**Request Body：**

```json
{
  "file_path": "D:/docs/psychology.docx",
  "user_id": "user_001",
  "session_id": "session_001",
  "domains": ["psychology"]
}
```

**Response：**

```json
{
  "status": "ok",
  "file_path": "D:/docs/psychology.docx",
  "total_docs_loaded": 5,
  "total_chunks": 128,
  "vector_inserts": 128,
  "kv_inserts": 128
}
```

### Knowledge QA

| Method | Path                   | Description                                            |
| ------ | ---------------------- | ------------------------------------------------------ |
| `POST` | `/chat`                | Send a question, get a RAG answer                      |
| `POST` | `/chat/stream`         | Stream node status & final answer over SSE             |
| `POST` | `/v1/chat/completions` | OpenAI-compatible chat endpoint (`stream: true/false`) |

**Request Body：**

```json
{
  "question": "What is social loafing?",
  "user_id": "user_001",
  "session_id": "session_001"
}
```

**Response：**

```json
{
  "answer": "Social loafing is the phenomenon...",
  "retrieval_grade": "yes",
  "documents": [{"content": "...", "metadata": {...}}]
}
```

### Data Management

| Method   | Path                   | Description                             |
| -------- | ---------------------- | --------------------------------------- |
| `GET`    | `/milvus/query`        | Directly query Milvus vector database   |
| `GET`    | `/milvus/count`        | Get Milvus collection statistics        |
| `DELETE` | `/milvus/collection`   | Delete Milvus collection                |
| `GET`    | `/mongo/get/{node_id}` | Read original document chunk by node_id |
| `GET`    | `/mongo/list`          | List all document chunk IDs             |
| `DELETE` | `/mongo/key/{key}`     | Delete specified MongoDB record         |

### Health Check

| Method | Path       | Description                                               |
| ------ | ---------- | --------------------------------------------------------- |
| `GET`  | `/health`  | Gateway liveness & upstream status check                  |
| `GET`  | `/ready`   | Readiness probe (checks upstream health & circuit breaker) |
| `GET`  | `/metrics` | Prometheus metrics exposition                             |

---

## 📁 Project Structure

```
adaptive_agentic_rag/
├── gateway/                        # Production Go API Gateway
│   ├── cmd/gateway/main.go         # Entrypoint & graceful shutdown
│   ├── internal/
│   │   ├── config/                 # Env config & constant-time API keys
│   │   ├── middleware/             # Request-ID, JSON logs, CORS, RBAC auth, rate limiting
│   │   ├── ratelimit/              # Redis Lua token bucket + in-memory fallback
│   │   ├── circuitbreaker/         # Closed/Open/Half-Open state machine
│   │   ├── metrics/                # Prometheus /metrics registry
│   │   └── proxy/                  # SSE reverse proxy, readiness, OpenAI adapter
│   └── Dockerfile                  # Multi-stage non-root gateway image
│
├── src/
│   ├── api/                        # FastAPI Route Layer
│   │   ├── main.py                 # App entry, lifespan, Request-ID middleware, sanitized errors
│   │   └── routers/
│   │       ├── chat.py             # /chat & /chat/stream (SSE) endpoints
│   │       ├── ingest.py           # /ingest/docx & /ingest/upload endpoints
│   │       └── query.py            # /milvus/* /mongo/* endpoints (RBAC protected)
│   │
│   ├── agent/                      # LangGraph Agent Core
│   │   ├── graph.py                # StateGraph construction, edge routing, node registration
│   │   ├── state.py                # GraphState definition
│   │   └── node/
│   │       ├── router.py           # Intent routing node (chat vs retrieval)
│   │       ├── rewriter_node.py    # Query rewrite node (coreference, multi-hop)
│   │       ├── retrieve.py         # Concurrent hybrid retrieval + deduped parent expansion
│   │       ├── grader_node.py      # Rerank + LLM Grader quality evaluation node
│   │       ├── generate_node.py    # Strict context-grounded generation node
│   │       └── web_search_node.py  # MCP web fallback node (timeout & fallback)
│   │
│   ├── core/                       # Low-level Client Wrappers
│   │   ├── config.py               # Config management (Pydantic Settings)
│   │   ├── security.py             # Milvus filter sanitization, path checks, gateway auth
│   │   ├── llm_manager.py          # LLM call management (multi-model support)
│   │   ├── embedding_client.py     # Embedding client
│   │   ├── vector_client.py        # Milvus vector database client
│   │   ├── reranker_client.py      # Reranker re-rank client
│   │   └── db_client.py            # MongoDB & Redis clients
│   │
│   ├── retrieval/                  # Retrieval Strategy
│   │   └── hybrid.py               # Hybrid retrieval (Dense + Sparse WeightedRanker)
│   │
│   ├── data/                       # Data Processing Pipeline
│   │   ├── loader/
│   │   │   ├── base.py             # Document loader base class
│   │   │   ├── docx_loader.py      # DOCX loader
│   │   │   └── factory.py          # Metadata injection factory (tags/user/domain)
│   │   ├── splitter/
│   │   │   ├── pipeline.py         # Chunking pipeline orchestration
│   │   │   └── steps/
│   │   │       ├── prose.py        # Prose/paper long-text recursive chunking
│   │   │       └── markup.py       # Markup document (Markdown) chunking
│   │   └── indexer.py              # Dual-write indexer (Milvus + MongoDB)
│   │
│   ├── tests/
│   │   ├── ragas_eval.py           # Ragas evaluation script
│   │   └── test.py                 # Unit tests
│   │
│   └── sources/                    # Static Resources
│       ├── ragas_scores_chart.png  # Evaluation result chart
│       └── 9qc6xt9qc6xt9qc6.png    # Logo
│
├── tests/                          # Automated security & RAG pipeline unit tests
│   ├── conftest.py
│   ├── test_security.py
│   └── test_rag_pipeline.py
├── .github/workflows/ci.yml        # GitHub Actions (Python ruff+pytest & Go race test)
├── docker-compose.yml              # Full stack (Milvus + MongoDB + Redis + RAG API + Go Gateway)
├── Dockerfile                      # Non-root RAG API image build
├── requirements.txt                # Python dependencies
├── .env.example                    # Local env template
├── .env.docker.example             # Docker env template
├── .gitignore                      # Git ignore config
└── .dockerignore                   # Docker build ignore config
```

---

## 📊 Evaluation Results

Evaluated on Faithfulness and Context Recall using the Ragas framework:

![Ragas Evaluation](src/sources/ragas_scores_chart.png)

> **📝 Evaluation Diagnosis: Retrieval Infrastructure Meets Expectations, Generation Node Needs Further Constraint**
>
> Based on 30 sets of high-difficulty automated evaluations covering single-hop, multi-hop, and coreference resolution questions, core performance is as follows:
>
> - 🟢 **Retrieval Side (Context Recall) Near Perfect**: The green bars show that the underlying Milvus + BGE Rerank vector retrieval and re-ranking architecture is very solid. The system can precisely and completely retrieve the vast majority of document snippets required for standard answers.
> - 🔵 **Generation Side (Faithfulness) ~80% Average**: The blue bars show some fluctuation in LLM faithfulness. Analysis reveals that point deductions were not due to failing to find answers, but because the LLM was too "enthusiastic" in the generation phase, proactively introducing prior knowledge outside the documents (e.g., adding examples on its own), triggering Ragas's hallucination penalty.
>
> **🚀 Optimization Plan (Next Steps)**
> The next core work will focus on `Generate Node` Prompt Lockdown Engineering: strictly restricting the LLM to "answer only based on given context, strictly prohibit divergence and self-improvisation" — expected to smoothly pull Faithfulness above 90%.
