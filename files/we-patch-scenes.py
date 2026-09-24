"""we-patch-scenes: extract workshop scene.pkgs and apply repairs.
Idempotent. Usage: we-patch-scenes [id...]

Repairs (verified 2026-09-24, nixpkgs linux-wallpaperengine):
  3604769947/3605722997 - text padding "X Y" aborts parser -> number
  3244466773 - trailing comma in fluidsimulation/effect.json
  3557068717 - general.orthogonalprojection null -> {"auto": true}
(NOTE: 3605722997 was deleted 2026-09-24 per owner; padding rule kept
for any future scene with string paddings.)
Output: ~/.cache/wallpaper-engine-patched/<id>/
"""
import json
import os
import re
import struct
import sys

SRC = os.environ.get("WE_DIR") or os.path.join(
    os.environ.get("HOME", os.path.expanduser("~")), "Wallpaper-Engine")
DST = os.path.join(
    os.environ.get("HOME", os.path.expanduser("~")),
    ".cache", "wallpaper-engine-patched")


def extract(pkg_path, outdir):
    with open(pkg_path, "rb") as f:
        data = f.read()
    pos = 0

    def u32():
        nonlocal pos
        v = struct.unpack("<I", data[pos:pos + 4])[0]
        pos += 4
        return v

    def sstr():
        nonlocal pos
        n = u32()
        s = data[pos:pos + n]
        pos += n
        return s

    magic = sstr()
    assert magic.startswith(b"PKGV"), magic
    count = u32()
    entries = []
    for _ in range(count):
        name = sstr().decode()
        off = u32()
        ln = u32()
        entries.append((name, off, ln))
    base = pos
    for name, off, ln in entries:
        fp = os.path.join(outdir, name)
        parent = os.path.dirname(fp)
        if parent:
            os.makedirs(parent, exist_ok=True)
        with open(fp, "wb") as f:
            f.write(data[base + off:base + off + ln])
    return len(entries)


def patch_padding(sj):
    """Text padding given as 'X Y' string crashes the parser (302). Use X."""
    fixed = []
    for ob in sj.get("objects", []):
        pad = ob.get("padding")
        if isinstance(pad, str):
            try:
                ob["padding"] = round(float(pad.split()[0]))
            except Exception:
                ob["padding"] = 0
            fixed.append((ob.get("id"), pad, ob["padding"]))
    return fixed


def repair(wid):
    srcdir = os.path.join(SRC, wid)
    outdir = os.path.join(DST, wid)
    pkg = os.path.join(srcdir, "scene.pkg")
    if not os.path.isfile(pkg):
        return f"{wid}: no scene.pkg (web/unknown, skipped)"
    n = extract(pkg, outdir)
    proj = os.path.join(srcdir, "project.json")
    if os.path.isfile(proj):
        with open(proj, "rb") as f:
            blob = f.read()
        with open(os.path.join(outdir, "project.json"), "wb") as f:
            f.write(blob)
    notes = [f"{n} files"]
    sj_path = os.path.join(outdir, "scene.json")
    if os.path.isfile(sj_path):
        sj = json.load(open(sj_path))
        fixed = patch_padding(sj)
        if fixed:
            notes.append(f"padding {fixed}")
        if wid == "3244466773":
            for root, _, files in os.walk(outdir):
                for fn in files:
                    if fn.endswith(".json"):
                        p = os.path.join(root, fn)
                        s = open(p).read()
                        s2 = re.sub(r",(\s*[\}\]])", r"\1", s)
                        if s2 != s:
                            open(p, "w").write(s2)
                            rel = os.path.relpath(p, outdir)
                            notes.append(f"trailing-comma {rel}")
        if wid == "3557068717":
            if not sj.get("general", {}).get("orthogonalprojection"):
                sj["general"]["orthogonalprojection"] = {"auto": True}
                notes.append("orthogonalprojection.auto")
        json.dump(sj, open(sj_path, "w"))
    return f"{wid}: " + "; ".join(notes)


if __name__ == "__main__":
    ids = sys.argv[1:] or [
        "3604769947", "3244466773", "3557068717",
    ]
    for wid in ids:
        print(repair(wid))
