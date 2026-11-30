# Distributed llama.cpp over RPC (NixOS + Windows)

Two machines on the LAN, one model, one API. The NixOS workstation runs
`llama-server` and offloads part of the model to a second machine that runs
`ggml-rpc-server`.

| Role        | Host              | Address       | Port   |
|-------------|-------------------|---------------|--------|
| API client  | NixOS (Dramatis)  | 192.168.1.31  | 38417  |
| model server (loopback only) | NixOS (Dramatis) | 127.0.0.1 | 38419 |
| RPC server  | Windows           | 192.168.1.108 | 47613  |

The NixOS address is DHCP: `.100` in old notes, `.112` after that, `.31`
now; some firewall examples below still use the older ones. Pin it with a
DHCP reservation, or update the Windows rules with `Set-NixosClient.ps1`.

### Port 38418 belongs to another project — do not use it

`myLlamaRpc.modelPort` is loopback-only and here is **38419**, not the
module default of `port + 1`. Loopback 38418 is owned by the
E-Comerence/VANTAGE stack (`~/Projects/E-Comerence/split`), which solves
the same problem the other way round: its `windows-model-tunnel.service`
forwards loopback 38418 to a llama-server *on the Windows box* over SSH,
and `model-gateway.service` puts an authenticated proxy on
`127.0.0.1:8010` in front of it. It never speaks the RPC protocol.

Using 38418 here fails in two ways at once, both seen on 2026-11-12:

- `llama-server` cannot bind and restart-loops every 5s:
  `E srv start: couldn't bind HTTP server socket, hostname: 127.0.0.1, port: 38418`.
- The failure is masked. The front door still accepts on 38417 and proxies
  to 38418, which is the tunnel, so requests succeed — answered by the
  *Windows* model. The tell is the model path in the reply: a
  `C:\AI\models\...` path means the tunnel, `/var/lib/llama-rpc/...` means
  this RPC client.

A quick check that the RPC path is really the one serving, on a spare port
that no other service owns:

```sh
BIN=$(systemctl show -p ExecStart --value llama-server | grep -o '/nix/store/[^ ]*-llama-cpp-rpc[^ ]*/bin/llama-server' || true)
# or take it from the launcher script the unit points at
"$BIN" --rpc 192.168.1.108:47613 --list-devices    # expect RPC0 (peer GPU) + RPC1 (peer RAM)
```

## Current build (2026-11): prebuilt binaries, protocol 8

The Nix side no longer compiles llama.cpp. `pkgs/llama-cpp-rpc` fetches
upstream's prebuilt release archive (`b12110`, llama.cpp v0.9.0, Vulkan +
RPC). `pkgs/llama-cpp-rpc-legacy` fetches `b11429` (v0.6.0) for old peers.
The model is LiquidAI LFM3 1.7B Q8_0, and `remoteOnly = true` keeps every
layer and the KV cache on the peer.

Both ends must agree on the RPC **major** protocol version:

| Build  | llama.cpp | RPC protocol | Notes |
|--------|-----------|--------------|-------|
| b11429 | v0.6.0    | 7.0.0        | old Windows installs; predates LFM3 |
| b11450 | --        | 8.0.0        | first 8.x build |
| b12110 | v0.9.0    | 8.0.1        | current default |

Use `myLlamaRpc.rpcProtocol = "7"` to run the old client against an
un-upgraded Windows server. That path cannot load LFM3 (support landed
upstream on 2026-10-27, after v0.6.0), so it also needs an older model.
The real fix is to update the Windows side.

## Upgrading the Windows peer

`ggml-rpc-server` on port 47613 is a **tensor-compute protocol only**. It
has no file transfer, no command execution and no self-update, so it
cannot be used to push its own upgrade. Ollama's HTTP API is a different
thing: `/api/pull` can fetch a model on a remote Ollama, but it cannot
replace an installed binary either.

To replace the Windows `ggml-rpc-server`, use a real management channel
(RDP, OpenSSH Server, WinRM, or SMB) and run
`scripts/win-pc-upgrade-llama-rpc.ps1` there. It stops the task, backs up
the current binaries, downloads the matching release, copies it in,
optionally fixes the firewall allowance and restarts the task. `-ClientIP` is
optional: it defaults to this machine's current address, resolved from
`dramatis.local` (the address is DHCP and the MAC randomised, so a hardcoded
value rots). The rule should admit only that address, because the RPC server
has no authentication. The SSH rule on win-pc is different: it is scoped to
`192.168.1.0/24`, not to one address, so an address change can never lock the
admin tunnel out again.

