# ~/nixos/packages.nix — add package names here, then:
#   sudo nixos-rebuild switch --flake ~/nixos#nixos
{ pkgs, ... }: {
  home.packages = with pkgs; [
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

    # Editors
    neovim

    # GUI Apps
    vesktop
    opencode
    steam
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
    exodus      # Crypto wallet with Trezor integration and built-in Exchange
    yt-dlp      # music playlists / TikTok fallback (2026.08.19 verified)
    deno        # yt-dlp JS-challenge (EJS) + spotDL "made for kids" fix
    spotdl      # Spotify playlist -> YouTube audio + tags (needs Spotify API keys)
    steamcmd    # Wallpaper Engine workshop downloads for we-add (needs Steam login)
    podman-tui  # container status in terminal for the Podman Cobalt backend
    ariang
    imv
    grim
    slurp
    wl-clipboard

    # Dev / runtime
    nodejs
    go
    rustup

    # TT-Offline Python env — replaces Arch `pip install -r requirements.txt` venv.
    # Provides click/rich/httpx/pytest/playwright directly; yt-dlp/spotdl are
    # separate binaries above (CLI-subprocess, not Python imports).
    (python3.withPackages (ps: with ps; [
      click
      rich
      httpx
      pytest
      playwright
      playwright-stealth
    ]))

    # Custom: TikTok Desktop — now a one-liner via overlay (like NUR's helium)
    # See ./pkgs/tiktok-desktop.nix for the full derivation
    # Overlay defined in flake.nix: nixpkgs.overlays = [ (final: prev: { tiktok-desktop = ... }) ]
    tiktok-desktop

    # Custom: TT-Offline CLI (`tt`) — same overlay pattern.
    # Self-contained: Python deps + yt-dlp/ffmpeg/mpv/spotdl/deno on PATH,
    # default config.json seeded to ~/.local/share/tt-offline on first run.
    tt-offline

    # Ente Auth — now directly from nixpkgs (was custom AppImage wrapper)
    # was: custom mkDerivation fetching AppImage and --appimage-extract without FHS patching
    # fix: pkgs.ente-auth handles Electron/FHS wrapping correctly; for raw AppImages use
    # programs.appimage.enable + appimageTools.wrapType2
    ente-auth
    freebuff

    # VPN / Privacy — Cloudflare WARP
    # Note: requires services.cloudflare-warp.enable = true in configuration.nix
    # for the warp-svc daemon (warp-cli alone can't connect).
    # After rebuild: warp-cli registration new <token>  OR  warp-cli register
    # then: warp-cli connect
    cloudflare-warp
  ];
}
