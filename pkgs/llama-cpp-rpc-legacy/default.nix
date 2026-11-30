# pkgs/llama-cpp-rpc-legacy/default.nix -- the *previous* RPC-compatible
# llama.cpp, kept only so a peer that has not been upgraded yet still works.
#
# WHY THIS EXISTS
# llama.cpp hard-aborts the RPC client when the peer's protocol major
# version differs. The prebuilt build in pkgs/llama-cpp-rpc is b12110
# (llama.cpp v0.9.0) and speaks RPC protocol 8.0.1. A Windows peer that was
# set up from the old instructions still runs b11429 (v0.6.0), which speaks
# 7.0.0. Without a second client there is no way to talk to it.
#
# The protocol boundary, verified from upstream releases:
#   * b11429 = v0.6.0, RPC protocol 7.0.0  (last 7.x build)
#   * b11450             RPC protocol 8.0.0 (first 8.x build)
#   * b12110 = v0.9.0, RPC protocol 8.0.1
#
# IMPORTANT: this old build predates LFM3 support (which landed upstream on
# 2026-10-27, after the 2026-10-05 v0.6.0 tag). It cannot load the LFM3
# GGUF. Selecting this package therefore also means selecting a model the
# old build understands; it is a compatibility path, not the default.
#
# Everything else -- the release archive, the flat-library layout, the
# wrapper for executable-directory backend discovery -- is the same as the
# primary package. See pkgs/llama-cpp-rpc for the long explanation.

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
  build = "b11429";
in
stdenv.mkDerivation {
  pname = "llama-cpp-rpc-legacy";
  version = "0.6.0-${build}";

  src = fetchurl {
    url = "https://github.com/ggml-org/llama.cpp/releases/download/${build}/llama-${build}-bin-ubuntu-vulkan-x64.tar.gz";
    hash = "sha256-YyxOmP66K5RAeiEw4xM+DDrvsOoatBM36SbYv6/dC3Q=";
  };

  nativeBuildInputs = [
    autoPatchelfHook
    makeWrapper
  ];

  buildInputs = [
    vulkan-loader
    openssl
    stdenv.cc.cc.lib
  ];

  installPhase = ''
    runHook preInstall

    mkdir -p "$out/libexec/llama-cpp" "$out/bin"
    cp -a ./. "$out/libexec/llama-cpp/"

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

  dontStrip = true;

  passthru = {
    rpcProtocolVersion = "7.0.0";
    upstreamTag = "v0.6.0";
    upstreamBuild = build;
    upstreamCommit = "d81235049384534c167caea52b85a694f6103d14";
  };

  meta = {
    description = "Prebuilt llama.cpp v0.6.0 release binaries (RPC protocol 7, for old peers)";
    homepage = "https://github.com/ggml-org/llama.cpp";
    license = lib.licenses.mit;
    platforms = [ "x86_64-linux" ];
    sourceProvenance = [ lib.sourceTypes.binaryNativeCode ];
    mainProgram = "llama-server";
  };
}
