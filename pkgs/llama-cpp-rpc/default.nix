# pkgs/llama-cpp-rpc/default.nix -- llama.cpp with the RPC backend, taken
# from the upstream release binaries instead of compiled from source.
#
# WHY PREBUILT
# Upstream ships `llama-<build>-bin-ubuntu-vulkan-x64.tar.gz` for every
# release, and that archive contains the dynamically loaded backends this
# setup needs: libggml-vulkan.so *and* libggml-rpc.so, plus the matching
# ggml-rpc-server. Building the same thing here with
# `llama-cpp.override { vulkanSupport = true; rpcSupport = true; }` is a
# multi-hour C++ compile and produces the same binaries. Fetching the
# release archive is a 35MB download and a few seconds of patchelf.
#
# RPC PROTOCOL VERSION MATTERS. Both ends of an RPC pair must agree on the
# major protocol version; the client hard-aborts (GGML_ABORT, not a caught
# error) if they do not. This build identifies itself as:
#   * upstream build b12110 (llama.cpp v0.9.0, 2026-11-04)
#   * RPC protocol 8.0.1 (ggml/include/ggml-rpc.h at that tag)
# A Windows peer running an older rpc-server (protocol 7.0.0, llama.cpp
# v0.6.0) will fail the handshake. Replace the peer's rpc-server with the
# `ggml-rpc-server` from the same b12110 Windows archive. This is recorded
# in passthru.rpcProtocolVersion so the handoff is not left to a
# release-note lookup.
#
# WHY THE WRAPPERS: the archive is a flat directory -- llama-server and the
# libggml-*.so backends sit side by side. llama.cpp finds out-of-tree
# backends by looking in the directory of /proc/self/exe, so the real
# binaries stay together in libexec and a thin wrapper on $PATH execs them.
# The wrapper also makes the same-dir libraries findable regardless of what
# autoPatchelfHook decides to put in RPATH.

{
  lib,
  stdenv,
  fetchurl,
  autoPatchelfHook,
  makeWrapper,
  vulkan-loader,
  openssl,
}:

let
  # Upstream nightly build number. The v0.9.0 tag and this build point at
  # the same commit; either URL works, the b-number is what the release
  # asset names use.
  build = "b12110";
in
stdenv.mkDerivation {
  pname = "llama-cpp-rpc";
  version = "0.9.0-${build}";

  src = fetchurl {
    url = "https://github.com/ggml-org/llama.cpp/releases/download/${build}/llama-${build}-bin-ubuntu-vulkan-x64.tar.gz";
    hash = "sha256-pddBlAlW7GLoeDruflpMfHYa+GfW8CfDJ3pR4aOsWbA=";
  };

  nativeBuildInputs = [
    autoPatchelfHook
    makeWrapper
  ];

  # NEEDED by the release binaries: libstdc++/libgomp (gcc runtime),
  # libssl/libcrypto (HTTPS in the server), libvulkan (Vulkan loader; the
  # ICD itself comes from the system's hardware.graphics.enable).
  buildInputs = [
    vulkan-loader
    openssl
    stdenv.cc.cc.lib
  ];

  installPhase = ''
    runHook preInstall

    mkdir -p "$out/libexec/llama-cpp" "$out/bin"
    cp -a ./. "$out/libexec/llama-cpp/"

    # One wrapper per executable. Anything ending in .so is a backend, not
    # a command; skip it. The flat libexec layout is preserved so the
    # executable-directory backend search keeps working.
    for exe in "$out/libexec/llama-cpp"/*; do
      name="$(basename "$exe")"
      case "$name" in
        *.so|*.so.*) continue ;;
      esac
      if [ -f "$exe" ] && [ -x "$exe" ]; then
        makeWrapper "$exe" "$out/bin/$name" \
          --prefix LD_LIBRARY_PATH : "$out/libexec/llama-cpp"
      fi
    done

    runHook postInstall
  '';

  # Do not rewrite the downloaded binaries beyond what patchelf has to do.
  dontStrip = true;

  passthru = {
    rpcProtocolVersion = "8.0.1";
    upstreamTag = "v0.9.0";
    upstreamBuild = build;
    upstreamCommit = "cd959bae99ff4bed22bef2604f45241c09bbb8c8";
  };

  meta = {
    description = "Prebuilt llama.cpp release binaries with the Vulkan and RPC backends";
    homepage = "https://github.com/ggml-org/llama.cpp";
    license = lib.licenses.mit;
    # The upstream asset is x86_64 Linux only.
    platforms = [ "x86_64-linux" ];
    sourceProvenance = [ lib.sourceTypes.binaryNativeCode ];
    mainProgram = "llama-server";
  };
}
