# Persistent terminal shell (tmux hub + sshd)

A server-side **tmux** running on Dramatis (this Linux box) is the single hub for
all terminal work. Every terminal — local kitty windows *and* `ssh` logins from
any other device — attaches to the same session, so:

- **closing a terminal window by accident loses nothing** (the tmux server owns
  the shells; the window is just a view),
- **switching devices is free**: from win-pc or any phone/other machine,
  `ssh dramatis` drops you into the exact same session,
- **the Windows remote shell is just a tmux window**: the `main` session has a
  `win` window running `ssh win-pc`, so toggling between "remote Windows" and
  "local Linux" is one keystroke, not a new terminal.

```
                 ┌──────────────────────── Dramatis (192.168.1.100) ─────────────────────────┐
 kitty (local) ──┤  tmux server                                                              sshd :22 ├─┐
 Windows Terminal│   session "main"                                                          │ │
  ssh dramatis ──┤     window "local"  (fish on Linux)                                         │ │
  (from win-pc)  │     window "win"    ──ssh──> jakep@192.168.1.108 (win-pc, PowerShell)        │ │
                 └───────────────────────────────────────────────────────────────────────────┘ │
                                                                                                │
   win-pc (192.168.1.108) already runs OpenSSH, pubkey-only, AllowUsers jakep ◄───────────────────┘
   (C:\ProgramData\ssh\administrators_authorized_keys holds this host's ~/.ssh/id_ed25519.pub)
```

## Why tmux (and not a "better" alternative)

Researched 2026-11: for **remote/server-side persistence over SSH**, tmux is still
the right tool — it is on every host, ~4 MB RSS, fully scriptable, and its
detach/reattach model is exactly the "switch devices" primitive needed here.
Zellij (friendlier UI, built-in resurrection, native Windows since 0.44) works
over SSH too but is not present on arbitrary remote hosts and uses more memory;
GNU screen does the persistence job but is dated. **mosh** is included as the
complement for flaky/roaming links (`mosh win-pc` instead of `ssh win-pc`; tmux
still owns persistence). WezTerm's mux / herdr are client-side or niche — not
needed since kitty is local-only and Windows Terminal is just an SSH client.

## Files

| File | Role |
| --- | --- |
| `modules/persistent-shell.nix` | sshd (key-only, port 22 LAN), authorized key, linger, tmux+mosh in systemPackages, mosh UDP ports |
| `hosts/nixos.nix` | `my.persistentShell.enable = true;` |
| `packages.nix` | `tmux`, `mosh` in the user profile |
| `home.nix` | `programs.tmux` (resurrect+continuum), `programs.ssh` aliases (`win-pc`, `dramatis`), fish conf.d mapping, boot-time `tmux-hub` user service |
| `dotfiles/tmux/tmux.conf` | tmux config (loaded as `programs.tmux.extraConfig`) |
| `dotfiles/bin/ssh-win` | the shell inside the `win` window: reconnects by itself when win-pc reboots, sleeps, or the wifi drops |
| `dotfiles/bin/tmux-win` | jump-or-create helper behind `C-b g` / `C-b l` |
| `dotfiles/fish/conf.d/persistent-shell.fish` | auto-attach every interactive shell to session `main` |
| `files/persistent-shell/` | snippets to install on win-pc / in Windows Terminal |

## Apply

```sh
cd ~/nixos
sudo nixos-rebuild switch --flake ~/nixos#nixos    # system + home-manager (HM is a NixOS module here)
```

(No sudo in the agent sandbox, so this last step is yours — everything evaluates
and the home-manager activation can also be applied standalone with
`nix build ~/nixos#nixosConfigurations.nixos.config.home-manager.users.mst.activationPackage`
then running its `activate`.)

## Day-2 usage

- Open any terminal (kitty locally, `ssh dramatis` remotely) → you are in `main`.
- **Toggle Windows ↔ Linux — exact keys:** the tmux prefix is **Ctrl+B**.
  Press and release **Ctrl+B**, then press **g** (go to the `win` window,
  `ssh win-pc`), or **l** (back to `local`), or **L** (previous window).
  Prefix-free alternative: **Alt+G** / **Alt+L** directly. (`C-b` means
  "Ctrl+B then, separately, the next key" — not holding Ctrl for both.)
  If the `win` window is missing or its pane died (win-pc was asleep),
  the toggle re-creates it on the spot via `~/.local/bin/tmux-win`.
- `C-b s` session picker · `C-b w` window picker · `C-b c` new window ·
  `C-b |` / `C-b -` splits · `C-b d` detach (everything keeps running).
- The `win` window does not run `ssh` directly: it runs `~/.local/bin/ssh-win`,
  which reconnects with backoff (5s doubling to 60s) when win-pc reboots,
  sleeps, or the wifi drops. Typing `exit` in PowerShell still closes the pane;
  `Ctrl-C` during a retry wait stops the retrying. Nothing is preserved across
  a reconnect — the remote side is a fresh PowerShell, as with any ssh.
