import asyncio
import logging
import tempfile
from pathlib import Path
from typing import List, Optional

from fastapi import APIRouter, File, Form, HTTPException, Request, UploadFile
from pydantic import BaseModel

from src.api.main import app_state
from src.core.config import get_settings
from src.core.security import resolve_request_user, validate_docx_bytes, validate_ingest_path
from src.data.loader.docx_loader import DocxLoader
from src.data.loader.factory import inject_knowledge_domains_batch, inject_user_session_batch, tag_modality_batch

logger = logging.getLogger(__name__)
router = APIRouter(prefix="/ingest", tags=["Ingestion"])


class IngestRequest(BaseModel):
    file_path: str
    user_id: Optional[str] = None
    session_id: Optional[str] = None
    slice_start: Optional[int] = None
    slice_end: Optional[int] = None
    domains: Optional[List[str]] = None


class IngestResponse(BaseModel):
    status: str
    file_path: str
    total_docs_loaded: int
    total_chunks: int
    vector_inserts: int
    kv_inserts: int
    

async def _run_ingest_pipeline(
    target_path: Path,
    *,
    display_name: str,
    user_id: Optional[str],
    session_id: Optional[str],
    slice_start: Optional[int] = None,
    slice_end: Optional[int] = None,
    domains: Optional[List[str]] = None,
) -> IngestResponse:
    def _load_and_split():
        loader = DocxLoader()
        docs = loader.load(str(target_path))
        if slice_start is not None or slice_end is not None:
            start = slice_start or 0
            end = slice_end or len(docs)
            docs = docs[start:end]
        total_loaded = len(docs)
        docs = tag_modality_batch(docs, display_name)
        docs = inject_user_session_batch(docs, user_id=user_id, session_id=session_id)
        docs = inject_knowledge_domains_batch(docs, domains=domains)
        chunks = app_state.pipeline.process_batch(docs)
        return total_loaded, chunks

    total_loaded, chunks = await asyncio.to_thread(_load_and_split)
    result = await app_state.indexer.aindex(chunks, user_id=user_id, session_id=session_id)

    return IngestResponse(
        status="ok",
        file_path=display_name,
        total_docs_loaded=total_loaded,
        total_chunks=len(chunks),
        vector_inserts=result["vector_inserts"],
        kv_inserts=result["kv_inserts"],
    )


@router.post("/docx", response_model=IngestResponse)
async def ingest_docx(req: IngestRequest, request: Request):
    if app_state.pipeline is None or app_state.indexer is None:
        raise HTTPException(status_code=503, detail="Pipeline 或 Indexer 尚未初始化，请稍后重试")

    effective_user = resolve_request_user(request, req.user_id or "default_user")
    settings = get_settings()
    safe_path = validate_ingest_path(req.file_path, settings.resolved_ingest_dir)

    try:
        return await _run_ingest_pipeline(
            safe_path,
            display_name=safe_path.name,
            user_id=effective_user,
            session_id=req.session_id,
            slice_start=req.slice_start,
            slice_end=req.slice_end,
            domains=req.domains,
        )
    except HTTPException:
        raise
    except Exception as e:
        logger.error(f"[Ingest] 失败: {e}", exc_info=True)
        raise HTTPException(status_code=500, detail="Document ingestion failed")


@router.post("/upload", response_model=IngestResponse)
async def ingest_upload(
    request: Request,
    file: UploadFile = File(...),
    user_id: Optional[str] = Form(None),
    session_id: Optional[str] = Form(None),
    domains: Optional[str] = Form(None),
):
    if app_state.pipeline is None or app_state.indexer is None:
        raise HTTPException(status_code=503, detail="Pipeline 或 Indexer 尚未初始化，请稍后重试")

    effective_user = resolve_request_user(request, user_id or "default_user")
    settings = get_settings()
    filename = Path(file.filename or "upload.docx").name
    content = await file.read()
    validate_docx_bytes(content, settings.max_upload_bytes, filename)

    domain_list = [d.strip() for d in domains.split(",") if d.strip()] if domains else None
    suffix = Path(filename).suffix.lower() or ".docx"
    tmp_path: Optional[Path] = None
    try:
        with tempfile.NamedTemporaryFile(suffix=suffix, delete=False) as tmp:
            tmp.write(content)
            tmp_path = Path(tmp.name)

        return await _run_ingest_pipeline(
            tmp_path,
            display_name=filename,
            user_id=effective_user,
            session_id=session_id,
            domains=domain_list,
        )
    except HTTPException:
        raise
    except Exception as e:
        logger.error(f"[Ingest Upload] 失败: {e}", exc_info=True)
        raise HTTPException(status_code=500, detail="Document upload ingestion failed")
    finally:
        if tmp_path is not None:
            tmp_path.unlink(missing_ok=True)
