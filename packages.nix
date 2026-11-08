# ~/nixos/packages.nix — add package names here, then:
#   sudo nixos-rebuild switch --flake ~/nixos#nixos
{ pkgs, lib, osConfig, ... }: {
  home.packages = with pkgs;
    [
      # Terminal & CLI
      # Note: eza/fzf/zoxide/mise are provided via programs.*.enable in home.nix (no need to list here)
      fish
      btop
      yazi
      htop
      fd
      ripgrep
      bat
      delta
      minisign

      # Editors
      neovim
      zed-editor
      antigravity

      # GUI Apps
      vesktop
      opencode
      t3code
      t3code-desktop
      ai-overlay
      cursor-agent
      eden
      zathura
      heroic
      easyeffects
      webcord
      ghostty
      obsidian
      chromium
      audacity
      localsend
      unzip
      pear-desktop
      protonplus
      system-config-printer
      # gparted — GUI partition editor. Needs root/polkit to touch real disks:
      # it ships its own polkit action, and polkit is already enabled in
      # configuration.nix, so the prompt comes from the Ryoku bar popdown.
      # NOTE: /mnt/data (label=data) is mounted `nofail`, but the root F2FS
      # filesystem CANNOT be unmounted while booted — unmount / and GParted
      # will refuse to touch it. Resize root from a live ISO, not from here.
      gparted
      # zoom removed — nixpkgs zoom-1.1.5 is marked broken and fails evaluation.
      # Use Flatpak instead: `flatpak run us.zoom.Zoom`
      # (auto-installed via systemd.services.flatpak-manage in configuration.nix)


      # Audio / mic diagnostics — Blue Yeti (b58e:9e84) is class-compliant,
      # pattern dial is hardware; amixer/arecord prove it without extra drivers.
      alsa-utils
      pavucontrol

      # Media / Utils
      vlc
      mpv
      ffmpeg      # includes ffprobe; compressor.py + yt-dlp -x need both
      ariang
      imv
      grim
      slurp
      wl-clipboard
      steamcmd    # Wallpaper Engine workshop downloads for we-add (needs Steam login)

      # Dev / runtime
      nodejs
      go
      rustup
      ollama

      # Ente Auth — now directly from nixpkgs (was custom AppImage wrapper)
      # was: custom mkDerivation fetching AppImage and --appimage-extract without FHS patching
      # fix: pkgs.ente-auth handles Electron/FHS wrapping correctly; for raw AppImages use
      #      programs.appimage.enable + appimageTools.wrapType2
      ente-auth
      freebuff
    ]
    ++ lib.optionals (osConfig.my.features.steam || osConfig.my.features.gaming) [
      steam
    ]
    ++ lib.optionals osConfig.my.features.cobalt [
      podman-tui
    ]
    ++ lib.optionals osConfig.my.features.tiktok [
      tiktok-desktop
    ]
    ++ lib.optionals osConfig.my.features.cloudflareWarp [
      cloudflare-warp
    ]
    # TT-Offline (`tt`) — the downloader stack, gated on its own feature
    # (hosts/<name>.nix). The CLI package is self-contained (Python deps +
    # yt-dlp/ffmpeg/mpv/spotdl/deno on PATH inside the wrapper); the
    # entries here are the loose binaries for direct/dev use and the dev
    # python env (`python3 cli.py` from pkgs/tt-offline/app, pytest).
    # General media tools (vlc/mpv/ffmpeg) stay ungated above.
    ++ lib.optionals osConfig.my.features.ttOffline [
      yt-dlp      # music playlists / TikTok fallback (2026.08.19 verified)
      deno        # yt-dlp JS-challenge (EJS) + spotDL "made for kids" fix
      spotdl      # Spotify playlist -> YouTube audio + tags (needs Spotify API keys)
      (python3.withPackages (ps: with ps; [
        click
        rich
        httpx
        pytest
        playwright
        playwright-stealth
      ]))
      tt-offline
    ]
    # delta-local — the local truth-first study assistant. The package bakes
    # in the brain configuration declared in modules/delta-local.nix (the
    # local model endpoint + the gemma4 model ids).
    ++ lib.optionals osConfig.my.features.deltaLocal [
      osConfig.my.deltaLocal.package
    ];
}
