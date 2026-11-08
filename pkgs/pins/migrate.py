# pins-migrate — convert legacy monolithic marker blocks in pins.nix into
# self-contained pins/<name>.nix modules.
#
# Legacy format (check-pins era): marker block pairs in pins.nix — a `let`
# block holding `<name>-lock/-source/-pin` bindings and a registry entry
# block `<name> = <name>-pin;`. A pin may own several marker ranges; this
# tool joins them per pin, extracts the `<name>-pin` attrset fields,
# converts dotted `apply.<option> = value;` entries into literal config
# overrides (rewriting `<name>-source.` references to the new `source.`
# binding), writes pins/<name>.nix, and deletes every marker range of the
# pin. Anything unparsable is left fully in place with a loud error.
"""Migrate legacy marker-block pins from pins.nix into pins/<name>.nix."""
import os
import re
import subprocess
import sys


def die(msg):
    print(f"pins migrate: {msg}", file=sys.stderr)
    sys.exit(2)


def find_ranges(text):
    """Every marker range: (name, begin_idx, end_idx) in line numbers.

    Also returns unmatched markers: an `end` without a begin, and begins
    left open at EOF, so a corrupted registry is reported instead of
    silently dropping half a pin.
    """
    ranges, unmatched = [], []
    open_at = {}
    for i, line in enumerate(text.splitlines()):
        m = re.match(r"^\s*# pin: (\S+) begin\s*$", line)
        if m:
            open_at.setdefault(m.group(1), []).append(i)
            continue
        m = re.match(r"^\s*# pin: (\S+) end\s*$", line)
        if m:
            if open_at.get(m.group(1)):
                start = open_at[m.group(1)].pop(0)
                ranges.append((m.group(1), start, i))
            else:
                unmatched.append(f"line {i + 1}: `# pin: {m.group(1)} end` has no begin")
    for name, starts in open_at.items():
        for s in starts:
            unmatched.append(f"line {s + 1}: `# pin: {name} begin` is never closed")
    return ranges, unmatched


def capture_attrset(lines, key):
    """Capture the balanced-brace attrset body after `key = {`.

    Brace counting is string- and comment-aware: braces inside double-
    or single-quoted Nix strings and after a `#` comment do not affect
    depth (a full Nix parser is not practical here, but the two classic
    false-bottom cases — `description = "with } brace"` and trailing
    comments — are handled).
    """
    rx = re.compile(rf"^\s*{re.escape(key)} = \{{\s*$")
    for i, l in enumerate(lines):
        if rx.match(l):
            depth = 1
            out = []
            for j in range(i + 1, len(lines)):
                line = lines[j]
                # strip line comments, then remove quoted strings, then
                # count braces on what's left
                code = re.sub(r"#.*$", "", line)
                code = re.sub(r'"(?:[^"\\]|\\.)*"', '""', code)
                code = re.sub(r"'(?:[^'\\]|\\.)*'", "''", code)
                depth += code.count("{") - code.count("}")
                if depth == 0:
                    # the closing `};` line is never appended — no strip
                    return out
                out.append(line)
    return None


