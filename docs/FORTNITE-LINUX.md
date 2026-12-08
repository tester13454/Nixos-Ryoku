# Fortnite on Linux — Epic's beta, and how this repo boots it

**Status: 2026-12-03. Fortnite is playable on Linux (beta since 2026-12-02).**
The Windows build runs through Proton, installed and launched from Epic's
native Linux launcher, gated by **Easy Anti-Cheat Linux v2**. This repository
now ships the boot chain that makes that possible on NixOS:
`my.features.fortniteReady` builds a separate protected-game entry around the
prebuilt, **CachyOS-signed** `linux-cachyos-eac` kernel and the CachyOS-signed
systemd-boot. Your everyday system keeps booting Limine with the stock kernel.

This page is the runbook. Read the whole thing before touching Secure Boot.

## What Epic shipped

From the EOS announcement and its FAQ:

- Fortnite's **Windows version** runs on Linux through Proton, from the new
  **Epic Games Launcher** (Linux preview since 2026-10-14).
- Tested and supported: **Bazzite, CachyOS, Fedora, Omarchy, Ubuntu**. "Any
  distro that meets the requirements … should be compatible."
- **No tournaments** yet — they have integrity requirements v2 does not cover.
- **Steam Deck / Steam Machine are excluded**: SteamOS does not support the
  Secure Boot features v2 relies on.
- A failed check shows an error, **never a ban**.

EAC v2 installs no kernel module. It requires, at protected-game start:

| # | Requirement | What it means |
|---|---|---|
| 1 | Kernel **and** every module signed with a well-known key | The running kernel image must verify against Epic's list |
| 2 | TPM 2.0 enabled | Firmware exposes `/sys/class/tpm/tpm0` |
| 3 | Secure Boot enabled, only well-known keys in `db` | Firmware rejects anything else |
| 4 | Measured boot | The boot manager extends PCRs with what it loaded |
| 5 | IOMMU on, passthrough off | `iommu.passthrough=0` |
| 6 | Kernel lockdown, integrity mode | Blocks even root from tampering with the kernel |
| 7 | Kexec disabled at boot | `sysctl.kernel.kexec_load_disabled=1` |
| 8 | BPF LSM active | `lsm=…,bpf` |

Epic's published well-known list (October) is Canonical, Fedora, Universal
Blue, Debian, openSUSE, SUSE Linux Enterprise, Rocky Linux, Microsoft UEFI CA
and AlmaLinux. CachyOS is **not** on that published list, but CachyOS shipped
`linux-cachyos-eac` plus a CachyOS-signed systemd-boot for the launch, and the
NixOS port that reached the Fortnite lobby on 2026-12-02 reports that Epic
accepted the **CachyOS EAC CA**. Treat that as beta behavior: it is not in the
published FAQ, and Epic can change it.

Epic's FAQ also answers the obvious question — you may keep your own Secure
Boot keys for every other boot path, because the requirement is scoped to "the
keys used to verify the boot chain and kernel modules for the boot session
where a protected game runs". Enrol your own keys in **db**, never as **MOKs**:
every enrolled MOK must be well-known.

## Why a kernel built by this flake cannot work

NixOS has no distribution signing key on Epic's list, and a locally built
kernel is signed with *your* key. The firmware would accept it (it is in your
`db`); EAC would not. Building with `boot.kernelPatches` to add lockdown does
not help either — it changes the signature, not who owns the key.

So this repo does what CachyOS does, with NixOS doing the initrd:

- `linux-cachyos-eac` is a **binary repackaging** of the Arch package from the
  CachyOS mirror (`pkgs/cachyos-eac`). The `bzImage` and all 6,594 modules keep
  the signatures CachyOS applied. The derivation only adds `depmod` metadata
  (`modules.dep` and friends), which pacman would normally write.
- The boot manager is the **CachyOS-signed systemd-boot**, installed as its own
  firmware entry. systemd-boot verifies against `db` and measures what it loads;
  Limine does neither, which is why the Limine entry NixOS generates for the
  specialisation is **not** EAC-valid.
- NixOS builds the **initrd** from that kernel's own module tree, so stage-1
  loads signed versions of the same kernel.
- The anti-cheat **systemd service** is declared by the configuration, because
  Epic's installer cannot run from inside Proton on NixOS (see error 13 below).

Nothing in the EAC boot chain is rebuilt, re-signed or stripped. `sbctl` must
never touch `EFI/cachyos-eac`: a second signature makes EAC treat the kernel as
tampered with.

## What the module installs

`my.features.fortniteReady = true` (already on in `hosts/nixos.nix`) adds:

