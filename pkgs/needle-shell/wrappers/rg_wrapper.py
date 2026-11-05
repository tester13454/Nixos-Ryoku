"""Wrapper for rg (ripgrep)."""
from needle_shell.request_models.rg_request import RgRequest
from needle_shell.wrappers.base import BaseWrapper


class RgWrapper(BaseWrapper):
    def build_cmd(self, req: RgRequest) -> list[str]:
        cmd = ["rg", "--line-number"]
        if req.ignore_case:
            cmd.append("-i")
        if req.files_with_matches:
            cmd.append("-l")
        if req.max_count is not None:
            cmd += ["-m", str(req.max_count)]
        if req.glob:
            cmd += ["--glob", req.glob]
        cmd += [req.pattern, req.path]
        return cmd
