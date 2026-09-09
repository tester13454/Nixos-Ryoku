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
    zathura
    heroic
    easyeffects
    webcord
    ghostty
    obsidian
    chromium
    

    # Media / Utils
    vlc
    mpv
    imv
    grim
    slurp
    wl-clipboard

    # Dev / runtime
    nodejs
    go
    rustup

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
  ];
}
