"""Wrapper for ai-vram (VRAM + resident-model management)."""
from needle_shell.request_models.vram_request import VramRequest
from needle_shell.wrappers.base import BaseWrapper


class VramWrapper(BaseWrapper):
    def build_cmd(self, req: VramRequest) -> list[str] | None:
        action = (req.action or "status").lower()
        if action == "status":
            return ["ai-vram", "status"]
        if action == "list":
            return ["ai-vram", "list"]
        if action == "unload":
            if not req.models:
                return None
            return ["ai-vram", "unload"] + list(req.models)
        if action == "clear":
            return ["ai-vram", "clear"]
        if action == "evict":
            cmd = ["ai-vram", "evict"]
            if req.if_full is not None:
                cmd += ["--if-full", str(req.if_full)]
            return cmd
        if action == "llama_status":
            return ["ai-vram", "llama", "status"]
        if action == "llama_stop":
            return ["ai-vram", "llama", "stop"]
        if action == "tts_status":
            return ["ai-vram", "tts", "status"]
        if action == "tts_stop":
            return ["ai-vram", "tts", "stop"]
        return None
