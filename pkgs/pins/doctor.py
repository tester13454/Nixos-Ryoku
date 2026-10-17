# pins-doctor — pre/post-update smoke suite for the running system.
#
# Probes the live system the way the 2026-10 glibc/mesa incident actually
# broke it: not by reading configs, but by asking the graphics stack to
# do real work (load drivers, create GBM devices, enumerate Vulkan). Plus
# audio, PAM and critical-service sanity.
#
#   pins doctor                       run the suite; exit 1 on any FAIL
#   pins doctor --save-baseline F    run + write results to F (JSON)
#   pins doctor --compare F           run + report only NEW failures vs F
#   pins doctor --rca OLD NEW        nix store diff-closures + pin
#                                    suggestion for known culprits
#   pins doctor --json               machine-readable results
#
# Tests:
#   display-manager     display-manager.service active
#   session-loader      compositor binary's RUNPATH glibc satisfies the
#                       live driver set's symbol requirements
#   gbm-probe           gbm_create_device succeeds under the compositor's
#                       loader stack (the exact call that failed in the
#                       2026-10 incident)
#   gpu-vulkan          vulkaninfo enumerates a real GPU (not llvmpipe)
#   quickshell-gpu      running quickshell holds renderD128 (amdgpu client)
#   audio-pipewire      pipewire/wireplumber user services active
#   pam-sanity          /etc/pam.d/sddm modules exist; no pam_deny on auth
#   service-sweep       NetworkManager/polkit/logind active
"""Smoke-test the running system for graphics/audio/login regressions."""
import glob as globmod
import json
import os
import re
import subprocess
import sys

PASS, FAIL, SKIP, WARN = "PASS", "FAIL", "SKIP", "WARN"

# packages the RCA suggester can auto-fill a rollback pin for
SUGGESTIBLE = {
    "mesa": {"attr": "mesa", "apply_pkg": "mesa", "target": "hyprland"},
}
RCA_FOCUS = re.compile(
    r"mesa|hyprland|glibc|vulkan|wayland|gbm|sddm|pipewire|quickshell|"
    r"libdrm|egl|glx", re.I)


def sh(cmd, **kw):
    return subprocess.run(cmd, capture_output=True, text=True, **kw)


def nix_eval_raw(root, path):
    r = sh(["nix", "eval", "--raw", f"{root}.{path}"])
    return r.stdout.strip() if r.returncode == 0 else None


def vkey(v):
    return tuple(int(x) if x.isdigit() else 0 for x in v.split("."))


def vle(a, b):
    return vkey(a) <= vkey(b)


def hyprland_out(root):
    out = nix_eval_raw(root, "config.programs.hyprland.package.outPath")
    return out


def elf_glibc(binary):
    r = sh(["readelf", "-d", binary])
    vs = re.findall(r"glibc-(\d+\.\d+)", r.stdout or "")
    return max(vs, key=vkey) if vs else None


def pkg_max_glibc(out, lib_glob):
    files = globmod.glob(os.path.join(out, lib_glob))
    if not files:
        return None
    vs = []
    for chunk in (sh(["objdump", "-T", *files]).stdout or "").splitlines():
        vs += [f"2.{x}" for x in re.findall(r"GLIBC_2\.(\d+)", chunk)]
    return max(vs, key=vkey) if vs else None


# ---------------------------------------------------------------- tests


def t_display_manager():
    r = sh(["systemctl", "is-active", "display-manager"])
    return (PASS, "active") if r.stdout.strip() == "active" else \
           (FAIL, f"display-manager is {r.stdout.strip() or 'unknown'}")


def t_session_loader(root):
    out = hyprland_out(root)
    if not out:
        return (FAIL, "cannot evaluate config.programs.hyprland.package")
    binfile = next((f"{out}/bin/{c}" for c in (".Hyprland-wrapped", "Hyprland")
                    if os.path.exists(f"{out}/bin/{c}")), None)
    if not binfile:
        return (FAIL, f"no Hyprland binary under {out}/bin")
    gbin = elf_glibc(binfile)
    if not gbin:
        return (WARN, f"no glibc pin in RUNPATH of {binfile}")
    driver_dir = "/run/opengl-driver"
    if not os.path.isdir(driver_dir):
        return (FAIL, "/run/opengl-driver missing")
    gdep = pkg_max_glibc(driver_dir, "lib/libgallium-*.so")
    if not gdep:
        return (FAIL, "no libgallium GLIBC symbols in /run/opengl-driver")
    if vle(gdep, gbin):
        return (PASS, f"driver needs glibc {gdep} <= compositor's {gbin}")
    return (FAIL, f"driver needs glibc {gdep} > compositor's {gbin} — "
                  f"the exact class of the 2026-10 login crash")


