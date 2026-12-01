# Live desktop medium — boots straight into the Ryoku desktop (its niri
# session, per the Ryoku module) with the primary home applied by
# home-manager: no install, no password, no disk writes.
#
# This is a *separate machine*, not an import of hosts/nixos.nix. An installed
# system's fileSystems, swapfile, Limine and /etc/secrets do not exist on a
# squashfs stick, so those are forced off below. The desktop itself is the
# real thing: configuration.nix, ryoku.nix and home.nix are the same modules
# an install uses.
#
# Build:  nix build .#nixosConfigurations.live.config.system.build.isoImage
#         → result/iso/*.iso, then dd it to a stick.
{ config, lib, pkgs, modulesPath, ... }:

{
  imports = [
    ./live-hardware.nix
    # The stock live-medium base: iso-image.nix (squashfs root + tmpfs
    # overlay, EFI/BIOS boot scaffolding) plus installation-device.nix (the
    # nixos sshd account, hardware detection). The desktop is added on top.
    "${modulesPath}/installer/cd-dvd/installation-cd-base.nix"
  ];

  networking.hostName = "ryoku";
  networking.domain = null;

  # Name the image file directly: nixpkgs 26.05 renamed isoImage.isoBaseName
  # to image.baseName, and iso-image.nix still assigns image.baseName itself,
  # so setting the old name is now a duplicate definition.
  image.fileName = "ryoku-live.iso";
  # Stage 1 mounts the medium by label, so this must match what the kernel
  # sees. iso-image.nix asserts it stays within 32 characters.
  isoImage.volumeID = "RYOKU_LIVE";

  # The live session's account: host-identity.nix creates it (wheel,
  # networkmanager, input, …) from ryoku.host.username. Passwordless, because
  # there is nothing to authenticate against on a read-only medium and the
  # alternative is not being able to log in at all — the operator machine sets
  # its password at install time.
  ryoku.host.username = "live";
  users.users.live.initialHashedPassword = lib.mkForce "";
  security.sudo.wheelNeedsPassword = false;

  # Straight into the desktop. The session itself is left to Ryoku/its
  # compositor modules (niri.nix also claims displayManager.defaultSession at
  # the same priority, so naming one here would be a conflicting definition
  # rather than a default).
  services.displayManager.autoLogin = {
    enable = true;
    user = "live";
  };

  # The stick boots on unknown hardware: include both vendors' microcode and
  # the Intel media stack as well as mesa's AMD drivers. The Intel packages
  # are inert on an AMD card (libva autodetects iHD).
  myHost.liveMedia = true;
  myHost.gpuVendor = "intel";

  # --- installed-system defaults that cannot exist on a live medium --------
  # No disk: iso-image owns fileSystems, and a 16 GiB swapfile on squashfs
  # would abort activation.
  swapDevices = lib.mkForce [ ];
  # Writing EFI variables and installing a bootloader from a stick writes into
  # whatever firmware it happens to be plugged into.
  boot.loader.limine.enable = lib.mkForce false;
  boot.loader.efi.canTouchEfiVariables = lib.mkForce false;
  # iso-image.nix sets 10s so the boot menu is usable; configuration.nix sets
  # 3s for an installed system's Limine.
  boot.loader.timeout = lib.mkForce 10;
  # btrfs scrub against a squashfs root fails on every boot.
  services.btrfs.autoScrub.enable = lib.mkForce false;
  # Reads /etc/secrets/hermes.env, which a redistributable image must not carry.
  services.hermes-agent.enable = lib.mkForce false;

  # Ryoku points /etc/iwd/main.conf at /var/lib/ryoku/network/iwd.conf, which
  # only exists on an installed system (/var/lib is empty on a live medium).
  # The symlink itself is forced by configuration.nix, so rather than fight it,
  # make the target exist at boot — tmpfiles runs before iwd, so the link
  # resolves and wifi works on the stick as it does on an install.
  systemd.tmpfiles.rules = [
    "d /var/lib/ryoku/network 0755 root root -"
    "C /var/lib/ryoku/network/iwd.conf 0644 root root - ${
      pkgs.writeText "iwd-main.conf" ''
        [General]
        EnableNetworkConfiguration=true

        [Network]
        EnableIPv6=true
        NameResolvingService=systemd
      ''
    }"
  ];

  # Keep the medium useful as a rescue/install stick, not just a demo.
  environment.systemPackages = with pkgs; [
    git
    vim
    wget
    curl
    parted
    gptfdisk
    btrfs-progs
    dosfstools
  ];
}
