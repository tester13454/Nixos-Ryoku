# Prebuilt ONNX Runtime with the AMD MIGraphX execution provider.
#
# WHY THIS EXISTS
# nixpkgs' `onnxruntime` exposes a `rocmSupport` flag which sets
# onnxruntime_USE_MIGRAPHX=ON, but nixpkgs CI does not build that variant, so
# cache.nixos.org has no substitute for it — `rocmSupport = true` means a
# multi-hour local compile of onnxruntime (HIP kernels + LTO) on every machine.
#
# This package wraps AMD's official prebuilt ROCm tarball instead, which turns
# that compile into a ~10 MB download. The tarball is published by the same
# maintainer who owns the `onnxruntime-rocm` / `onnxruntime-migraphx` PyPI
# packages, and its binary matches the ROCm sonames nixpkgs already ships
# (libmigraphx_c.so.3, libamdhip64.so.7), so it only needs its RPATH pointed at
# the Nix store copy of ROCm.
#
# USED BY modules/obs.nix so obs-backgroundremoval can run inference on AMD GPUs.
{ lib
, stdenv
, fetchurl
, patchelf

, onnxruntime
, rocmPackages
}:

stdenv.mkDerivation rec {
  pname = "onnxruntime-rocm-prebuilt";
  version = "1.27.0";

  src = fetchurl {
    url = "https://github.com/Looong01/onnxruntime-rocm-build/releases/download/v${version}/onnxruntime-linux-x64-rocm-${version}.tgz";
    # GitHub release metadata lists this asset as
    # sha256:d3b1b1026ba064e51c1dcd1eac1ccf10e40916e537d9e1625ad51d369c6a60eb
    # (hex, as printed by `sha256sum`); the SRI form of that same digest is below.
    hash = "sha256-07GxAmugZOUcHc0erBzPEOQJFuU32eFiWtUdNpxqYOs=";
  };

  # The release ships an INCOMPLETE header set: include/onnxruntime_c_api.h
  # unconditionally does `#include "onnxruntime_ep_c_api.h"` (line 8648) but
  # that file is absent from the tarball, so nothing can compile against it.
  # Lift the one missing header from nixpkgs' pinned ORT source. Both trees
  # declare ORT_API_VERSION 27, and the header only pulls in
  # onnxruntime_c_api.h itself, so there is no further cascade.
  epCApiHeader = "${onnxruntime.src}/include/onnxruntime/core/session/onnxruntime_ep_c_api.h";

  nativeBuildInputs = [ patchelf ];

  dontConfigure = true;
  dontBuild = true;

  installPhase = ''
    runHook preInstall

    mkdir -p $out/lib $out/include/onnxruntime

    cp -r lib/. $out/lib/

    # The tarball lays headers out flat (include/*.h, include/core/...), but
    # lib/cmake/onnxruntime/onnxruntimeTargets.cmake advertises
    # INTERFACE_INCLUDE_DIRECTORIES="''${_IMPORT_PREFIX}/include/onnxruntime" and
    # the headers reference each other as <onnxruntime/core/...>. Rebuild the
    # expected include/onnxruntime/ tree so find_package(onnxruntime CONFIG)
    # works unmodified.
    cp include/*.h $out/include/onnxruntime/
    cp -r include/core $out/include/onnxruntime/core
    cp ${epCApiHeader} $out/include/onnxruntime/onnxruntime_ep_c_api.h

    # pkg-config fallback: the shipped .pc hardcodes prefix=/usr/local.
    substituteInPlace $out/lib/pkgconfig/libonnxruntime.pc \
      --replace prefix=/usr/local "prefix=$out"
    # It also names itself libonnxruntime.pc while consumers ask pkg-config for
    # "onnxruntime"; provide that name too so the fallback path in
    # obs-backgroundremoval's CMakeLists resolves.
    cp $out/lib/pkgconfig/libonnxruntime.pc $out/lib/pkgconfig/onnxruntime.pc

    # Repoint the MIGraphX provider at nixpkgs' ROCm. Only two DT_NEEDED
    # entries are unresolvable out of the box; both exist in nixpkgs' ROCm with
    # identical sonames (libmigraphx_c.so.3, libamdhip64.so.7). Everything else
    # (libLLVM, abseil, protobuf, fmt, glog, gflags, libdrm, X11) resolves
    # transitively through the embedded RPATHs of those two — verified with ldd,
    # which is why rocmPackages.llvm is not listed (it is an attrset, not a
    # derivation, and unnecessary anyway).
    #
    # This MUST run here rather than in postFixup: `dontFixup = true` below
    # disables the whole fixup phase chain including postFixup, which would
    # silently leave the RPATH pointing at /opt/rocm-7.2.4 and make the EP fail
    # to dlopen at runtime.
    patchelf --set-rpath ${lib.makeLibraryPath [
      rocmPackages.migraphx
      rocmPackages.clr
      rocmPackages.rocm-runtime
      rocmPackages.rocm-comgr
    ]} $out/lib/libonnxruntime_providers_migraphx.so
    # `ldd` on this file will still report libstdc++.so.6 as "not found", and
    # that is expected: the EP is dlopen()'d rather than linked, so it takes
    # libstdc++ from the already-loaded host process. OBS's plugin is itself a
    # C++ shared object, so libstdc++ is always present when the EP loads. This
    # is the same arrangement nixpkgs uses for every dlopen'd OBS plugin.

    chmod -R u+w $out
    runHook postInstall
  '';

  # The plugin dlopen()s this EP by soname at runtime rather than linking it,
  # so it is intentionally NOT a DT_NEEDED of the plugin. Disabling the fixup
  # chain also stops autoPatchelf from rewriting the untouched libs.
  dontFixup = true;
  dontPatchELF = true;

  strictDeps = true;

  passthru = {
    inherit (rocmPackages) migraphx;
    # Consumers (obs-backgroundremoval) only need the plugin .so to resolve.
    inherit (rocmPackages) clr;
  };

  meta = {
    description = "ONNX Runtime with the AMD MIGraphX execution provider (prebuilt)";
    homepage = "https://github.com/Looong01/onnxruntime-rocm-build";
    license = lib.licenses.mit;
    platforms = lib.platforms.linux;
  };
}
