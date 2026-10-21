# pkgs/llama-cpp-rpc/default.nix -- llama.cpp with the RPC backend compiled in.
#
# WHY A SEPARATE PACKAGE instead of touching pkgs/llama-cpp (llama-cpp-050):
# that one is v0.5.0 and is what the embedding/reranking sidecars run. The RPC
# pair here is v0.6.0, because the RPC *protocol* moved between the two and
# the two ends of an RPC pair must speak the same protocol. Keeping them in
# separate derivations means the sidecars' store paths -- and the running
# sidecar units -- are untouched by this change.
#
# RPC PROTOCOL VERSION MATTERS. ggml/include/ggml-rpc.h in v0.6.0 declares
# RPC_PROTO_MAJOR_VERSION 7 / MINOR 0 / PATCH 0. The client aborts at
# startup if the server answers with a different major version
# (ggml-rpc.cpp: "RPC handshake failed for %s"), and it aborts *hard* --
# GGML_ABORT, not an error return -- so llama-server dies instead of
# falling back. The Windows rpc-server must therefore be the same upstream
# version as this build. See passthru.rpcProtocolVersion below.
#
# WHY `llama-cpp.override { vulkanSupport = true; rpcSupport = true; }`:
# both of these are *function arguments* of nixpkgs' llama-cpp package, not
# derivation attributes, so overrideAttrs cannot set them -- it would build
# successfully and silently produce a binary with no Vulkan and no RPC
# backend. `override` re-invokes the package function with the arguments,
# which is the only way to reach them. This is the same trap that
# pkgs/llama-cpp/default.nix documents for vulkanSupport; it applies to
# rpcSupport identically.
#
# The upstream source is NOT overridden: nixpkgs already pins tag v0.6.0
# with its source hash and its npmDepsHash, so this derivation inherits
# both and needs no new hashes. What it adds is GGML_RPC=ON on top of
# GGML_VULKAN=ON.
#
# Binaries this produces (verified against the v0.6.0 source tree, not
# assumed):
#   * llama-server   -- tools/server/CMakeLists.txt, target `llama-server`
#   * ggml-rpc-server-- tools/rpc/CMakeLists.txt, target `ggml-rpc-server`
#     NOTE the name: it is NOT llama-rpc-server. Upstream renamed the tool
#     from `rpc-server` to `ggml-rpc-server`, and it is installed as
#     `$out/bin/ggml-rpc-server`. This is the binary the Windows box runs.
#
# BLAS stays off: nixpkgs computes blasSupport as "none of the accelerated
# backends is enabled", so turning Vulkan on turns BLAS off automatically.
# Vulkan and BLAS are not complementary here.
#
# This machine has no CUDA; the local GPU is an AMD Radeon RX 9060 XT
# (RADV GFX1200) driven by Mesa's radv, so Vulkan is the only accelerated
# backend available.

{ llama-cpp }:

(llama-cpp.override { vulkanSupport = true; rpcSupport = true; }).overrideAttrs (old: {
  # Upstream's ctest does not cover the RPC path under this configuration:
  # the only RPC test (test-rpc-multi-server) is compiled only when
  # `NOT GGML_BACKEND_DL`, and nixpkgs sets GGML_BACKEND_DL=true so the
  # backends are dynamically loaded. ctest here would exercise the CPU and
  # Vulkan backends again -- the same ground the Vulkan build already
  # covers -- while adding a large test-binary build to every rebuild.
  # The RPC path is verified by actually running it (see modules/llama-rpc.nix).
  doCheck = false;

  passthru = (old.passthru or { }) // {
    # The number the Windows build must agree with. A mismatch aborts the
    # client at startup, so it is recorded here rather than left to a
    # release-note lookup at handoff time.
    rpcProtocolVersion = "7.0.0";

    # Exact upstream identity of this build, for the Plan B handoff. The
    # commit is the one the v0.6.0 annotated tag points at, which is the
    # same commit nixpkgs hardcodes as LLAMA_BUILD_COMMIT -- so
    # `llama-server --version` already reports it truthfully.
    upstreamTag = "v0.6.0";
    upstreamCommit = "d81235049384534c167caea52b85a694f6103d14";
    upstreamBuildNumber = "11429";
  };
})