def t_gbm_probe(root):
    if not os.path.exists("/dev/dri/renderD128"):
        return (SKIP, "no /dev/dri/renderD128")
    driver_dir = "/run/opengl-driver"
    if not os.path.isdir(driver_dir):
        return (FAIL, "/run/opengl-driver missing")
    # libgbm from the system package set — it must match the python
    # interpreter's loader era; loading the compositor's closure libgbm
    # here would mix glibcs and crash the probe itself. The mismatch we
    # are hunting lives in the DRIVER backend, which LD_LIBRARY_PATH
    # points at, not in libgbm.
    gbm_out = nix_eval_raw(root, "pkgs.libgbm.outPath")
    if not gbm_out or not os.path.exists(f"{gbm_out}/lib/libgbm.so.1"):
        return (SKIP, "cannot evaluate/locate system libgbm")
    env = dict(os.environ)
    env["LD_LIBRARY_PATH"] = f"{driver_dir}/lib"
    env["GBM_BACKENDS_PATH"] = f"{driver_dir}/lib/gbm"
    env["LIBGL_DRIVERS_PATH"] = f"{driver_dir}/lib/dri"
    probe = (
        "import ctypes, sys, os\n"
        "lib = ctypes.CDLL(sys.argv[1])\n"
        "lib.gbm_create_device.restype = ctypes.c_void_p\n"
        "lib.gbm_create_device.argtypes = [ctypes.c_int]\n"
        "fd = os.open('/dev/dri/renderD128', os.O_RDWR)\n"
        "dev = lib.gbm_create_device(fd)\n"
        "os.close(fd)\n"
        "sys.exit(0 if dev else 1)\n"
    )
    r = sh([sys.executable, "-c", probe, f"{gbm_out}/lib/libgbm.so.1"], env=env)
    if r.returncode == 0:
        return (PASS, "gbm_create_device OK against the live driver set")
    detail = (r.stderr or r.stdout or "").strip().splitlines()
    return (FAIL, "gbm_create_device FAILED: " + (detail[-1] if detail else "no output"))


def t_gpu_vulkan():
    if not globmod.glob("/dev/dri/renderD*"):
        return (SKIP, "no DRI device")
    r = sh(["vulkaninfo", "--summary"])
    devices = re.findall(r"deviceName\s*=\s*(.*)", r.stdout or "")
    if not devices:
        return (FAIL, f"vulkaninfo produced no devices: "
                      f"{(r.stderr or '').strip()[-120:]}")
    gpu = [d for d in devices if "llvmpipe" not in d.lower()]
    if gpu:
        return (PASS, f"{gpu[0].strip()}")
    return (FAIL, f"only llvmpipe enumerated: {devices}")


def t_quickshell_gpu():
    r = sh(["pgrep", "-f", "quickshell"])
    pids = [p for p in (r.stdout or "").split() if p]
    if not pids:
        return (SKIP, "no quickshell running (no graphical session?)")
    for pid in pids:
        fd_dir = f"/proc/{pid}/fd"
        try:
            if any(os.path.exists(os.path.join(fd_dir, f)) and
                   "renderD128" in os.path.basename(os.path.realpath(os.path.join(fd_dir, f)))
                   for f in os.listdir(fd_dir)):
                return (PASS, f"pid {pid} holds /dev/dri/renderD128 (amdgpu client)")
        except (FileNotFoundError, PermissionError):
            continue
    return (FAIL, "quickshell running but no renderD128 fd — software rendering?")


def t_audio_pipewire():
    bad = []
    for unit in ("pipewire", "wireplumber", "pipewire-pulse"):
        r = sh(["systemctl", "--user", "is-active", unit])
        if r.stdout.strip() != "active":
            bad.append(unit)
    if bad:
        return (FAIL, f"inactive: {', '.join(bad)}")
    return (PASS, "pipewire/wireplumber/pipewire-pulse active")


def t_pam_sanity():
    pam_file = "/etc/pam.d/sddm"
    if not os.path.exists(pam_file):
        return (SKIP, f"{pam_file} not present (no sddm?)")
    missing, denied = [], False
    for line in open(pam_file):
        line = line.strip()
        if not line or line.startswith("#"):
            continue
        parts = line.split()
        if len(parts) < 2:
            continue
        iface, module = parts[0], parts[1]
        if iface == "auth" and module.endswith("pam_deny.so"):
            denied = True
        if module.startswith("/") and not os.path.exists(module):
            missing.append(module)
    if denied:
        return (FAIL, "pam_deny on an auth line of sddm PAM config")
    if missing:
        return (FAIL, f"missing PAM modules: {', '.join(missing[:3])}")
    return (PASS, "sddm PAM modules present")


