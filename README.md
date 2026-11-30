# Nixos-Ryoku

NixOS flake for this machine: Ryoku desktop (Hyprland + quickshell), the
character platform, local inference stack, and the declarative pin system.

## Documentation

- [nixified — the one command that manages this machine](docs/NIXIFIED.md) —
  the update/rebuild/verify/commit pipeline, all subcommands, recipes, and
  the rollback safety model.
- [AI-assisted update repair](docs/REPAIR.md) — failure-log capture, the
  shadow-worktree repair agent, the verification harness, and the
  human-gated switch.
- [AI Router](docs/AI-ROUTER.md) — the local 9Router gateway: one
  OpenAI-compatible endpoint over Antigravity/Claude Code/Codex/Copilot,
  free tiers, and API-key providers.
- [REA Studio](docs/REA-STUDIO.md) — the loopback reverse-engineering UI:
  REA MCP + Ghidra + JDK 21, routed through a local model endpoint and
  opencode.
- [delta-local](docs/DELTA-LOCAL.md) — the local truth-first study assistant:
  answers read from the platform's own payload, a local model that only
  labels complexity, writes wrong answers and teaches.
- [The Pin System — User Guide](docs/pins.md) — pins, source specs,
  conditions, the `pins` toolkit, the doctor, and the `nixified update`
  integration.
- [Onboarding a fresh NixOS machine](docs/ONBOARDING.md) — multi-host flake,
  hardware files, secrets provisioning, preflight downloads.
- [Bootable USB](docs/USB.md) — `nix build .#usb`, the installer image that
  carries this checkout, and the `dd` / `nixos-install` steps.