## The model

**Ornith 1.5 35B-A3B, Q4_K_M** (`qwen35moe` architecture: a hybrid of gated
delta net and full attention, every fourth layer).

| | |
|---|---|
| Repo | `bartowski/Ornith-1.5-35B-A3B-GGUF` |
| File | `Ornith-1.5-35B-A3B-Q4_K_M.gguf`, 20.4 GiB |
| Parameters | 35B total, 3B active per token |
| Layers | 41 |
| KV cache | 640 MiB at 32K context -- only every fourth layer keeps one, and it has two KV heads |

Unsloth publishes no GGUF for the 1.5 35B-A3B (only the 122B), so
bartowski's imatrix-calibrated build is used: an imatrix quant measures
better than a plain quant at the same bit width.

**Never go below a 4-bit quant.** The weights are what dominates the split.
A 3-bit quantisation would save about 5GB, which would fit on a single card
-- and would leave the entire point of the distributed setup unused.

### How the split is decided

`-ngl auto` and `--fit-target`, not a hand-written tensor split:

* `-ngl auto` hands the decision to llama.cpp's fit logic, which measures
  the memory each device actually has free and fills the devices in turn.
  It fills the **remote device first** (the remote devices are enumerated
  before the local one), so the peer gets the larger share -- as far as its
  VRAM allows.
* `--fit-target` is the free memory to leave on each device, in the same
  order: remote GPU, remote CPU, local GPU. The local card gets the largest
  margin because it is shared with the other models on this machine.

Measured on this machine (RX 9060 XT, 16GB) against a peer with a 10GB
card:

| | free VRAM | weights |
|---|---|---|
| peer GPU (`RPC0`) | 10074 MiB | 8133 MiB (17 layers) |
| local GPU (`Vulkan0`) | 16304 MiB | 11449 MiB (24 layers) |
| host | | 802 MiB (the token embedding, host-mapped by design) |

The peer cannot hold more: its whole card is smaller than the local one.
**Most of the model on the peer is only possible if the peer also exposes
its RAM over RPC** -- see Plan B below. With the peer's RAM in the pool the
same model splits as:

| | weights |
|---|---|
| peer GPU | 6969 MiB |
| peer RAM (`RPC1`) | 7222 MiB |
| local GPU | 5922 MiB |

That is 70% of the model on the peer, `42/42 layers offloaded to GPU`, and
**no CPU spill on this machine at all**.

## Layout

| Where | What |
|-------|------|
| `pkgs/llama-cpp-rpc/default.nix` | prebuilt llama.cpp **b12110** (v0.9.0), Vulkan + RPC, protocol 8.0.1 |
| `pkgs/llama-cpp-rpc-legacy/default.nix` | prebuilt llama.cpp **b11429** (v0.6.0), protocol 7.0.0, for un-upgraded peers |
| `modules/llama-rpc.nix` | the module: launcher, systemd units, watcher, firewall, options |
| `hosts/nixos.nix` | the host's settings (peer address, ports, firewall interface) |

The `llama-cpp-050` build that the embedding/reranking sidecars use is a
separate derivation and is untouched by this.

## Why there is a launcher script

`llama-server --rpc HOST:PORT` does not fall back when the peer is
unreachable. `ggml/src/ggml-rpc/ggml-rpc.cpp` calls

    GGML_ABORT("Failed to connect to %s")

from `rpc_dispatcher::start()`, which is reached eagerly from
`ggml_backend_rpc_add_server()` while the backend registry is being built --
before the model is loaded. `GGML_ABORT` is a hard abort: the process dies
rather than running on the CPU. A server started with `--rpc` against a
machine that is off therefore crash-loops.

Layer placement is also decided once, at model load, so changing between
local and remote requires a restart.

So the mode is decided at launch and kept in sync afterwards:

* **`llama-rpc-launch`** probes `192.168.1.108:47613` and `exec`s
  `llama-server` either with `--rpc` or without it, then records which mode
  it chose in `/var/lib/llama-rpc/mode`.
* **`llama-rpc-watch`** (timer, every 15 s) compares a debounced reading of
  the peer against the recorded mode and restarts `llama-server` when they
  disagree. Two consecutive agreeing readings are required, so a wifi blip
  does not cause a restart.

### The peer cannot be probed while it is in use

