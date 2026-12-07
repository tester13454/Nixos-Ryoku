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

  # zram tuning (swappiness/watermarks/page-cluster) follows the Arch Wiki
  # zram guidance: swap anonymous pages into the compressed device first and
  # keep dentries/inodes cached. The writeback limits below are the missing
  # half: the ratio-based defaults scale with RAM (20%/10% of 15G = 3G/1.5G
  # dirty), so one large copy can dirty gigabytes before anything is flushed
  # and then stall every app on the SSD while it drains. Absolute limits keep
  # writeback steady and bounded regardless of how much RAM a workload maps.
  boot.kernel.sysctl = {
    "vm.swappiness" = 180;
    "vm.vfs_cache_pressure" = 50;
    "vm.watermark_boost_factor" = 0;
    "vm.watermark_scale_factor" = 125;
    "vm.page-cluster" = 0;
    "vm.dirty_background_bytes" = 268435456; # 256 MiB: start background writeback
    "vm.dirty_bytes" = 1073741824; # 1 GiB: hard cap before writers throttle
    # The stock ~66 MiB is thin for 12 threads on a 15 GiB box; leave ~1%
    # reserved so zram compression and reclaim never hit allocation stalls.
    "vm.min_free_kbytes" = 131072; # 128 MiB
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
    # Exactly one terminal, for every user, from the first boot. It used to
    # live only in the primary home (packages.nix), which meant a machine
    # that had not run home-manager yet — fresh install, second user, live
    # medium — had a launcher whose "terminal" entry opened nothing, and
    # troubleshooting it needs the very shell that is missing. ghostty is the
    # terminal the primary home declares (packages.nix, `$TERMINAL`, Luciole's
    # terminal_command); tmux is the shell he lives in, so the binary must be
    # here too and not only on hosts with my.persistentShell. The *config* is
    # home-side (home.nix, gated on nothing since the tmux rework).
    ghostty
    tmux
    pins # pins.nix registry toolkit: check/apply/resolve (runs in `nixified update`)
    check-updates # upstream version checker for pkgs/* (also runs in `nixified update`)
    mergerfs # two-disk union for /mnt/pool (see the mergerfs-pool unit below)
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

  # nix-ld — run prebuilt, dynamically linked ELFs that a user downloads at
  # runtime. Antigravity IDE's backend (`agy`) is the reason this exists: the
  # extension fetches its own CLI into ~/.gemini/bin and re-downloads it on
  # updates, so it can never be patched by a Nix wrapper. Without nix-ld the
  # kernel hits NixOS's stub-ld and the IDE dies with
  # "Server failed to start: process exited early with code 127"
  # ("Could not start dynamically linked executable", see
  # /home/mst/.config/Antigravity IDE/logs/*/2-Antigravity.log).
  # `agy` links only libc/libm/libdl/librt/libpthread/libresolv, all from
  # glibc, so stdenv.cc.cc.lib is the whole requirement.
  programs.nix-ld = {
    enable = true;
    libraries = with pkgs; [
      stdenv.cc.cc.lib # glibc + libstdc++/libgcc_s
      zlib
      openssl
    ];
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

  # --- Two-disk data pool -------------------------------------------------
  # /home (nvme0n1p6) and /mnt/data (nvme1n1p2) are separate btrfs filesystems
  # on separate physical SSDs. mergerfs unions two branches into one mount so
  # newly written data lands on whichever disk has the most free space instead
  # of always hitting /home -- which reached 100% (5 MB free) on 2026-11-17
  # while the second SSD sat 99% empty.
  #
  #   /mnt/data/pool   branch 1, the WDC 500G (data disk)
  #   /home/pool       branch 2, the PCIe SSD (home partition)
  #   /mnt/pool        the union, symlinked into the home directory as ~/pool
  #
  # `category.create=mfs` = "most free space": the branch with the most room
  # gets new files. `minfreespace=20G` stops mergerfs from writing to a branch
  # that is nearly full, so /home can no longer be the only write target.
  # `statfs=base` keeps df/statvfs reporting the combined capacity of both
  # branches (~791G here), so apps see one drive. Balancing is per file: each
  # new file is created on the emptier branch, and if that branch fills
  # mid-write `moveonenospc=mfs` relocates it. Files are not striped across
  # the two SSDs -- that is what keeps either drive from being overloaded.
  #
  # Steam is deliberately NOT in the pool. Steam relocates files between its
  # own libraries and a union filesystem makes that unreliable; it lives at
  # /mnt/data/Steam with a symlink from ~/.local/share/Steam.

  systemd.tmpfiles.rules = lib.mkIf (config.fileSystems ? "/mnt/data") [
    # /mnt and /home are root-owned, so the union's mount point and both
    # branches need creating. The mergerfs unit repeats this in ExecStartPre:
    # tmpfiles runs before the data disk is mounted, so a fresh @data
    # subvolume would not yet have its /mnt/data/pool branch.
    "d /mnt/pool 0755 root root -"
    "d /home/pool 0755 ${config.ryoku.host.username} users -"
  ];

  # mergerfs is a FUSE filesystem, so it is started explicitly rather than
  # through fileSystems: the nixpkgs package ships mount.mergerfs in bin/, not
  # sbin/, so mount(8) would not find the helper for fsType = "mergerfs".
  systemd.services.mergerfs-pool = lib.mkIf (config.fileSystems ? "/mnt/data") {
    description = "mergerfs union of /home/pool and /mnt/data/pool";
    documentation = [ "man:mergerfs(1)" ];
    after = [ "local-fs.target" "home.mount" "mnt-data.mount" ];
    wants = [ "mnt-data.mount" ];
    unitConfig.ConditionPathIsMountPoint = "/mnt/data";
    serviceConfig = {
      # Run mergerfs in the foreground (-f) so systemd tracks the real
      # process instead of guessing the pid of a libfuse daemon.
      Type = "exec";
      # Both branches must exist before the union mounts. Doing it here (not
      # only in tmpfiles) covers /mnt/data/pool, which lives on the data disk
      # and cannot be created until that disk is mounted.
      ExecStartPre = "${pkgs.coreutils}/bin/install -d -m 0755"
        + " -o ${config.ryoku.host.username} -g users"
        + " /mnt/data/pool /home/pool /mnt/pool";
      ExecStart = "${pkgs.mergerfs}/bin/mergerfs -f"
        + " -o defaults,allow_other,use_ino,fsname=pool"
        + ",statfs=base"          # df/statvfs report both branches combined
        + ",category.create=mfs"  # new files go to the branch with most free space
        + ",minfreespace=20G"     # keep 20G headroom on each branch
        + ",moveonenospc=mfs"     # relocate a file that runs out mid-write
        + ",posix-acl=true"       # let apps use setfacl on pool files
        + " /mnt/data/pool:/home/pool /mnt/pool";
      # /run/wrappers/bin/fusermount3 is the setuid wrapper, so unmounting does
      # not need the service to keep privileges.
      ExecStop = "/run/wrappers/bin/fusermount3 -u /mnt/pool";
      Restart = "on-failure";
      RestartSec = "5s";
      TimeoutStartSec = "30";
      TimeoutStopSec = "30";
    };
    wantedBy = [ "multi-user.target" ];
  };

  # /mnt/data is a separate btrfs subvolume (@data). Its root directory is
  # owned by root (uid 0, shown as "nobody" in this containerised/namespace
  # view) with mode 0755, so only root can create entries there -- that is
  # why an ordinary user gets EACCES even though the mount is rw. The mount
  # options (nosuid,nodev,noatime) are not the blocker.
  #
  # Treat the mounted filesystem as a shared, second home area: make its root
  # world-writable with the sticky bit (like /tmp) so any account can create
  # its own files/directories but cannot remove someone else's. The oneshot
  # only runs when /mnt/data is actually a mount point, so a nofail/absent
  # data disk never creates a stray world-writable directory on the root fs.
  systemd.services.mnt-data-world-writable = lib.mkIf (config.fileSystems ? "/mnt/data") {
    description = "Make /mnt/data writable by any user";
    after = [ "local-fs.target" ];
    wants = [ "local-fs.target" ];
    wantedBy = [ "multi-user.target" ];
    unitConfig.ConditionPathIsMountPoint = "/mnt/data";
    serviceConfig = {
      Type = "oneshot";
      RemainAfterExit = true;
    };
    script = ''
      ${pkgs.coreutils}/bin/chown root:root /mnt/data
      ${pkgs.coreutils}/bin/chmod 1777 /mnt/data
    '';
  };
}
