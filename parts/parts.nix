# The systems matrix: every architecture this flake declares outputs for.
# `perSystem` blocks in the other parts materialize once per entry here; a
# given machine only ever builds its own, so listing darwin or aarch64 costs
# nothing on an x86_64 host. Arch-limited packages are guarded individually
# (see parts/packages.nix) so every listed system evaluates.
#
# NixOS hosts themselves are per-machine and stay where they are declared
# (parts/hosts.nix); an ARM host would set its own `system` there.
{
  config.systems = [
    "x86_64-linux"
    "aarch64-linux"
    "x86_64-darwin"
    "aarch64-darwin"
  ];
}
