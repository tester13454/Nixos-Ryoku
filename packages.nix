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
    # zoom removed — nixpkgs zoom-1.1.5 is marked broken and fails evaluation.
    # Use Flatpak instead: `flatpak run us.zoom.Zoom`
    # (auto-installed via systemd.services.flatpak-manage in configuration.nix)
    

    # Media / Utils
    vlc
    mpv
    ariang
    imv
    grim
    slurp
    wl-clipboard

    # Dev / runtime
    nodejs
    go
    rustup
    antigravity

    # Custom: TikTok Desktop — now a one-liner via overlay (like NUR's helium)
    # See ./pkgs/tiktok-desktop.nix for the full derivation
    # Overlay defined in flake.nix: nixpkgs.overlays = [ (final: prev: { tiktok-desktop = ... }) ]
    tiktok-desktop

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
