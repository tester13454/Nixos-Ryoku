# Fortnite on Linux — Epic's announcement, and what it takes on NixOS

**Status: 2026-10-21. Fortnite is *not* playable on Linux yet. This page
records what Epic announced, which of their requirements this machine
already satisfies, which ones are out of reach, and what the NixOS project
is doing about the rest.**

## What Epic announced (2026-10-14)

Two posts on the same day:

- **[Epic Games Store news — "The new Epic Games Launcher is finally here in
  Preview"](https://store.epicgames.com/news/epic-games-launcher-preview)** —
  Epic's first-party launcher, rebuilt on Tauri/WebView, ships for Windows,
  macOS and **Linux** (AppImage and `.deb`). It is the first native Linux
  Epic Games Store client ever.
- **[Epic Online Services tech blog — "Introducing Easy Anti-Cheat Linux
  v2"](https://onlineservices.epicgames.com/news/introducing-easy-anti-cheat-linux-v2)**
  — the anti-cheat rebuild that gates Fortnite.

The exact wording, from the EGS post:

> "To bring Fortnite to Linux, we are rebuilding Easy Anti-Cheat (EAC) and
> working with distro maintainers on security requirements. Once it's working
> with a **critical mass of distro maintainers**, we'll bring Fortnite to
> Linux **via the Epic Games Launcher**."

And from the EOS post:

> "This is why Fortnite isn't available on Linux yet, but it's coming."

**Still unknown:** no release date, no Steam Deck support, no statement on
whether the Linux build is native or the Windows build under the launcher's
bundled GE-Proton, no Linux system requirements, and the "critical mass"
threshold is undefined. GamingOnLinux still lists Fortnite → Easy Anti-Cheat
→ **Broken**.

## How EAC Linux v2 works

It installs **no kernel module**. At protected-game launch it checks a
handful of system requirements, then runs a **systemd service** and **eBPF
programs** for as long as the game is open. A failed check produces an error
message — **never a ban**.

## The eight requirements, and this machine

`fortnite-readiness` (shipped by `my.features.fortniteReady`) checks all of
them against the running system. Here is the state of this machine.

| # | Epic's requirement | This machine | How it is met |
|---|---|---|---|
| 1 | Kernel **and** every module signed with a key on Epic's **well-known** list | ✗ | **Not reachable from a config.** Needs a distribution-owned CA, a Microsoft-signed `shim`, and an entry on Epic's list. See "The blocker" below. |
| 2 | TPM 2.0 present and enabled | ✓ | The firmware exposes `MSFT0101` (TPM 2.0). `security.tpm2.enable` in the protected profile. |
| 3 | Secure Boot on, **only well-known keys** | ✗ | Secure Boot is currently *disabled* in the firmware (`bootctl status`: "disabled (setup)"). Even enabled with a self-signed key it fails #1 — Epic requires every enrolled MOK to be well-known. |
| 4 | Measured boot | ✓ | Limine 12.9.3 (installed) has supported measured boot since 12.1.0; `measured_boot: yes` is set in `boot.loader.limine.extraConfig`. Limine extends PCR 8/9 and needs the firmware to expose `EFI_TCG2_PROTOCOL`. |
| 5 | IOMMU on, passthrough off | ✓ | `iommu.passthrough=0` and `iommu.strict=1` in the protected boot entry. (On AMD the IOMMU is on by default; `amd_iommu=on` is *not* a valid kernel option — only `off`/`force_enable`/`force_isolation` are.) |
| 6 | Kernel lockdown, integrity mode, enabled at boot | ✗ | nixpkgs' stock kernel is built with `CONFIG_SECURITY_LOCKDOWN_LSM=no`, so `lockdown=integrity` would be a no-op. Making it real means a **second kernel** (a patched one) plus a rebuilt initrd — deliberately not done, see below. |
| 7 | Kexec explicitly disabled at boot | ✓ (in the protected entry) | `sysctl.kernel.kexec_load_disabled=1` on the kernel command line — the *boot-time* form Epic asks for, the same one RakuOS uses. `boot.kexec.enable = false` as well. |
| 8 | BPF LSM loaded and active | ✓ | Already true: `lsm=landlock,yama,bpf`. |

### A note on requirement 6 (lockdown) and the "no second kernel" decision

`CONFIG_SECURITY_LOCKDOWN_LSM` selects `CONFIG_MODULE_SIG`, and under
`lockdown=integrity` the kernel **refuses unsigned modules** regardless of
`module.sig_enforce` (`kernel/module/signing.c`:
`security_locked_down(LOCKDOWN_MODULE_SIGNATURE)`).

Making the requirement real on NixOS means a *patched* kernel, via
`boot.kernelPatches` with `structuredExtraConfig`:

```nix
boot.kernelPatches = [
  {
    name = "eac-linux-v2-lockdown";
    patch = null;
    structuredExtraConfig = {
      SECURITY_LOCKDOWN_LSM.tristate = lib.mkForce "y";
      SECURITY_LOCKDOWN_LSM_EARLY.tristate = lib.mkForce "y";
      MODULE_SIG.tristate = lib.mkForce "y";   # Kconfig selects it anyway
    };
  }
];
```

That works — the kernel builds, and the config comes out with
`CONFIG_SECURITY_LOCKDOWN_LSM=y` — but it means a **second full kernel
build** plus a rebuilt initrd for the specialisation, every time the kernel
config changes. nixpkgs' deterministic per-module signing (`kmodigest`)
landed upstream in [nixpkgs#571181](https://github.com/NixOS/nixpkgs/pull/571181)
on 2026-10-14 — **after** the nixpkgs revision this flake is pinned to
(2026-07-29) — so until the pin moves past it, out-of-tree modules built
outside the kernel derivation are unsigned and would be refused under
lockdown anyway. The **Vader 3 Pro driver** (`pkgs/hid-vader3`) is the
casualty.

Since Fortnite is not released for Linux yet, the trade is not worth it:
**the protected boot entry uses the stock kernel**, and requirement 6 is
reported as *failed* by `fortnite-readiness` rather than papered over. When
Fortnite actually ships, enable the patch above, move the nixpkgs pin past
#571181, and the requirement becomes satisfiable with the Vader 3 Pro driver
still working.

## The blocker: requirement 1

Epic's "well-known" list has nine entries — Canonical, Fedora, Universal
Blue, Debian, openSUSE, SUSE Linux Enterprise, Rocky Linux, AlmaLinux and
the Microsoft UEFI CA. Those are the Linux Foundation's **Microsoft UEFI CA**
keyholders: the public certificate is free, the **private key is not** — it
is only given to the distributions the Linux Foundation has signed
agreements with.

Consequences for NixOS:

- **NixOS is not an LF member** and has deliberately chosen independent
  governance (NixOS Foundation board, 2024), so it has no path to that key.
- Epic's own FAQ says explicitly that **NixOS (like Arch, Gentoo, CachyOS,
  Garuda and Nobara) does not pass today**, and that *every* enrolled MOK
  must be well-known — so a self-signed sbctl/Limine/Lanzaboote key cannot
  work either.
- Epic's list is maintained privately for now; opening it up and taking
  community PRs was promised, not done.

### It is not impossible — it is unfinished

**RakuOS** (2026-10-17) proves the technical path end to end: a distro-owned
key, a Microsoft-signed `shim` + GRUB, `lockdown=integrity`,
`module.sig_enforce=1`, `iommu.passthrough=0`, `sysctl.kernel.kexec_load_disabled=1`,
the BPF LSM, every out-of-tree driver signed in CI, and a `rakuos eac-check`
command. Its own words:

> "on a correctly set up machine the result is **yellow**, not green. RakuOS
> meets every requirement on its side, but the RakuOS key still has to be
> added to Epic's list of well-known keys. We're waiting on Epic for that
> step."

So the hard part is organisational, not technical.

### What the NixOS project is doing

[nixpkgs#549372 — "Tracking: End-to-end NixOS boot security"](https://github.com/NixOS/nixpkgs/issues/549372)
(opened 2026-08-05 by @emilazy and @ElvishJerricco, funded by the **NLnet
NGI Fediversity** grant `NixOS-verifiedboot`). All six linked PRs are merged:

| PR | Merged | What it landed |
|---|---|---|
| #545457 `autopen: init` | 2026-08-27 | a signing tool that runs *inside* Nix builds, keeping builds pure and reproducible |
| #549373 `mkSignedPackages: init` | 2026-08-28 | signs `shim`, `systemd-boot`, `fwupd-efi`. *"Signing of kernel images will come in a follow-up PR"* — **that PR does not exist yet** |
| #571141 / #571142 / #571170 | 2026-10-09/10/11 | kernel builder cleanups; keep `vmlinux` so a signed `vmlinuz.efi` can be rebuilt afterwards |
| #571181 `kmodigest` | 2026-10-14 | `MODULE_SIG = yes`, `SECURITY_LOCKDOWN_LSM = yes`, deterministic per-module certificates |

The project's own position (Emily, [NixOS Discourse,
2026-10-15](https://discourse.nixos.org/t/eac-linux-v2-requirements-vs-boot-security-work-in-549372/80560/9)):

> "I wouldn't be holding your breath to play Fortnite on NixOS when EAC
> Linux v2 launches! That said, I don't think there should be any **technical**
> obstacle to having NixOS trusted by Epic. The requirements seem **wholly
> compatible** with our work."

and, on the remaining steps:

> "Getting official first-party NixOS hardware-backed signing keys deployed,
> successfully going through the shim review process and Microsoft signing,
> and coordinating with Epic to get NixOS trusted would all individually be
> significant further milestones beyond the current technical work."

Getting a `shim` signed by Microsoft means: a Microsoft Partner Center
account, an **EV code-signing certificate** (paid), the volunteer
[shim review board](https://github.com/rhboot/shim-review) (typically 2–3
months), an FIPS 140-2 L2 HSM, and a signed SPDX SBOM. Rocky Linux's
[submission #529](https://github.com/rhboot/shim-review/issues/529) is the
recent worked example: accepted 2026-04-17, signed 2026-05-20.

**NixOS is not asking users to contact Epic** while the keys do not exist
yet — the request would be premature. This machine's own readiness is
therefore a *preparation*, not a solution.

## What this flake does about it

### `my.features.epicGamesLauncher`

Installs the **Epic Games Launcher** (Epic's native Linux Preview build)
from `pkgs/epic-games-launcher`. There is no nixpkgs package for it — only
`heroic` (the third-party client) and `legendary-gl` exist.

The package is built from Epic's official **AppImage**, unpacked and run
inside an FHS environment via nixpkgs' `appimageTools`:

- the AppImage is a self-contained bundle (its own GTK 3, WebKit2GTK and
  ICU 70) and its inner binaries are dynamically linked against
  `/lib64/ld-linux-x86-64.so.2` — which on NixOS is the *"this is not a Nix
  binary"* stub. `appimageTools` exists for exactly that: it extracts the
  AppImage and runs its `AppRun` under bubblewrap with a working loader and
  a coherent set of X11/GL libraries.
- the desktop entry is written here (the AppImage's own `Exec=EpicGamesLauncher
  %u` does not point at the FHS wrapper), and the 256×256 icon is taken
  from the AppImage.

**Why the AppImage and not the `.deb`?** Epic ships both. The `.deb` is the
tidier artifact — a plain Tauri/WebKit2GTK app that links against system
libraries, so nixpkgs' own `webkitgtk_4_1` could be used instead of a
bundled copy. It was the first implementation here, and it *runs*: the app
starts, the web process spawns, the React frontend completes its startup
and the launcher reports `paint_observed=true`. But on this machine
(Wayland/Hyprland, AMDGPU) it never presents anything — the window stays an
empty gray/black surface showing the desktop through it. Neither
`WEBKIT_DISABLE_COMPOSITING_MODE=1` nor overriding `GDK_BACKEND` changed
that. The AppImage, in its FHS environment, renders the UI correctly. Since
the launcher is in Preview and ships new builds several times a week,
"works" beats "tidier".

The download URL is **version-agnostic** (Epic's CDN redirects it to the
current build), and the redirect's `Location` header names that build's
version — so a HEAD request detects a new release without downloading
anything. That is exactly what the repo's updater does:

- **`nixified update`** (which runs `check-updates`) probes the URL with a
  HEAD request, compares the version against `version =` in the package
  file, and on a mismatch prefetches the new AppImage's hash, rewrites
  `version` and `hash`, and builds the package to verify. The launcher is
  its registry entry with the `redirect` probe type in
  `pkgs/check-updates/default.nix`.
- **Standalone**: `nix run .#nixosConfigurations.nixos.pkgs.epic-games-launcher.updateScript`
  performs the same self-editing bump by hand.

The only manual case left is a hash mismatch at build time (for example if
Epic publishes between the probe and the fetch), and its error message
carries the new hash to paste.

### `my.features.fortniteReady`

Prepares the machine and makes the remaining gap measurable:

- **a separate protected-game boot entry** — a NixOS *specialisation*
  (`specialisation.fortnite`), reachable from the Limine menu or with
  `sudo /run/current-system/specialisation/fortnite/bin/switch-to-configuration test`.
  It carries the command line `iommu.passthrough=0 iommu.strict=1
  sysctl.kernel.kexec_load_disabled=1`, plus `security.tpm2.enable` and no
  kexec service. **The daily system is untouched** — it keeps the stock
  kernel and the stock command line, exactly as Epic's FAQ suggests
  ("you can easily toggle between an anti-cheat compatible boot path for
  playing protected games and one that you control yourself").
  It uses the **stock kernel** on purpose: see the note on requirement 6
  above — a patched kernel is not worth building for a game that is not
  released yet. Only the initrd is rebuilt (it carries the different
  command line).
- **`fortnite-readiness`** — a read-only, unprivileged checker that reports
  every requirement with a "Fix:" line. Run it any time:

  ```
  fortnite-readiness
  ```

  It exits 0 when every locally verifiable requirement passes and 1
  otherwise; requirements that cannot be decided from user space (the
  well-known key check) are reported as UNKNOWN rather than failed.

- **measured boot** in the Limine configuration (global, and harmless —
  Limine falls back to "no" when the firmware has no `EFI_TCG2_PROTOCOL`).

## What the launcher can and cannot do today

The launcher is live and works: it signs in, browses the store and installs
games. Windows-only titles are run through **GE-Proton**, which the launcher
downloads itself into `~/.local/share/com.epicgames.eglv2/compat/runtime/`
— nothing to configure on the NixOS side.

**Fortnite itself is not in the store for Linux yet.** When it lands, it will
be distributed through this launcher, and it will need the protected boot
entry.

## Sources

- <https://store.epicgames.com/news/epic-games-launcher-preview>
- <https://onlineservices.epicgames.com/news/introducing-easy-anti-cheat-linux-v2>
- <https://launcher.epicgames.com/> (launcher system requirements)
- <https://github.com/NixOS/nixpkgs/issues/549372> (NixOS boot security)
- <https://discourse.nixos.org/t/eac-linux-v2-requirements-vs-boot-security-work-in-549372/80560>
- <https://rakuos.org/blog/release-2026-10-17> (a distro that meets every requirement today)
- <https://github.com/rhboot/shim-review> (getting a `shim` signed by Microsoft)
- <https://www.gamingonlinux.com/anticheat/> (live anti-cheat compatibility list)
