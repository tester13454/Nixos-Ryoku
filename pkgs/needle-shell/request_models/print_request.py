"""Request model for printing files (lp command)."""
from pydantic import Field
from typing import Optional
from needle_shell.request_models.base import BaseRequest


class PrintRequest(BaseRequest):
    """Parameters for lp (CUPS printing)."""
    path: str = Field(..., description="File to print")
    printer: Optional[str] = Field(None, description="Destination printer (-d)")
    copies: int = Field(1, description="Number of copies (-n)")
    landscape: bool = Field(False, description="Print in landscape orientation")
    duplex: Optional[str] = Field(None, description="one-sided, two-sided-long-edge, two-sided-short-edge")
    media: Optional[str] = Field(None, description="Page size: a4, letter, legal")
    quality: Optional[int] = Field(None, description="Print quality: 3=draft, 4=normal, 5=best")
    pages: Optional[str] = Field(None, description="Page range, e.g. '1-5' or '1,3,5'")
    title: Optional[str] = Field(None, description="Job title (-t)")
    priority: int = Field(50, description="Job priority 1-100 (-q)")
    silent: bool = Field(False, description="Suppress job ID output (-s)")
