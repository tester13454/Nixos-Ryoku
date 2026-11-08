"""Wrapper for directory listing (ls, eza, tree)."""
from needle_shell.wrappers.base import BaseWrapper
from needle_shell.utils import has
from needle_shell.request_models.ls_request import LsRequest


class LsWrapper(BaseWrapper):
    def build_cmd(self, req: LsRequest) -> list[str]:
        if req.tree:
            return self._build_tree(req)
        return self._build_ls(req)

    def _build_ls(self, req: LsRequest) -> list[str]:
        if has("eza"):
            cmd = ["eza"]
            if req.long_format:
                cmd.append("-l")
            if req.show_hidden:
                cmd.append("-a")
            if req.sort_by:
                cmd += ["--sort", req.sort_by]
            cmd.append(req.path)
            return cmd
        # fallback to ls
        cmd = ["ls"]
        if req.long_format:
            cmd.append("-l")
        if req.show_hidden:
            cmd.append("-a")
        if req.sort_by == "size":
            cmd.append("-S")
        elif req.sort_by == "modified":
            cmd.append("-t")
        cmd.append(req.path)
        return cmd

    def _build_tree(self, req: LsRequest) -> list[str]:
        if has("tree"):
            cmd = ["tree"]
            if req.show_hidden:
                cmd.append("-a")
            if req.depth is not None:
                cmd += ["-L", str(req.depth)]
            cmd.append(req.path)
            return cmd
        # fallback: find with depth
        cmd = ["find", req.path]
        if req.depth is not None:
            cmd += ["-maxdepth", str(req.depth)]
        if not req.show_hidden:
            cmd += ["-not", "-name", ".*"]
        return cmd
