# ~/nixos/modules/waydroid-extras.nix — Waydroid ARM translation + extras.
#
# Goal: run ARM-only apps (e.g. Instagram) on x86_64 + Widevine L3 + SmartDock,
# with clipboard/camera/mic passthrough working.
#
# Host context (verified 2026-10-10): AMD Ryzen 5 5600G -> libndk preferred
# (libhoudini = Intel fallback; never install both at once), Android 13 /
# SDK 33 GAPPS MAINLINE image, Hyprland native Wayland, PipeWire-pulse audio
# (mic already works — no audio changes here), C920 on /dev/video0,1 +
# OBS virtual cam on /dev/video2 with ro.hardware.camera=v4l2.
#
# IMPORTANT NixOS caveat: casualsnek/waydroid_script injects binaries
# imperatively into /var/lib/waydroid/overlay (overlayfs upperdir). That
# state survives `nixos-rebuild` but is WIPED by `waydroid init -f` and must
# be re-installed after system/vendor OTA image updates. This module therefore
# provides (a) the script's hard dependencies declaratively (lzip, python3,
# git) and (b) an idempotent `waydroid-extras-install` wrapper. It does NOT
# try to bake the proprietary blobs into the store.
#
# After rebuild:
#   waydroid-extras-install [11|13]   # default 13; clones/updates
#                                     # ~/waydroid_script, builds venv,
#                                     # installs libndk + widevine + smartdock
#   sudo waydroid shell -- getprop ro.dalvik.vm.native.bridge
#                                     # expect: libndk_translation.so
# After any `waydroid init -f` or OTA image update, re-run the wrapper.
{ config, lib, pkgs, ... }:

{
  environment.systemPackages = with pkgs; [
    lzip # hard requirement of waydroid_script (archive extraction)
    python3 # venv host for waydroid_script (never --break-system-packages)
    git # to clone waydroid_script
    v4l-utils # v4l2-ctl --list-devices for camera passthrough debugging
    # wl-clipboard + waydroid-helper are already in configuration.nix;
    # listed here via the wrapper's PATH only, not duplicated.

    # Idempotent installer wrapper for the proprietary extras.
    (writeShellScriptBin "waydroid-extras-install" ''
      set -euo pipefail
      ANDROID_VERSION="''${1:-13}"
      SCRIPT_DIR="$HOME/waydroid_script"
      if [ ! -d "$SCRIPT_DIR" ]; then
        ${git}/bin/git clone https://github.com/casualsnek/waydroid_script "$SCRIPT_DIR"
      else
        ${git}/bin/git -C "$SCRIPT_DIR" pull --ff-only || true
      fi
      cd "$SCRIPT_DIR"
      if [ ! -d venv ]; then
        ${python3}/bin/python3 -m venv venv
      fi
      venv/bin/pip install -r requirements.txt
      echo "==> Installing libndk + widevine + smartdock for Android $ANDROID_VERSION ..."
      sudo venv/bin/python3 main.py -a "$ANDROID_VERSION" install libndk widevine smartdock
      echo "==> Restarting waydroid-container ..."
      sudo systemctl restart waydroid-container
      echo "==> Verify with:"
      echo "    sudo waydroid shell -- getprop ro.dalvik.vm.native.bridge"
      echo "    (expect libndk_translation.so; lifecycle: re-run after OTA/init -f)"
    '')
  ];
}
