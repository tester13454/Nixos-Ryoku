# REA Studio — local reverse-engineering UI

`my.features.rea = true` installs:

- **rea-agents** (`rea`) from npm `rea-agents@6.7.0`, with the bundled
  `reverse-engineer-anything` skill and `procps`/Node on its wrapper PATH.
- **Ghidra 12.1.4** and **JDK 21** (the versions REA validates).
- **Rea Studio**: a loopback-only web UI, PWA manifest, and desktop entry
  (`REA Studio`). It runs as the `rea-studio.service` systemd user service on
  `127.0.0.1:8733`.

The agent runs through the existing **OmniRoute** gateway
(`http://127.0.0.1:20128/v1`) with the existing **opencode** binary
(`1.18.31`). It uses the `rea` MCP server with the Ghidra provider.

## Prerequisites

`my.features.rea` uses the gateway provided by the AI-repair stack, so this
host also has:

```nix
aiRepair = true;
aiRepairOmniroute = true;
rea = true;
```

The assertion in `modules/rea-studio.nix` enforces that combination while
OmniRoute is the selected provider.

## OmniRoute client key

The gateway rejects unauthenticated requests with `401 AUTH_002`. Create a
**client API key** in the OmniRoute dashboard (`http://127.0.0.1:20128`), then
either:

- open **REA Studio → Setup → OmniRoute API key**, paste it, and press
  **Save**; it is written to `~/.config/rea-studio/omniroute.key` (mode 600);
- or export `OMNIROUTE_API_KEY` in the service environment;
- or point `REA_STUDIO_OMNIROUTE_KEY_FILE` at another user-readable file.

The key is only used for `Authorization: Bearer …` / `x-api-key` to the local
gateway. Upstream provider keys stay in OmniRoute's own storage
(`/etc/secrets/omniroute.env` and the OmniRoute volume).

## Use

1. Launch **REA Studio** from the app launcher, or open
   `http://127.0.0.1:8733/`.
2. Choose a target file or directory (the Browse/Folder buttons use Zenity),
   pick an analysis mode, and optionally add a focus question.
3. Press **Start analysis**. The UI streams the agent log, then shows the
   report when the run finishes.
4. Runtime capture is **off** by default. It only changes the brief; REA's
   bounded capture tools are still the only dynamic surface. Leave it off for
   untrusted targets.

Each run is stored under:

```
~/.local/state/rea-studio/runs/<id>/
  target.info.json   # resolved path, size, SHA-256 (files)
  prompt.md          # exact brief sent to the agent
  opencode.json      # isolated provider/MCP/agent config (mode 600)
  events.jsonl       # raw opencode JSON events
  job.log            # human-readable live log
  session.json       # opencode export
  report.md          # final assistant report
  status.json        # job state
```

## How the isolation works

The per-run opencode config:

- registers `mcp.rea = local ["rea", "mcp"]` with `GHIDRA_INSTALL_DIR`,
  `JAVA_HOME`, `REA_ANALYSIS_PROVIDER=ghidra`, and the compact schema profile;
- defines a primary `rea` agent whose prompt requires evidence and a
  `report.md`;
- denies `bash`, `webfetch`, `websearch`, `question`, and `task`;
- exposes file tools only to the run directory and the target; the brief forbids modifying the target;
- disables sharing and auto-update.

`opencode run --agent rea --auto --format json` is started with
`start_new_session=True`; the UI can cancel the whole process group and
enforces `REA_STUDIO_JOB_TIMEOUT` (default 3600 s). One job runs at a time.

The HTTP server binds loopback only, checks the `Origin` header on writes,
requires a per-process `X-Rea-Token`, caps request bodies, and validates
targets before use. It runs as the user, with `NoNewPrivileges` and
`PrivateTmp`.

## Useful commands

```bash
# Non-activating build
nix build .#nixosConfigurations.nixos.config.system.build.toplevel

# After the human switch
systemctl --user status rea-studio
journalctl --user -u rea-studio -f
curl -s http://127.0.0.1:8733/healthz

rea --version
GHIDRA_INSTALL_DIR=/nix/store/.../lib/ghidra \
JAVA_HOME=/nix/store/.../openjdk \
  rea doctor --provider ghidra --json

opencode debug config
opencode debug skill
opencode models omniroute
```

`rea doctor` treats NixOS as an unsupported distribution for its automated
Hopper/setup path; the Ghidra provider checks themselves (version, headless
launcher, native decompiler, JDK) are healthy. Do **not** run `rea setup` to
"fix" that on NixOS: it mutates user config and is not needed here.

## Troubleshooting

- **OmniRoute 401 / no models** — add the client key in Setup. Confirm the
  gateway is up: `curl -i http://127.0.0.1:20128/v1/models`.
- **`rea` MCP fails to start** — run `rea --version` from the Home Manager
  profile and check `journalctl --user -u rea-studio`. The wrapper includes
  Node, `procps`, Python, and coreutils.
- **Ghidra analysis fails** — check the `GHIDRA_INSTALL_DIR` and `JAVA_HOME`
  values in the generated `opencode.json`; run `rea doctor --provider ghidra
  --json` with the same environment.
- **The report is missing** — inspect `job.log`, `events.jsonl`, and
  `session.json` in the run directory. The UI extracts the final assistant
  text if the agent did not write `report.md`.
- **Port conflict** — set `my.reaStudio.port` in `hosts/nixos.nix`; the module
  passes it to the desktop entry and the service. Manual runs of
  `rea-studio-open` default to 8733 unless `REA_STUDIO_PORT` is set.

## Updating REA

Bump `version` and the npm tarball `hash` in
`pkgs/rea-agents/default.nix`, regenerate a lockfile from the new tarball's
`package.json` (without dev/optional dependencies):

```bash
cd /tmp && mkdir rea-lock && cd rea-lock
curl -sL https://registry.npmjs.org/rea-agents/-/rea-agents-<ver>.tgz -o rea.tgz
tar -xzf rea.tgz && cp package/package.json .
node -e 'const fs=require("fs");let p=JSON.parse(fs.readFileSync("package.json"));delete p.devDependencies;delete p.optionalDependencies;fs.writeFileSync("package.json",JSON.stringify(p,null,2))'
npm install --package-lock-only --ignore-scripts

nix shell nixpkgs#prefetch-npm-deps -c prefetch-npm-deps package-lock.json
# copy package-lock.json into pkgs/rea-agents/ and the printed hash into npmDepsHash
```

Then `git add -A` and rebuild.
