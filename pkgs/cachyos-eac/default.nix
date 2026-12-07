# CachyOS's prebuilt, CachyOS-signed boot chain for Easy Anti-Cheat Linux v2.
#
# Structural credit: this is adapted from nonetrix/nix-cachyos-kernel-eac
# (GPL-2.0), which proved the approach end to end on 2026-12-02: a binary
# repackaging of the Arch package `linux-cachyos-eac`, booted through the
# CachyOS-signed systemd-boot as its own firmware entry, with a NixOS-built
# initrd. Local changes: a sign helper for this machine's own boot chain, a
# setup-mode-aware key enrollment script, and this repo's comment style.
#
# Why a binary and not a kernel build: EAC Linux v2 only starts a protected
# game when the kernel *and* every module were signed with a key on Epic's
# well-known list. A kernel built here would be signed with this machine's
# key — the firmware would accept it, EAC would not. The CachyOS EAC kernel
# keeps the signatures CachyOS applied at build time; nothing in this
# package rebuilds, re-signs, strips or patches a signed file.
#
# The only addition is depmod metadata (modules.dep and friends), which the
# Arch package leaves to pacman and NixOS' initrd builder needs.
{
  callPackage,
  lib,
  pkgs,
  ...
}:
let
  sources = lib.importJSON ./version.json;

  # Imported directly rather than through callPackage: callPackage wraps the
  # result in its own `override`, which would shadow the kernel's passthru
  # override that NixOS' boot.kernelPackages relies on.
  kernel = import ./kernel.nix {
    inherit lib sources;
    inherit (pkgs)
      stdenvNoCC
      fetchurl
      zstd
      kmod
      ;
  };
  packages = callPackage ./packages.nix { inherit sources; };
  scripts = callPackage ./scripts.nix { inherit packages sources; };
in
{
  # The prebuilt, CachyOS-signed kernel. Not built from source on purpose.
  linux-cachyos-eac = kernel;

  # Shaped like the other linuxPackages-* entries, but without out-of-tree
  # modules: they cannot be built against this kernel and would not be signed.
  # `extend`, `kernelAtLeast`, `kernelOlder` and `stdenv` are what NixOS itself
  # reads from boot.kernelPackages.
  linuxPackages-cachyos-eac = lib.makeExtensible (self: {
    inherit kernel;
    inherit (pkgs) stdenv;
    kernelAtLeast = lib.versionAtLeast kernel.version;
    kernelOlder = lib.versionOlder kernel.version;
  });

  inherit (packages) systemd-boot-cachyos-signed cachyos-eac-signing-key;

  inherit (scripts)
    cachyos-eac-install
    cachyos-eac-boot-once
    cachyos-eac-verify
    cachyos-eac-enroll-db
    cachyos-eac-sign
    ;
}
