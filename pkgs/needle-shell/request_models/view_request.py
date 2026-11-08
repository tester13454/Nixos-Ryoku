"""Structured request for viewing file contents (bat, cat, head, tail, less)."""
from __future__ import annotations
from typing import Optional
from pydantic import Field

from needle_shell.request_models.base import BaseRequest


class ViewRequest(BaseRequest):
    """Parameters for viewing a file."""
    path: str = Field(description="File to view")
    tool: str = Field(
        default="auto",
        description="Which viewer: auto, bat, cat, head, tail, less",
    )
    lines: Optional[int] = Field(default=None, description="Number of lines (for head/tail)")
    offset: Optional[int] = Field(default=None, description="Line offset (for tail -n +N)")
