# delta-local-solver — the local deterministic engine (tier 2) for the
# delta-local extension, and (v0.7.9) optionally the brain itself.
#
# A loopback-only SymPy HTTP server (GET /health, POST /solve, POST /mcp) the
# browser extension asks for answers the platform has not released yet.
# Everything is exact math: fractions, complex numbers, equations, systems,
# radicals, polynomials — plus a numeric -> exact-rational conversion path
# for plain arithmetic. No model is involved in /solve; nothing leaves the
# machine.
#
# BUNDLED BRAIN (v0.7.9): set brainModel (a GGUF path) and llamaCpp (a
# llama-cpp package) via overrideAttrs and the solver also serves
# /proxy/ollama* itself, spawning llama-server on brainPort — the extension's
# model tier then needs NO other inference stack (no ollama service). The
# brain can call the exact engine back through the math_solve tool.
#
# The server script is vendored by pkgs/delta-local/sync.sh into
# pkgs/delta-local/server/ (one source of truth with the extension), and
# the offline oracle test suite ships next to it. modules/delta-local.nix
# runs the binary as a systemd user service behind the
# my.features.deltaLocalSolver toggle.
{
  lib,
  stdenvNoCC,
  python3,
  python3Packages,
  # optional bundled-brain configuration (set by modules/delta-local.nix
  # through overrideAttrs); empty defaults keep the plain solver build.
  # These are plain string/int attrs, so they reach the builder as env vars
  # and overrideAttrs can change them.
  brainModel ? "",
  brainName ? "",
  brainPort ? 20131,
  brainCtx ? 8192,
  brainThreads ? 0,
  brainGpuLayers ? 999,
  brainTools ? "1",
  llamaServer ? "",   # path to the llama-server binary, e.g. "${pkgs.llama-cpp-vulkan}/bin/llama-server"
}:

let
  version = "0.5.0";
  py = python3.withPackages (ps: [ ps.sympy ]);
in
stdenvNoCC.mkDerivation {
  pname = "delta-local-solver";
  inherit version;

  src = ../delta-local/server;

  dontBuild = true;

  # the offline oracle suite spawns the server on a scratch loopback port
  # and runs the engines end to end (fractions, complex, equations,
  # systems, radicals, percent, conversions, CORS, crash-proofness,
  # bundled-brain pipe, math tool, MCP endpoint)
  doCheck = true;
  nativeCheckInputs = [ ];
  checkPhase = ''
    runHook preCheck
    ${py}/bin/python3 test_solver_server.py
    runHook postCheck
  '';

  installPhase = ''
    runHook preInstall
    mkdir -p $out/share/delta-local-solver $out/bin
    cp solver_server.py $out/share/delta-local-solver/
    {
      printf '#!/usr/bin/env bash\n'
      # bundled brain (v0.7.9): the attrs arrive as builder env vars, so
      # overrideAttrs can set them
      if [ -n "''${brainModel:-}" ]; then
        printf 'export DELTA_LOCAL_BRAIN_MODEL="%s"\n' "$brainModel"
        printf 'export DELTA_LOCAL_BRAIN_PORT="%s"\n' "''${brainPort:-20131}"
        printf 'export DELTA_LOCAL_BRAIN_CTX="%s"\n' "''${brainCtx:-8192}"
        printf 'export DELTA_LOCAL_BRAIN_THREADS="%s"\n' "''${brainThreads:-0}"
        printf 'export DELTA_LOCAL_BRAIN_GPU_LAYERS="%s"\n' "''${brainGpuLayers:-999}"
        printf 'export DELTA_LOCAL_BRAIN_TOOLS="%s"\n' "''${brainTools:-1}"
        if [ -n "''${brainName:-}" ]; then
          printf 'export DELTA_LOCAL_BRAIN_NAME="%s"\n' "$brainName"
        fi
        if [ -n "''${llamaServer:-}" ]; then
          printf 'export DELTA_LOCAL_LLAMA_SERVER="%s"\n' "$llamaServer"
        fi
      fi
      printf 'exec %s/bin/python3 %s/share/delta-local-solver/solver_server.py "$@"\n' \
        "${py}" "$out"
    } > $out/bin/delta-local-solver
    chmod +x $out/bin/delta-local-solver
    runHook postInstall
  '';

  meta = {
    description = "delta-local solver — loopback SymPy engine (exact answers, no model) + optional bundled brain";
    license = lib.licenses.mit;
    platforms = lib.platforms.linux;
    mainProgram = "delta-local-solver";
  };
}
