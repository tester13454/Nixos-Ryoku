# pkgs/t3code — T3 Code CLI (v0.1.2), the open-source control plane for
# coding agents that orchestrates Claude Code, Codex, OpenCode, Cursor,
# Grok and Antigravity from one surface.
#
# Upstream publishes a PREBUILT release tarball per platform
# (t3-<version>-linux-x64.tar.gz, checksum in the release's SHA256SUMS).
# We install that binary as-is (patchelf only swaps the interpreter for the
# nix store glibc) instead of rebuilding the project from source.
{ lib, stdenv, fetchurl, patchelf, alsa-lib, glib }:

stdenv.mkDerivation rec {
  pname = "t3code";
  version = "0.1.2";

  src = fetchurl {
    url = "https://github.com/pingdotgg/t3code/releases/download/v${version}/t3-${version}-linux-x64.tar.gz";
    hash = "sha256-eu1iXLlhk43xdMGgZ8DwUjU2CUC1PogqFkMSa3VNoWw=";
  };

  sourceRoot = "t3-${version}-linux-x64";

  nativeBuildInputs = [ patchelf ];

  dontStrip = true;

  # Runtime libs the agent binary and its native sidecars resolve from the
  # nix store (C runtime + audio).
  buildInputs = [
    alsa-lib
    glib
  ];

  installPhase = ''
    runHook preInstall
    mkdir -p $out/bin
    cp t3 $out/bin/t3
    cp -r client node_modules resource-monitor $out/
    patchelf --set-interpreter "$(cat $NIX_CC/nix-support/dynamic-linker)" \
      --set-rpath "${lib.makeLibraryPath [ stdenv.cc.cc.lib ]}" \
      $out/bin/t3 \
      $out/resource-monitor/linux-x64/t3-resource-monitor
    runHook postInstall
  '';

  meta = with lib; {
    description = "Open-source control plane for coding agents: orchestrate Claude Code, Codex, OpenCode, Cursor, Grok and Antigravity";
    homepage = "https://t3.codes";
    license = licenses.mit;
    platforms = [ "x86_64-linux" ];
    mainProgram = "t3";
  };
}