`ggml-rpc-server` listens with a backlog of **one**
(`transport.cpp: listen(sockfd, 1)`) and serves **one client at a time**:
its loop is `accept() -> serve_client() -> accept()`.

While `llama-server` is connected, the peer is inside `serve_client()` and
does not accept anything else. A bare TCP probe of the peer at that moment
is not a liveness test, it is a queue-occupancy test: the first probe
completes the handshake in the kernel and succeeds, the connection sits in
the accept queue, the peer never accepts it, and every *later* probe has its
SYN dropped and times out. A watcher that probes every 15 s would conclude
the peer had died while it was serving happily, and restart in a loop.

The watcher therefore probes the peer **only in local mode**, where nothing
is connected to it and the accept queue is empty. In RPC mode it reads the
client's health instead: if the peer had died, `ggml.cpp` would have
aborted the server (`Remote RPC server crashed` is a `GGML_ABORT`, which no
C++ `catch` can intercept), systemd would have restarted the unit, and the
launcher would have re-probed and recorded local mode.

## Operating it

    systemctl status llama-server
    journalctl -u llama-server -f
    journalctl -u llama-rpc-watch -f
    cat /var/lib/llama-rpc/mode        # local | rpc
    cat /var/lib/llama-rpc/watch-state  # observed / candidate / streak / blocked

The log shows the split between the two GPUs. With `-lv 5` (the service's
default, see the `verbosity` option) `llama.cpp` reports per-device
placement:

    load_tensors: offloaded 49/49 layers to GPU
    load_tensors:      Vulkan0 model buffer size = 17524.42 MiB
    llama_kv_cache: RPC0[192.168.1.108:47613] KV buffer size = ...
    llama_kv_cache:    Vulkan0 KV buffer size = ...

`-lv 5` is not cosmetic: `common.cpp` sets ggml's log level to
`GGML_LOG_LEVEL_ERROR` unless the verbosity reaches `LOG_LEVEL_DEBUG` (5),
so below that the offload report is suppressed entirely.

## Security

* `ggml-rpc-server` has **no authentication**. Upstream says so in
  `tools/rpc/README.md`: *"Never run the RPC server on an open network or in
  a sensitive environment!"*
* On the Nix side nothing inbound is needed for RPC: this machine is the
  client and connects out. Port 47613 is **not** opened here.
* The only inbound port opened is the llama-server API/UI, and only on the
  LAN interface:

      -A nixos-fw -i wlp8s0 -p tcp -m tcp --dport 38417 -j nixos-fw-accept

* The launcher runs as the dedicated `llama-rpc` system user (in the `video`
  and `render` groups). The watcher runs as root, because it has to restart
  a unit; it is a oneshot with no credentials.
* **Never port-forward 47613.** The Windows firewall rule must admit
  192.168.1.112 and nothing else.

## Plan B: the Windows side

The two ends must speak the same RPC protocol. The default build
(`b12110`) speaks **RPC protocol 8.0.1**; the legacy build (`b11429`)
speaks **7.0.0**.

> **The rolling release builds are NOT cross-compatible across the 7/8
> boundary.** `b11429` is the last build on 7.0.0 and `b11450` is the first
> on 8.0.0. A mismatched major version makes the client abort with
> `RPC server version mismatch`.

### The exact build to use

    https://github.com/ggml-org/llama.cpp/releases/download/b12110/llama-b12110-bin-win-vulkan-x64.zip
    https://github.com/ggml-org/llama.cpp/releases/download/b12110/llama-b12110-bin-win-sycl-x64.zip

`b12110` is the build number of the `v0.9.0` tag
(commit `cd959bae9`), i.e. exactly the version fetched by
`pkgs/llama-cpp-rpc`, and it speaks RPC protocol 8.0.1.

An un-upgraded peer still runs `b11429` (v0.6.0, protocol 7.0.0); that pair
only works with `myLlamaRpc.rpcProtocol = "7"`, and not with LFM3.

The complete, ready-to-paste instruction set for the Windows side — install,
service, firewall and SSH administration — is
[`docs/WINDOWS-PEER-PROMPT.md`](WINDOWS-PEER-PROMPT.md).

The vulkan zip contains (verified, not assumed):

    ggml-rpc-server.exe   <- the RPC server
    ggml-rpc.dll          <- the RPC backend
    ggml-vulkan.dll       <- the Vulkan backend, so the GPU is exposed

