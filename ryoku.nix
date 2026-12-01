# Managed by ryoku-install.
{ ... }:

{
  programs.ryoku = {
    enable = true;

    # Hyprland is this flake's desktop: the dotfiles (dotfiles/hypr), the
    # launcher entries and every desktop module here assume it. Ryoku also
    # installs its niri and mango sessions, so the session picker in the
    # greeter can switch compositors at login without a rebuild; this only
    # decides which one is preselected.
    defaultCompositor = "hyprland";
  };
}
