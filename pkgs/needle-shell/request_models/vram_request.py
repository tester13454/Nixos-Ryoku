"""Structured request for ai-vram (VRAM + resident-model management)."""
from __future__ import annotations
from typing import Optional
from pydantic import Field

from needle_shell.request_models.base import BaseRequest


class VramRequest(BaseRequest):
    """Parameters for the ai-vram command."""
    action: str = Field(
        default="status",
        description="status, list, unload, clear, evict, llama_status, llama_stop, tts_status, tts_stop",
    )
    models: list[str] = Field(default_factory=list, description="Model names to unload")
    if_full: Optional[int] = Field(default=None, description="Only evict if free VRAM < N MiB")
