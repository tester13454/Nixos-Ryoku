"""Base wrapper: validate → build cmd → execute."""
from __future__ import annotations
import os
from needle_shell.utils import expand_path, run as run_cmd


class BaseWrapper:
    """All wrappers inherit this.  Subclasses implement build_cmd()."""

    def execute(self, req) -> str:
        """Expand paths, build command, run it."""
        self._expand(req)
        cmd = self.build_cmd(req)
        if cmd is None:
            return f"error: could not build command for {type(req).__name__}"
        return run_cmd(cmd)

    def build_cmd(self, req) -> list[str] | None:
        raise NotImplementedError

    def _expand(self, req) -> None:
        """Expand ~ in any 'path' field on the request."""
        if hasattr(req, "path"):
            req.path = expand_path(req.path)
