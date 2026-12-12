<div align="right">
  <a href="README_EN.md">English</a> / 中文
</div>

# Adaptive Agentic RAG

---

<div align="center">

  <div style="margin: 20px 0;">
    <img src="src/sources/9qc6xt9qc6xt9qc6.png" width="150" height="150" alt="Adaptive RAG Logo" style="border-radius: 20px; box-shadow: 0 8px 32px rgba(0, 120, 255, 0.3);">
  </div>

  **基于 Go Gateway + LangGraph 与混合检索的企业级自适应智能 RAG 系统**

  <div style="width: 100%; height: 2px; margin: 20px 0; background: linear-gradient(90deg, transparent, #007DFF, transparent);"></div>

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
<br> > 本项目通过动态意图路由、代词消解及多跳问题拆分，实现了针对垂直领域（如心理学）的精准知识检索与抗幻觉回答。


## 🏗️ 核心架构

```mermaid
graph TD
    Client([Client / OpenAI SDK]) --> Gateway

    subgraph GatewayLayer["Go API Gateway (:8080)"]
        Gateway[Auth / RBAC / Anti-Spoofing] --> RateLimit[Redis + Memory Token Bucket]
        RateLimit --> Breaker[Circuit Breaker + SSE Proxy + /v1/chat/completions]
        Gateway -.-> Metrics["Prometheus /metrics & /ready"]
    end

    Breaker -->|"X-Gateway-Secret + X-User-Id"| Router{Router: 意图路由}

    Router -- 闲聊 / 无需检索 --> Generator[Generator: 生成回答]
    Router -- 存在检索需求 --> Rewriter[Rewriter: 问题重写/多跳拆分]

    Rewriter -- 知识域内问题 --> LocalRetrieve[(Local Retrieve: 并发混合检索)]
    Rewriter -- 知识域外问题 --> WebSearch[Web Search: 联网兜底搜索]

    LocalRetrieve --> Detection{Detection: Rerank + LLM Grader}
    WebSearch --> Detection

    Detection -- 未通过检测触发重写 --> Rewriter
    Detection -- 通过检测 --> Generator

    Generator --> Output([Output: 最终输出 / SSE 流])

    classDef highlight fill:#e1f5fe,stroke:#01579b,stroke-width:2px;
    class Router,Detection,Gateway highlight;
```

## ✨ 主要功能

- **🛡️ Go 生产级网关（`:8080`）**：
  - **零信任认证与 RBAC**：常量时间 API Key 校验、剥离客户端伪造的 `X-User-Id`/`X-User-Role` 请求头并注入可信 `X-Gateway-Secret`，管理员路由（`/milvus/collection`、`/mongo/*`）强制 `admin` 角色校验。
  - **分布式限流与熔断**：基于 Redis Lua 脚本的令牌桶限流（Redis 不可用时自动无缝降级为本地内存令牌桶）+ Closed/Open/Half-Open 熔断器保护上游。
  - **OpenAI 兼容 & SSE 流式透传**：内置 `/v1/chat/completions`（流式与非流式）与 `/chat/stream` 零缓冲 SSE 转发，可直接接入任何 OpenAI 兼容前端/SDK。
  - **可观测性**：全链路 `X-Request-Id`、`slog` 结构化 JSON 访问日志、`/metrics` Prometheus 指标暴露及 `/ready` 上游探活。
- **🔒 纵深安全加固**：Milvus 过滤表达式白名单校验与转义防注入、MongoDB `$regex` 转义防 ReDoS、DOCX 路径穿越防御与上传文件魔数/体积校验、CORS 白名单及 500 脱敏响应。
- **📥 文档导入即用**：支持安全路径入库（`POST /ingest/docx`）及 Multipart 文件流上传（`POST /ingest/upload`），自动完成智能分块、向量化与双写入库（Milvus + MongoDB）。
- **🔀 智能意图路由与查询自优化**：自动区分闲聊与知识密集型问题，支持代词指代消解、多跳问题拆分、`asyncio.gather` 并发检索及父文档去重扩展。
- **🛡️ 质量闭环**：Reranker 重排序（异常时自动降级保留混合检索排序）+ LLM Grader 二次评估 + 严格上下文锁死与 `[1]`/`[2]` 来源引用。

