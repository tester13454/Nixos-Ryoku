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
#   quickshell-gpu      running quickshell holds a renderD* node (GPU client)
#   audio-pipewire      pipewire/wireplumber user services active
#   pam-sanity          /etc/pam.d/sddm modules exist; pam_deny must not be
#                       the first/only auth module (later fallbacks are
#                       standard hardening and pass)
#   service-sweep       NetworkManager/polkit/logind active
#   unit-health        no failed units system-wide
#
# Every probe has a hard deadline so a wedged driver or systemd bus cannot
# hang the update pipeline:
#   PINS_DOCTOR_TIMEOUT      per-probe seconds (default 30)
#   PINS_DOCTOR_NIX_TIMEOUT  the suite's single nix eval, seconds (180)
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


# Hard deadlines: a wedged GPU probe, a systemd bus that never answers, or
# a nix eval that goes to the network must not stall the update. Every
# external command is bounded; the evaluation gets the longest leash.
PROBE_TIMEOUT = int(os.environ.get("PINS_DOCTOR_TIMEOUT", "30"))
NIX_TIMEOUT = int(os.environ.get("PINS_DOCTOR_NIX_TIMEOUT", "180"))
TIMEOUT_RC = 124

# The attrpaths the suite needs, evaluated together (see path_of).
EVAL_PATHS = (
    "config.programs.hyprland.package.outPath",
    "pkgs.libgbm.outPath",
)


def sh(cmd, timeout=PROBE_TIMEOUT, **kw):
    try:
        return subprocess.run(cmd, capture_output=True, text=True,
                              timeout=timeout, **kw)
    except subprocess.TimeoutExpired:
        return subprocess.CompletedProcess(
            cmd, TIMEOUT_RC, "", f"timed out after {timeout}s")
    except OSError as e:
        return subprocess.CompletedProcess(cmd, 127, "", str(e))


def eval_paths(root, paths):
    """Evaluate several attrpaths in ONE nix eval.

    Every `nix eval` re-walks the whole system configuration (seconds per
    call, tens on a cold eval cache), so the suite asks for everything it
    needs at once instead of one invocation per probe.
    """
    sel = " ".join(f"{json.dumps(p)} = c.{p};" for p in paths)
    r = sh(["nix", "eval", "--json", root, "--apply", f"c: {{ {sel} }}"],
           timeout=NIX_TIMEOUT)
    if r.returncode != 0:
        return None, (r.stderr or r.stdout or "nix eval failed").strip()
    try:
        data = json.loads(r.stdout)
    except (ValueError, TypeError):
        return None, "nix eval returned invalid JSON"
    return data if isinstance(data, dict) else None, None


def path_of(ctx, attrpath):
    """Cached outPath lookup: one evaluation serves the whole suite."""
    if "eval_error" not in ctx:
        data, err = eval_paths(ctx["root"], EVAL_PATHS)
        ctx["paths"] = data or {}
        ctx["eval_error"] = err
    return ctx["paths"].get(attrpath)


def eval_failure(ctx):
    err = ctx.get("eval_error") or ""
    lines = [ln for ln in err.splitlines() if ln.strip()]
    msg = next((ln for ln in reversed(lines) if ln.lstrip().startswith("error:")),
               lines[-1] if lines else "failed")
    return f" (nix eval: {msg.strip()[:160]})"


def vkey(v):
    return tuple(int(x) if x.isdigit() else 0 for x in v.split("."))


def vle(a, b):
    return vkey(a) <= vkey(b)


def elf_glibc(binary):
    r = sh(["readelf", "-d", binary])
    vs = re.findall(r"glibc-(\d+\.\d+)", r.stdout or "")
    return max(vs, key=vkey) if vs else None


def pkg_max_glibc(out, lib_glob):
    """(max glibc symbol version, timed_out) for the libs matching a glob."""
    files = globmod.glob(os.path.join(out, lib_glob))
    if not files:
        return None, False
    r = sh(["objdump", "-T", *files])
    if r.returncode == TIMEOUT_RC:
        return None, True
    vs = []
    for chunk in (r.stdout or "").splitlines():
        vs += [f"2.{x}" for x in re.findall(r"GLIBC_2\.(\d+)", chunk)]
    return (max(vs, key=vkey) if vs else None), False


# ---------------------------------------------------------------- tests


