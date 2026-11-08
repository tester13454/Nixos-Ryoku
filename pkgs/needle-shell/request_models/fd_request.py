"""Structured request for fd (fast finder)."""
from __future__ import annotations
from typing import Optional
from pydantic import Field

from needle_shell.request_models.base import BaseRequest


class FdRequest(BaseRequest):
    """Parameters for the fd command.  Needle emits this; the wrapper builds the cmd."""
    pattern: str = Field(description="Regex or glob for the filename")
    path: str = Field(default=".", description="Directory to search in")
    extension: Optional[str] = Field(default=None, description="File extension filter, e.g. 'py'")
    hidden: bool = Field(default=False, description="Include hidden files")
    exclude: list[str] = Field(default_factory=list, description="Directory names to exclude")
    max_depth: Optional[int] = Field(default=None, description="Max search depth")
    type: Optional[str] = Field(default=None, description="Type filter: f=file, d=dir, l=symlink")
