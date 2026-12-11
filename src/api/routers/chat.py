import json
import logging
from typing import Any, Dict, List

from fastapi import APIRouter, HTTPException, Request
from fastapi.responses import StreamingResponse
from pydantic import BaseModel, Field

from src.api.main import app_state
from src.core.security import resolve_request_user

logger = logging.getLogger(__name__)
router = APIRouter(prefix="/chat", tags=["Chat"])


class ChatRequest(BaseModel):
    question: str = Field(..., min_length=1, max_length=8000)
    user_id: str = Field(default="default_user", max_length=128)
    session_id: str = Field(default="default_session", max_length=128)


class ChatResponse(BaseModel):
    answer: str
    retrieval_grade: str
    documents: List[Dict[str, Any]]


def _build_graph_inputs(req: ChatRequest, effective_user_id: str):
    try:
        from langgraph.types import Overwrite
    except ImportError:
        class Overwrite:
            def __init__(self, value):
                self.value = value

    config = {
        "configurable": {
            "thread_id": req.session_id,
            "user_id": effective_user_id,
            "session_id": req.session_id,
        }
    }
    inputs = {
        "question": req.question,
        "messages": [("human", req.question)],
        "retrieve_loop_step": Overwrite(0),
        "web_search_loop_step": Overwrite(0),
        "past_search_queries": Overwrite([]),
        "retrieval_grade": "none",
        "matched_domain": "",
    }
    return inputs, config


def _format_documents(docs: List[Any]) -> List[Dict[str, Any]]:
    return [
        {
            "content": d.page_content[:500],
            "metadata": d.metadata,
        }
        for d in (docs or [])
    ]


def _sse_event(event: str, payload: Dict[str, Any]) -> str:
    return f"event: {event}\ndata: {json.dumps(payload, ensure_ascii=False)}\n\n"


@router.post("", response_model=ChatResponse)
async def chat_endpoint(req: ChatRequest, request: Request):
    if app_state.agent_app is None:
        raise HTTPException(status_code=503, detail="Agent App 尚未初始化，请稍后重试")

    effective_user_id = resolve_request_user(request, req.user_id)
    inputs, config = _build_graph_inputs(req, effective_user_id)

    try:
        logger.info(f"[Chat API] 收到问题: user={effective_user_id}, session={req.session_id}")
        final_state = await app_state.agent_app.ainvoke(inputs, config=config)

        answer = final_state.get("generation", "未生成回答")
        grade = final_state.get("retrieval_grade", "none")
        formatted_docs = _format_documents(final_state.get("documents", []))

        return ChatResponse(
            answer=answer,
            retrieval_grade=grade,
            documents=formatted_docs,
        )

    except HTTPException:
        raise
    except Exception as e:
        logger.error(f"[Chat API] 调用失败: {e}", exc_info=True)
        raise HTTPException(status_code=500, detail="Chat execution failed")


@router.post("/stream")
async def chat_stream_endpoint(req: ChatRequest, request: Request):
    if app_state.agent_app is None:
        raise HTTPException(status_code=503, detail="Agent App 尚未初始化，请稍后重试")

    effective_user_id = resolve_request_user(request, req.user_id)
    inputs, config = _build_graph_inputs(req, effective_user_id)

    async def _event_generator():
        answer = "未生成回答"
        grade = "none"
        docs: List[Any] = []
        try:
            async for event in app_state.agent_app.astream(inputs, config=config, stream_mode="updates"):
                if isinstance(event, dict):
                    for node_name, state_update in event.items():
                        yield _sse_event("status", {"node": node_name})
                        if isinstance(state_update, dict):
                            if "generation" in state_update:
                                answer = state_update["generation"]
                                yield _sse_event("delta", {"content": answer})
                            if "retrieval_grade" in state_update:
                                grade = state_update["retrieval_grade"]
                            if "documents" in state_update:
                                docs = state_update["documents"] or []

            yield _sse_event(
                "done",
                {
                    "answer": answer,
                    "retrieval_grade": grade,
                    "documents": _format_documents(docs),
                },
            )
        except Exception as e:
            logger.error(f"[Chat Stream API] 流式调用失败: {e}", exc_info=True)
            yield _sse_event("error", {"detail": "Chat streaming failed"})

    return StreamingResponse(
        _event_generator(),
        media_type="text/event-stream",
        headers={
            "Cache-Control": "no-cache",
            "Connection": "keep-alive",
            "X-Accel-Buffering": "no",
        },
    )