def t_display_manager():
    r = sh(["systemctl", "is-active", "display-manager"])
    return (PASS, "active") if r.stdout.strip() == "active" else \
           (FAIL, f"display-manager is {r.stdout.strip() or 'unknown'}")


def t_session_loader(ctx):
    out = path_of(ctx, "config.programs.hyprland.package.outPath")
    if not out:
        return (FAIL, "cannot evaluate config.programs.hyprland.package"
                      + eval_failure(ctx))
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
    gdep, timed_out = pkg_max_glibc(driver_dir, "lib/libgallium-*.so")
    if timed_out:
        return (FAIL, f"measuring libgallium GLIBC symbols timed out "
                      f"after {PROBE_TIMEOUT}s")
    if not gdep:
        return (FAIL, "no libgallium GLIBC symbols in /run/opengl-driver")
    if vle(gdep, gbin):
        return (PASS, f"driver needs glibc {gdep} <= compositor's {gbin}")
    return (FAIL, f"driver needs glibc {gdep} > compositor's {gbin} — "
                  f"the exact class of the 2026-10 login crash")


def t_gbm_probe(ctx):
    # Enumerate render nodes — renderD128 is a convention, not a promise
    # (second GPU, renumbered nodes after driver changes).
    nodes = sorted(globmod.glob("/dev/dri/renderD*"))
    if not nodes:
        return (SKIP, "no /dev/dri/renderD* devices")
    node = nodes[0]
    driver_dir = "/run/opengl-driver"
    if not os.path.isdir(driver_dir):
        return (FAIL, "/run/opengl-driver missing")
    # libgbm from the system package set — it must match the python
    # interpreter's loader era; loading the compositor's closure libgbm
    # here would mix glibcs and crash the probe itself. The mismatch we
    # are hunting lives in the DRIVER backend, which LD_LIBRARY_PATH
    # points at, not in libgbm.
    gbm_out = path_of(ctx, "pkgs.libgbm.outPath")
    if not gbm_out or not os.path.exists(f"{gbm_out}/lib/libgbm.so.1"):
        return (SKIP, "cannot evaluate/locate system libgbm" + eval_failure(ctx))
    env = dict(os.environ)
    env["LD_LIBRARY_PATH"] = f"{driver_dir}/lib"
    env["GBM_BACKENDS_PATH"] = f"{driver_dir}/lib/gbm"
    env["LIBGL_DRIVERS_PATH"] = f"{driver_dir}/lib/dri"
    probe = (
        "import ctypes, sys, os\n"
        "lib = ctypes.CDLL(sys.argv[1])\n"
        "lib.gbm_create_device.restype = ctypes.c_void_p\n"
        "lib.gbm_create_device.argtypes = [ctypes.c_int]\n"
        "fd = os.open(sys.argv[2], os.O_RDWR)\n"
        "dev = lib.gbm_create_device(fd)\n"
        "os.close(fd)\n"
        "sys.exit(0 if dev else 1)\n"
    )
    r = sh([sys.executable, "-c", probe, f"{gbm_out}/lib/libgbm.so.1", node], env=env)
    if r.returncode == 0:
        return (PASS, f"gbm_create_device OK on {os.path.basename(node)} "
                      f"against the live driver set")
    detail = (r.stderr or r.stdout or "").strip().splitlines()
    return (FAIL, "gbm_create_device FAILED: " + (detail[-1] if detail else "no output"))


