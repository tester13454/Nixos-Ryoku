# modules/omphoria.nix — the omphoria desktop chat client.
#
# A loopback web app that spawns `omp --mode rpc-ui` children per session
# and streams text / thinking / tool-call deltas to a chromium --app
# window. The interactive sibling of the repair harness (nix-repair runs
# headless; here the human is in the loop). Gated behind
# my.features.omphoria — see docs/ONBOARDING.md for the feature-gate
# convention.
{
  config,
  lib,
  pkgs,
  ...
}: {
  config = lib.mkIf (config.my.features.omphoria or false) {
    environment.systemPackages = [ pkgs.omphoria ];
  };
}
