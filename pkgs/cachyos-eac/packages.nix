# Companion packages from the CachyOS binary repository that make up the EAC
# boot chain. They are unpacked verbatim; both are signed by the CachyOS EAC CA.
#
# Adapted from nonetrix/nix-cachyos-kernel-eac (GPL-2.0).
{
  lib,
  stdenvNoCC,
  fetchurl,
  zstd,
  sources,
}:
let
  unpackPackage =
    meta:
    stdenvNoCC.mkDerivation {
      pname = meta.pkgname;
      version = meta.pkgver;

      src = fetchurl {
        inherit (meta) url hash;
      };

      nativeBuildInputs = [ zstd ];

      dontConfigure = true;
      dontBuild = true;
      dontFixup = true;
      dontStrip = true;

      unpackPhase = ''
        runHook preUnpack
        tar --zstd -xf "$src"
        runHook postUnpack
      '';

      installPhase = ''
        runHook preInstall
        mkdir -p "$out"
        cp -a usr "$out/"
        runHook postInstall
      '';

      meta = {
        description = "${meta.pkgname} (prebuilt, CachyOS-signed)";
        homepage = "https://github.com/CachyOS/linux-cachyos";
        license = lib.licenses.gpl2Only;
        platforms = [ "x86_64-linux" ];
        sourceProvenance = [ lib.sourceTypes.binaryNativeCode ];
      };
    };
in
{
  # /usr/lib/systemd/boot/efi/systemd-bootx64.efi.signed
  systemd-boot-cachyos-signed = unpackPackage sources.systemdBoot;

  # /usr/share/cachyos-eac/cachyos-eac-ca.{crt,der}
  # /var/lib/sbctl/keys/custom/db/cachyos-eac-ca.der
  cachyos-eac-signing-key = unpackPackage sources.signingKey;
}