## 🚀 一键启动

### Docker Compose（推荐：Go Gateway + RAG API 全栈）

```bash
# 1. 复制 Docker 环境变量模板并填入真实密钥
cp .env.docker.example .env.docker

# 2. 一键启动 Milvus + MongoDB + Redis + RAG API + Go Gateway
docker compose up -d --build

# 3. 通过网关统一入口 (:8080) 验证健康检查与 OpenAI 兼容问答
curl http://localhost:8080/ready
curl http://localhost:8080/v1/chat/completions \
  -H "Authorization: Bearer sk-user-demo" \
  -H "Content-Type: application/json" \
  -d '{"model":"adaptive-agentic-rag","messages":[{"role":"user","content":"什么是社会惰化效应？"}]}'
```

> 所有数据库与 `rag_api` 均处于 Docker 内网，仅 Go Gateway (`:8080`) 对外暴露统一入口；Prometheus 指标可通过 `GET http://localhost:8080/metrics` 获取。

### 本地开发与测试

```bash
# 启动 Python RAG API
pip install -r requirements.txt
uvicorn src.api.main:app --host 0.0.0.0 --port 8000 --reload

# 启动 Go Gateway（另一终端）
cd gateway && go run ./cmd/gateway

# 运行自动化测试
pytest tests/ -v
cd gateway && go test -race -v ./...
```

---

## 🛠️ 核心技术细节

### 1. 混合检索与大文档持久化

采用 **"小块检索，大块生成"** 的分离存储架构：

- **Milvus（向量检索区）**：存储 250-token 子块的 Dense + Sparse 双向量（BGE-M3 编码，1024 维），通过 WeightedRanker (0.7/0.3) 加权融合召回，保证精度。
- **MongoDB（文档存储区）**：存储 1000-token 父块完整上下文。Milvus 命中后根据 `parent_id` 回源拉取大块，避免上下文截断。当 Router 判定需要宏观总结时，自动触发大块替换。

### 2. 基于 LangGraph 的状态机自纠错

系统基于 LangGraph StateGraph 构建，非固定 Pipeline，而是条件边驱动的图状态机：

- **Reranker + Grader 闭环重试**：检索结果先经 `gte-rerank-v2` 重排序并过滤低分文档（< 0.05），再由 LLM Grader 评估是否包含回答所需事实。不合格则携带反馈打回 Rewriter 反思重写，最多重试 3 次。
- **多跳拆分**：Rewriter 将复杂问题拆解为多个独立子查询，并行检索后合并去重，提升复杂逻辑下的召回率。
- **Checkpoint 三级降级**：会话持久化依次尝试 MongoDB → Redis → MemorySaver，兼顾生产可靠性与本地调试便利性。

### 3. 抗幻觉与兜底机制

- **动态边界识别**：Router 预先判定提问是否超出预设知识域，域内走本地检索，域外直接走联网搜索，闲聊跳过检索。
- **联网兜底**：当本地知识库无法覆盖时，通过 MCP 协议连接本地部署的 `bing-cn-mcp`（`npx -y bing-cn-mcp` 启动，需提前在宿主机运行），`asyncio.gather` 并发搜索所有子查询，自动添加领域前缀提升相关性。
- **精准拒答**：多次检索 + 联网均失败时，标记 `potential_hallucination`，告知用户无法回答而非强行编造。

### 4. 领域模态下推

入库时通过 `inject_knowledge_domains_batch()` 为文档注入领域标签，检索时 Router 匹配到的 `matched_domain` 会转化为 Milvus 过滤表达式，在同一 Collection 内精准限定搜索范围，避免跨领域噪音。
同时网络搜索时，会自动添加领域前缀，提升相关性，提升搜索准确率。

## 📡 API 接口

> 完整 Swagger 文档：http://localhost:8000/docs

### 文档导入

| 方法   | 路径             | 说明                                           |
| ------ | ---------------- | ---------------------------------------------- |
| `POST` | `/ingest/docx`   | 指定允许目录内 DOCX 文件，分块、向量化、入库   |
| `POST` | `/ingest/upload` | Multipart 直接上传 DOCX 文件并安全校验后入库   |

