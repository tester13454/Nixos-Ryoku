"""Wrapper for system/network commands."""
from needle_shell.wrappers.base import BaseWrapper
from needle_shell.request_models.sys_request import SysRequest

# Allowlist — Needle can only invoke these binaries via SysRequest
_ALLOWED_COMMANDS = frozenset({
    "ps", "free", "uname", "uptime", "df", "top",
    "ping", "curl", "wget", "ss", "ip", "ifconfig",
    "wc", "sort", "uniq", "sed", "awk",
})


class SysWrapper(BaseWrapper):
    def build_cmd(self, req: SysRequest) -> list[str]:
        if req.command not in _ALLOWED_COMMANDS:
            return None  # rejected — not in allowlist
        return [req.command] + req.args