and so does the **sycl** zip, plus the SYCL backend:

    ggml-rpc-server.exe   <- the RPC server
    ggml-rpc.dll          <- the RPC backend
    ggml-sycl.dll         <- the Intel SYCL (oneAPI Level-Zero) backend
    sycl9.dll, mkl_sycl_blas.6.dll, sycl-ls.exe

Same build number ⇒ same RPC protocol (7.0.0) both ways, so the SYCL
server is drop-in compatible with this client.

**Use the SYCL build on the Intel Arc if it can be made to run.** Intel's
own prefill/decode kernels through Level-Zero use the card's XMX units and
other dedicated instructions; the generic Vulkan path is considerably
slower for the small, sequential per-token workloads (each delta-net layer
is a run of tiny matrix ops, of which the peer holds ~17 per token). The
Q4_K_M Ornith measures ~7-8 tok/s distributed over Vulkan on the peer; the
same split on SYCL should be several times faster. Try SYCL first, fall
back to Vulkan only if the SYCL runtime cannot find the card (run
`sycl-ls.exe` from the same zip: it must list the Arc under a level-zero
backend; if the Intel "compute runtime" driver is missing, `sycl-ls.exe`
prints nothing and you go back to the vulkan zip).

The official release workflow builds with `-DGGML_RPC=ON`, so the RPC server
is in the release artifacts; only the *version* has to match.

### Running it

    ggml-rpc-server.exe -H 192.168.1.108 -p 47613 -d SYCL0,CPU

* `-H` binds the listener. Use the machine's **LAN address**, not
  `0.0.0.0` and not `127.0.0.1` -- the client is on another machine.
* `-p 47613` matches the Nix side.
* **`-d <card>,CPU` exposes the card *and* the machine's RAM.** This is
  what puts most of the model on the peer: `ggml-rpc-server` exposes one
  device per name, and without the CPU entry the peer's RAM cannot take
  any of the model. With it, the client sees two remote devices
  (`RPC0` = the card, `RPC1` = the RAM), the remote devices are enumerated
  *before* the local card, and the fit puts the overflow there instead of
  on this machine's CPU.
  The device names are whatever `ggml-rpc-server` prints at startup --
  `SYCL0` for a SYCL card, `Vulkan0` for Vulkan, `CPU` for the processor.
  If the card shows up under a different name, use that.
* The server prints the devices it exposes. It must list the Intel GPU
  **and** the CPU.

Run it headless (a scheduled task at startup, or `nssm`/`sc.exe`), not
interactively: the client is the only thing that should ever connect.

### Boot persistence and recovery

The live peer uses the native Task Scheduler task `llama-rpc` (SYSTEM, boot
trigger, restart 999x at one-minute intervals, no execution limit). That task
already survives a reboot on its own.

`scripts/win-pc-persist-llama-rpc.ps1` adds the second layer. Run it elevated
on the Windows PC (or copy it to `C:\llama-rpc\tools` and run it there):

    powershell -ExecutionPolicy Bypass -File .\win-pc-persist-llama-rpc.ps1

It installs and starts these pieces:

* `llama-rpc` is re-registered with explicit `StartWhenAvailable` and
  battery settings while keeping its boot trigger and action.
* `llama-rpc-watchdog` is a SYSTEM task that runs at boot and every five
  minutes. It checks the `ggml-rpc-server.exe` process **and** the listening
  socket, and restarts `llama-rpc` if either disappears. It waits up to 30
  seconds during a boot start, so a slow bind is not mistaken for a crash.
  Its log is `C:\llama-rpc\logs\watchdog.log`.
* `sshd` gets Windows service recovery actions, so the management channel is
  restarted if it crashes.

The watchdog deliberately does not use a bare TCP connect as its health
check: `ggml-rpc-server` has a one-connection backlog, so a connected
`llama-server` can make a probe time out while the peer is healthy.

> **One client at a time.** `ggml-rpc-server` serves a single client at a
> time and listens with a backlog of one. Nothing else may connect to it.

### Windows firewall

Allow **inbound TCP 47613** from **192.168.1.112 only**:

    netsh advfirewall firewall add rule name="llama-rpc" dir=in action=allow protocol=TCP localport=47613 remoteip=192.168.1.112

Nothing else needs to be opened on the Windows box.

### Checking it

From the Nix machine:

    nc -z -w2 192.168.1.108 47613 && echo reachable

