# home/child.nix — the TEMPLATE home for a guardian child account.
#
# Copy to home/<name>.nix (the name must match the key in
# my.guardian.children) and edit. Deliberately an ALLOW-list: a curated
# set of things that work, rather than a deny-list that leaks.
#
# Rules this home follows (the "adversarial but friendly" line):
#   * no wheel, no sudo, no polkit admin, no kvm/input/video groups
#   * the home directory is 0700 and owned by the child
#   * their own nix profile, keyring, dbus session, flatpak
#   * no Steam/OBS/Waydroid/Genymotion — those are the owner's
#   * the child can SEE their own remaining budget (guardian budget) and
#     gets a heads-up notification before any limit ends their session
#
# The desktop session itself (Hyprland/Ryoku) comes from the system
# configuration; this home only decides what is IN it.
{ config, lib, pkgs, ... }:

{
  home.stateVersion = "26.05";

  home.packages = with pkgs; [
    # Browser (the web filter lives in the root-owned browser policies)
    firefox
    # Terminal + shell
    kitty
    fish
    # Reading, notes, media
    zathura
    mpv
    # Files
    gv
  ];

  # A friendly, visible budget: the child never has to guess. `guardian`
  # itself is a system package (on PATH for everyone). A terminal entry
  # shows the number; the desktop-entry spec reserves ';', so the Exec
  # line stays a single command.
  xdg.desktopEntries.guardian-budget = {
    name = "My time budget";
    comment = "How much screen time is left today";
    exec = "guardian budget";
    icon = "preferences-system-time";
    terminal = true;
    type = "Application";
    categories = [ "Utility" ];
  };

  # Fish extras (the fish module has no init hook in current
  # home-manager, so the config is written the same way the owner's
  # home does it — a plain config file).
  xdg.configFile."fish/config.fish".text = ''
    function guardian_budget
        guardian budget 2>/dev/null
    end
    function guardian_status
        guardian budget 2>/dev/null; or echo "guardian: no limit configured"
    end
  '';
}
