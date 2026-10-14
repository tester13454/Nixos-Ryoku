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
    ./modules/obs.nix
    ./modules/moonlight-sunshine.nix
    ./modules/remote-access.nix
    ./modules/inference-load.nix
    ./modules/platform.nix
    ./modules/dramatis-web.nix
    ./modules/platform-anubis.nix
    ./modules/inference.nix
    ./modules/waydroid-extras.nix
    ./modules/age-serve.nix
  ];

  # Remote access over Tailscale, serving the web app at https://<magicDNS>.
  # See ./modules/remote-access.nix. SillyTavern used to own this; it now owns
  # only inference, so the tailnet survives the frontend's removal.
  myRemoteAccess.enable = true;

  # AI Character Platform backend (Go + Postgres + Ollama), proprietary.
  # See ./modules/platform.nix. After rebuild: curl localhost:8088/healthz
  myPlatform.enable = true;
  myDramatisWeb.enable = true;
  myPlatform.linkvertise.enable = true;
  myPlatform.linkvertise.apiKeyFile = "/etc/secrets/platform-lv-api-key";
  myPlatform.anubis.enable = true;
  # Model-training capture (WS13): creates platform_training DB, pepper, and
  # enables capture for accounts whose consent permits it.
  myPlatform.training.enable = true;

  # Ollama and the model aliases, owned independently of any client so that
  # removing SillyTavern cannot take the inference stack with it.
  myInference.enable = true;

  # Roleplay models. `rp-8b` (Ministral 3 8B, Nymphaea roleplay fine-tune) is the
  # default for character chats; `rp-14b` is the same family one size up, which
  # is what the per-chat model picker offers for a scene that deserves more. Both
  # run on the RX 9060 XT through Ollama's Vulkan backend.
  #
  # The allowlist is configuration, never whatever Ollama advertises: the backend
  # will serve the base tag behind a paid alias, so deriving the list from it
  # would let a caller pick heavy inference and be billed as if they had not.
  myPlatform.modelDefault = "rp-8b";
  myPlatform.modelAllow = [ "rp-8b" "rp-14b" ];
  myPlatform.modelHeavy = [ "rp-14b" ];

  # A GPU box or a hosted uncensored provider, for the larger model:
  #
  #   myPlatform.modelBackend = "openai";
  #   myPlatform.remoteModel.url = "http://gpu-box:8080";
  #   myPlatform.remoteModel.model = "rp-14b";
  #   myPlatform.remoteModel.apiKeyFile = "/run/secrets/...";
  #
  # Left off: the local card already serves both models at a usable speed (~40 and
  # ~28 tok/s). Worth turning on only for a model larger than 14B. Nothing in the
  # app needs changing to turn it on.

  # Four llama.cpp sidecars on loopback, alongside Ollama:
  #   :8090 embeddings (Qwen3-Embedding-0.6B, 1024-dim)
  #   :8091 reranking   (bge-reranker-v2-m3)
  #   :8093 decision    (Laya relation classifier, shadow mode — see below)
  #   :8094 classify    (general encoder for profiling heads — see below)
  # Measured together with the 7B chat model: 6674 of 16304 MiB (embed+rerank
  # side); the two small additions are ~450MB and ~700MB of VRAM.
  myInference.sidecar.enable = true;

  # Laya relation classifier: ON IN SHADOW MODE for the memory engine.
  #
  # The plumbing works -- llama.cpp master's /v1/systemone serves Laya and
  # returns calibrated probabilities. The classifier is not good enough yet
  # (1-4/6 vs relations.py's deterministic 6/6, failing on locations), so it
  # does not decide anything: the memory worker queries it after relations.py
  # assigns a slot and logs both answers to relation_shadow. relations.py
  # remains the only writer. The shadow log is the eval set a future
  # fine-tuned predicate->slot checkpoint needs before promotion.
  myInference.sidecar.decision.enable = true;

  # Classify encoder sidecar: ON, feeding the profiling engine.
  #
  # Same weights as the recall embedder (already cached: enabling this adds a
  # resident, not a download; vectors stay comparable with
  # memory_embeddings). The backend runs small linear heads in-process over
  # these vectors (age-band, same-author, style) -- the sidecar only embeds,
  # so its failure degrades profiling signals, never chat. Point
  # myInference.sidecar.classify.model at a fine-tuned checkpoint when one
  # clears eval; no unit changes needed.
  myInference.sidecar.classify.enable = true;

  # Load detection: hysteresis across invocations, so the verdict cannot flap.
  myInference.loadDetect.enable = true;
  # Kept in step with PLATFORM_MODEL_URL in modules/platform.nix.
  myInference.loadDetect.ollamaUrl = "http://127.0.0.1:11434";

  # `lightweight` (OpenHermes 2.5 Mistral 7B) is the default for both
  # roleplay and light chat. `empath` (13B) stays available but is not the
  # default and is not kept resident: the card also hosts the embedding
  # sidecar and a reranker, and 13B resident starves both.

  # The ST panel and the web app run in a browser on the MagicDNS origin and
  # send `Authorization`, so those calls are preflighted. The allowlist is
  # explicit rather than a wildcard: any site in the user's browser must not be
  # able to drive the platform. Loopback needs no TLS here because Chrome and
  # Firefox treat http://127.0.0.1 as a secure context.
  #
  # Add this host's MagicDNS name when the tailnet is renamed.
  myPlatform.corsOrigins = [ "https://nixos.unicorn-mixolydian.ts.net" ];

  # Credential requests are throttled per peer address because /api/auth/login
  # runs 120k-iteration PBKDF2 unauthenticated. The Go default of 10 per 5 min
  # locks a single human out during normal use (and starves the local test
  # scripts, which all share loopback); 25 keeps a real ceiling while leaving
  # plenty of headroom.
  myPlatform.authRateLimit = 25;

  # Wallpaper Engine scenes via ryogami's native provider.
  programs.wallpaper-engine.enable = true;

  # F2FS is our root filesystem.
  # Make the F2FS kernel module available during early boot.
  boot.initrd.kernelModules = [ "f2fs" ];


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
      device = "/swap/swapfile";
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

  # Keep vboxnet0, but make the generated address unit depend on the service that
  # creates it instead of the device unit directly. During switch the device unit
  # can be skipped/inactive, which makes network-addresses-vboxnet0 fail with a
  # BindsTo dependency error and fails the whole switch (status 4).
  systemd.services."network-addresses-vboxnet0" = {
    bindsTo = lib.mkForce [ "vboxnet0.service" ];
    after = lib.mkForce [ "network-pre.target" "vboxnet0.service" ];
  };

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
         flatpak remote-add --if-not-exists flathub https://dl.flathub.org/repo/flathub.flatpakrepo || true
      flatpak install -y --noninteractive flathub us.zoom.Zoom || true
      flatpak install -y --noninteractive flathub org.vinegarhq.Sober || true
      flatpak install -y --noninteractive flathub io.github.hmlendea.geforcenow-electron || true
    '';
    serviceConfig = {
      Type = "oneshot";
      RemainAfterExit = true;
      TimeoutStartSec = "10min";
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
    # TEMPORARY PIN (2026-10-03, see flake.nix nixpkgs-gl-good): Sep-19 mesa
    # needs at most GLIBC_2.38, loadable under the session's 2.42-pinned
    # Hyprland/quickshell. New mesa needs GLIBC_2.43 -> GBM fails -> no login.
    package = inputs.nixpkgs-gl-good.legacyPackages.${pkgs.stdenv.hostPlatform.system}.mesa;
    package32 = inputs.nixpkgs-gl-good.legacyPackages.${pkgs.stdenv.hostPlatform.system}.pkgsi686Linux.mesa;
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

  # Btrfs maintenance + snapshots (F2FS->Btrfs migration 2026-10-13).
  services.btrfs.autoScrub = {
    enable = true;
    fileSystems = [ "/" "/mnt/data" ];
    interval = "weekly";
  };

  services.btrbk.instances.btrbk = {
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
}
                                                                                                                                                                                                                                                                                                                                                                
