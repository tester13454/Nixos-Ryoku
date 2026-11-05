"""Wrapper for recent files (find -printf)."""
from needle_shell.wrappers.base import BaseWrapper
from needle_shell.request_models.recent_request import RecentRequest


class RecentWrapper(BaseWrapper):
    def execute(self, req: RecentRequest) -> str:
        """Custom execute: find + sort + slice (no pure cmd does this)."""
        from needle_shell.utils import run as run_cmd
        self._expand(req)
        cmd = ["find", req.path, "-type", "f", "-printf", "%T@ %p\n"]
        output = run_cmd(cmd)
        if output.startswith("error:") or output == "(no output)":
            return output
        lines = [ln for ln in output.splitlines() if ln.strip()]
        try:
            parsed = sorted(
                (ln.split(" ", 1) for ln in lines),
                key=lambda p: float(p[0]),
                reverse=True,
            )
        except ValueError:
            return output
        top = parsed[: req.count]
        return "\n".join(p for _, p in top) if top else "(no files found)"
