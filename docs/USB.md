# Bootable USB installer

`nix build .#usb` produces a bootable NixOS image that carries this checkout
*and* a guided installer. Boot it on the target machine, pick the disk, answer
four questions, and end up with this flake installed on that machine.

Two deliberate properties:

- It is built from the stock **minimal installer** profile plus
  `scripts/install-to-disk.sh`, not from `hosts/<name>.nix`. No hardware UUIDs,
  accounts, secrets or feature toggles from this machine end up on the stick,
  so it boots the same anywhere and cannot half-install the wrong host. The
  host profile on the target is written from `hosts/_generic.nix`.
- The checkout is baked in at `/etc/nixos-flake` — the exact revision the
  image was built from — so the target's host profile starts from that
  revision, not from whatever is on GitHub later.

## 1. Build the image

    nix build .#usb
    ls -lh result/iso/

`result/iso/*.iso` is a hybrid image: written to a whole disk it boots both EFI
and legacy BIOS machines. Building activates nothing.

## 2. Write it to the stick

    lsblk                     # find the stick: /dev/sdb, /dev/mmcblk0, ...
    sudo dd if=result/iso/*.iso of=/dev/sdX bs=4M status=progress conv=fsync
    sync

`of=` is the **whole disk**, never a partition (`/dev/sdb`, not `/dev/sdb1`).
This erases the stick.

## 3. Boot it and install

Boot the stick (usually F12/F11/Esc at power-on). tty1 hands its autologin
shell to a small menu — **install** or **repair an existing install's boot** —
and tty2 is a normal root shell. When the machine is booted headless with
`console=ttyS0`, the menu follows the serial console instead.

**Pick the UEFI entry for the stick**, not the legacy/CSM one. This flake's
bootloader is limine in EFI mode (`biosSupport = false`), so an install done
from a legacy-BIOS boot produces a disk the firmware cannot boot. The
installer now refuses to partition in that case instead of building for hours
and failing at the last step.

The install path asks, in order:

1. **Flake host name** — becomes `hosts/<name>.nix` and the flake attribute
   (`nixosConfigurations.<name>`); defaults to the current hostname.
2. **Primary username** and **hostname** — written as `ryoku.host.username`
   and `networking.hostName`.
3. **Password** for that user (hashed into the profile; root stays locked).
4. **Disk** — a numbered list of internal disks. The live medium and any disk
   with a mounted partition are never offered.

It then prints the disk's current contents, and refuses to continue until you
type the disk's name (e.g. `nvme0n1`) and confirm once more. Nothing is written
before that.

### What it creates

    /boot       1 GiB vfat EFI system partition (label NIXBOOT)
    /           btrfs subvol=@            compress=zstd:3, noatime
    /home       btrfs subvol=@home        compress=zstd:3, noatime
    /nix        btrfs subvol=@nix         compress=zstd:3, noatime
    /swap       btrfs subvol=@swap        nodatacow, noatime + /swap/swapfile
    /.snapshots btrfs subvol=@snapshots   noatime

The swapfile is 16 GiB on disks ≥ 120 GiB, 8 GiB ≥ 60 GiB, otherwise 4 GiB;
zram swap from `configuration.nix` is active in every case. This is the layout
`configuration.nix` and the hardware template assume, so `btrfs.autoScrub`,
btrbk snapshots and the swapfile unit all line up without further edits.

Then it generates `hosts/<name>-hardware.nix` from the real disks (with the
canonical mount options above), writes `hosts/<name>.nix` from
`hosts/_generic.nix`, sets `programs.nixified.flakeAttr = "<name>"`, and runs
`nixos-install --flake`. Finally it copies the checkout to
`/home/<user>/nixos`, which is where `nixified` and `provision-secrets.sh`
expect it.

The profile it writes is the **minimal** one: `nixified` on, every other
toggle off. That is the install's own speed-up — far fewer packages to fetch
and build, and no background stacks on a machine nobody has configured yet —
and the desktop is still the complete Ryoku/Hyprland session. Adding stacks
later takes one command and no reinstall (§4).

### Requirements and expectations

- **UEFI.** `configuration.nix` uses limine with `biosSupport = false`, so the
  installed machine must boot in UEFI mode. The stick itself boots either way;
  the installer stops when it is not in UEFI mode (override with `--force`).
- **Boot loader check.** `nixos-install` finishes with limine writing the ESP
  and adding a firmware NVRAM entry. If that step fails — or succeeds but the
  firmware keeps no entry — the disk would have nothing to boot. After the
  install the image checks for `<ESP>/EFI/BOOT/BOOTX64.EFI` and writes it
  (limine + its config) when it is missing, so there is always a boot path.
  The same check runs when `nixos-install` fails after the build finished.
- **Network — wired or Wi-Fi, no cable needed.** The install fetches the
  flake inputs and builds the system, so it needs the internet, and it is the
  long step (a first Ryoku build can take hours on a laptop). The image ships
  NetworkManager with the wpa_supplicant backend, `nmtui`/`nmcli`, `iw` and
  the full `linux-firmware` set, so a laptop's Wi-Fi card associates with no
  extra packages.

  The installer checks `cache.nixos.org` **before it touches the disk**. If the
  machine is offline it lists the Wi-Fi devices it found and offers `nmtui` on
  the same console — Enter, pick the network, type the password, come back —
  then re-checks. It refuses to partition unless you explicitly choose
  "install anyway" (or pass `--force`), so the worst case is a refused
  install rather than a wiped disk with nothing on it. tty2 is a root shell if
  you would rather run `nmtui` there.
- **Disk space and RAM.** `nixos-install` builds the system into the
  *target's* own store, on the disk being installed, so the build does not
  have to fit in RAM; the live store only holds the checkout and the flake
  inputs.   A fresh profile's closure is about 33 GiB, which is checked after
  formatting (the installer warns, and asks, on a smaller disk). zram is on,
  and the target's swapfile is enabled for the live system while it builds, so
  a memory spike during the compile goes to disk instead of stopping the
  install.
- **Build parallelism.** RAM, not CPU, decides how the build goes: `max-jobs`
  stays at **1**. Two derivations at once means two toolchains' compilers in
  memory at the same time, and that is what has OOM-killed installs on this
  image — the kernel kills the build, the console comes back as a bare root
  prompt, and it looks like a crash with no error. The speed comes from
  `cores`: as many compiler threads inside that one derivation as the RAM holds
  (~2 GiB each, up to one per CPU), so a 12-core / 16 GiB box builds with 8
  threads. The values are printed before the build starts, and the installer
  adds the target's swapfile to the live system's swap for the duration so a
  spike goes to disk. Pass `--jobs N` / `--cores N` to change them (`--cores 2`
  for a quiet, cooler run on battery); `--jobs 2` and up still works but warns,
  because that is the setting that runs out of memory. The installer writes the
  same numbers into `hosts/<name>.nix` as `nix.settings`, so a later
  `nixos-rebuild` builds the same way instead of falling back to NixOS' default
  of one build per CPU with every core inside each.

### Non-interactive use

`scripts/install-to-disk.sh` also accepts flags for automation:

    install-to-disk.sh --device /dev/nvme0n1 --host myhost --user me \
      --hostname myhost --password '…' --yes --force

`--yes` on a non-loop device additionally requires `--force`, and `--yes`
without a working network is refused unless `--force` is also given;
`--skip-install` stops after partitioning, mounting and writing the profiles.
`--jobs` / `--cores` set the build parallelism described above.

## 4. After the first boot

Log in as the user you created. The greeter preselects **Hyprland**
(`programs.ryoku.defaultCompositor` in `ryoku.nix`); the niri and mango
sessions are installed too, so the session picker switches compositor at login
without a rebuild.

All feature toggles start off except `nixified`, so the first install is the
Ryoku desktop and nothing else. Add stacks to the same host file whenever you
want them:

    sudo ./scripts/setup.sh <host> --preset desktop    # flatpak, AppImages, AI gateways
    sudo ./scripts/setup.sh <host> --preset gaming     # Steam, OBS, Sunshine, Epic, Android VMs
    sudo ./scripts/setup.sh <host> --preset full       # every public stack
    sudo ./scripts/setup.sh <host> --customize         # decide toggle by toggle
    sudo ./scripts/provision-secrets.sh                # per-machine secrets (optional stacks)

`setup.sh` is for an *installed* system: it keeps the hardware file generated
from the running machine, offers a swapfile if one is missing, builds with the
machine's own parallelism, and switches. Each preset only flips
`my.features.*` lines in `hosts/<host>.nix`, so `git diff` shows exactly what
was enabled and turning a stack off is the same command with the preset
re-applied or the flag edited by hand.

## 5. Repair a system that does not boot

If the install finished (the build takes hours and succeeds) but the machine
then shows **nothing to boot** — no entry in the firmware boot menu — the
bootloader step is missing, not the system. Boot the stick again, in **UEFI**
mode, choose **2) Repair the boot of an existing install**, and pick the disk.

`scripts/repair-boot.sh` then:

- finds the installed root (`/nix/var/nix/profiles/system/boot.json`) and its
  ESP (the `/boot` entry in that system's `fstab`),
- copies the installed limine to `EFI/BOOT/BOOTX64.EFI` with its `limine.conf`
  beside it — the path every UEFI firmware falls back to, so it boots with no
  NVRAM entry at all,
- adds a `Ryoku rescue` firmware entry when the EFI variables are writable
  (a full NVRAM is reported, not fatal),
- if the ESP holds no limine at all, writes a self-contained rescue entry
  instead: kernel and initrd copied onto the ESP plus a generated config, using
  limine from the live image.

The repair reads the ESP's device from the mounted `/boot` and the installed
system from the target's own store, so it works on a system that was installed
minutes ago and has never booted — that is exactly the state in which the
fstab- and store-based lookups used to fail with "no installed NixOS found".
`/nix`, a separate subvolume in this layout, is mounted for it.

Nothing on the installed root is modified, nothing is rebuilt, and no data is
touched. It is also callable from a shell on a running system:

    sudo ./scripts/repair-boot.sh --list
    sudo ./scripts/repair-boot.sh --root /dev/nvme0n1p2

Once the installed system boots, reinstall the real boot menu the normal way
(`sudo nixos-rebuild boot --flake ~/nixos`), which also writes the NVRAM entry.

If instead the build itself stopped (no system on the disk at all), the
installer prints the failure's log path, `df -h` of the target, and the exact
`nixos-install --root /mnt --flake …` line that resumes the build without
repartitioning. Every run is also written to `/tmp/ryoku-install.log`, and to
`/var/log/ryoku-install.log` on the target once it is mounted.

## What it does not do

- **No persistence.** The live image is a read-only squashfs. Anything written
  while booted from the stick — including a `nixos-rebuild switch` — is gone
  after reboot. Install to disk (or boot the installed system) for a writable
  machine.
- **No secrets.** `/etc/secrets` is provisioned per machine by
  `scripts/provision-secrets.sh` after installation (ONBOARDING.md §4).
- **No activation.** Building and writing the stick touch no system
  configuration; the only switch is the human-run one after installation.
- **No dual-boot / shrink.** It erases the whole disk; it does not shrink an
  existing OS or add entries for one.
