"""Structured request for recent files (find -printf)."""
from __future__ import annotations
from pydantic import Field

from needle_shell.request_models.base import BaseRequest


class RecentRequest(BaseRequest):
    """Parameters for listing recently modified files."""
    path: str = Field(default=".", description="Directory to search")
    count: int = Field(default=10, description="Number of recent files to show")
