{ config, lib, pkgs, inputs, ... }:

{
  imports = [
    # NOTE: the hardware file is per-host (hosts/<name>.nix imports its own
    # <name>-hardware.nix). Feature selection is also per-host
    # (hosts/<name>.nix sets my.features.*); option definitions + wiring
    # live in modules/features.nix.
    ./pins.nix
    # Dendritic: every .nix file under modules/ is auto-imported — drop a
    # feature file in, `git add` it, switch. (Untracked files are invisible
    # to flake evaluation, same rule the pins registry lives by.)
    (inputs.import-tree ./modules)
  ];

  myPlatform.linkvertise.apiKeyFile = "/etc/secrets/platform-lv-api-key";
  myPlatform.modelDefault = "rp-8b";
  myPlatform.modelAllow = [ "rp-8b" "rp-14b" ];
  myPlatform.modelHeavy = [ "rp-14b" ];
  # Signed backend release (public artifacts, private builds):
  # https://github.com/tester13454/dramatis-releases/releases/tag/v0.1.1
  # v0.1.1 is garble-obfuscated (-tiny -literals) with buildinfo stripped.
  # Pinned here so the operator checkout can switch to binary installs by
  # flipping hosts/nixos.nix myPlatform.usePrivateSource to false.
  myPlatform.release = {
    version = "0.1.1";
    url = "https://github.com/tester13454/dramatis-releases/releases/download/v0.1.1/charplatform-server-0.1.1-x86_64-linux.tar.xz";
    hash = "sha256-YFTkr/la4aP0gqE+ju6HEWzGlWsLRTqMiftwcA1WUlw=";
    signatureUrl = "https://github.com/tester13454/dramatis-releases/releases/download/v0.1.1/charplatform-server-0.1.1-x86_64-linux.tar.xz.minisig";
    signatureHash = "sha256-Nu46QvF0/XYwHcXbehU7NONRYsEjzX8wGozwSgKwMGE=";
    publicKey = "RWTGq8K5cSamBY8uPPUP70dfelSjmi+5q4yvynK+yLuj4QR1so8MRAah";
  };
  myInference.loadDetect.ollamaUrl = "http://127.0.0.1:11434";
  # Per-host override (hosts/<name>.nix). Empty = loopback only.
  myPlatform.corsOrigins = lib.mkDefault [ ];
  myPlatform.authRateLimit = 25;
  boot.loader.systemd-boot.enable = false;
  boot.loader.grub.enable = false;
  boot.loader.efi.canTouchEfiVariables = true;
  boot.loader.efi.efiSysMountPoint = lib.mkDefault "/boot";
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

  networking.networkmanager.enable = true;

  services.xserver.enable = true;
  services.displayManager.sddm.enable = true;

  # Needs /etc/secrets/hermes.env (root-only, KEY=value). Fresh machines:
  # run scripts/provision-secrets.sh first; scripts/setup.sh checks for it
  # and aborts with instructions instead of failing mid-activation.
  services.hermes-agent = {
    enable = true;
    addToSystemPackages = true;
    settings = {
      provider = "nous-portal";
      model = "upstage/solar-pro4";
    };
    environmentFiles = [ "/etc/secrets/hermes.env" ];
  };

  services.printing = {
    enable = true;
    drivers = [ pkgs.gutenprint pkgs.hplip pkgs.brlaser ];
  };

  services.avahi = {
    enable = true;
    nssmdns4 = true;
    openFirewall = true;
  };

  security.polkit.enable = true;
  security.polkit.enablePkexecWrapper = true;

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

  security.rtkit.enable = true;
  services.pipewire = {
    enable = true;
    alsa.enable = true;
    alsa.support32Bit = true;
    pulse.enable = true;
  };

  boot.zswap.enable = false;
  zramSwap = {
    enable = true;
    algorithm = "zstd";
    memoryPercent = 50;
    priority = 100;
  };

  # NOTE: listOf merges across files, so the generated hardware file's
  # `swapDevices = [ ];` combines with this rather than conflicting.
  # A host without the btrfs @swap subvolume opts out with
  # `swapDevices = lib.mkForce [ ];` in hosts/<name>.nix.
  swapDevices = [
    {
      device = "/swap/swapfile";
      size = 16 * 1024;
      priority = 10;
    }
  ];

  boot.kernel.sysctl = {
    "vm.swappiness" = 180;
    "vm.vfs_cache_pressure" = 50;
    "vm.watermark_boost_factor" = 0;
    "vm.watermark_scale_factor" = 125;
    "vm.page-cluster" = 0;
  };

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

  environment.systemPackages = with pkgs; [
    git
    vim
    wget
    curl
    pkgs.nur.repos.Ev357.helium
    wl-clipboard
    pins # pins.nix registry toolkit: check/apply/resolve (runs in `nixified update`)
    check-updates # upstream version checker for pkgs/* (also runs in `nixified update`)
  ];

  programs.nixified = {
    directory = config.ryoku.host.flakeDirectory;
    # Per-host override (hosts/<name>.nix sets its own flake attr).
    flakeAttr = lib.mkDefault "nixos";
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
  hardware.enableRedistributableFirmware = true;

  # NOTE: the temporary Mesa/GL pin moved to pins.nix (myPins.mesa-glibc);
  # managed + auto-removable via `check-pins` (runs in `nixified update`).
  hardware.graphics = {
    enable = true;
    enable32Bit = true; # Crucial for 32-bit Steam UI/OpenGL/Vulkan
  };

  programs.steam = {
    remotePlay.openFirewall = true;
    dedicatedServer.openFirewall = true;
  };

  nixpkgs.config.allowUnfree = true;
  nix.settings.experimental-features = [ "nix-command" "flakes" ];
  nix.settings.auto-optimise-store = true;

  nix.gc = {
    automatic = true;
    dates = "weekly";
    options = "--delete-older-than 7d";
  };

  system.stateVersion = "26.05";

  # /mnt/data is optional: present on the operator machine, absent on a
  # fresh install until the data disk is added (see docs/ONBOARDING.md).
  # Scrub and backup targets follow the mount instead of failing without it.
  services.btrfs.autoScrub = {
    enable = true;
    fileSystems = [ "/" ] ++ lib.optional (config.fileSystems ? "/mnt/data") "/mnt/data";
    interval = "weekly";
  };

  services.btrbk.instances.btrbk = lib.mkIf (config.fileSystems ? "/mnt/data") {
    onCalendar = "daily";
    settings = {
      snapshot_preserve_min = "2d";
      snapshot_preserve = "14d";
      target_preserve_min = "2d";
      target_preserve = "14d";
      stream_buffer = "256m";
      volume = {
        "/" = {
          snapshot_dir = "/.snapshots";
          subvolume = "/";
          target = "/mnt/data/btrbk/root";
        };
        "/home" = {
          snapshot_dir = "/home-snapshots";
          subvolume = "/home";
          target = "/mnt/data/btrbk/home";
        };
      };
    };
  };

  # Runtime mount guards: a mount declared in fileSystems is not proof it
  # actually mounted (unplugged data disk, nofail). nixpkgs' scrub template
  # already RequiresMountsFor=%f (hard failure); this turns that into a clean
  # skip, and skips the whole btrbk run when its backup target is gone rather
  # than erroring daily into the journal.
  systemd.services."btrfs-scrub@".unitConfig.ConditionPathIsMountPoint = "%f";
  systemd.services.btrbk-btrbk = lib.mkIf (config.fileSystems ? "/mnt/data") {
    unitConfig.ConditionPathIsMountPoint = "/mnt/data";
  };
}
