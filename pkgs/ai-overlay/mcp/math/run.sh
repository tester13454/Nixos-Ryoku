#!/usr/bin/env bash
# Launch the delta-math MCP server from wherever this checkout lives.
#
# Nothing here is machine-specific: the interpreter comes from PATH (or
# AI_OVERLAY_PYTHON) and the server path is resolved relative to this script,
# so the repo can be cloned to any directory on any machine.
#
# Extra site-packages (e.g. sympy from a dev shell) can be supplied with
# AI_OVERLAY_PYTHONPATH; when unset, the interpreter's own environment is used.
set -euo pipefail
here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
if [ -n "${AI_OVERLAY_PYTHONPATH:-}" ]; then
  export PYTHONPATH="$AI_OVERLAY_PYTHONPATH${PYTHONPATH:+:$PYTHONPATH}"
fi
exec "${AI_OVERLAY_PYTHON:-python3}" "$here/mcp_server.py" "$@"
