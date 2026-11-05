# omp (oh-my-pi) — terminal coding agent harness used by the repair agent.
#
# Pinned upstream release binary. The core ships as one bun-compiled
# single executable: it locates its embedded blob by reading its own
# ELF image, so ANY ELF rewrite (autoPatchelfHook, and even plain
# `patchelf --set-interpreter`) silently degrades it into the bare bun
# CLI — verified: patched build prints `bun 1.4.4`, the pristine file
# prints `omp/18.13.1` under both glibc 2.42 and 2.44 loaders. The
# fix is to not touch the ELF at all (dontStrip/dontPatchELF: even
# stdenv's fixup-phase strip corrupts the blob — measured byte deltas) —
# ship it unmodified and exec it
# through the build-time glibc loader with a tiny launcher (NixOS's
# /lib64 is a musl stub, so a direct entry -- let alone the PT_INTERP
# string — could not be relied on anyway). Version-pinned like every
# other channel — a mutable :latest would make repairs
# non-reproducible.
{
  lib,
  stdenv,
  fetchurl,
}:
stdenv.mkDerivation {
  pname = "omp";
  version = "18.13.1";

  src = fetchurl {
    url = "https://github.com/can1357/oh-my-pi/releases/download/v18.13.1/omp-linux-x64";
    hash = "sha256-7ilhx9oC5RSiR17pWML9hdur9NCQeUm6UCLtspUfhLU=";
  };

  dontUnpack = true;
  dontConfigure = true;
  dontBuild = true;
  dontStrip = true;
  dontPatchELF = true;

  installPhase = ''
    runHook preInstall
    install -Dm0555 $src $out/libexec/omp
    loader="$(cat $NIX_CC/nix-support/dynamic-linker)"
    mkdir -p $out/bin
    cat > $out/bin/omp <<EOF
#!/bin/sh
exec "$loader" "$out/libexec/omp" "\$@"
EOF
    chmod 0555 $out/bin/omp
    runHook postInstall
  '';

  meta = with lib; {
    description = "oh-my-pi: terminal coding agent (headless --print mode, yolo + deny-pattern approvals, local ollama provider)";
    homepage = "https://omp.sh";
    license = licenses.mit;
    mainProgram = "omp";
    platforms = [ "x86_64-linux" ];
  };
}
