# guardian — the owner-side control plane for child accounts.
#
# One program, several subcommands (see modules/guardian.nix for the Nix
# wiring):
#   guardian daemon            the root control loop (limits, curfew, usage)
#   guardian switch [user]     move the seat to another user's live session
#   guardian report            screen time + app usage (owner)
#   guardian serve             loopback dashboard (owner)
#   guardian budget            your own remaining budget (child-friendly)
#
# The daemon is deliberately unprivileged-friendly in its *reporting* paths
# so a child can read their own allowance without root; enforcement paths
# require root and are only reachable from the system unit.
{
  lib,
  writeShellApplication,
  python3,
  systemd,
  libnotify,
  util-linux,
  nftables,
  coreutils,
  gnugrep,
  gawk,
}:

writeShellApplication {
  name = "guardian";

  runtimeInputs = [
    python3
    systemd # loginctl
    libnotify # notify-send
    util-linux # runuser
    nftables # nft
    coreutils
    gnugrep
    gawk
  ];

  text = ''
    exec ${python3}/bin/python3 ${./guardian.py} "$@"
  '';

  meta = with lib; {
    description = "Guardian: per-child account limits, screen-time accounting and the owner dashboard";
    license = licenses.mit;
    platforms = platforms.linux;
    maintainers = [ ];
    mainProgram = "guardian";
  };
}