**请求体：**

```json
{
  "file_path": "D:/docs/心理学.docx",
  "user_id": "user_001",
  "session_id": "session_001",
  "domains": ["心理学"]
}
```

**响应：**

```json
{
  "status": "ok",
  "file_path": "D:/docs/心理学.docx",
  "total_docs_loaded": 5,
  "total_chunks": 128,
  "vector_inserts": 128,
  "kv_inserts": 128
}
```

### 知识问答

| 方法   | 路径                   | 说明                                       |
| ------ | ---------------------- | ------------------------------------------ |
| `POST` | `/chat`                | 发送问题，获取 RAG 回答                    |
| `POST` | `/chat/stream`         | SSE 流式推送节点状态与最终回答             |
| `POST` | `/v1/chat/completions` | OpenAI 兼容对话接口（支持 `stream: true`） |

**请求体：**

```json
{
  "question": "什么是社会惰化效应？",
  "user_id": "user_001",
  "session_id": "session_001"
}
```

**响应：**

```json
{
  "answer": "社会惰化效应是指...",
  "retrieval_grade": "yes",
  "documents": [{"content": "...", "metadata": {...}}]
}
```

### 数据管理

| 方法     | 路径                   | 说明                        |
| -------- | ---------------------- | --------------------------- |
| `GET`    | `/milvus/query`        | 直接查询 Milvus 向量库      |
| `GET`    | `/milvus/count`        | 查看 Milvus 集合统计        |
| `DELETE` | `/milvus/collection`   | 删除 Milvus 集合            |
| `GET`    | `/mongo/get/{node_id}` | 根据 node_id 读取原始文档块 |
| `GET`    | `/mongo/list`          | 列出当前所有文档块 ID       |
| `DELETE` | `/mongo/key/{key}`     | 删除指定 MongoDB 记录       |

### 健康检查

| 方法  | 路径       | 说明                                    |
| ----- | ---------- | --------------------------------------- |
| `GET` | `/health`  | 网关存活与上游状态检查                  |
| `GET` | `/ready`   | 网关就绪探针（校验上游健康与熔断状态）  |
| `GET` | `/metrics` | Prometheus 指标暴露（QPS/延迟/限流/熔断） |

---

## 📁 项目结构

