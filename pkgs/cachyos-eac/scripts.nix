# The EAC boot-chain helpers. Each is a writeShellApplication so its runtime
# inputs (sbsigntools, efibootmgr, sbctl, …) are on PATH without polluting the
# system profile further than the script itself.
#
# Adapted from nonetrix/nix-cachyos-kernel-eac (GPL-2.0); `cachyos-eac-sign`
# is local to this repo.
{
  lib,
  writeShellApplication,
  sbsigntool,
  systemd,
  efibootmgr,
  util-linux,
  coreutils,
  gnugrep,
  gnused,
  kmod,
  sbctl,
  mokutil,
  packages,
  sources,
}:
let
  bootEfi = "${packages.systemd-boot-cachyos-signed}/usr/lib/systemd/boot/efi/systemd-bootx64.efi.signed";
  caCrt = "${packages.cachyos-eac-signing-key}/usr/share/cachyos-eac/cachyos-eac-ca.crt";
  caDer = "${packages.cachyos-eac-signing-key}/usr/share/cachyos-eac/cachyos-eac-ca.der";

  mkScript =
    name: runtimeInputs: env: file:
    writeShellApplication {
      inherit name runtimeInputs;
      text =
        lib.concatStringsSep "\n" (
          lib.mapAttrsToList (key: value: "${key}=${lib.escapeShellArg value}") env
        )
        + "\n"
        + builtins.readFile file;
    };
in
{
  cachyos-eac-install = mkScript "cachyos-eac-install" [
    sbsigntool
    systemd
    efibootmgr
    util-linux
    coreutils
    gnugrep
  ] {
    CACHYOS_EAC_BOOT_EFI = bootEfi;
    CACHYOS_EAC_CA = caCrt;
  } ./scripts/install.sh;

  cachyos-eac-boot-once = mkScript "cachyos-eac-boot-once" [
    efibootmgr
    systemd
    coreutils
    gnused
    gnugrep
  ] { } ./scripts/boot-once.sh;

  cachyos-eac-verify = mkScript "cachyos-eac-verify" [
    sbsigntool
    systemd
    coreutils
    gnugrep
    kmod
    sbctl
    mokutil
  ] {
    CACHYOS_EAC_CA = caCrt;
    CACHYOS_EAC_MODDIR = sources.kernel.modDirVersion;
  } ./scripts/verify.sh;

  cachyos-eac-enroll-db = mkScript "cachyos-eac-enroll-db" [
    sbctl
    coreutils
  ] {
    CACHYOS_EAC_DB_CERT = caDer;
  } ./scripts/enroll-db.sh;

  # Sign this machine's OWN boot chain (Limine / NixOS kernels) with sbctl's
  # key. Never touches EFI/cachyos-eac: those files must keep exactly the
  # signature CachyOS applied.
  cachyos-eac-sign = mkScript "cachyos-eac-sign" [
    sbctl
    systemd
    coreutils
    gnugrep
  ] { } ./scripts/sign.sh;
}
