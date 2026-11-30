# BlissOS (Android-x86) VM with KVM + USB webcam passthrough for face-verification apps.
{
  config,
  lib,
  pkgs,
  ...
}: let
  cfg = config.my.features.blissos;
  stateDir = "/var/lib/blissos";
  launcher = pkgs.writeShellScriptBin "blissos-vm" ''
    set -euo pipefail
    STATE_DIR="${stateDir}"
    ISO="$STATE_DIR/blissos.iso"
    DISK="$STATE_DIR/blissos.qcow2"
    mkdir -p "$STATE_DIR"
    if [ ! -f "$DISK" ]; then
      echo "blissos-vm: creating 32G disk image at $DISK"
      ${pkgs.qemu}/bin/qemu-img create -f qcow2 "$DISK" 32G
    fi

    USB_ARGS=()
    if [ -n "''${BLISSOS_USB_VENDOR:-}" ] && [ -n "''${BLISSOS_USB_PRODUCT:-}" ]; then
      USB_ARGS+=(-device "usb-host,vendorid=$BLISSOS_USB_VENDOR,productid=$BLISSOS_USB_PRODUCT")
    else
      # Auto-detect a UVC webcam from lsusb (first match).
      while IFS= read -r line; do
        if echo "$line" | grep -qiE 'camera|webcam|uvc'; then
          vid="$(echo "$line" | sed -n 's/.*ID \([0-9a-fA-F]\{4\}\):\([0-9a-fA-F]\{4\}\).*/\1/p')"
          pid="$(echo "$line" | sed -n 's/.*ID \([0-9a-fA-F]\{4\}\):\([0-9a-fA-F]\{4\}\).*/\2/p')"
          if [ -n "$vid" ] && [ -n "$pid" ]; then
            USB_ARGS+=(-device "usb-host,vendorid=0x$vid,productid=0x$pid")
            echo "blissos-vm: passing through USB camera $vid:$pid"
            break
          fi
        fi
      done < <(${pkgs.usbutils}/bin/lsusb)
    fi
    if [ "''${#USB_ARGS[@]}" -eq 0 ]; then
      echo "blissos-vm: no USB camera auto-detected; set BLISSOS_USB_VENDOR/BLISSOS_USB_PRODUCT or plug a webcam" >&2
    fi

    BOOT_ARGS=()
    if [ -f "$ISO" ]; then
      BOOT_ARGS+=(-cdrom "$ISO" -boot d)
      echo "blissos-vm: booting from $ISO"
    else
      echo "blissos-vm: no ISO at $ISO; booting from disk (place BlissOS ISO there to (re)install)" >&2
    fi

    exec ${pkgs.qemu_kvm}/bin/qemu-system-x86_64 \
      -enable-kvm -m 4096 -smp 4 -cpu host \
      -drive "file=$DISK,format=qcow2,if=virtio" \
      "''${BOOT_ARGS[@]}" \
      -device virtio-gpu-pci -display gtk,gl=on \
      -device virtio-net-pci,netdev=net0 -netdev user,id=net0,hostfwd=tcp::5555-:5555 \
      -usb -device usb-tablet \
      "''${USB_ARGS[@]}"
  '';
in {
  config = lib.mkIf cfg {
    virtualisation.libvirtd = {
      enable = true;
      qemu = {
        package = pkgs.qemu_kvm;
        runAsRoot = true;
        swtpm.enable = true;
      };
    };

    programs.virt-manager.enable = true;

    # Primary user comes from the host identity (hosts/<name>.nix), not a
    # hardcoded account name, so the VM works on any machine.
    users.users.${config.ryoku.host.username}.extraGroups = [ "libvirtd" "kvm" ];

    environment.systemPackages = [
      pkgs.qemu_kvm
      pkgs.qemu
      pkgs.usbutils
      launcher
    ];
  };
}
