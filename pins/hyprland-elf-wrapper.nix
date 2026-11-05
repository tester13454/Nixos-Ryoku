# pins/hyprland-elf-wrapper.nix — managed by the pins toolkit.
#
# One pin per file under pins/; the loader (pins.nix) auto-imports every
# tracked *.nix here via builtins.readDir, so removing a pin is deleting
# its file and adding one is creating a new file (see `pins add`).
# Each file is self-contained: metadata under myPins.<name> (consumed by
# the pins toolkit), the resolved source from pins-lock.nix (none here —
# this pin overrides config only, it fetches nothing), and the overrides
# it forces wrapped in mkIf <pin>.enable.
#
# Condition is manual: no mechanical type can detect "upstream ships the
# ELF again" (stale-path would expire on any rebuild since store paths
# move; version-until would need a guessed fix version). Remove after
# verifying: `pins check` still reports this ACTIVE; once Ryoku ships a
# Hyprland whose bin/Hyprland is the ELF, `pins remove hyprland-elf-wrapper`.
{ config, lib, pkgs, ... }:

{
  config = lib.mkMerge [
    {
      myPins.hyprland-elf-wrapper = {
        enable = true;
        description = ''
          nixpkgs (2026-10) added an ensure-wrapper-integrity system
          check: every security.wrappers.*.source must be an ELF — a
          setuid *script* wrapper is an env-injection risk. Ryoku's
          pinned Hyprland 0.56.2 ships bin/Hyprland as a shell script
          that execs bin/.Hyprland-wrapped, so building against current
          nixos-unstable dies at the check. This pin points the Hyprland
          setuid wrapper at the real ELF inside the same package — which
          is what setuid should wrap anyway. Remove after verifying
          Ryoku ships a Hyprland whose bin/Hyprland is the ELF again
          (file $out/bin/Hyprland, not .Hyprland-wrapped).
        '';
        condition = {
          type = "manual";
        };
      };
    }

    (lib.mkIf config.myPins.hyprland-elf-wrapper.enable {
      # mkForce: Ryoku's module sets the source plainly; this pin must win.
      security.wrappers.Hyprland = {
        owner = lib.mkDefault "root";
        group = lib.mkDefault "root";
        capabilities = lib.mkDefault "cap_sys_nice+ep";
        source = lib.mkForce
          "${config.programs.hyprland.package}/bin/.Hyprland-wrapped";
      };
    })
  ];
}
