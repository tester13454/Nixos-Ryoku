# Fortnite / Easy Anti-Cheat Linux v2 readiness.
#
# Epic announced on 2026-10-14 that Fortnite will come to Linux via the
# native Epic Games Launcher, once their rebuilt "EAC Linux v2" passes on the
# machine. EAC v2 installs no kernel module: it checks a handful of system
# requirements when a protected game starts, then runs a systemd service and
# eBPF programs for as long as the game is open. A failed check is an error
# message, never a ban.
#
# This module prepares what CAN be prepared and makes the rest measurable.
# It does NOT make Fortnite playable on Linux — that needs a kernel signed
# with a key on Epic's well-known list, which is a distribution-level
# problem, not a configuration one. See docs/FORTNITE-LINUX.md for the full
# write-up and the upstream NixOS work that will eventually close the gap.
#
# The strict settings live in a *specialisation* — a second kernel command
# line reached through a separate boot-menu entry — so the daily system is
# left alone. That mirrors Epic's own advice ("you can easily toggle between
# an anti-cheat compatible boot path for playing protected games and one that
# you control yourself").
#
#   my.features.fortniteReady = true;   # in hosts/<name>.nix
#
# Boot it with:  sudo /run/current-system/specialisation/fortnite/bin/switch-to-configuration test
# (or pick the "fortnite" entry in the Limine menu).
{ config, lib, pkgs, ... }:

let
  cfg = config.my.features.fortniteReady;
in
{
  config = lib.mkIf cfg {
    # The readiness checker — read-only, unprivileged, safe to run any time.
    environment.systemPackages = [ pkgs.fortnite-readiness ];

    # The protected-game boot entry.
    specialisation.fortnite = {
      inheritParentConfig = true;

      configuration = {
        # EAC Linux v2 checks:
        #   * kexec explicitly disabled at boot
        #   * IOMMU on with passthrough off
        #
        # NOTE: kernel lockdown is NOT enabled here. nixpkgs' stock kernel
        # is built with CONFIG_SECURITY_LOCKDOWN_LSM=no, so `lockdown=integrity`
        # would be a no-op — and making it real means building a second
        # kernel (a patched one, plus a rebuilt initrd for this
        # specialisation), which is not worth it for a game that is not
        # released for Linux yet. The requirement is reported as failed by
        # fortnite-readiness, honestly. See docs/FORTNITE-LINUX.md.
        boot.kernelParams = [
          # AMD: the IOMMU is on by default; these two pin the DMA behaviour
          # Epic asks for (translated domains, synchronous TLB invalidation).
          "iommu.passthrough=0"
          "iommu.strict=1"
          # Kexec is disabled from the command line, not just at runtime:
          # Epic asks for it to be "explicitly disabled at boot time".
          "sysctl.kernel.kexec_load_disabled=1"
        ];

        # Belt and braces: no kexec-tools and no prepare-kexec service in the
        # protected profile either.
        boot.kexec.enable = false;

        # EAC's systemd service talks to the TPM; give it the userspace stack.
        security.tpm2.enable = true;
      };
    };
  };

  meta.maintainers = [ ];
}
