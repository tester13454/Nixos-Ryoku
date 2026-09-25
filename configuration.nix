{ config, lib, pkgs, inputs, ... }:

{

  imports = [
    ./hardware-configuration.nix
    ./modules/vader3-pro.nix
    ./modules/bedrock.nix
    ./modules/gaming.nix
    ./modules/wallpaper-engine.nix
    ./modules/host-identity.nix
    ./modules/languagetool.nix
  ];

  # Wallpaper Engine scenes via ryogami's native provider.
  programs.wallpaper-engine.enable = true;

  # F2FS is our root filesystem.
  # Make the F2FS kernel module available during early boot.
  boot.initrd.kernelModules = [ "f2fs" ];

  # Mount options for the F2FS root filesystem.
  fileSystems."/".options = [
    "noatime"
    "compress_algorithm=zstd:6"
    "compress_chksum"
  ];

  # Bootloader — Limine (ESP on /boot is left in place, never reformatted).
  # Old Arch Limine entries (root=UUID=93a6… subvol=@) die with the btrfs wipe by design.
  # Ryoku theming copied from /boot/limine.conf (backed up to files/limine-ryoku-backup.conf).
  boot.loader.systemd-boot.enable = false;
  boot.loader.grub.enable = false;
  boot.loader.efi.canTouchEfiVariables = true;
  boot.loader.efi.efiSysMountPoint = "/boot";
  boot.loader.timeout = 3;
  boot.loader.limine = {
    enable = true;
    efiSupport = true;
    biosSupport = false;
    maxGenerations = 10;
    extraConfig = ''
      remember_last_entry: yes
      interface_branding: Ryoku Bootloader
      interface_branding_color: C75D2B
      interface_help_color: C75D2B
      hash_mismatch_panic: no
      term_background: 060607
      backdrop: 060607
      term_palette: 060607;EAE2D5;C75D2B;3A3630;88A57D;C75D2B;8C857A;EAE2D5
      term_palette_bright: 141210;EAE2D5;C75D2B;3A3630;88A57D;C75D2B;8C857A;EAE2D5
      term_foreground: EAE2D5
      term_foreground_bright: EAE2D5
      term_background_bright: 141210
    '';
  };

  # Networking
  networking.networkmanager.enable = true;

  # Cloudflare WARP — Zero Trust client daemon (warp-svc + warp-cli)
  # Package is in packages.nix (home.packages); service is required for connectivity.
  # After rebuild: warp-cli registration new <token>  OR  warp-cli register, then warp-cli connect
  services.cloudflare-warp.enable = true;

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
  services.printing = {
  enable = true;
  drivers = [ pkgs.gutenprint pkgs.hplip pkgs.brlaser ]; # add drivers for your printer brand
};

services.avahi = {
  enable = true;
  nssmdns4 = true;
  openFirewall = true;
};

  # Polkit — provides the SUID pkexec wrapper (security.wrappers.pkexec)
  # required for applications to request administrative privileges.
  # The graphical prompt is Ryoku shell's own bar popdown: the ryoku-shell
  # daemon is the PolicyKit1 agent (RYOKU_POLKIT_AGENT=1) and streams prompts
  # to the shell island. Do NOT install a second agent (hyprpolkitagent etc.):
  # polkit allows a single agent per session and a second one steals the slot.
  # NOTE: every `nixos-rebuild switch` restarts polkit.service, which wipes
  # in-memory agent registrations. ryoku-polkit-watchdog (below) re-registers
  # the shell agent automatically after each restart. Fixed 2026-09-24.
  security.polkit.enable = true;
  security.polkit.enablePkexecWrapper = true;

  # Watchdog: re-register Ryoku's bar-popdown polkit agent after polkitd
  # restarts (every nixos-rebuild switch wipes the in-memory registration).
  # Single source: files/ryoku-polkit-watchdog.sh (also used pre-rebuild via
  # ~/.config/systemd/user unit until this lands).
  systemd.user.services.ryoku-polkit-watchdog = {
    description = "Re-register Ryoku shell polkit agent after polkitd restarts";
    wantedBy = [ "graphical-session.target" ];
    wants = [ "graphical-session.target" ];
    after = [ "graphical-session.target" "ryoku-shell.service" ];
    path = [ pkgs.systemd ];
    serviceConfig = {
      Type = "simple";
      ExecStart = "${pkgs.writeShellScript "ryoku-polkit-watchdog" (builtins.readFile ./files/ryoku-polkit-watchdog.sh)}";
      Restart = "on-failure";
      RestartSec = 5;
    };
  };

  # Audio (PipeWire)
  security.rtkit.enable = true;
  services.pipewire = {
    enable = true;
    alsa.enable = true;
    alsa.support32Bit = true;
    pulse.enable = true;
  };

  # Memory: zram (fast, in-RAM) + disk swapfile (fallback). Wiki: use one of zram/zswap, not both.
  # Ports the old Arch recipe: zram ram/2 pri 100 + swapfile + swappiness 180.
  # NOTE: zramSwap.enable=true already pulls in services.zram-generator — do NOT set it here (conflicts).
  boot.zswap.enable = false;

  zramSwap = {
    enable = true;
    algorithm = "zstd";
    memoryPercent = 50;
    priority = 100;
  };

  swapDevices = [
    {
      device = "/var/lib/swapfile";
      size = 16 * 1024;
      priority = 10;
    }
  ];

  # ArchWiki Zram tuning: swap early to compressed RAM, reclaim promptly.
  boot.kernel.sysctl = {
    "vm.swappiness" = 180;
    "vm.vfs_cache_pressure" = 50;
    "vm.watermark_boost_factor" = 0;
    "vm.watermark_scale_factor" = 125;
    "vm.page-cluster" = 0;
  };

  # Pressure-aware kills on all slices (was user-slices only). /tmp stays on disk:
  # tmpfs /tmp would steal RAM during Nix builds and worsen OOM.
  boot.tmp.useTmpfs = false;
  boot.tmp.cleanOnBoot = true;
  services.journald.settings.Journal.SystemMaxUse = "1G";
  systemd.oomd = {
    enable = true;
    enableRootSlice = true;
    enableSystemSlice = true;
    enableUserSlices = true;
  };
  services.earlyoom.enable = false;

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

  # Containers — Cobalt backend for TT-Offline (was: manual `podman run` on Arch).
  # Podman backend (NixOS default since 22.05): daemonless, each container is
  # its own systemd service (`podman-cobalt.service`), smaller attack surface
  # than Docker's central root daemon. Rootful (default) avoids the known
  # 25.05 rootless oci-container `protocol` startup bugs + linger/uid setup.
  # Port bound to localhost only — Cobalt never needs LAN exposure.
  # After rebuild: `sudo podman ps`, `sudo podman logs cobalt`, `curl http://localhost:9000/`
  # NOTE: Docker daemon is enabled elsewhere in this flake (ryoku module) and
  # stays as-is per owner decision. dockerCompat must remain false: it asserts
  # against virtualisation.docker.enable and would fail evaluation.
  # Use `podman` for Cobalt, `docker` for everything else — both daemons coexist.
  virtualisation.podman = {
    enable = true;
    dockerCompat = false;
    defaultNetwork.settings.dns_enabled = true;
  };
  virtualisation.oci-containers = {
    backend = "podman";
    containers.cobalt = {
      image = "ghcr.io/imputnet/cobalt:latest";
      ports = [ "127.0.0.1:9000:9000" ];
      # NOTE: no `--restart` flag here — the module generates `podman run --rm`
      # and systemd already restarts the service on failure. The two conflict
      # (exit 125: "--rm conflicts with --restart").
      # Cobalt 7+ refuses to start without API_URL (its public base URL).
      environment = {
        API_URL = "http://localhost:9000";
      };
    };
  };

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

  # Flatpak — used for packages broken/unavailable in nixpkgs (e.g. Zoom).
  # Provides Flathub + auto-installs us.zoom.Zoom declaratively.
  services.flatpak.enable = true;
  xdg.portal = {
    enable = true;
    extraPortals = with pkgs; [ xdg-desktop-portal-gtk ];
  };

  # Declarative Flatpak management: add Flathub + ensure apps are installed.
  # Runs once per boot after network is up; idempotent (--if-not-exists / reinstall check).
  systemd.services.flatpak-manage = {
    description = "Add Flathub remote and install Flatpak apps";
    wantedBy = [ "multi-user.target" ];
    after = [ "network-online.target" ];
    wants = [ "network-online.target" ];
    path = [ pkgs.flatpak ];
    script = ''
      flatpak remote-add --if-not-exists flathub https://dl.flathub.org/repo/flathub.flatpakrepo
      flatpak install -y --noninteractive flathub us.zoom.Zoom || true
      flatpak install -y --noninteractive flathub org.vinegarhq.Sober || true
      flatpak install -y --noninteractive flathub io.github.hmlendea.geforcenow-electron || true
    '';
    serviceConfig = {
      Type = "oneshot";
      RemainAfterExit = true;
    };
  };

  # AppImage support (needed for raw AppImages; provides FHS wrappers via appimageTools)
  programs.appimage = {
    enable = true;
    binfmt = true;
  };

  # nixified — `nixified update` = nix flake update + nixos-rebuild switch + git commit/push.
  # See ./pkgs/nixified/default.nix (package) + ./modules/nixified.nix (options).
  programs.nixified = {
    enable = true;
    directory = config.ryoku.host.flakeDirectory;
    flakeAttr = "nixos";
  };

  hardware.bluetooth = {
    enable = true;
    powerOnBoot = true;
    settings = {
      General = {
        Experimental = true;
        JustWorksRepairing = "always";
        FastConnectable = true;
      };
    };
    input = {
      General = {
        ClassicBondedOnly = false;
        UserspaceHID = true;
        IdleTimeout = 0;
      };
    };
  };
  hardware.steam-hardware.enable = true;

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

  # Minecraft Bedrock on Linux — Windows Bedrock via launcher (flake input).
  # See ./modules/bedrock.nix. After rebuild: `bedrock-on-linux` or app menu -> Minecraft Bedrock.
  programs.bedrock-on-linux.enable = true;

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
                                                                                                                                                                                                                                                                                                                                                                