The Nix watcher picks the peer up within about 30 seconds (two 15 s probe
cycles) and restarts `llama-server` into RPC mode:

    llama-rpc-watch: peer state changed: local -> rpc
    llama-rpc-watch: mode mismatch: running=local desired=rpc; restarting llama-server.service
    llama-rpc-watch: server reached the requested mode (rpc)

## Verified peer state (2026-11-11)

Installed and tested end to end from this machine over SSH:

| | |
|---|---|
| OS | Windows 11 Pro build 26200 |
| CPU / GPU / RAM | Ryzen 7 3700X (16 threads), Arc B570, 15.9 GB |
| Backend | SYCL, llama.cpp `b12110` (0.9.0-dev), GPU device `SYCL0` |
| Task | `llama-rpc`, SYSTEM, AtStartup, restart 999x/1 min, no time limit |
| Persistence | `llama-rpc` boot task + `llama-rpc-watchdog` every 5 min; `sshd` service recovery |
| Command | `ggml-rpc-server.exe -H 0.0.0.0 -p 47613 -d SYCL0,CPU -t 16` |
| Network | Wi-Fi, DHCP — hence `0.0.0.0` plus a firewall scoped to .100/.112 |
| SSH | `jakep`, key-only, admin (High integrity), `AllowUsers jakep` |

`-H 0.0.0.0` rather than a literal address is deliberate while the peer is on
DHCP: binding a lease address makes the service fail to start after a lease
change. The firewall rule is then the only control, which is why it lists
exactly two addresses and not a subnet.

Measured with LFM3-1.7B-Q8_0, `--device RPC0`, 4K context:

| | |
|---|---|
| Model load | 138 s (1.8 GB GGUF uploaded over Wi-Fi) |
| Peer VRAM used | 1998 MiB of the B570 — weights and KV, nothing local |
| Generation | 14.7–17.4 tok/s |
| Prompt eval | 10–29 tok/s |

Those numbers are **latency-bound, not bandwidth-bound**: every layer's
matrices round-trip to the peer per token, so ~67 ms/token is roughly 32
layers of Wi-Fi round trip. Wired Ethernet to the Windows box is the single
biggest improvement available; a 1.7B model on a B570 should be an order of
magnitude faster locally.

### The GPU is shared with the owner's own model

`C:\AI\llama.cpp\llama-server.exe` may be running the owner's 27B
`Underdog-Saluki-27B-1.0-IQ2-mix.gguf` on `127.0.0.1:20131`, holding ~6.6 GB
of the B570. With `--device RPC0` this client only uses the peer's **GPU**, so
the two cannot be resident at once: with saluki loaded the RPC model has
~2.8 GB and its load fails. Stop saluki first:

    ssh jakep@192.168.1.108 'Stop-Process -Name llama-server -Force'

or restart it afterwards with its original command line:

    C:\AI\llama.cpp\llama-server.exe --model C:\AI\models\saluki\Underdog-Saluki-27B-1.0-IQ2-mix.gguf --host 127.0.0.1 --port 20131 --ctx-size 8192 --threads 14 --n-gpu-layers 999 --no-webui

Keeping it off the GPU permanently (or using a smaller quant/context) would
let the two coexist; otherwise the RPC load fails and the watcher counts it as
an RPC failure.

### Remote upgrade, tested

`scripts/win-pc-upgrade-llama-rpc.ps1` was run against the live peer over SSH
and replaces the binaries, restarts the task and re-points the firewall. Two
bugs found that way, both fixed:

* current Windows release zips are **flat** (no `llama-<build>/` directory),
  so the script now falls back to the extraction root;
* `-File` passes `a,b` as one string, so `-ClientIP` is split on commas, and
  the task is restarted *before* the firewall update so a firewall error can
  never leave the peer down.

    scp scripts/win-pc-upgrade-llama-rpc.ps1 jakep@192.168.1.108:C:/llama-rpc/tools/
    ssh jakep@192.168.1.108 'powershell -File C:\llama-rpc\tools\Update-LlamaRpc.ps1 -Build b12110 -Backend sycl -ClientIP 192.168.1.100,192.168.1.112'

and the launcher log shows which mode it started in:

    llama-rpc: mode=rpc (peer 192.168.1.108:47613 blocked=0) model=...

If the Windows box runs a llama.cpp whose protocol does not match, the
client aborts on every start. The watcher notices the repeated failures in
the journal, marks the peer unusable and falls back to local-only rather
than crash-looping:

    llama-rpc-watch: peer marked unusable; falling back to local-only
