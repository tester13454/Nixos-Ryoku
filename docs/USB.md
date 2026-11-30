# Bootable USB

`nix build .#usb` produces a bootable NixOS installer image that carries this
checkout. Boot it on the target machine, install, then run the normal
onboarding — the USB replaces "download a NixOS ISO and clone the repo".

Two deliberate properties:

- It is built from the stock **minimal installer** profile, not from
  `hosts/<name>.nix`. No hardware UUIDs, accounts, secrets or feature
  toggles from this machine end up on the stick, so it boots on any EFI or
  BIOS machine and cannot half-install the wrong host.
- The checkout is baked in at `/etc/nixos-flake` — the exact revision the
  image was built from — so installing does not depend on GitHub being
  reachable. It is a read-only store path: copy it somewhere writable before
  editing it.

## 1. Build the image

    nix build .#usb
    ls -lh result/iso/

`result/iso/*.iso` is a hybrid image: written to a whole disk it boots both
EFI and legacy BIOS machines. Building activates nothing.

## 2. Write it to the stick

    lsblk                     # find the stick: /dev/sdb, /dev/mmcblk0, ...
    sudo dd if=result/iso/*.iso of=/dev/sdX bs=4M status=progress conv=fsync
    sync

`of=` is the **whole disk**, never a partition (`/dev/sdb`, not
`/dev/sdb1`). This erases the stick. Re-run `lsblk` after plugging it in and
check the size before pressing Enter — the wrong device here destroys the
wrong disk.

## 3. Install from it

Boot the stick (usually F12/F11/Esc at power-on for the boot menu).

### A. Guided (recommended)

Install NixOS normally from the stick — a stock minimal profile is enough —
reboot into the new system, then follow [docs/ONBOARDING.md](ONBOARDING.md)
using the checkout the stick already carries instead of a clone:

    cp -r /etc/nixos-flake ~/nixos && chmod -R u+w ~/nixos && cd ~/nixos
    sudo ./scripts/setup.sh <host>

`setup.sh` generates the hardware file from the installed system (real
UUIDs), writes the host profile with `programs.nixified.flakeAttr = "<host>"`
so `nixified` targets the new machine rather than whichever attr built the
installer, builds without activating, then switches.

### B. One shot, from the live image

Partition and mount the target at `/mnt` (NixOS manual, "Installation"), then:

    cp -r /etc/nixos-flake ~/nixos && chmod -R u+w ~/nixos && cd ~/nixos

    # Hardware for the target disk, not for the live stick
    sudo nixos-generate-config --root /mnt
    cp /mnt/etc/nixos/hardware-configuration.nix hosts/<host>-hardware.nix

    # Host profile from the template
    cp hosts/_generic.nix hosts/<host>.nix
    $EDITOR hosts/<host>.nix    # username, hostname, features; and change
                                # ./_generic-hardware.nix to ./<host>-hardware.nix

    sudo nixos-install --flake .#<host>

`nixos-install` creates the accounts and copies the exact system closure; it
runs no activation on the live image. `setup.sh` itself wants an installed
system (it reads the real disks for the hardware file), so it is path A, not
this one.

## What it does not do

- **No persistence.** The live image is a read-only squashfs. Anything
  written while booted from the stick — including a `nixos-rebuild switch` —
  is gone after reboot. Install to disk (or boot the installed system) for a
  writable machine.
- **No secrets.** `/etc/secrets` is provisioned per machine by
  `scripts/provision-secrets.sh` after installation (ONBOARDING.md §4).
- **No activation.** Building and writing the stick touch no system
  configuration; the only switch is the human-run one after installation.