| Path / command | What it is |
|---|---|
| `specialisation.fortnite` | the EAC kernel + a NixOS initrd for it, with `lockdown=integrity lsm=landlock,lockdown,yama,integrity,bpf iommu.passthrough=0 intel_iommu=on amd_iommu=on module.sig_enforce=1 sysctl.kernel.kexec_load_disabled=1` |
| `cachyos-eac-enroll-db` | one-time Secure Boot key setup (own key + CachyOS EAC CA) |
| `cachyos-eac-sign` | signs this machine's own boot chain with the sbctl key; never the CachyOS files. `nixified switch`/`update`/`boot` run it automatically at the end of the run |
| `cachyos-eac-install` | copies the CachyOS-signed boot manager, kernel and NixOS initrd to the ESP, writes the loader entry and a firmware entry |
| `cachyos-eac-boot-once` | sets EFI `BootNext` to that entry and reboots |
| `cachyos-eac-verify` | post-boot check of every EAC requirement plus the signatures |
| `fortnite-readiness` | read-only requirement checker (also lists the EAC service) |
| `sbctl`, `sbsigntool`, `efibootmgr`, `mokutil` | the tools the runbook calls by hand |

The daily generation is untouched: same kernel, same command line, same
bootloader. The specialisation is a **second boot path**, not a replacement.

## Runbook

### 0. Know what can break

Enabling Secure Boot changes what the TPM measures. **BitLocker** on a dual
boot may ask for its recovery key; a **TPM-bound LUKS** volume may ask for its
passphrase. Have both ready, and know how to disable Secure Boot in the
firmware before you start. This machine's Secure Boot was disabled in December
2026 (`bootctl status`), so the runbook starts from Setup Mode.

### 1. Build the entry

```sh
sudo nixos-rebuild switch --flake ~/nixos#nixos
```

The first build downloads ~190 MB of CachyOS packages and builds an initrd from
their module tree. The EAC kernel is **not** compiled.

### 2. Install Fortnite and copy Epic's anti-cheat helper

Install Fortnite from the Epic Games Launcher (`my.features.epicGamesLauncher`),
then copy `EasyAntiCheat_EOS_Setup` out of the game's `EasyAntiCheat` directory
inside the Proton prefix — for example:

```sh
find ~/.local/share/com.epicgames.eglv2 -name 'EasyAntiCheat_EOS_Setup' -type f
```

Put it somewhere stable and point the module at it:

```nix
my.fortnite.eacSetupBinary = "/home/mst/eac/EasyAntiCheat_EOS_Setup";
```

Rebuild (`nixified switch` re-signs the boot chain at the end of the run).
Without this, the first protected
launch fails with **"Easy Anti-Cheat service installation failed with 13"** —
Epic's FHS helper cannot load `libsystemd.so.0` from the Proton sandbox. The
service is socket-activated and only runs while a protected game runs.

### 3. Secure Boot keys (one time)

If the firmware is not in Setup Mode and you have no sbctl keys:

1. Firmware setup → disable Secure Boot → clear the Secure Boot keys (ASUS:
   Advanced → Boot → Secure Boot → Key Management → delete keys).
2. Confirm: `sudo sbctl status` (Setup Mode: Enabled).
3. Enrol:

```sh
sudo cachyos-eac-enroll-db            # review the plan
sudo cachyos-eac-enroll-db --execute  # create own keys + enrol Microsoft + CachyOS EAC CA
```

`db` must list your **Database Key**, Microsoft's certificates and
**CachyOS EAC CA**. Do not run it twice: sbctl does not deduplicate and firmware
key storage is small.

If you already use Secure Boot with sbctl keys, the same command switches to the
append path (`--append --partial db`) and keeps everything enrolled.

### 4. Sign your own boot chain

```sh
sudo cachyos-eac-sign
sudo sbctl verify        # every file must show a tick
```

This signs **Limine, the fallback loader and the NixOS kernels** with your key —
the everyday chain. It deliberately skips `EFI/cachyos-eac`. The EAC chain is
verified by the CachyOS EAC CA instead.

**After every rebuild** the boot manager and kernel copies under `/boot` are
rewritten and lose their signature, so the firmware would refuse to boot with
Secure Boot on. `nixified switch`, `nixified update` and `nixified boot` now end
by running `sudo cachyos-eac-sign` themselves — the only step left is the
reboot. A bare `sudo nixos-rebuild switch` bypasses that, and so does a switch
made while `NIXIFIED_NO_SIGN=1` is set: sign by hand before rebooting, or the
firmware will refuse the new generation. (Selecting an older generation, or
disabling Secure Boot, gets you back.)

### 5. Install the EAC entry

```sh
sudo cachyos-eac-install --dry-run            # review
sudo cachyos-eac-install --write-loader-conf
```

Files written:

```
ESP/EFI/cachyos-eac/systemd-bootx64.efi   CachyOS-signed systemd-boot
ESP/EFI/cachyos-eac/vmlinuz               CachyOS-signed EAC kernel
ESP/EFI/cachyos-eac/initrd                NixOS initrd for that kernel
ESP/loader/entries/cachyos-eac.conf       boot entry
ESP/loader/loader.conf                    default = cachyos-eac.conf
```

`--write-loader-conf` matters here: this ESP already has a
`loader/loader.conf` from an older systemd-boot install, whose default is a
stale NixOS entry. Without the flag, the CachyOS boot manager would follow that
default and start the wrong kernel. The boot **order** is not changed: Limine
stays the everyday default, and the new "CachyOS EAC" firmware entry is only
used when you ask for it.

Keep ~50 MiB free on the ESP.

### 6. Boot it

