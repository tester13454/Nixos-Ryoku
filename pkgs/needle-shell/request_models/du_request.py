"""Structured request for disk usage (du, df)."""
from __future__ import annotations
from pydantic import Field

from needle_shell.request_models.base import BaseRequest


class DuRequest(BaseRequest):
    """Parameters for disk usage."""
    path: str = Field(default=".", description="Directory to measure")
    human_readable: bool = Field(default=True, description="Show 1.2G instead of bytes")