def t_gpu_vulkan():
    if not globmod.glob("/dev/dri/renderD*"):
        return (SKIP, "no DRI device")
    r = sh(["vulkaninfo", "--summary"])
    if r.returncode == TIMEOUT_RC:
        return (FAIL, f"vulkaninfo timed out after {PROBE_TIMEOUT}s "
                      f"(wedged GPU driver?)")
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
    render_names = {os.path.basename(n) for n in globmod.glob("/dev/dri/renderD*")}
    if not render_names:
        return (SKIP, "no /dev/dri/renderD* devices")
    for pid in pids:
        fd_dir = f"/proc/{pid}/fd"
        try:
            for f in os.listdir(fd_dir):
                try:
                    target = os.path.basename(os.path.realpath(os.path.join(fd_dir, f)))
                except OSError:
                    continue
                if target in render_names:
                    return (PASS, f"pid {pid} holds /dev/dri/{target} (GPU client)")
        except (FileNotFoundError, PermissionError):
            continue
    return (FAIL, f"quickshell running but holds no fd to any of "
                  f"{', '.join(sorted(render_names))} — software rendering?")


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
    # PAM lines are `iface CONTROL module [args...]`. Evaluate the auth
    # stack's control flow instead of pattern-matching module names:
    # pam_deny.so as a FALLBACK after modules that can grant auth is a
    # standard hardening pattern, not a failure; pam_deny.so as the
    # first/only auth module can never let anyone in — that is a failure.
    missing, auth_grantable, deny_fallback, deny_first = [], False, False, False
    for line in open(pam_file):
        line = line.strip()
        if not line or line.startswith("#"):
            continue
        parts = line.split()
        if len(parts) < 3:
            continue
        iface, control, module = parts[0], parts[1], parts[2]
        if iface == "auth":
            is_deny = module.endswith("pam_deny.so")
            if is_deny:
                if auth_grantable:
                    deny_fallback = True
                else:
                    deny_first = True
            else:
                # any real auth module before/at this point could grant
                # access (control values sufficient/requisite/required/
                # optional/[...] all may contribute to a grantable stack)
                auth_grantable = True
        if module.startswith("/") and not os.path.exists(module):
            missing.append(module)
    if deny_first:
        return (FAIL, "pam_deny is the first/only auth module in sddm PAM — "
                      "nobody could authenticate")
    if missing:
        return (FAIL, f"missing PAM modules: {', '.join(missing[:3])}")
    if deny_fallback:
        return (PASS, "sddm PAM modules present (pam_deny is a later "
                      "fallback — standard hardening)")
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


def t_unit_health():
    # Wide net for anything the focused probes miss: a repair that leaves a
    # unit crash-looping (Case B) surfaces here on the post-switch compare.
    r = sh(["systemctl", "--failed", "--no-legend"])
    units = [
        line.split()[0]
        for line in (r.stdout or "").splitlines()
        if line.strip() and not line.startswith("  ")
    ]
    if units:
        return (FAIL, f"failed units: {', '.join(units[:5])}")
    return (PASS, "no failed units")


TESTS = [
    ("display-manager", lambda ctx: t_display_manager()),
    ("session-loader", lambda ctx: t_session_loader(ctx)),
    ("gbm-probe", lambda ctx: t_gbm_probe(ctx)),
    ("gpu-vulkan", lambda ctx: t_gpu_vulkan()),
    ("quickshell-gpu", lambda ctx: t_quickshell_gpu()),
    ("audio-pipewire", lambda ctx: t_audio_pipewire()),
    ("pam-sanity", lambda ctx: t_pam_sanity()),
    ("service-sweep", lambda ctx: t_service_sweep()),
    ("unit-health", lambda ctx: t_unit_health()),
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
        try:
            with open(args.compare) as f:
                base = json.load(f)
        except (OSError, ValueError) as e:
            # A baseline that was never written (or is corrupt) must not be
            # read as "every test regressed": report the raw result instead.
            print(f"pins doctor: no usable baseline at {args.compare} ({e}) — "
                  "reporting the raw suite result, not a comparison",
                  file=sys.stderr)
            return 1 if fails else 0
        # Three distinct classes, so a reader can tell a fresh break from
        # a known one and a skip that went red from a clean pass that did:
        #   REGRESSIONS  previously green (PASS), or previously not
        #                assessable (SKIP/WARN), now FAIL
        #   NEW          test absent from the baseline, now FAIL
        #   PERSISTING   already FAIL before, still FAIL (pre-existing)
        regressions = [n for n, r in results.items()
                       if r["status"] == FAIL
                       and base.get(n, {}).get("status") in (PASS, SKIP, WARN)]
        new_fails = [n for n, r in results.items()
                     if r["status"] == FAIL and n not in base]
        persisting = [n for n, r in results.items()
                      if r["status"] == FAIL
                      and base.get(n, {}).get("status") == FAIL]
        for label, names in (("REGRESSIONS", regressions), ("NEW FAILURES", new_fails),
                             ("still-failing (pre-existing)", persisting)):
            if names:
                print(f"pins doctor: {label} vs baseline: {', '.join(sorted(names))}",
                      file=sys.stderr)
        if regressions or new_fails:
            return 1
        if persisting:
            print("pins doctor: no new regressions vs baseline "
                  "(pre-existing failures unchanged)", file=sys.stderr)
        else:
            print("pins doctor: no regressions vs baseline", file=sys.stderr)

    return 1 if fails else 0


if __name__ == "__main__":
    sys.exit(main())
