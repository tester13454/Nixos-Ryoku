"""Wrapper for disk usage (du)."""
from needle_shell.wrappers.base import BaseWrapper
from needle_shell.request_models.du_request import DuRequest


class DuWrapper(BaseWrapper):
    def build_cmd(self, req: DuRequest) -> list[str]:
        cmd = ["du", "-s"]
        if req.human_readable:
            cmd.append("-h")
        cmd.append(req.path)
        return cmd
