# Genymotion Android emulator on the VirtualBox host backend.
{
  config,
  lib,
  pkgs,
  ...
}: {
  config = lib.mkIf config.my.features.genymotion {
    virtualisation.virtualbox.host = {
      enable = true;
    };

    # nixpkgs 27.05pre (e713fda) calls the VirtualBox kernel-module package
    # with an argument named `virtualbox`, but that package takes
    # `virtualboxHardened`, so evaluating boot.extraModulePackages dies with
    #   error: function 'anonymous lambda' called with unexpected argument 'virtualbox'
    # Upstream fixed the call in commit 0ef46068 ("nixos/virtualbox: fix
    # evaluation error"), which is on nixpkgs master but not yet in the
    # nixos-unstable branch. Patch only that package's `.override` interface
    # so the virtualbox-host module's own boot.extraModulePackages definition
    # works and every other contributor (obs/v4l2loopback, vader3-pro) still
    # merges normally. Drop this once nixos-unstable carries 0ef46068.
    nixpkgs.overlays = [
      (_final: prev: {
        linuxPackages = prev.linuxPackages.extend (_finalLP: prevLP: {
          virtualbox = prevLP.virtualbox // {
            override = args: prevLP.virtualbox.override {
              virtualboxHardened = args.virtualbox;
            };
          };
        });
      })
    ];

    systemd.services."network-addresses-vboxnet0" = {
      bindsTo = lib.mkForce [ "vboxnet0.service" ];
      after = lib.mkForce [ "network-pre.target" "vboxnet0.service" ];
    };

    environment.systemPackages = [
      pkgs.genymotion
    ];
  };
}
