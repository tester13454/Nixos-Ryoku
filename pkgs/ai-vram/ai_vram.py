#!/usr/bin/env python3
"""ai-vram — VRAM + resident-model management for the local AI inference stack.

Subcommands:
  status                VRAM used/total/free (MiB) plus the resident model list
  list                 resident models on the local backend
  unload <model>...    unload specific resident model(s)
  clear                unload every resident model (manual VRAM release)
  evict [--if-full N]  evict the oldest non-used resident model; with
                       --if-full N only when the card has less than N MiB free,
                       and then cascade to the llama-rpc server / breeze-tts
                       services if the floor is still not met (guard mode)
"""
import argparse
import json
import os
import subprocess
import sys
import urllib.request

OLLAMA_URL = os.environ.get("OLLAMA_URL", "http://127.0.0.1:11434").rstrip("/")
LLAMA_RPC_UNIT = os.environ.get("LLAMA_RPC_UNIT", "llama-server.service")
TTS_UNIT = os.environ.get("TTS_UNIT", "breeze-tts.service")


def say(msg):
    print(f"ai-vram: {msg}", file=sys.stderr)


def drm_cards():
    cards = []
    try:
        entries = sorted(os.listdir("/sys/class/drm"))
    except OSError:
        return cards
    for entry in entries:
        if not entry.startswith("card"):
            continue
        dev = f"/sys/class/drm/{entry}/device"
        if not os.path.isdir(dev):
            continue
        try:
            with open(f"{dev}/mem_info_vram_total") as fh:
                total = int(fh.read().strip())
            with open(f"{dev}/mem_info_vram_used") as fh:
                used = int(fh.read().strip())
        except (OSError, ValueError):
            continue
        if total <= 0:
            continue
        cards.append({"slot": entry, "total_mib": total / 1048576.0, "used_mib": used / 1048576.0})
    return cards


def vram_total_mib():
    cards = drm_cards()
    return sum(c["total_mib"] for c in cards) if cards else 0.0


def vram_used_mib():
    cards = drm_cards()
    return sum(c["used_mib"] for c in cards) if cards else 0.0


def vram_free_mib():
    return vram_total_mib() - vram_used_mib()


def resident_models():
    try:
        with urllib.request.urlopen(f"{OLLAMA_URL}/api/ps", timeout=5) as resp:
            data = json.load(resp)
    except Exception:
        return []
    out = []
    for m in data.get("models") or []:
        out.append({
            "name": m.get("name") or m.get("model") or "",
            "size_vram_mib": (m.get("size_vram") or 0) / 1048576.0,
            "size_mib": (m.get("size") or 0) / 1048576.0,
            "expires_at": m.get("expires_at") or "",
        })
    return out


def ollama_rm(name):
    proc = subprocess.run(["ollama", "rm", name], capture_output=True, text=True)
    return proc.returncode == 0


def unit_state(unit):
    proc = subprocess.run(["systemctl", "is-active", unit], capture_output=True, text=True)
    return (proc.stdout or "").strip() or "unknown"


def stop_unit(unit):
    proc = subprocess.run(["systemctl", "stop", unit], capture_output=True, text=True)
    return proc.returncode, (proc.stderr or "").strip()


def llama_rpc_state():
    return unit_state(LLAMA_RPC_UNIT)


def cmd_llama_status(_args):
    print(f"llama-rpc server ({LLAMA_RPC_UNIT}): {llama_rpc_state()}")
    print(f"vram free: {vram_free_mib():.0f} MiB")
    return 0


def cmd_llama_stop(_args):
    rc, err = stop_unit(LLAMA_RPC_UNIT)
    if rc != 0:
        say(f"failed to stop {LLAMA_RPC_UNIT}: {err[:200]}")
        return 1
    print(f"stopped {LLAMA_RPC_UNIT} (public socket keeps the port open; next request restarts it)")
    return 0


def tts_state():
    return unit_state(TTS_UNIT)


def cmd_tts_status(_args):
    print(f"breeze-tts service ({TTS_UNIT}): {tts_state()}")
    print(f"vram free: {vram_free_mib():.0f} MiB")
    return 0


def cmd_tts_stop(_args):
    rc, err = stop_unit(TTS_UNIT)
    if rc != 0:
        say(f"failed to stop {TTS_UNIT}: {err[:200]}")
        return 1
    print(f"stopped {TTS_UNIT} (TTS model released from VRAM)")
    return 0


def cmd_status(_args):
    cards = drm_cards()
    used = sum(c["used_mib"] for c in cards)
    total = sum(c["total_mib"] for c in cards)
    print(f"vram: {used:.0f} / {total:.0f} MiB used, {total - used:.0f} MiB free")
    for c in cards:
        print(f"  drm/{c['slot']}: {c['used_mib']:.0f} / {c['total_mib']:.0f} MiB used")
    models = resident_models()
    print("resident models:")
    for m in models:
        print(f"  {m['name']}\t{m['size_vram_mib']:.0f} MiB vram\texpires {m['expires_at']}")
    return 0


def cmd_list(_args):
    for m in resident_models():
        print(f"{m['name']}\t{m['size_vram_mib']:.0f}\t{m['expires_at']}")
    return 0


def cmd_unload(args):
    if not args.models:
        say("unload: at least one model is required")
        return 2
    rc = 0
    for name in args.models:
        if ollama_rm(name):
            print(f"unloaded {name}")
        else:
            say(f"failed to unload {name}")
            rc = 1
    return rc