- fish helpers: `ta` attach · `tw`/`tl` jump to win/local window · `ts` fzf session switch.
- Close the whole terminal window any time — reopen and you are back exactly
  where you were. Even a reboot is fine: continuum saves every 15 min and
  resurrect restores on server start (`C-b C-r` forces a manual restore).
- `remain-on-exit` is on, so a failed `ssh win-pc` leaves the window visible —
  just rerun `ssh win-pc` in it once the Windows box is awake.
- Opt out of auto-attach for one raw terminal: `TMUX_HUB_OFF=1 kitty`.
- Flaky link while roaming: `mosh win-pc` (UDP 60000-61000 open) instead of ssh.

### UI inside tmux (fastfetch emblem)

`ryoku-fastfetch` draws the emblem with the kitty graphics protocol in kitty
itself; on any other terminal (tmux panes, Windows Terminal over ssh) it falls
back to **chafa**, which is why `chafa` is in `packages.nix` — without it the
readout renders with `--logo-type none` (no emblem, text flush left). The
emblem PNG must exist at `~/.config/fastfetch/fastfetch-emblem.png`; if ryoku
theming ever drops it, re-link it:

```sh
ln -sf ~/.local/share/ryoku/assets/brand/fastfetch-emblem.png ~/.config/fastfetch/fastfetch-emblem.png
```

## win-pc side (already done + one snippet)

- win-pc runs OpenSSH with `AuthenticationMethods publickey`, `AllowUsers jakep`,
  and this host's key in `C:\ProgramData\ssh\administrators_authorized_keys`
  (fingerprint verified against `~/.ssh/known_hosts`:
  `SHA256:Y7XQGsUdqqlY0C2ctHH7yrr+B7o/9DrV7uUCZud9+Hw`).
- To go the other way (Windows → Linux hub), install two snippets from
  `files/persistent-shell/`:
  1. copy `win-pc-ssh-config` to `C:\Users\jakep\.ssh\config` — gives `ssh dramatis`;
  2. authorize win-pc's own key on Dramatis:
     `ssh-copy-id -i ~/.ssh/id_ed25519 mst@dramatis.local` (run on win-pc), or paste
     `C:\Users\jakep\.ssh\id_ed25519.pub` into `~/.ssh/authorized_keys` on Dramatis;
  3. optional: add `windows-terminal-profile.json` as a Windows Terminal profile
     (`"commandline": "ssh dramatis"`) for a one-click hub tab.

## Security notes

- Linux sshd: port 22 open on the LAN, **key-only** (`PasswordAuthentication no`,
  `PermitRootLogin no`), mst's pubkey authorized declaratively.
- Dramatis' LAN IP is DHCP and its Wi-Fi MAC is randomised
  (`modules/spectrum-bypass.nix`), so the address changes freely. `home.nix`
  therefore points `Host dramatis` at `dramatis.local` (mDNS via avahi; verified
  resolvable from win-pc on 2026-11-16). When `my.features.dramatis` turns on
  Tailscale (`modules/remote-access.nix`), prefer the MagicDNS name
  `dramatis.<tailnet>.ts.net` for off-LAN use.
- win-pc is reachable at 192.168.1.108:22 with the existing key; host key pinned.

## Troubleshooting

- `C-b g` shows a dead `win` pane with an ssh error → win-pc was unreachable;
  press `C-b g` again once it is awake (the pane is respawned), or just type
  `ssh-win` in the dead window (`remain-on-exit` keeps it visible). A pane
  running `ssh-win` normally does not die: it prints `[ssh-win] peer
  unreachable …` and reconnects by itself.
- The `win` pane sits at `[ssh-win] retrying in 60s` and never connects → check
  the peer: `ping 192.168.1.108`, then its firewall rules (`llama-rpc`,
  `OpenSSH SSH Server (sshd)`) must list this host's *current* address; a DHCP
  change silently blocks both.
- `ssh: Bad owner or permissions on ~/.ssh/config` → the config must be a real
  file owned by you, mode 600 (OpenSSH refuses HM's store symlink, whose target
  is owned by `nobody`). home.nix writes it via `home.activation` for exactly
  this reason; to fix a live system by hand:
  `cp -L ~/.ssh/config /tmp/c && rm ~/.ssh/config && install -m600 /tmp/c ~/.ssh/config`.
- `ssh win-pc` says "No route to host" while win-pc is up → its IP changed
  (DHCP) or its NIC is still asleep; check `ipconfig` on win-pc and update
  `HostName` in the ssh config + `networking.hosts` in `hosts/nixos.nix`.
- `ssh win-pc` fails after win-pc reboots with a changed host key → remove the
  old line: `ssh-keygen -R 192.168.1.108`, then reconnect (expected fingerprint
  above).
- Auto-attach loops or hijacks an IDE terminal → `TMUX_HUB_OFF=1 <terminal-app>`.
- Session didn't restore after reboot → `tmux ls` (server up?), then
  `C-b C-r`; saves live in `~/.local/share/tmux/resurrect/`.
- `tmux-hub` service failed at boot (e.g. win-pc unreachable, ssh window shows
  an error) → the session is still fine; rerun `ssh win-pc` in the `win` window.
