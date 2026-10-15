# Waydroid ARM translation + extras.
{ config, lib, pkgs, ... }:
{
  config = lib.mkIf config.my.features.waydroid {
    environment.systemPackages = with pkgs; [
      lzip
      python3
      git
      v4l-utils

      # Idempotent installer for libndk/widevine/smartdock.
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
  };
}
