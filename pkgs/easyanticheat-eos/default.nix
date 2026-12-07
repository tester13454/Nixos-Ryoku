# Epic's Easy Anti-Cheat (EOS) launcher/service binary, packaged against the
# Nix store's systemd.
#
# Why this exists: on the first protected launch Epic asks systemd to install
# an anti-cheat service. On NixOS that step fails before the game starts with
#
#     Easy Anti-Cheat service installation failed with 13.
#
# which is exit 127 underneath: the helper Epic runs is an FHS binary linked
# against libsystemd.so.0, and NixOS has no /usr/lib/libsystemd.so.0, so the
# process the user manager starts cannot load its libraries. Nothing about
# Secure Boot or the kernel signature is involved at that point. Declaring the
# socket, the service and the tmpfiles entries here means EAC finds everything
# already installed and never needs to escalate out of the Proton sandbox.
#
# The binary is Epic's, shipped inside the game's EasyAntiCheat directory; it
# is not redistributed here. Pass its path as `src` (my.fortnite.eacSetupBinary).
#
# Mirrors the unit Epic's installer writes. EAC_MODE_SERVICE=1 is the switch
# that makes the binary act as the service rather than print its setup usage.
# Credit: the unit shape is from nonetrix/nix-cachyos-kernel-eac (GPL-2.0).
{
  stdenv,
  lib,
  autoPatchelfHook,
  systemd,
  src,
  uid ? "1000",
}:

stdenv.mkDerivation {
  pname = "easyanticheat-eos";
  version = "0.1.7";

  inherit src;

  dontUnpack = true;
  dontStrip = true;
  nativeBuildInputs = [ autoPatchelfHook ];
  buildInputs = [
    systemd
    stdenv.cc.cc.lib
  ];

  installPhase = ''
    runHook preInstall
    install -Dm755 "$src" "$out/bin/easyanticheat_eos"
    runHook postInstall
  '';

  passthru = {
    # Consumed by modules/fortnite-ready.nix to declare the units.
    inherit uid;
  };

  meta = {
    description = "Easy Anti-Cheat (Epic Online Services) service binary";
    homepage = "https://easy.ac";
    license = lib.licenses.unfreeRedistributable;
    platforms = [ "x86_64-linux" ];
    sourceProvenance = [ lib.sourceTypes.binaryNativeCode ];
  };
}
