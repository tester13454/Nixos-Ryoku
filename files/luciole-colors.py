#!/usr/bin/env python3
"""Bridge Ryoku's matugen palette into Luciole's colors.toml.

Luciole normally takes its palette from Noctalia's Luciole template. Ryoku is
quickshell-based and writes the same Material palette to
~/.cache/ryoku/colors.json (camelCase roles) on every matugen run, i.e. on each
wallpaper/theme change. This translates those roles into the Noctalia token
names Luciole reads from ~/.config/luciole/colors.toml and rewrites the file
atomically; Luciole watches it and re-applies the palette live.

Missing source file = no-op (a fresh boot before Ryoku has themed anything).
"""

from __future__ import annotations

import json
import os
import sys
import tempfile
from pathlib import Path

# Noctalia token -> Ryoku colors.json key. Noctalia exposes more tokens than
# Luciole uses, so only the roles in luciole/lib/ui/palette.h are mapped.
ROLES = {
    "primary": "primary",
    "on_primary": "onPrimary",
    "primary_container": "primaryContainer",
    "on_primary_container": "onPrimaryContainer",
    "secondary": "secondary",
    "on_secondary": "onSecondary",
    "secondary_container": "secondaryContainer",
    "on_secondary_container": "onSecondaryContainer",
    "tertiary": "tertiary",
    "on_tertiary": "onTertiary",
    "tertiary_container": "tertiaryContainer",
    "on_tertiary_container": "onTertiaryContainer",
    "error": "error",
    "on_error": "onError",
    "error_container": "errorContainer",
    "on_error_container": "onErrorContainer",
    "surface": "surface",
    "on_surface": "onSurface",
    "on_surface_variant": "onSurfaceVariant",
    "surface_container_low": "surfaceContainerLow",
    "surface_container": "surfaceContainer",
    "surface_container_high": "surfaceContainerHigh",
    "surface_container_highest": "surfaceContainerHighest",
    "outline_variant": "outlineVariant",
    "shadow": "shadow",
    "scrim": "scrim",
    # Ryoku's palette has no dedicated hover pair; use the top surface tone.
    "hover": "surfaceContainerHighest",
    "on_hover": "onSurface",
}


def xdg_dir(variable: str, fallback: str, home: Path) -> Path:
    value = os.environ.get(variable)
    return Path(value) if value else home / fallback


def main() -> int:
    home = Path.home()
    source = xdg_dir("XDG_CACHE_HOME", ".cache", home) / "ryoku" / "colors.json"
    dest = xdg_dir("XDG_CONFIG_HOME", ".config", home) / "luciole" / "colors.toml"

    try:
        palette = json.loads(source.read_text())
    except FileNotFoundError:
        print(f"luciole-colors: {source} not found, leaving {dest} alone")
        return 0
    except (OSError, ValueError) as error:
        print(f"luciole-colors: cannot read {source}: {error}", file=sys.stderr)
        return 1

    lines = [
        "# Generated from Ryoku's matugen palette (%s)." % source,
        "# Do not edit: this file is rewritten whenever Ryoku regenerates colors.",
        "[colors]",
    ]
    for token, key in ROLES.items():
        value = palette.get(key)
        if isinstance(value, str) and value.startswith("#"):
            lines.append(f'{token} = "{value}"')
    lines.append("")

    dest.parent.mkdir(parents=True, exist_ok=True)
    try:
        # Atomic replace so Luciole's watcher never reads a partial file.
        with tempfile.NamedTemporaryFile(
            "w", dir=dest.parent, prefix=".colors.", suffix=".toml", delete=False
        ) as handle:
            handle.write("\n".join(lines))
            temporary = Path(handle.name)
        temporary.chmod(0o644)
        temporary.replace(dest)
    except OSError as error:
        print(f"luciole-colors: cannot write {dest}: {error}", file=sys.stderr)
        return 1

    print(f"luciole-colors: wrote {dest}")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