Enable Secure Boot in the firmware, then:

```sh
sudo cachyos-eac-boot-once      # sets BootNext and reboots
```

`BootNext` applies to one boot only; the next reboot returns to Limine. You can
also pick "CachyOS EAC" in the firmware's one-time boot menu — but never start
`linux-cachyos-eac` from the Limine menu.

### 7. Verify, then play

```sh
sudo cachyos-eac-verify     # all checks must pass
fortnite-readiness          # independent, read-only second opinion
```

Then start Fortnite from the Epic Games Launcher. The launcher downloads
GE-Proton itself into `~/.local/share/com.epicgames.eglv2/compat/runtime/`.
Expect one polkit prompt on the very first protected launch while EAC records
the product id and authorises your user.

## Verifying by hand

```sh
uname -r                                   # 7.3.7-2-cachyos-eac
cat /proc/cmdline                          # lockdown=integrity module.sig_enforce=1 …
cat /sys/kernel/security/lockdown          # [integrity]
cat /sys/kernel/security/lsm               # …,bpf
cat /sys/module/module/parameters/sig_enforce   # Y
cat /proc/sys/kernel/kexec_load_disabled   # 1
mokutil --sb-state                         # SecureBoot enabled
sbctl list-enrolled-keys | grep 'CachyOS EAC CA'
systemctl status easyanticheat_eos.socket
```

## Troubleshooting

| What you see | Likely cause |
|---|---|
| Firmware: Secure Boot violation | CachyOS EAC CA not in `db`, or `sbctl` signed the CachyOS files (two signatures) |
| Boots, but the game says the system is not supported | wrong entry: the EAC options are missing from the measured cmdline. Check `/proc/cmdline`, then `sudo cachyos-eac-boot-once` |
| Kernel panic, root cannot be mounted | the EAC kernel was started with another kernel's initrd; re-run `cachyos-eac-install` |
| `dmesg`: `module verification failed` | an unsigned or out-of-tree module; the EAC kernel only loads its own signed modules |
| Game starts, EAC complains about the environment | IOMMU off in firmware, or `iommu.passthrough` not 0; run `cachyos-eac-verify` |
| Error 13 on first launch | `my.fortnite.eacSetupBinary` not set / binary not built; see step 2 |
| Limine starts instead of the EAC entry | firmware lost the entry after an update/reset; re-run `cachyos-eac-install` |

## Known limitations

- **One data point.** The approach was verified end to end on one AMD machine
  (systemd-boot, sbctl keys) on 2026-12-02: Secure Boot + TPM boot, every check
  green, anti-cheat service running, Fortnite in the lobby. This repo adapts it
  to Limine + a NixOS specialisation; that exact combination has not been
  booted here yet. Firmware, GPU and future EAC builds can all differ.
- **Beta.** Tournaments are unsupported, Epic may tighten checks, and the
  CachyOS CA trust is not in the published key list.
- **No out-of-tree modules.** The EAC kernel only loads modules signed at its
  build time, so `boot.extraModulePackages` are dropped for that entry. On this
  host that is the Flydigi Vader 3 Pro driver: the controller falls back to
  generic HID in the EAC session. NVIDIA/ZFS/r8125 have prebuilt CachyOS
  packages but are not wired up here; a ZFS root is refused by an assertion.
- **No VirtualBox/Genymotion.** The EAC kernel ships no `vboxdrv`,
  `vboxnetadp` or `vboxnetflt`, so `vboxnet0.service` would sit out its full
  90 s device timeout waiting for `/dev/vboxnetctl`. The specialisation
  disables that unit and its address config; use the normal generation for
  VirtualBox or Genymotion.
- **Pinned kernel.** `pkgs/cachyos-eac/version.json` pins 7.3.7-2 and its hash.
  Module ABI only matches that exact kernel. When the mirror rolls forward the
  fetch fails loudly; update `pkgver`, `modDirVersion`, `pkgrel` and `hash`
  (the URL is predictable) to the current `linux-cachyos-eac` package.
- **Shared ESP config.** The CachyOS systemd-boot reads the same
  `loader/loader.conf` and `loader/entries/` as any other systemd-boot on this
  partition.
- **Re-signing is tied to `nixified`** (step 4): `switch`, `update` and `boot`
  re-sign at the end of the run, but a bare `nixos-rebuild switch` does not.
  Putting it in an activation script would cover every rebuild, including
  switches this repo did not drive — deliberately not done, because it writes
  Secure Boot state from inside the activation that might be rolling back.

## Sources

- <https://onlineservices.epicgames.com/news/eac-linux-v2-brings-fortnite-to-linux-in-beta>
- <https://onlineservices.epicgames.com/news/introducing-easy-anti-cheat-linux-v2>
- <https://www.epicgames.com/help/c-34254770/c-33726977/linux-a22610900>
- <https://wiki.cachyos.org/configuration/easy_anti_cheat>
- <https://cachyos.org/blog/2611-november-release/>
- <https://github.com/nonetrix/nix-cachyos-kernel-eac> (working NixOS port, GPL-2.0)
- <https://www.easy.ac/support/articles> (player guide)
