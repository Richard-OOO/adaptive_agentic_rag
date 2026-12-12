import logging
from pathlib import Path
from functools import lru_cache

from pydantic_settings import BaseSettings, SettingsConfigDict

logger = logging.getLogger(__name__)

_PROJECT_ROOT = Path(__file__).parent.parent.parent


class Settings(BaseSettings):
    model_config = SettingsConfigDict(
        env_file=str(_PROJECT_ROOT / ".env"),
        env_file_encoding="utf-8",
        extra="ignore",
        frozen=True,
    )

    # ---- LLM ----
    openai_api_base: str
    openai_api_key: str = "EMPTY"
    openai_model: str
    openai_max_tokens: int = 8192

    # ---- Milvus ----
    milvus_uri: str
    milvus_collection_name: str = "rag_collection"

    # ---- Embedding ----
    embedding_api_url: str
    embedding_model_name: str
    embedding_api_key: str



    # ---- Reranker ----
    reranker_api_base: str
    reranker_model_name: str = "bge-m3-reranker"
    reranker_api_key: str = "EMPTY"

    # ---- Redis ----
    redis_url: str = "redis://localhost:6379/0"

    # ---- MongoDB ----
    mongodb_uri: str = "mongodb://localhost:27017"
    mongodb_db_name: str = "db"
    mongodb_collection_name: str = "chunks"

    # ---- MCP Web Search ----
    mcp_server_url: str = ""
    web_search_enabled: bool = True
    web_search_timeout_sec: float = 20.0

    # ---- Security & Gateway ----
    cors_allow_origins: str = "http://localhost:3000,http://localhost:8080"
    internal_gateway_secret: str = ""
    admin_api_token: str = ""
    ingest_allowed_dir: str = ""
    max_upload_bytes: int = 20 * 1024 * 1024

    # ---- LangSmith ----
    langsmith_api_key: str = ""
    langsmith_tracing: bool = False
    langsmith_project: str = "adaptive-rag"

    @property
    def cors_origins_list(self) -> list[str]:
        origins = [o.strip() for o in self.cors_allow_origins.split(",") if o.strip()]
        return origins or ["http://localhost:3000"]

    @property
    def resolved_ingest_dir(self) -> Path:
        if self.ingest_allowed_dir.strip():
            return Path(self.ingest_allowed_dir.strip())
        return _PROJECT_ROOT / "data"


@lru_cache
def get_settings() -> Settings:
    return Settings()


def reload_settings() -> Settings:
    get_settings.cache_clear()
    return get_settings()
