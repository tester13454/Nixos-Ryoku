# ~/nixos/modules/build-limits.nix — how many builds Nix runs at once, and how
# wide each one is.
#
# NixOS' default is `max-jobs = auto` (one build per CPU) with `cores = 0`
# (every build may use every CPU), so a 12-core machine starts up to 12 × 12
# compiler processes for one rebuild. They fight each other for the same cores
# and, worse, the same RAM: several toolchains compiling at once is what gets a
# Ryoku build OOM-killed mid-install, and the OOM killer takes the biggest
# process it can find. Hence one derivation at a time, and the parallelism
# bought *inside* it with compiler threads.
#
# This default is deliberately small (1 × 2): it has to work on a host whose
# RAM is unknown, and evaluation cannot read /proc (flake evaluation is pure),
# so no formula can run here. scripts/install-to-disk.sh and scripts/setup.sh
# do know the machine — they run on it — and write its numbers into
# hosts/<name>.nix, sized to the RAM (one build, ~2 GiB of compiler memory per
# thread). This module is only the fallback for a host that sets nothing.
#
# Override for one host or one command:
#   nix.settings = { max-jobs = 1; cores = 7; };            # hosts/<name>.nix
#   sudo nixos-rebuild switch --flake .#<host> --max-jobs 1 --cores 4
{ lib, ... }:
{
  nix.settings = {
    max-jobs = lib.mkDefault 1;
    cores = lib.mkDefault 2;
  };
}
