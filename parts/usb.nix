# parts/usb.nix — `nix build .#usb`: a bootable USB installer for this flake.
#
# The image is the stock NixOS minimal installer profile (deliberately NOT
# built from hosts/<name>.nix: no machine's UUIDs, accounts or secrets ride
# along, so it boots the same anywhere) plus:
#
#   /etc/nixos-flake                 this checkout, exactly as built
#   /etc/ryoku-installer/install.sh  scripts/install-to-disk.sh
#
# tty1 hands its autologin shell to that installer once per boot: it lists the
# internal disks, wipes the one you confirm, creates the btrfs layout
# configuration.nix expects (@, @nix, @home, @swap, @snapshots, a swapfile on
# @swap), writes hosts/<host>.nix for the machine, and runs nixos-install.
# tty2 is a normal root shell. See docs/USB.md.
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
            # the installer copies it before editing.
            environment.etc."nixos-flake".source = lib.cleanSource ../.;

            # The guided installer the tty1 shell execs into, and the boot repair
            # it hands over to when an install finished building but the disk
            # still has no boot entry.
            environment.etc."ryoku-installer/install.sh".source = ../scripts/install-to-disk.sh;
            environment.etc."ryoku-installer/repair-boot.sh".source = ../scripts/repair-boot.sh;

            # Partitioning, formatting, and the inspection commands the
            # installer prints. nixos-install/nixos-enter come with the
            # installer profile itself.
            environment.systemPackages = with pkgs; [
              btrfs-progs
              dosfstools
              gptfdisk
              openssl
              parted
              util-linux
              git
              vim
              # Wi-Fi: most laptops have no ethernet port and the install
              # needs the network, so nmtui/nmcli and the supplicant are on
              # the image itself, not something to install later.
              networkmanager
              wpa_supplicant
              iw
              curl
              # Boot repair: limine is the loader the installed system uses
              # (configuration.nix), so the image needs it to write a fallback
              # EFI/BOOT/BOOTX64.EFI when the install's own limine step failed.
              # efibootmgr comes with the installer profile, but the repair
              # relies on it too, so pin it. jq reads the installed system's
              # boot.json (kernel, initrd, kernel params).
              jq
              limine
              efibootmgr
            ];

            # Wi-Fi association on the live medium. The installer profile
            # ships NetworkManager, but pin the backend explicitly so the
            # image never depends on iwd (this file also has to work when the
            # operator's own configuration.nix is not in scope).
            networking.networkmanager.wifi.backend = lib.mkDefault "wpa_supplicant";

            # iwlwifi, rtw88/rtw89, ath10k/ath11k, brcmfmac and the regulatory
            # database: without these a card enumerates and never associates.
            hardware.enableRedistributableFirmware = lib.mkDefault true;

            # scripts/install-to-disk.sh, `nix build` and `nixos-rebuild
            # --flake` all need flakes; the minimal installer leaves them off.
            nix.settings.experimental-features = [ "nix-command" "flakes" ];

            # nixos-install builds the target closure in the live store, which
            # is a tmpfs (RAM) on this image; zram keeps a first install from
            # being OOM-killed on an 8 GiB machine.
            zramSwap.enable = true;

            # The stock installer profile autologins its unprivileged `nixos`
            # user; this image's shell hands over to an installer that
            # partitions disks, so the autologin shell has to be root. (The
            # live medium is already passwordless by design.)
            services.getty.autologinUser = lib.mkForce "root";

            # Hand the autologin shell to the installer, once per boot, on the
            # console a person is actually looking at: tty1 normally, or the
            # serial console when the machine was booted headless with
            # console=ttyS0. The marker means leaving the installer (its
            # shell option) drops back to a normal root shell.
            environment.loginShellInit = ''
              if [ ! -e /run/ryoku-installer-started ]; then
                _ryoku_console=$(cat /sys/class/tty/console/active 2>/dev/null || true)
                if printf '%s' "$_ryoku_console" | grep -qE 'tty0|tty1'; then
                  _ryoku_tty=/dev/tty1
                elif printf '%s' "$_ryoku_console" | grep -q 'ttyS0'; then
                  _ryoku_tty=/dev/ttyS0
                else
                  _ryoku_tty=/dev/tty1
                fi
                if [ "$(tty 2>/dev/null || true)" = "$_ryoku_tty" ]; then
                  : > /run/ryoku-installer-started 2>/dev/null || true
                  exec ${pkgs.bash}/bin/bash /etc/ryoku-installer/install.sh
                fi
              fi
            '';
          })
        ];
      }).config.system.build.isoImage;
    };
}
