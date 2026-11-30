# Hardware file for the live desktop medium (hosts/live.nix).
#
# Deliberately empty of disks. `hosts/*.nix` files are only valid machines
# when paired with a real `nixos-generate-config` output; a live medium has
# no installation, so fileSystems, swap and the microcode defaults are all
# owned elsewhere:
#   * fileSystems — `installer/cd-dvd/iso-image.nix` (squashfs root,
#     tmpfs overlay, /nix/store from the ISO)
#   * swap         — none (nothing on the medium is swappable; zram covers it)
#   * microcode    — modules/host-identity.nix, which enables BOTH vendors
#                    for the live host (see hosts/live.nix)
#
# The *-hardware.nix suffix keeps this file OUT of host discovery (see
# parts/hosts.nix) — it is imported by hosts/live.nix, not a machine.
{ lib, ... }:

{
  # No kvm-amd/kvm-intel here: a failed modprobe fails
  # systemd-modules-load.service, and one stick has to boot on either vendor.
  boot.kernelModules = [ ];
  boot.initrd.kernelModules = [ ];
  boot.extraModulePackages = [ ];

  # Storage, input and virtio (the stick must also boot in a VM). i915 and
  # amdgpu are listed so the KMS driver is in the initrd and the logo/session
  # come up on Intel iGPUs and AMD cards alike.
  boot.initrd.availableKernelModules = [
    "xhci_pci"
    "ahci"
    "nvme"
    "usbhid"
    "usb_storage"
    "sd_mod"
    "sdhci_pci"
    "vmd"
    "i915"
    "amdgpu"
    "virtio_blk"
    "virtio_pci"
    "virtio_net"
    "virtio_console"
    "9p"
    "9pnet_virtio"
  ];

  # parts/hosts.nix passes system = null and lets the hardware file decide.
  nixpkgs.hostPlatform = lib.mkDefault "x86_64-linux";
}
