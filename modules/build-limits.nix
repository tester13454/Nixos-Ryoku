# ~/nixos/modules/build-limits.nix — how many builds Nix runs at once, and how
# wide each one is.
#
# NixOS' default is `max-jobs = auto` (one build per CPU) with `cores = 0`
# (every build may use every CPU), so a 12-core machine starts up to 12 × 12
# compiler processes for one rebuild. They fight each other for the same cores
# and the same RAM, which is why a rebuild can feel slower than the hardware.
# This module keeps every CPU busy without the oversubscription: one build per
# CPU — "auto" is resolved by Nix at run time, so it follows the machine — with
# one compiler thread inside each. The machine still does nothing but build.
#
# A host whose numbers are known gets better ones, and both setup paths write
# them: scripts/install-to-disk.sh and scripts/setup.sh apply the same rule
# they use for the first build (half the CPUs in parallel, at most one build
# per 3 GiB of RAM, the rest of the CPUs as compiler threads inside each
# build) into hosts/<name>.nix. This module is the fallback for a host that
# sets nothing.
#
# Override for one host or one command:
#   nix.settings = { max-jobs = 5; cores = 3; };            # hosts/<name>.nix
#   sudo nixos-rebuild switch --flake .#<host> --max-jobs 3 --cores 2
{ lib, ... }:
{
  nix.settings = {
    max-jobs = lib.mkDefault "auto";
    cores = lib.mkDefault 1;
  };
}
