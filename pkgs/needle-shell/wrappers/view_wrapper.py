"""Wrapper for file viewers (bat, cat, head, tail)."""
from needle_shell.wrappers.base import BaseWrapper
from needle_shell.utils import has
from needle_shell.request_models.view_request import ViewRequest

_ALLOWED_VIEWERS = frozenset({"auto", "bat", "cat", "head", "tail"})


class ViewWrapper(BaseWrapper):
    def build_cmd(self, req: ViewRequest) -> list[str]:
        tool = self._pick_tool(req.tool)
        cmd = [tool]
        if tool in ("head", "tail") and req.lines is not None:
            cmd += ["-n", str(req.lines)]
        if tool == "tail" and req.offset is not None:
            cmd += ["-n", f"+{req.offset}"]
        cmd.append(req.path)
        return cmd

    def _pick_tool(self, preference: str) -> str:
        if preference not in _ALLOWED_VIEWERS:
            return "cat"
        if preference != "auto":
            return preference
        if has("bat"):
            return "bat"
        return "cat"
