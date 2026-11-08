"""Structured request for directory listing (ls, eza, tree)."""
from __future__ import annotations
from typing import Optional
from pydantic import Field

from needle_shell.request_models.base import BaseRequest


class LsRequest(BaseRequest):
    """Parameters for listing a directory."""
    path: str = Field(default=".", description="Directory to list")
    show_hidden: bool = Field(default=False, description="Include dotfiles")
    long_format: bool = Field(default=True, description="Show sizes, dates, permissions")
    sort_by: Optional[str] = Field(default=None, description="Sort: name, size, modified")
    tree: bool = Field(default=False, description="Show as tree instead of flat list")
    depth: Optional[int] = Field(default=None, description="Tree depth limit")
