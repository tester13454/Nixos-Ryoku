{ config, lib, pkgs, inputs, ... }:

{

  imports = [
    ./hardware-configuration.nix
  ];

  # F2FS is our root filesystem.
  # Make the F2FS kernel module available during early boot.
  boot.initrd.kernelModules = [ "f2fs" ];

  # Mount options for the F2FS root filesystem.
  fileSystems."/".options = [
    "noatime"
    "compress_algorithm=zstd:6"
    "compress_chksum"
  ];

  # UEFI bootloader
  boot.loader.systemd-boot.enable = true;
  boot.loader.efi.canTouchEfiVariables = true;

  # Networking
  networking.networkmanager.enable = true;

  # Display manager: SDDM with Ryoku's greeter theme (theme auto-configured
  # by programs.ryoku when sddm.enable is true).
  services.xserver.enable = true;
  services.displayManager.sddm = {
    enable = true;
    # Ryoku auto-configures the SDDM theme when enable is true.
    # SDDM runs on X11 and launches Hyprland as the Wayland session.
  };

  # Hermes Agent Configuration
  services.hermes-agent = {
    enable = true;
    addToSystemPackages = true;

    # Model settings
    settings = {
      provider = "nous-portal";
      model = "upstage/solar-pro4";
    };

    # API key location
    environmentFiles = [ "/etc/secrets/hermes.env" ];
  };

  # Printing (CUPS)
  services.printing.enable = true;

  # Polkit — provides the SUID pkexec wrapper (security.wrappers.pkexec)
  # required for applications to request administrative privileges.
  security.polkit.enable = true;
  security.polkit.enablePkexecWrapper = true;

  # Audio (PipeWire)
  security.rtkit.enable = true;
  services.pipewire = {
    enable = true;
    alsa.enable = true;
    alsa.support32Bit = true;
    pulse.enable = true;
  };

  # Zram compressed swap — modern zram-generator backend.
  # With a newer kernel, zstd gives excellent compression at high speed.
  services.zram-generator = {
    enable = true;
    settings = {
      "zram0" = {
        # Use up to 50% of total RAM for the compressed swap device.
        zram-size = "50 / 100 * ram";
        compression-algorithm = "zstd";
        swap-priority = 5;
      };
    };
  };

  # Early OOM killer — prevents system freezes when zram/swap fills up
  # by terminating the most memory-hungry processes before the kernel OOM.
  services.earlyoom.enable = true;

  # User account
  users.users.mst = {
    isNormalUser = true;
    extraGroups = [
      "wheel"
      "networkmanager"
      "hermes"
      "vboxusers"
      "kvm"
    ];
  };

  # Backwards compat for wiki snippet: also expose vboxusers group membership via extraGroups
  users.extraGroups.vboxusers.members = [ "mst" ];

  # Virtualization — Waydroid + Genymotion (VirtualBox backend)
  # Waydroid: LXC container for Android apps (requires Wayland — you run Hyprland, so OK)
  # https://wiki.nixos.org/wiki/Waydroid
  virtualisation.waydroid = {
    enable = true;
    # Kernel 6.18 lacks ip_tables; must use nftables variant. Also ensure firewall uses nft path.
    package = pkgs.waydroid-nftables;
  };
  # LXC is enabled automatically by waydroid module; firewall trustedInterfaces waydroid0 added automatically

  # Genymotion: Android emulator (ships its own QEMU + supports VirtualBox engine)
  # VirtualBox host enables /dev/vbox* and vboxnet0; required for Genymotion's VirtualBox hypervisor
  # https://wiki.nixos.org/wiki/VirtualBox
  virtualisation.virtualbox.host = {
    enable = true;
    # enableExtensionPack = true; # uncomment if you need USB2/3 passthrough (requires unfree, causes frequent rebuilds)
    # enableKvm = true; # experimental KVM backend — breaks host-only networking needed by Genymotion VirtualBox engine, so leave disabled
  };
  # Note: do NOT add `virtualbox` to environment.systemPackages when host.enable is true — it breaks driver access

  # Optional but recommended for Waydroid/Genymotion UX
  environment.systemPackages = with pkgs; [
    git
    vim
    wget
    curl
    pkgs.nur.repos.Ev357.helium

    # Waydroid + Genymotion
    genymotion          # unfree — allowed via nixpkgs.config.allowUnfree already true
    waydroid-helper     # GUI for host dir mounts + clipboard; also provides systemd units
    wl-clipboard        # clipboard sharing for Waydroid (wiki recommends)
  ];

  # systemd integration for waydroid-helper mounts (optional, from wiki Tips)
  systemd.packages = [ pkgs.waydroid-helper ];

  # AppImage support (needed for raw AppImages; provides FHS wrappers via appimageTools)
  programs.appimage = {
    enable = true;
    binfmt = true;
  };

  # Enable firmware where applicable
  hardware.enableRedistributableFirmware = true;

  # Graphics + Steam - hardware.graphics.enable32Bit is required for Steam's 32-bit libs
  # programs.steam.enable also auto-enables graphics + steam-hardware (controllers)
  hardware.graphics = {
    enable = true;
    enable32Bit = true; # Crucial for 32-bit Steam UI/OpenGL/Vulkan
  };

  programs.steam = {
    enable = true;
    remotePlay.openFirewall = true; # Open ports for Steam Remote Play
    dedicatedServer.openFirewall = true; # Open ports for Source Dedicated Server
    # localNetworkGameTransfers.openFirewall = true; # Uncomment for LAN game transfers
  };

  #Unfreepackages
  nixpkgs.config.allowUnfree = true;


  #Experimental Features
  nix.settings.experimental-features = [ "nix-command" "flakes" ];
  nix.settings.auto-optimise-store = true;

  # Garbage collection: run weekly, delete old generations
  nix.gc = {
    automatic = true;
    dates = "weekly";
    options = "--delete-older-than 7d";
  };


  # Don't change this after installation without understanding
  # the compatibility implications.
  system.stateVersion = "26.05";
}
