# ~/nixos/modules/persistent-shell.nix — persistent, device-independent
# terminal sessions: a server-side tmux hub on this host.
#
# What this module provides (full picture in docs/PERSISTENT-SHELL.md):
#   * sshd on this machine, key-only, so any device can `ssh dramatis` and
#     land in the SAME tmux hub session the local terminals use (TCP 22, LAN).
#   * tmux + mosh in systemPackages, so the hub works even on a fresh ssh
#     login before home-manager has run.
#   * the user's own pubkey in authorized_keys, and linger = true so the
#     user-level tmux-hub service (home.nix) starts at boot — sessions then
#     survive reboots via tmux-resurrect/continuum.
#
# The remote direction (Linux -> win-pc) needs no sshd here: win-pc already
# runs OpenSSH pubkey-only (C:\ProgramData\ssh\administrators_authorized_keys,
# AllowUsers jakep) and this host's ~/.ssh/id_ed25519 is authorized there
# (verified 2026-11-11, host key SHA256:Y7XQGsUdqqlY0C2ctHH7yrr+B7o/9DrV7uUCZud9+Hw).
# The `win-pc` ssh alias lives in home.nix (programs.ssh.matchBlocks).
#
# Enable per host: hosts/<name>.nix sets `my.persistentShell.enable = true;`.

{ config, lib, pkgs, ... }:

let
  cfg = config.my.persistentShell;
  # Follow the host identity instead of a literal /home/<name>, so the hub
  # works on any device regardless of the primary user or home location.
  pubkeyPath = "${config.ryoku.host.homeDirectory}/.ssh/id_ed25519.pub";
in
{
  options.my.persistentShell = {
    enable = lib.mkEnableOption "the persistent terminal hub (sshd + tmux server on this host)";

    username = lib.mkOption {
      type = lib.types.str;
      default = config.ryoku.host.username;
      description = "User whose ~/.ssh/id_ed25519.pub is authorized and whose tmux hub runs (defaults to ryoku.host.username).";
    };

    mosh = lib.mkOption {
      type = lib.types.bool;
      default = true;
      description = "Install mosh and open UDP 60000-61000 for roaming/flaky links (pairs with tmux).";
    };
  };

  config = lib.mkIf cfg.enable {
    services.openssh = {
      enable = true;
      openFirewall = true; # TCP 22 on the LAN
      settings = {
        PermitRootLogin = "no";
        # Key-only, the same posture win-pc already uses. Flip both to true
        # only if you ever need password login from a keyless device.
        PasswordAuthentication = false;
        KbdInteractiveAuthentication = false;
      };
    };

    users.users.${cfg.username} = {
      openssh.authorizedKeys.keys =
        lib.optional (builtins.pathExists pubkeyPath)
          (builtins.readFile pubkeyPath);
      # Start user services (tmux-hub) at boot, before the first login.
      linger = true;
    };

    environment.systemPackages =
      [ pkgs.tmux ]
      ++ lib.optional cfg.mosh pkgs.mosh;

    networking.firewall.allowedUDPPortRanges =
      lib.optionals cfg.mosh [ { from = 60000; to = 61000; } ];
  };
}
