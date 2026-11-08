"""Wrapper for fd (fast finder)."""
from needle_shell.request_models.fd_request import FdRequest
from needle_shell.wrappers.base import BaseWrapper


class FdWrapper(BaseWrapper):
    def build_cmd(self, req: FdRequest) -> list[str]:
        cmd = ["fd"]
        if req.type:
            cmd += ["--type", req.type]
        if req.extension:
            cmd += ["--extension", req.extension]
        if req.hidden:
            cmd.append("--hidden")
        if req.max_depth is not None:
            cmd += ["--max-depth", str(req.max_depth)]
        for ex in req.exclude:
            cmd += ["--exclude", ex]
        # fd treats positional patterns as regex; detect globs
        if any(c in req.pattern for c in "*?[{"):
            cmd += ["--glob", req.pattern, req.path]
        else:
            cmd += [req.pattern, req.path]
        return cmd
