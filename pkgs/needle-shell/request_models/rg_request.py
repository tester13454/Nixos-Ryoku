"""Structured request for rg (ripgrep)."""
from __future__ import annotations
from typing import Optional
from pydantic import Field

from needle_shell.request_models.base import BaseRequest


class RgRequest(BaseRequest):
    """Parameters for the rg command."""
    pattern: str = Field(description="Text or regex pattern to search for")
    path: str = Field(default=".", description="Directory or file to search in")
    glob: Optional[str] = Field(default=None, description="File glob filter, e.g. '*.py'")
    ignore_case: bool = Field(default=False, description="Case-insensitive search")
    max_count: Optional[int] = Field(default=None, description="Max matches per file")
    files_with_matches: bool = Field(default=False, description="Only print filenames")
