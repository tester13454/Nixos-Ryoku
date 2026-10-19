# Template hardware file for a new machine. DO NOT USE AS-IS: every
# /dev/disk/by-uuid below is a placeholder. Generate the real one with:
#
#   sudo nixos-generate-config --show-hardware-config > hosts/<name>-hardware.nix
#
# then point hosts/<name>.nix at it (replace the ./generic-hardware.nix
# import). scripts/setup.sh does both steps for you.
#
# The *-hardware.nix suffix is the discovery convention: parts/hosts.nix
# auto-discovers every OTHER hosts/*.nix as a machine and skips files
# matching *-hardware.nix.
#
# Layout notes (must match configuration.nix assumptions, or override them
# in hosts/<name>.nix):
#   /boot      vfat EFI mount (boot.loader.efi.efiSysMountPoint, default "/boot")
#   /          btrfs subvol=@            (+ @nix, @swap, @snapshots siblings)
#   /swap      btrfs subvol=@swap nodatacow (hosts the /swap/swapfile;
#              without it, set `swapDevices = lib.mkForce [ ];` in hosts/<name>.nix)
#   /mnt/data  OPTIONAL btrfs (autoScrub + btrbk follow it automatically;
#              absent = backups silently skipped, boot unaffected)
{ config, lib, pkgs, modulesPath, ... }:

{
  imports =
    [ (modulesPath + "/installer/scan/not-detected.nix")
    ];

  # Fail-fast: placeholder UUIDs must never reach a real build. scripts/setup.sh
  # replaces this file with generated output, but the assertion catches a
  # hand-copied template before nixos-rebuild does something confusing.
  assertions =
    let
      placeholderMounts = lib.filterAttrs
        (_: fs: lib.hasInfix "CHANGE-ME" fs.device)
        config.fileSystems;
    in
    [
      {
        assertion = placeholderMounts == { };
        message = "hosts/hardware-generic.nix: placeholder disk UUIDs still present for ${lib.concatStringsSep ", " (lib.attrNames placeholderMounts)} — generate a real hardware file with scripts/setup.sh or nixos-generate-config.";
      }
    ];

  boot.initrd.availableKernelModules = [ "xhci_pci" "ahci" "nvme" "usbhid" "usb_storage" "sd_mod" ];
  boot.initrd.kernelModules = [ ];
  # AMD example. Intel machines: [ "kvm-intel" ] (setup.sh fixes this up
  # automatically from the generated config).
  boot.kernelModules = [ "kvm-amd" ];
  boot.extraModulePackages = [ ];

  fileSystems."/" =
    { device = "/dev/disk/by-uuid/CHANGE-ME-ROOT";
      fsType = "btrfs";
      options = [ "subvol=@" "compress=zstd:3" "noatime" ];
      neededForBoot = true;
    };

  fileSystems."/nix" =
    { device = "/dev/disk/by-uuid/CHANGE-ME-ROOT";
      fsType = "btrfs";
      options = [ "subvol=@nix" "compress=zstd:3" "noatime" ];
      neededForBoot = true;
    };

  fileSystems."/swap" =
    { device = "/dev/disk/by-uuid/CHANGE-ME-ROOT";
      fsType = "btrfs";
      options = [ "subvol=@swap" "nodatacow" "noatime" ];
    };

  fileSystems."/.snapshots" =
    { device = "/dev/disk/by-uuid/CHANGE-ME-ROOT";
      fsType = "btrfs";
      options = [ "subvol=@snapshots" "noatime" ];
    };

  fileSystems."/boot" =
    { device = "/dev/disk/by-uuid/CHANGE-ME-BOOT";
      fsType = "vfat";
      options = [ "fmask=0022" "dmask=0022" ];
    };

  fileSystems."/home" =
    { device = "/dev/disk/by-uuid/CHANGE-ME-HOME";
      fsType = "btrfs";
      options = [ "subvol=@home" "compress=zstd:3" "noatime" ];
    };

  fileSystems."/home-snapshots" =
    { device = "/dev/disk/by-uuid/CHANGE-ME-HOME";
      fsType = "btrfs";
      options = [ "subvol=@snapshots" "noatime" ];
    };

  # Optional: omit this whole block if the machine has no data disk.
  # fileSystems."/mnt/data" =
  #   { device = "/dev/disk/by-uuid/CHANGE-ME-DATA";
  #     fsType = "btrfs";
  #     options = [ "subvol=@data" "compress=zstd:3" "noatime" "nofail" "x-gvfs-show" ];
  #   };

  swapDevices = [ ];

  nixpkgs.hostPlatform = lib.mkDefault "x86_64-linux";
  hardware.cpu.amd.updateMicrocode = lib.mkDefault config.hardware.enableRedistributableFirmware;
}