def t_service_sweep():
    bad = []
    for unit in ("NetworkManager", "polkit", "systemd-logind"):
        r = sh(["systemctl", "is-active", unit])
        if r.stdout.strip() != "active":
            bad.append(unit)
    if bad:
        return (FAIL, f"inactive: {', '.join(bad)}")
    return (PASS, "NetworkManager/polkit/logind active")


TESTS = [
    ("display-manager", lambda ctx: t_display_manager()),
    ("session-loader", lambda ctx: t_session_loader(ctx["root"])),
    ("gbm-probe", lambda ctx: t_gbm_probe(ctx["root"])),
    ("gpu-vulkan", lambda ctx: t_gpu_vulkan()),
    ("quickshell-gpu", lambda ctx: t_quickshell_gpu()),
    ("audio-pipewire", lambda ctx: t_audio_pipewire()),
    ("pam-sanity", lambda ctx: t_pam_sanity()),
    ("service-sweep", lambda ctx: t_service_sweep()),
]


def run_suite(only=None, skip=None):
    root = (f"{os.environ.get('NIXIFIED_DIR', os.path.expanduser('~/nixos'))}"
            f"#nixosConfigurations.{os.environ.get('NIXIFIED_FLAKE', 'nixos')}")
    ctx = {"root": root}
    results = {}
    for name, fn in TESTS:
        if (only and name not in only) or (skip and name in skip):
            continue
        try:
            status, detail = fn(ctx)
        except Exception as e:  # noqa: BLE001
            status, detail = FAIL, f"test crashed: {e}"
        results[name] = {"status": status, "detail": detail}
        print(f"  {name:16} {status:4}  {detail}", file=sys.stderr)
    return results


def cmd_rca(old, new):
    r = sh(["nix", "store", "diff-closures", old, new])
    lines = (r.stdout or "").splitlines()
    focus = [l for l in lines if RCA_FOCUS.search(l)]
    print("== closure diff (graphics/login-relevant) ==")
    for l in focus:
        print(f"  {l}")
    if not focus:
        print("  (no graphics/login-relevant changes detected)")
    # suggester: upgrades of known packages -> rollback pin command
    for l in lines:
        m = re.match(r"([A-Za-z0-9._-]+): (\S+) -> (\S+)", l.strip())
        if not m:
            continue
        pkg, oldv, _new = m.groups()
        s = SUGGESTIBLE.get(pkg)
        if not s:
            continue
        name = f"{pkg}-rollback"
        print(f"pin-suggestion: pins add {name} --source {s['attr']}-{oldv} "
              f"--condition-type glibc-compat --target {s['target']} "
              f"--dep {s['attr']} --apply-pkg {s['apply_pkg']} "
              f"--description 'doctor-suggested rollback pin ({pkg} {oldv})' --yes")
        break


def main():
    import argparse
    ap = argparse.ArgumentParser(prog="pins doctor")
    ap.add_argument("--save-baseline", metavar="F")
    ap.add_argument("--compare", metavar="F")
    ap.add_argument("--rca", nargs=2, metavar=("OLD", "NEW"))
    ap.add_argument("--json", action="store_true")
    ap.add_argument("--only")
    ap.add_argument("--skip")
    args = ap.parse_args()

    if args.rca:
        cmd_rca(*args.rca)
        return 0

    only = set(args.only.split(",")) if args.only else None
    skip = set(args.skip.split(",")) if args.skip else None

    if not args.json:
        print("pins doctor: running smoke suite", file=sys.stderr)
    results = run_suite(only, skip)
    fails = [n for n, r in results.items() if r["status"] == FAIL]

    if args.json:
        print(json.dumps(results, indent=2))
    elif not args.save_baseline and not args.compare:
        if fails:
            print(f"pins doctor: {len(fails)} FAILURE(S): {', '.join(fails)}", file=sys.stderr)
        else:
            print("pins doctor: all green", file=sys.stderr)

    if args.save_baseline:
        os.makedirs(os.path.dirname(args.save_baseline) or ".", exist_ok=True)
        with open(args.save_baseline, "w") as f:
            json.dump(results, f, indent=2)
        print(f"pins doctor: baseline saved to {args.save_baseline}", file=sys.stderr)

    if args.compare:
        with open(args.compare) as f:
            base = json.load(f)
        regressions = [n for n, r in results.items()
                      if r["status"] == FAIL and base.get(n, {}).get("status") == PASS]
        if regressions:
            print(f"pins doctor: REGRESSIONS vs baseline: {', '.join(regressions)}",
                  file=sys.stderr)
            return 1
        print("pins doctor: no regressions vs baseline", file=sys.stderr)

    return 1 if fails else 0


if __name__ == "__main__":
    sys.exit(main())
