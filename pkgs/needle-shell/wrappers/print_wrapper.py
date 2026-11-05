"""Wrapper for lp (CUPS printing)."""
from needle_shell.wrappers.base import BaseWrapper
from needle_shell.request_models.print_request import PrintRequest


class PrintWrapper(BaseWrapper):
    def build_cmd(self, req: PrintRequest) -> list[str]:
        cmd = ["lp"]
        
        if req.printer:
            cmd += ["-d", req.printer]
        
        if req.copies != 1:
            cmd += ["-n", str(req.copies)]
        
        if req.title:
            cmd += ["-t", req.title]
        
        if req.priority != 50:
            cmd += ["-q", str(req.priority)]
        
        if req.silent:
            cmd.append("-s")
        
        # Build options list
        options = []
        
        if req.landscape:
            options.append("landscape")
        
        if req.duplex:
            options.append(f"sides={req.duplex}")
        
        if req.media:
            options.append(f"media={req.media}")
        
        if req.quality:
            options.append(f"print-quality={req.quality}")
        
        if options:
            cmd += ["-o", " ".join(options)]
        
        if req.pages:
            cmd += ["-P", req.pages]
        
        cmd.append(req.path)
        return cmd
