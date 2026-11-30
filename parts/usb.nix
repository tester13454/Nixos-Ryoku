# parts/usb.nix — `nix build .#usb`, a bootable USB installer for this flake.
#
# The image is a stock NixOS minimal installer plus this checkout at
# /etc/nixos-flake. It is deliberately NOT built from a host configuration:
# no machine's hardware UUIDs, accounts, secrets or feature toggles ride
# along, so it boots the same on any machine and cannot half-install the
# wrong host. See docs/USB.md for the build/write/install commands.
{ inputs, lib, ... }:

{
  perSystem = { pkgs, system, ... }:
    lib.mkIf pkgs.stdenv.hostPlatform.isLinux {
      packages.usb = (inputs.nixpkgs.lib.nixosSystem {
        modules = [
          # hostPlatform, not the deprecated `system` argument: the
          # architecture is the one this packages.<system> output was asked
          # for (the systems matrix lists darwin too, hence the mkIf above).
          { nixpkgs.hostPlatform = system; }

          "${inputs.nixpkgs}/nixos/modules/installer/cd-dvd/installation-cd-minimal.nix"

          ({ pkgs, lib, ... }: {
            # The exact revision this image was built from, so the USB can
            # install it without a network clone. Read-only (a store path);
            # docs/USB.md copies it somewhere writable before editing.
            environment.etc."nixos-flake".source = lib.cleanSource ../.;

            environment.systemPackages = with pkgs; [ git vim ];

            # scripts/setup.sh, `nix build` and `nixos-rebuild --flake` all
            # need flakes; the minimal installer profile leaves them off.
            nix.settings.experimental-features = [ "nix-command" "flakes" ];
          })
        ];
      }).config.system.build.isoImage;
    };
}
