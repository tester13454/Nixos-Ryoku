#!/usr/bin/env bash
export PYTHONPATH=/nix/store/f87ia1rp7rv9g9d5gzajw4j9c4x9h6s9-python3.14-sympy-1.14.0/lib/python3.14/site-packages
exec /nix/store/piiwalklax7z8l3qk2s7in0q1agfig8d-python3-3.14.7-env/bin/python3 /home/mst/nixos/pkgs/ai-overlay/mcp/math/mcp_server.py
