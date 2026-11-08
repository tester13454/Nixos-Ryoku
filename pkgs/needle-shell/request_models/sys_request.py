"""Structured request for system/network operations."""
from __future__ import annotations
from typing import Optional
from pydantic import Field

from needle_shell.request_models.base import BaseRequest


class SysRequest(BaseRequest):
    """Parameters for system/network commands.

    The 'command' field selects the binary; 'args' holds its arguments.
    The wrapper validates that the command is in an allowlist.
    """
    command: str = Field(
        description="Command to run: ps, free, uname, uptime, df, top, ping, curl, wget, ss, ip, ifconfig, wc, sort, uniq, sed, awk",
    )
    args: list[str] = Field(default_factory=list, description="Arguments for the command")