```
adaptive_agentic_rag/
├── gateway/                        # Go 高性能 API 网关
│   ├── cmd/gateway/main.go         # 网关入口与优雅停机
│   ├── internal/
│   │   ├── config/                 # 环境变量与常量时间 API Key 管理
│   │   ├── middleware/             # Request-ID、结构化日志、CORS、RBAC 鉴权、限流中间件
│   │   ├── ratelimit/              # Redis Lua 分布式令牌桶 + 内存降级
│   │   ├── circuitbreaker/         # Closed/Open/Half-Open 熔断状态机
│   │   ├── metrics/                # Prometheus /metrics 指标注册表
│   │   └── proxy/                  # SSE 反向代理、探活聚合与 OpenAI 兼容适配
│   └── Dockerfile                  # 多阶段构建非 root 网关镜像
│
├── src/
│   ├── api/                        # FastAPI 路由层
│   │   ├── main.py                 # 应用入口、lifespan 管理、Request-ID 中间件、脱敏全局异常
│   │   └── routers/
│   │       ├── chat.py             # /chat 与 /chat/stream (SSE) 接口
│   │       ├── ingest.py           # /ingest/docx 与 /ingest/upload 文档导入接口
│   │       └── query.py            # /milvus/* /mongo/* 数据管理接口（RBAC 保护）
│   │
│   ├── agent/                      # LangGraph Agent 核心
│   │   ├── graph.py                # StateGraph 构建、边路由、节点注册
│   │   ├── state.py                # GraphState 状态定义
│   │   └── node/
│   │       ├── router.py           # 意图路由节点（闲聊 vs 检索）
│   │       ├── rewriter_node.py    # 查询重写节点（代词消解、多跳拆分）
│   │       ├── retrieve.py         # 并发混合检索 + 父文档去重扩展节点
│   │       ├── grader_node.py      # Rerank + LLM Grader 质量评估节点
│   │       ├── generate_node.py    # 严格上下文约束生成节点
│   │       └── web_search_node.py  # MCP 联网兜底节点（含超时与降级）
│   │
│   ├── core/                       # 底层客户端封装
│   │   ├── config.py               # 配置管理（Pydantic Settings）
│   │   ├── security.py             # Milvus 防注入、路径穿越校验、网关鉴权
│   │   ├── llm_manager.py          # LLM 调用管理（支持多模型）
│   │   ├── embedding_client.py     # Embedding 客户端
│   │   ├── vector_client.py        # Milvus 向量库客户端
│   │   ├── reranker_client.py      # Reranker 重排客户端
│   │   └── db_client.py            # MongoDB & Redis 客户端
│   │
│   ├── retrieval/                  # 检索策略
│   │   └── hybrid.py               # 混合检索（Dense + Sparse WeightedRanker）
│   │
│   ├── data/                       # 数据处理管道
│   │   ├── loader/
│   │   │   ├── base.py             # 文档加载器基类
│   │   │   ├── docx_loader.py      # DOCX 加载器
│   │   │   └── factory.py          # 元数据注入工厂（标签/用户/领域）
│   │   ├── splitter/
│   │   │   ├── pipeline.py         # 分块流水线编排
│   │   │   └── steps/
│   │   │       ├── prose.py        # 散文/论文类长文本递归分块
│   │   │       └── markup.py       # 标记文档（Markdown）分块
│   │   └── indexer.py              # 双写索引（Milvus + MongoDB）
│   │
│   ├── tests/
│   │   ├── ragas_eval.py          # Ragas 评估脚本
│   │   └── test.py                # 单元测试
│   │
│   └── sources/                   # 静态资源
│       ├── ragas_scores_chart.png  # 评估结果图表
│       └── 9qc6xt9qc6xt9qc6.png    # Logo
│
├── tests/                          # 自动化安全与核心流水线单元测试
│   ├── conftest.py
│   ├── test_security.py
│   └── test_rag_pipeline.py
├── .github/workflows/ci.yml        # GitHub Actions (Python ruff+pytest & Go race test)
├── docker-compose.yml              # 全栈编排（Milvus + MongoDB + Redis + RAG API + Go Gateway）
├── Dockerfile                      # 非 root RAG API 镜像构建
├── requirements.txt                # Python 依赖
├── .env.example                    # 本地开发环境变量模板
├── .env.docker.example             # Docker 环境变量模板
├── .gitignore                      # Git 忽略配置
└── .dockerignore                   # Docker 构建忽略配置
```

---

## 📊 评估结果

基于 Ragas 框架对系统进行 Faithfulness（忠实度）与 Context Recall（上下文召回率）评估：

![Ragas Evaluation](src/sources/ragas_scores_chart.png)

> **📝 评测诊断：检索基建符合预期，生成节点需进一步约束**
>
> 基于 Ragas 框架对当前 Agentic RAG 系统进行的 30 组高难度自动化评测（涵盖单跳、多跳及指代消解问题），核心表现如下：
>
> - 🟢 **检索侧 (Context Recall) 接近满分**：绿色柱状图显示，底层基于 `Milvus` + `BGE Rerank` 的向量检索与重排架构非常扎实。系统能够精准、完整地召回绝大部分标准答案所需的文档片段。
> - 🔵 **生成侧 (Faithfulness) 均分约 80%**：蓝色柱状图显示，大模型在忠实度上存在一定波动。经分析，失分并非由于未找到答案，而是因为 LLM 在生成环节过于"热心"，主动引入了文档外的先验知识（如自行补充举例），触发了 Ragas 的幻觉惩罚机制。
>
> **🚀 优化计划 (Next Steps)**
> 下一步的核心工作将聚焦于 `Generate Node` 的 Prompt 锁死工程：严格限制大模型"仅基于给定上下文作答，严禁发散与自我发挥"，预计可将 Faithfulness 指标平滑拉升至 90% 以上。