def cmd_clear(_args):
    models = resident_models()
    if not models:
        print("ai-vram: no resident models; nothing to clear")
        return 0
    rc = 0
    for m in models:
        if ollama_rm(m["name"]):
            print(f"cleared {m['name']}")
        else:
            say(f"failed to clear {m['name']}")
            rc = 1
    return rc


def wait_for_release(seconds=20):
    """Poll VRAM usage briefly; unload/stop release is asynchronous."""
    import time
    deadline = time.time() + seconds
    last = vram_free_mib()
    while time.time() < deadline:
        time.sleep(2)
        last = vram_free_mib()
    return last


def cmd_evict(args):
    floor = args.if_full
    guard = floor is not None
    if guard and vram_free_mib() >= floor:
        print(f"ai-vram: free vram {vram_free_mib():.0f} MiB >= {floor:.0f} MiB; nothing to evict")
        return 0
    rc = 0
    models = resident_models()
    if models:
        victim = sorted(models, key=lambda m: (m.get("expires_at") or "", m["name"]))[0]
        ok = ollama_rm(victim["name"])
        print(f"ai-vram: evicted oldest non-used model {victim['name']} (expires {victim['expires_at']})")
        if not ok:
            say(f"ai-vram: failed to evict {victim['name']}")
            rc = 1
    elif not guard:
        print("ai-vram: no resident models; nothing to evict")
        return 0
    if guard:
        # Guard mode (--if-full, driven by the ai-vram-evict timer): the card is
        # nearly full, which is exactly when amdgpu starts failing command
        # submission ("Not enough memory for command submission") and the
        # resulting GL context reset aborts Hyprland. Cascade to the big VRAM
        # holders -- the llama-rpc model server and the TTS service -- so the
        # compositor keeps headroom. Both are socket/request activated, so the
        # next request simply reloads them.
        for unit, label in ((LLAMA_RPC_UNIT, "llama-rpc model server"), (TTS_UNIT, "breeze-tts")):
            if vram_free_mib() >= floor:
                break
            if unit_state(unit) != "active":
                continue
            stop_rc, err = stop_unit(unit)
            if stop_rc == 0:
                free = wait_for_release()
                print(f"ai-vram: stopped {label} ({unit}) to release VRAM; free vram now {free:.0f} MiB")
            else:
                say(f"ai-vram: failed to stop {unit}: {err[:200]}")
                rc = 1
        free = vram_free_mib()
        if free < floor:
            say(f"ai-vram: warning: free vram {free:.0f} MiB still below the {floor:.0f} MiB floor after eviction")
        else:
            print(f"ai-vram: free vram {free:.0f} MiB back above the {floor:.0f} MiB floor")
    return rc


def main():
    ap = argparse.ArgumentParser(prog="ai-vram", description=__doc__.splitlines()[0])
    sub = ap.add_subparsers(dest="cmd")

    p = sub.add_parser("status", help="VRAM usage + resident models")
    p.set_defaults(func=cmd_status)

    p = sub.add_parser("list", help="list resident models")
    p.set_defaults(func=cmd_list)

    p = sub.add_parser("unload", help="unload specific resident models")
    p.add_argument("models", nargs="+", help="model names to unload")
    p.set_defaults(func=cmd_unload)

    p = sub.add_parser("clear", help="unload every resident model (manual VRAM release)")
    p.set_defaults(func=cmd_clear)

    p = sub.add_parser("evict", help="evict the oldest non-used resident model")
    p.add_argument("--if-full", type=float, default=None, help="only evict while free VRAM is below this many MiB")
    p.set_defaults(func=cmd_evict)

    p = sub.add_parser("llama", help="manage the distributed llama-rpc model server")
    sub2 = p.add_subparsers(dest="llama_cmd")
    p_ls = sub2.add_parser("status", help="llama-rpc model server state + VRAM")
    p_ls.set_defaults(func=cmd_llama_status)
    p_st = sub2.add_parser("stop", help="stop the llama-rpc model server (manual VRAM release)")
    p_st.set_defaults(func=cmd_llama_stop)

    p = sub.add_parser("tts", help="manage the Breeze TTS service")
    sub3 = p.add_subparsers(dest="tts_cmd")
    p_tts_ls = sub3.add_parser("status", help="breeze-tts service state + VRAM")
    p_tts_ls.set_defaults(func=cmd_tts_status)
    p_tts_st = sub3.add_parser("stop", help="stop the Breeze TTS service (release TTS model from VRAM)")
    p_tts_st.set_defaults(func=cmd_tts_stop)

    args = ap.parse_args()
    cmd = args.cmd or "status"
    if cmd == "status":
        return cmd_status(args)
    if cmd == "list":
        return cmd_list(args)
    if cmd == "unload":
        return cmd_unload(args)
    if cmd == "clear":
        return cmd_clear(args)
    if cmd == "evict":
        return cmd_evict(args)
    if cmd == "llama":
        subcmd = args.llama_cmd or "status"
        if subcmd == "status":
            return cmd_llama_status(args)
        if subcmd == "stop":
            return cmd_llama_stop(args)
        say(f"unknown llama subcommand {subcmd}")
        return 1
    if cmd == "tts":
        subcmd = args.tts_cmd or "status"
        if subcmd == "status":
            return cmd_tts_status(args)
        if subcmd == "stop":
            return cmd_tts_stop(args)
        say(f"unknown tts subcommand {subcmd}")
        return 1
    say(f"unknown command {cmd}")
    return 1


if __name__ == "__main__":
    try:
        sys.exit(main())
    except KeyboardInterrupt:
        sys.exit(0)
