# Luciole — native Wayland file manager from the Noctalia family. It is
# shell-agnostic (no Noctalia/Quickshell dependency), so it runs under Ryoku's
# Hyprland as-is. The palette is bridged from Ryoku's own matugen output in
# home.nix (files/luciole-colors.py), which is the adaptation this system needs
# in place of Noctalia's Luciole template.
{ inputs, ... }:

{
  imports = [ inputs.luciole.nixosModules.default ];

  programs.luciole.enable = true;

  # Trash, drive mounting/LUKS prompts and sftp://, smb:// and WebDAV locations
  # all go through GVfs. The package alone does not enable these services.
  # Avahi (DNS-SD discovery) is already on in configuration.nix.
  services.gvfs.enable = true;

  # Prebuilt binaries. Deliberately no `inputs.luciole.nixpkgs.follows`:
  # following nixpkgs changes the derivation hash and loses the cache.
  nix.settings = {
    extra-substituters = [ "https://noctalia.cachix.org" ];
    extra-trusted-public-keys = [
      "noctalia.cachix.org-1:pCOR47nnMEo5thcxNDtzWpOxNFQsBRglJzxWPp3dkU4="
    ];
  };
}
