# pkgs/llama-cpp-decision/default.nix -- llama.cpp with /v1/systemone.
#
# Decision models ("System One": a state plus typed questions in, calibrated
# probabilities out, no text generation) are served on `/v1/systemone`. That
# endpoint is NOT in the v0.5.0 release -- `tools/server/server-decision.cpp`
# exists only on master. Verified by grepping both source trees: v0.5.0 has no
# such file and its router registers no such route.
#
# An exact `rev` is pinned rather than `refs/heads/master` on purpose:
# tracking the branch would change the store path underneath us on every
# rebuild and silently change the runtime. When a release ships this endpoint,
# switch to a tag and delete this derivation.
#
# See ../llama-cpp for why the base is llama-cpp-vulkan.

{ llama-cpp-vulkan, fetchgit }:

llama-cpp-vulkan.overrideAttrs (old: {
  version = "0.5.0-unreleased-systemone";

  src = fetchgit {
    url = "https://github.com/ggml-org/llama.cpp";
    # Full 40-character SHA, not an abbreviation. A short rev resolves against
    # the remote at build time, so the checkout can change under a cached build.
    rev = "889edf43ddae0cfe9a4564a882764dc879759870";
    hash = "sha256-27RaG/wujyeJezRyHKFH8hav6KWW8jIIetXXz3ieVEw=";
  };

  # Differs from the v0.5.0 release: master has moved on, and the web UI's
# dependency tree with it. Re-discover with
#   nix build --impure --expr '...llama-cpp-decision'   # read the "got:" value
  npmDepsHash = "sha256-a17M+L3nLdRnN6WMB6imPFmwqG2g8uv+gwN0XTAUrf8=";

  cmakeFlags = old.cmakeFlags ++ [
    "-DLLAMA_BUILD_NUMBER=0"
    "-DLLAMA_BUILD_COMMIT=889edf43ddae"
  ];

  passthru = old.passthru or { };
})
