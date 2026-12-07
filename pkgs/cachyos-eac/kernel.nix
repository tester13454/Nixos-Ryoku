# The prebuilt, CachyOS-signed `linux-cachyos-eac` kernel, presented in the
# shape NixOS expects from `boot.kernelPackages.kernel`.
#
# Adapted from nonetrix/nix-cachyos-kernel-eac (GPL-2.0). The package is
# unpacked as-is: the bzImage and every module keep the PE/PKCS#7 signature
# CachyOS applied at build time. Nothing here rebuilds, re-signs, strips or
# patches the kernel or its modules.
#
# `version.json` pins the exact Arch package (version + SRI hash); the CachyOS
# mirror rolls packages forward, so a stale pin fails the hash check instead of
# silently booting a different kernel. Update it with
# `pkgs/check-updates`-style probing of the mirror, or by hand.
{
  lib,
  stdenvNoCC,
  fetchurl,
  zstd,
  kmod,
  sources,
}:
let
  meta = sources.kernel;
  modDirVersion = meta.modDirVersion;
  # Version NixOS compares against, without any -rc suffix.
  baseVersion = lib.head (lib.splitString "-rc" meta.pkgver);
in
stdenvNoCC.mkDerivation (finalAttrs: {
  pname = meta.pkgname;
  version = meta.pkgver;

  src = fetchurl {
    inherit (meta) url hash;
  };

  nativeBuildInputs = [
    zstd
    kmod
  ];

  dontConfigure = true;
  dontBuild = true;
  dontFixup = true;
  dontStrip = true;
  dontPatchELF = true;
  dontPatchShebangs = true;

  unpackPhase = ''
    runHook preUnpack
    tar --zstd -xf "$src"
    runHook postUnpack
  '';

  installPhase = ''
    runHook preInstall

    mkdir -p $out/lib/modules
    cp -a "usr/lib/modules/${modDirVersion}" "$out/lib/modules/"

    # The Arch package relies on pacman to run depmod at install time. Generate
    # the dependency metadata here; only new index files are written next to the
    # modules, the .ko.zst files themselves are untouched.
    depmod -b "$out" "${modDirVersion}"

    # NixOS looks for the kernel image at $out/bzImage (boot.loader.kernelFile).
    ln -s "lib/modules/${modDirVersion}/vmlinuz" "$out/bzImage"

    runHook postInstall
  '';

  # `boot.kernelPackages` is massaged by NixOS with `kernelPackages.extend` and
  # `kernel.override`, so the kernel has to answer to both. Overriding a
  # prebuilt signed kernel is meaningless: it would either rebuild it (losing
  # the signature) or silently ignore the request, so refuse instead.
  passthru = {
    inherit modDirVersion;
    isEacBinaryKernel = true;
    inherit (meta) pkgver pkgrel;

    # Name of the kernel image inside $out, as NixOS' bootloader code expects.
    target = "bzImage";

    # NixOS' initrd builder and several modules address the module tree as
    # `kernel.modules`; for a prebuilt kernel that is this same store path.
    modules = finalAttrs.finalPackage;

    # Version helpers NixOS reads straight off the kernel (e.g. btrfs.nix).
    inherit baseVersion;
    kernelOlder = lib.versionOlder baseVersion;
    kernelAtLeast = lib.versionAtLeast baseVersion;

    # x86_64 has no device trees; NixOS' hardware.deviceTree reads this.
    buildDTBs = false;

    # NixOS reads kernel feature flags here instead of probing the config (which
    # a binary package cannot provide at evaluation time). These are nixpkgs'
    # x86_64 defaults, and all three are true in the shipped config:
    # CONFIG_EFI_STUB=y, CONFIG_IP_NF_MATCH_RPFILTER=m, CONFIG_IA32_EMULATION=y.
    features = {
      efiBootStub = true;
      netfilterRPFilter = true;
      ia32Emulation = true;
    };

    # The kernel's own configuration, extracted from the signed image with
    # scripts/extract-ikconfig. NixOS reads it for sysctl defaults
    # (mmap_rnd_bits) and for a few capability checks.
    configfile = ./kernel-config;

    # NixOS reads kernel.config as a helper set, not a plain attrset.
    config = rec {
      _config = builtins.listToAttrs (
        lib.concatMap (
          line:
          let
            match = builtins.match "CONFIG_([^=]+)=(.*)" line;
          in
          lib.optional (match != null) (
            lib.nameValuePair (builtins.elemAt match 0) (builtins.elemAt match 1)
          )
        ) (lib.splitString "\n" (builtins.readFile ./kernel-config))
      );
      isSet = attr: _config ? ${attr};
      getValue = attr: _config.${attr} or null;
      isYes = attr: getValue attr == "y";
      isNo = attr: getValue attr == "n";
      isModule = attr: getValue attr == "m";
      isEnabled = attr: isModule attr || isYes attr;
      isDisabled = attr: !(isSet attr) || isNo attr;
    };
    override =
      args:
      if (args.kernelPatches or [ ]) != [ ] then
        throw ''
          linux-cachyos-eac is a prebuilt, CachyOS-signed binary kernel and cannot
          take kernelPatches. boot.kernelPatches must be empty for the EAC boot
          entry; a rebuilt kernel would not pass Easy Anti-Cheat.
        ''
      else
        finalAttrs.finalPackage;
  };

  meta = {
    description = "CachyOS Linux kernel configured for Easy Anti-Cheat Linux v2 (prebuilt, CachyOS-signed)";
    homepage = "https://github.com/CachyOS/linux-cachyos";
    license = lib.licenses.gpl2Only;
    platforms = [ "x86_64-linux" ];
    sourceProvenance = [ lib.sourceTypes.binaryNativeCode ];
    # The value of this package is that it is signed; rebuilding it is pointless.
    broken = false;
  };
})
