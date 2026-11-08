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
      # Measured boot (Limine >= 12.1.0): the bootloader extends PCR 8/9 with
      # the kernel, initrd and command line. Required by Epic's Easy
      # Anti-Cheat Linux v2 and harmless otherwise — Limine silently falls
      # back to "no" when the firmware does not expose EFI_TCG2_PROTOCOL.
      # See docs/FORTNITE-LINUX.md.
      measured_boot: yes
    '';
  };

  networking.networkmanager.enable = true;

  # Explicitly select the iwd Wi-Fi backend so NixOS enables iwd as a real
  # service (wireless.iwd.enable) rather than only D-Bus-activating it on
  # demand. Without this, a rebuild that restarts NM tears iwd down mid-query
  # and leaves wlan0 wedged (GetOrderedNetworks: NotFound).
  networking.networkmanager.wifi.backend = "iwd";

  # Order iwd before NM so the iwd D-Bus name is registered when NM's iwd
  # plugin probes Station1 (fixes GetOrderedNetworks: NotFound on rebuild).
  systemd.services.iwd.serviceConfig.Before = [ "NetworkManager.service" ];

  # Resolve the etc-file conflict between the NixOS iwd module (generated
  # main.conf derivation) and Ryoku's module (symlink to the custom iwd.conf).
  # Keep Ryoku's custom config at /var/lib/ryoku/network/iwd.conf.
  environment.etc."iwd/main.conf".source = lib.mkForce "/var/lib/ryoku/network/iwd.conf";
  systemd.services.NetworkManager.serviceConfig.After = [ "iwd.service" ];
  systemd.services.NetworkManager.serviceConfig.Wants = [ "iwd.service" ];

  services.xserver.enable = true;
  services.displayManager.sddm.enable = true;

  # Keep coredumps long enough to actually diagnose a compositor crash.
  # systemd-coredump's default retention auto-removed the Hyprland cores from
  # the 2026-11-04 crash loop ("Removed old coredump") before anyone read the
  # stack trace, leaving only the journal fragments. External storage with a
  # hard cap so a crash loop can't fill the root filesystem.
  environment.etc."systemd/coredump.conf".text = ''
    [Coredump]
    Storage=external
    Compress=yes
    MaxUse=8G
    KeepFree=2G
  '';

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

  # iwd needs AF_PACKET packet sockets. It is normally auto-loaded on
  # demand, but after a rebuild+reboot iwd can lose the race and come up
  # broken (no wifi until it is restarted by hand). Force the module into
  # the boot-time module list so iwd never starts without it.
  boot.kernelModules = [ "af_packet" ];

  # Rebuilds restart NetworkManager, and iwd (this machine's wifi backend,
  # pinned by Ryoku's /etc/NetworkManager/conf.d/wifi-backend.conf) comes
  # back wedged if it restarts in the same instant as NM — restarting it
  # only helps once NM has settled. That is the proven manual fix
  # (`systemctl restart iwd` after a rebuild), so automate precisely that:
  # iwd is now a proper systemd service (started before NM) so NM restarts no
  # longer tear it down; the dispatcher only fires once on NM `startup` to
  # settle any initial iwd/NM race. Guard file prevents re-entry and the
  # restart loop that `start`/`up` events caused (iwd restart bounces the
  # interface, which re-triggered the dispatcher forever).
  networking.networkmanager.dispatcherScripts = [
    {
      type = "basic";
      source = pkgs.writeShellScript "iwd-rekick" ''
        case "$2" in
          startup) ;;
          *) exit 0 ;;
        esac
        STATE=/run/iwd-rekick.done
        [ -f "$STATE" ] && exit 0
        touch "$STATE"
        exec ${pkgs.systemd}/bin/systemd-run \
          --collect --on-active=15s \
          --unit=iwd-rekick \
          ${pkgs.systemd}/bin/systemctl try-restart iwd.service
      '';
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
  nixpkgs.config.problems.handlers = {
    "gtk+".broken = "warn";
  };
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

  # btrbk daily snapshots disabled: all snapshots/backups were deleted
  # (2026-11-03) and are no longer wanted. Re-enable the instance above to
  # resume.

  # Runtime mount guards: a mount declared in fileSystems is not proof it
  # actually mounted (unplugged data disk, nofail). nixpkgs' scrub template
  # already RequiresMountsFor=%f (hard failure); this turns that into a clean
  # skip.
  systemd.services."btrfs-scrub@".unitConfig.ConditionPathIsMountPoint = "%f";
}