def main():
    d = os.environ.get("NIXIFIED_DIR", os.path.expanduser("~/nixos"))
    pins_path = os.path.join(d, "pins.nix")
    pindir = os.path.join(d, "pins")
    if not os.path.exists(pins_path):
        die(f"pins registry not found: {pins_path}")

    text = open(pins_path).read()
    lines = text.splitlines()
    ranges, unmatched = find_ranges(text)
    if unmatched:
        for u in unmatched:
            print(f"pins migrate: UNMATCHED MARKER: {u}", file=sys.stderr)
    if not ranges:
        if unmatched:
            die("marker pairs are inconsistent — fix the markers by hand first")
        print("pins migrate: no legacy marker blocks found — nothing to do")
        return

    # join every range of a pin for parsing
    by_name = {}
    for name, s, e in ranges:
        by_name.setdefault(name, []).append((s, e))
    print(f"pins migrate: found {len(by_name)} legacy pin(s): "
          + ", ".join(sorted(by_name)))

    os.makedirs(pindir, exist_ok=True)
    keep = set(range(len(lines)))
    migrated, failed = [], []

    for name in sorted(by_name):
        block = []
        for s, e in by_name[name]:
            block += lines[s + 1:e]
        pin_body = capture_attrset(block, f"{name}-pin")
        if pin_body is None:
            failed.append(name)
            print(f"pins migrate: WARNING: cannot parse `{name}-pin = {{ … }}` "
                  f"— migrate {name} BY HAND (template: pins/mesa-glibc.nix)",
                  file=sys.stderr)
            continue

        def field_str(key):
            m = re.search(rf'^\s*{re.escape(key)} = "([^"]*)";\s*$',
                          "\n".join(pin_body), re.M)
            return m.group(1) if m else None

        enable = re.search(r"^\s*enable = (true|false);", "\n".join(pin_body), re.M)
        desc = re.search(r'^\s*description = "(.*)";\s*$', "\n".join(pin_body), re.M)
        source = field_str("source")
        gate = field_str("gatePkg")
        condition = capture_attrset(pin_body, "condition")

        apply_pairs = re.findall(r"^\s*apply\.([A-Za-z0-9.-]+) = (.*);\s*$",
                                 "\n".join(pin_body), re.M)
        if not apply_pairs:
            failed.append(name)
            print(f"pins migrate: WARNING: pin {name} has no parseable "
                  f"`apply.<option> = value;` lines — migrate BY HAND",
                  file=sys.stderr)
            continue

        # the new module binds the fetched tree as `source`
        def fix_value(v):
            v = v.replace(f"{name}-source.", "source.")
            v = v.replace(f"{name}-lock.", "lock.")
            return v

        cond_out = ["        condition = {"]
        if condition:
            for cl in condition:
                cond_out.append("          " + cl.strip())
        else:
            cond_out.append('          type = "manual";')
        cond_out.append("        };")

        desc_text = (desc.group(1).strip() if desc
                     else f"{name} pin (migrated from legacy pins.nix)")
        desc_text = desc_text.replace('"', "'").splitlines()[0].strip()

        out = [
            f"# pins/{name}.nix — migrated from legacy pins.nix markers by pins migrate.",
            "{ config, lib, pkgs, ... }:",
            "",
            "let",
            f"  lock = (import ../pins-lock.nix).sources.{name}",
            f'    or (throw "pin {name}: no lock entry — run: pins resolve");',
            "",
            "  source = import (builtins.fetchTarball {",
            "    inherit (lock) url sha256;",
            "  }) { inherit (pkgs.stdenv.hostPlatform) system; config.allowUnfree = true; };",
            "in",
            "{",
            "  config = lib.mkMerge [",
            "    {",
            f"      myPins.{name} = {{",
            f"        enable = {enable.group(1) if enable else 'true'};",
            f'        description = "{desc_text}";',
        ]
        if source:
            out.append(f'        source = "{source}";')
        if gate:
            out.append(f'        gatePkg = "{gate}";')
        out += cond_out
        out += [
            "      };",
            "    }",
            "",
            f"    (lib.mkIf config.myPins.{name}.enable {{",
        ]
        for path, value in apply_pairs:
            out.append(f"      {path} = {fix_value(value)};")
        out += ["    })", "  ];", "}"]

        outfile = os.path.join(pindir, f"{name}.nix")
        if os.path.exists(outfile):
            failed.append(name)
            print(f"pins migrate: WARNING: pins/{name}.nix already exists — "
                  f"not overwriting; remove the legacy blocks by hand",
                  file=sys.stderr)
            continue
        open(outfile, "w").write("\n".join(out) + "\n")
        # Validate the generated module BEFORE deleting the legacy blocks:
        # a Nix syntax error in the new file must leave the pin intact.
        v = subprocess.run(["nix-instantiate", "--parse", outfile],
                           capture_output=True, text=True)
        if v.returncode != 0:
            os.remove(outfile)
            failed.append(name)
            print(f"pins migrate: WARNING: generated pins/{name}.nix failed "
                  f"Nix syntax validation ({v.stderr.strip().splitlines()[-1] if v.stderr.strip() else 'parse error'}) "
                  f"— legacy blocks kept; migrate BY HAND", file=sys.stderr)
            continue
        migrated.append(name)
        # remove ALL of this pin's marker ranges
        for s, e in by_name[name]:
            for i in range(s, e + 1):
                keep.discard(i)
        print(f"pins migrate: {name} -> pins/{name}.nix")

    if migrated:
        # Backup the pre-migration registry (belt and braces — git history
        # also has it when tracked, but the backup survives even for an
        # untracked or freshly-cloned-and-edited file).
        bak = pins_path + ".pre-migrate"
        if not os.path.exists(bak):
            open(bak, "w").write(text)
            print(f"pins migrate: backup of the original registry: {bak}")
        new_text = "\n".join(l for i, l in enumerate(lines) if i in keep) + "\n"
        open(pins_path, "w").write(new_text)
        if os.path.isdir(os.path.join(d, ".git")):
            # Stage BOTH the new modules and the rewritten registry —
            # flake evaluation only sees tracked files, and an unstaged
            # pins.nix would leave the repo building the old registry.
            subprocess.run(["git", "-C", d, "add", "pins", "pins.nix"],
                           capture_output=True)
        print("pins migrate: legacy blocks removed from pins.nix")
        print("pins migrate: next: pins resolve   # regenerate pins-lock.nix")

    if failed:
        print(f"pins migrate: DONE WITH WARNINGS — {len(failed)} pin(s) could "
              f"not be converted; their marker blocks remain in pins.nix",
              file=sys.stderr)
        sys.exit(1)


if __name__ == "__main__":
    main()
