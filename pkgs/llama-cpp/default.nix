# pkgs/llama-cpp/default.nix -- llama.cpp v0.5.0 sidecar for the platform.
#
# WHY AN OVERRIDE: nixpkgs pins llama-cpp v0.4.1. We need v0.5.0, which carries a
# native `/v1/rerank` endpoint next to `/v1/embeddings` -- both are used by the
# memory recall path.
#
# DECISION MODELS ARE NOT IN v0.5.0. `tools/server/server-decision.cpp` and the
# `/v1/systemone` endpoint exist only on master. Verified by inspecting both
# source trees rather than trusting a changelog: v0.5.0's server router
# registers exactly completions, embeddings, health, messages, models, rerank,
# reranking, responses and stream. Anything wanting a decision model uses
# ../llama-cpp-decision, which pins an exact master rev.
#
# Built on `llama-cpp-vulkan` rather than `llama-cpp` + vulkanSupport=true.
# Two reasons: vulkanSupport is a *function argument* of nixpkgs' package.nix,
# not a derivation attribute, so overrideAttrs cannot set it -- an earlier
# attempt set it there, built successfully, and silently produced a CPU-only
# binary with no Vulkan backend. And llama-cpp-vulkan already resolves
# blasSupport to false, which matters because BLAS and Vulkan are not
# complementary here.
#
# This machine has no CUDA and an AMD iGPU (RX 9060 XT / Navi 44), so Vulkan is
# the only accelerated backend available.

{ llama-cpp-vulkan, fetchFromGitHub }:

llama-cpp-vulkan.overrideAttrs (old: {
  version = "0.5.0";

  src = fetchFromGitHub {
    owner = "ggml-org";
    repo = "llama.cpp";
    tag = "v0.5.0";
    hash = "sha256-MtSVt0qM8I0MeMzVxT7+nVkhQ7ysMS4/kbk/DxzTI2A=";
  };

  # Unchanged from nixpkgs' v0.4.1 value: established by letting the build fail
  # with a hash mismatch and reading off the real value, rather than assuming
  # the UI dependencies had moved between the two releases. They had not.
  npmDepsHash = "sha256-2Q7XhaLAArmviOLdQsNbYTfdyDE5pW9lR26cRHEVl9k=";

  # Upstream reads the build number and commit from git, which release tarballs
  # do not ship, so nixpkgs hardcodes v0.4.1's. Left alone,
  # `llama-server --version` reports the wrong build for the binary actually
  # running -- exactly the wrong thing during incident triage. Appended so they
  # win under CMake's last-definition-wins handling of -D flags.
  cmakeFlags = old.cmakeFlags ++ [
    "-DLLAMA_BUILD_NUMBER=0"
    "-DLLAMA_BUILD_COMMIT=v0.5.0"
  ];

  passthru = old.passthru or { };
})
