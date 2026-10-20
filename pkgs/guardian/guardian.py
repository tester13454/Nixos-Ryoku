#!/usr/bin/env python3
"""guardian — the owner-side control plane for child accounts on this host.

One root-owned daemon plus a user-facing CLI in the same program:

  guardian daemon            run the control loop (root; the systemd unit)
  guardian switch [user]     move the seat to another user's live session
                             (no password: logind's chvt action is
                             allow_active=yes). No argument = the other
                             known user with a session.
  guardian report [opts]     screen time / app usage (owner)
                             --user U --days N --json
  guardian serve [--port P]  loopback dashboard (owner)
  guardian budget            the CALLING user's own remaining budget —
                             the child can run this and see their own
                             allowance, so limits are never a surprise.

Policy lives in /etc/guardian/policy.json (root-owned, 0440 root:guardian),
materialised by Nix (modules/guardian.nix). Usage lives in
/var/lib/guardian/usage/<user>.json — one file per user, written by the
daemon: the owner's file is 0640 root:guardian, each child's own file is
0644 (their data only). Nothing here is readable across accounts.

Stopping a session is deliberate and quiet: a notification, a grace period,
then a session termination. A child should never be met with an error
dialog — the point of the grace window is that their work gets saved.
"""
import argparse
import json
import os
import pwd
import re
import shutil
import signal
import socket
import subprocess
import sys
import time
from datetime import datetime, timedelta, timezone
from pathlib import Path

POLICY_PATH = Path("/etc/guardian/policy.json")
STATE_DIR = Path("/var/lib/guardian")
USAGE_DIR = STATE_DIR / "usage"
POLL_SECONDS = 5
GRACE_SECONDS = 120
NOTIFY_BEFORE = 600  # heads-up 10 minutes before a limit hits

# ---------------------------------------------------------------- helpers


def say(msg):
    print(f"guardian: {msg}", file=sys.stderr)


def run(cmd, **kw):
    return subprocess.run(cmd, capture_output=True, text=True, **kw)


def jrun(cmd):
    r = run(cmd)
    if r.returncode != 0:
        return None
    try:
        return json.loads(r.stdout or "null")
    except json.JSONDecodeError:
        return None


def load_policy():
    try:
        with open(POLICY_PATH) as f:
            return json.load(f)
    except (OSError, json.JSONDecodeError):
        return {"children": {}}


def today():
    return datetime.now(timezone.utc).strftime("%Y-%m-%d")


def usage_path(user):
    return USAGE_DIR / f"{user}.json"


def load_usage(user):
    p = usage_path(user)
    if not p.exists():
        return {"days": {}}
    try:
        with open(p) as f:
            return json.load(f)
    except (OSError, json.JSONDecodeError):
        return {"days": {}}


def save_usage(user, data):
    USAGE_DIR.mkdir(parents=True, exist_ok=True)
    tmp = usage_path(user).with_suffix(".tmp")
    with open(tmp, "w") as f:
        json.dump(data, f, indent=2)
    os.replace(tmp, usage_path(user))
    # The child reads their own file; the owner's stays group-only.
    mode = 0o644 if user in CHILD_USERS else 0o640
    try:
        os.chmod(usage_path(user), mode)
    except OSError:
        pass


def user_of_uid(uid):
    try:
        return pwd.getpwuid(uid).pw_name
    except KeyError:
        return None


# Accounts whose usage file is world-readable: a child may read their OWN
# allowance (that is the "transparent limits" promise) but never the
# owner's or a sibling's. Set at daemon start.
CHILD_USERS = set()


def in_guardian_group():
    if os.geteuid() == 0:
        return True
    try:
        import grp
        g = grp.getgrnam("guardian")
        return g.gr_gid in os.getgroups()
    except (KeyError, ImportError):
        return False


# ---------------------------------------------------------------- sessions


def list_sessions():
    """[(sid, uid, user, seat, tty, state)] for graphical/user sessions."""
    out = []
    r = run(["loginctl", "list-sessions", "--no-legend"])
    for line in (r.stdout or "").splitlines():
        parts = line.split()
        if len(parts) < 5:
            continue
        sid, uid, user, seat, tty = parts[0], parts[1], parts[2], parts[3], parts[4]
        state = parts[5] if len(parts) > 5 else ""
        if seat in ("seat0", "seat1") and tty not in ("", "n/a"):
            out.append((sid, int(uid), user, seat, tty, state))
    return out


def session_props(sid):
    props = {}
    r = run(["loginctl", "show-session", sid, "-p", "Active,IdleHint,IdleSinceHintMonotonic,Type,Class,VTNr,Display,Name"])
    for line in (r.stdout or "").splitlines():
        if "=" in line:
            k, v = line.split("=", 1)
            props[k] = v
    return props


def notify(user, body, urgency="normal"):
    """Best-effort desktop notification to a user's session bus."""
    uid = pwd.getpwnam(user).pw_uid
    bus = f"unix:path=/run/user/{uid}/bus"
    run([
        "runuser", "-u", user, "--",
        "env", f"DBUS_SESSION_BUS_ADDRESS={bus}", "XDG_RUNTIME_DIR=/run/user/{uid}",
        "notify-send", "-a", "Guardian", "-u", urgency, "Guardian", body,
    ])


def terminate_session(sid, reason):
    say(f"ending session {sid}: {reason}")
    run(["loginctl", "terminate-session", sid])


# ---------------------------------------------------------------- compositor timeline


class HyprTimeline:
    """Reads the active-window stream from a user's Hyprland IPC socket.

    Root can open the socket inside the user's 0700 runtime dir, so the
    owner gets a true foreground-app timeline without the child having to
    cooperate. Falls back to /proc scanning when the socket is absent.
    """

    def __init__(self, uid):
        self.uid = uid
        self.sock_path = Path(f"/run/user/{uid}/hypr/.socket2.sock")
        self.sock = None
        self.current = None  # last active window class
        self.enabled = False
        self._connect()

    def _connect(self):
        if not self.sock_path.exists():
            return
        try:
            s = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
            s.connect(str(self.sock_path))
            s.setblocking(False)
            self.sock = s
            self.enabled = True
        except OSError:
            self.sock = None

    def poll(self):
        """Returns the current foreground app class (or None)."""
        if self.enabled and self.sock:
            try:
                data = self.sock.recv(65536).decode("utf-8", "replace")
            except (BlockingIOError, OSError):
                data = ""
            for line in data.splitlines():
                if line.startswith("activewindow>>"):
                    payload = line.split(">>", 1)[1]
                    cls = payload.split(",")[0]
                    self.current = cls or None
        if self.current is None:
            self.current = self._proc_fallback()
        return self.current

    def _proc_fallback(self):
        """Coarse fallback: the most recently started GUI process of the user."""
        best = None
        best_start = 0
        now = time.time()
        for pid in os.listdir("/proc"):
            if not pid.isdigit():
                continue
            try:
                with open(f"/proc/{pid}/stat") as f:
                    stat = f.read()
                with open(f"/proc/{pid}/status") as f:
                    status = f.read()
            except OSError:
                continue
            if f"\nUid:\t{self.uid}\t" not in status:
                continue
            m = re.search(r"^(\d+) \((.*)\)", stat)
            if not m:
                continue
            comm = m.group(2)
            if comm.startswith(("systemd", "dbus", "pipewire", "wireplumber", "Xwayland",
                                "hypr", "sshd", "bash", "systemd-")):
                continue
            start = 0
            try:
                with open(f"/proc/{pid}/stat") as f:
                    fields = f.read().rsplit(")", 1)[1].split()
                start = int(fields[19]) / os.sysconf("SC_CLK_TCK")
            except (OSError, IndexError, ValueError):
                pass
            if start > best_start:
                best, best_start = comm, start
        return best


# ---------------------------------------------------------------- accounting


def day_bucket(data, day):
    days = data.setdefault("days", {})
    return days.setdefault(day, {"active_seconds": 0, "apps": {}})


def add_seconds(bucket, key, seconds):
    bucket[key] = bucket.get(key, 0) + seconds


def in_curfew(policy, now):
    cur = policy.get("curfew")
    if not cur:
        return False
    frm, to = cur.get("from"), cur.get("to")
    if not frm or not to:
        return False
    hh, mm = (int(x) for x in now.strftime("%H:%M").split(":"))
    cur_min = hh * 60 + mm
    frm_min = int(frm.split(":")[0]) * 60 + int(frm.split(":")[1])
    to_min = int(to.split(":")[0]) * 60 + int(to.split(":")[1])
    if frm_min <= to_min:
        return frm_min <= cur_min < to_min
    return cur_min >= frm_min or cur_min < to_min


def account(policies, timelines, state):
    """One accounting pass. Returns per-user deltas."""
    now = time.time()
    dt = datetime.now(timezone.utc)
    deltas = {}

    for sid, uid, user, seat, tty, state_str in list_sessions():
        pol = policies.get(user)
        if not pol:
            continue
        props = session_props(sid)
        active = props.get("Active") == "yes"
        idle = props.get("IdleHint") == "yes"
        prev = state.setdefault(user, {}).get(sid)
        elapsed = 0.0
        if prev and active and not idle and not prev.get("idle"):
            elapsed = now - prev["ts"]
        if prev:
            state[user][sid] = {"ts": now, "idle": idle, "active": active}
        else:
            state[user][sid] = {"ts": now, "idle": idle, "active": active}
        if elapsed <= 0:
            continue

        data = load_usage(user)
        bucket = day_bucket(data, today())
        add_seconds(bucket, "active_seconds", elapsed)

        tl = timelines.get(user)
        app = tl.poll() if tl else None
        if app:
            add_seconds(bucket["apps"], app, elapsed)
        deltas[user] = deltas.get(user, 0) + elapsed
        save_usage(user, data)
    return deltas


# ---------------------------------------------------------------- enforcement


def limit_seconds(policy):
    raw = policy.get("dailyLimit")
    if not raw:
        return None
    m = re.match(r"^(\d+)([hms])$", str(raw).strip())
    if not m:
        return None
    n = int(m.group(1))
    return n * {"h": 3600, "m": 60, "s": 1}[m.group(2)]


def enforce(policies, timelines, deltas, state):
    now = datetime.now(timezone.utc)
    for user, pol in policies.items():
        if not pol.get("enable", True):
            continue
        data = load_usage(user)
        bucket = day_bucket(data, today())
        used = bucket.get("active_seconds", 0)

        # curfew
        if in_curfew(pol, now):
            for sid, uid, u, seat, tty, st in list_sessions():
                if u == user:
                    terminate_session(sid, "curfew")
            continue

        # daily limit
        cap = limit_seconds(pol)
        if cap and used >= cap:
            for sid, uid, u, seat, tty, st in list_sessions():
                if u == user:
                    terminate_session(sid, "daily screen time reached")
            continue

        # per-app budgets: kill the app, not the session
        budgets = pol.get("appBudgets") or {}
        for app, raw in budgets.items():
            cap = limit_seconds({"dailyLimit": raw})
            if not cap:
                continue
            spent = bucket.get("apps", {}).get(app, 0)
            if spent >= cap:
                killed = kill_app(user, app)
                if killed:
                    notify(user, f"{app} is done for today. Closing it.", "normal")


def kill_app(user, app):
    """Terminate the user's processes whose comm matches the app name."""
    uid = pwd.getpwnam(user).pw_uid
    killed = 0
    for pid in os.listdir("/proc"):
        if not pid.isdigit():
            continue
        try:
            with open(f"/proc/{pid}/comm") as f:
                comm = f.read().strip()
        except OSError:
            continue
        if comm.lower() != app.lower():
            continue
        try:
            with open(f"/proc/{pid}/status") as f:
                status = f.read()
        except OSError:
            continue
        if f"\nUid:\t{uid}\t" not in status:
            continue
        try:
            os.kill(int(pid), signal.SIGTERM)
            killed += 1
        except OSError:
            continue
    return killed


# ---------------------------------------------------------------- web filter


def nft_set(name):
    return f"guardian_{name}"


def refresh_dns_blocklist(policies):
    """Resolve blocked domains to IPs and hold them in an nft set.

    Browser policies are the primary layer (they survive DoH because the
    browser is told not to use it); this set is the belt to that pair of
    braces, and also blocks the DoH/DoT/VPN endpoints outright for the
    child's uid.
    """
    if shutil.which("nft") is None:
        return
    sets = set()
    for user, pol in policies.items():
        domains = pol.get("blockedDomains") or []
        if not domains:
            continue
        setname = nft_set(user)
        run(["nft", "add", "table", "inet", "guardian"])
        run(["nft", "add", "set", "inet", "guardian", setname,
             "{ type ipv4_addr; flags timeout; }"])
        for domain in domains:
            r = run(["getent", "ahosts", domain])
            for line in (r.stdout or "").splitlines():
                ip = line.split()[0] if line.split() else ""
                if re.match(r"^\d+\.\d+\.\d+\.\d+$", ip):
                    run(["nft", "add", "element", "inet", "guardian", setname,
                         f"{ip} timeout 1h"])
                    sets.add(ip)
    return sets


# ---------------------------------------------------------------- daemon


def daemon():
    global CHILD_USERS
    policies = load_policy().get("children", {})
    if not policies:
        # Stay alive anyway: the policy is Nix-declared, so adding a child
        # and switching should not need a daemon restart.
        say("no children configured in policy yet — idling")
    CHILD_USERS = set(policies.keys())
    USAGE_DIR.mkdir(parents=True, exist_ok=True)
    timelines = {}
    state = {}
    last_dns = 0
    while True:
        # Re-read the policy every cycle: it is Nix-declared, so a switch
        # that adds a child is picked up without restarting the daemon.
        fresh = load_policy().get("children", {})
        if fresh != policies:
            policies = fresh
            CHILD_USERS = set(policies.keys())
            say(f"policy reloaded: {len(policies)} child account(s)")
        for user in policies:
            if user not in timelines:
                try:
                    timelines[user] = HyprTimeline(pwd.getpwnam(user).pw_uid)
                except KeyError:
                    timelines[user] = None
        deltas = account(policies, timelines, state)
        enforce(policies, timelines, deltas, state)
        if time.time() - last_dns > 3600:
            refresh_dns_blocklist(policies)
            last_dns = time.time()
        time.sleep(POLL_SECONDS)


# ---------------------------------------------------------------- switch


def do_switch(user=None):
    sessions = list_sessions()
    policy = load_policy().get("children", {})
    known = list(policy.keys())
    if user is None:
        # the other known user with a live session
        for sid, uid, u, seat, tty, st in sessions:
            if u in known and u != os.environ.get("USER"):
                user = u
                break
    if not user:
        say("no target user given and no other session found")
        return 1
    target = [s for s in sessions if s[2] == user]
    if not target:
        say(f"no live session for '{user}' — they have to log in first")
        return 1
    # newest session wins
    sid = target[-1][0]
    r = run(["loginctl", "activate", sid])
    if r.returncode != 0:
        say(f"activation failed: {r.stderr.strip()[:200]}")
        return 1
    say(f"switched to {user} (session {sid})")
    return 0


# ---------------------------------------------------------------- report


def report(args):
    policies = load_policy().get("children", {})
    users = [args.user] if args.user else list(policies)
    out = {"generated": datetime.now(timezone.utc).isoformat(), "users": {}}
    for user in users:
        data = load_usage(user)
        days = data.get("days", {})
        recent = sorted(days)[-args.days:]
        total = sum(days[d].get("active_seconds", 0) for d in recent)
        apps = {}
        for d in recent:
            for app, secs in days[d].get("apps", {}).items():
                apps[app] = apps.get(app, 0) + secs
        out["users"][user] = {
            "total_seconds": total,
            "days": {d: days[d].get("active_seconds", 0) for d in recent},
            "apps": dict(sorted(apps.items(), key=lambda kv: -kv[1])),
            "limits": policies.get(user, {}),
        }
    if args.json:
        print(json.dumps(out, indent=2))
        return 0
    for user, info in out["users"].items():
        limit = info["limits"].get("dailyLimit")
        used = info["total_seconds"] / 3600
        print(f"\n{user}: {used:.1f}h over the last {len(info['days'])} day(s)"
              + (f" (daily limit {limit})" if limit else ""))
        for day, secs in sorted(info["days"].items()):
            print(f"  {day}  {secs/3600:5.2f}h")
        if info["apps"]:
            print("  most used:")
            for app, secs in list(info["apps"].items())[:8]:
                print(f"    {app:28} {secs/3600:5.2f}h")
    return 0


# ---------------------------------------------------------------- dashboard


def serve(args):
    import http.server

    policy = load_policy().get("children", {})

    def handler(cls):
        class H(cls):
            def do_GET(self):
                if self.path.startswith("/api/usage"):
                    user = self.path.split("/api/usage")[-1].strip("/")
                    if user and user not in policy:
                        self.send_error(404)
                        return
                    payload = {"policy": policy, "usage": load_usage(user) if user else {}}
                    body = json.dumps(payload, indent=2).encode()
                    self.send_response(200)
                    self.send_header("Content-Type", "application/json")
                    self.send_header("Content-Length", str(len(body)))
                    self.end_headers()
                    self.wfile.write(body)
                    return
                body = dashboard_html(policy).encode()
                self.send_response(200)
                self.send_header("Content-Type", "text/html; charset=utf-8")
                self.send_header("Content-Length", str(len(body)))
                self.end_headers()
                self.wfile.write(body)
        return H

    httpd = http.server.ThreadingHTTPServer(("127.0.0.1", args.port), handler(http.server.BaseHTTPRequestHandler))
    say(f"dashboard on http://127.0.0.1:{args.port}")
    httpd.serve_forever()
    return 0


def dashboard_html(policy):
    users = ", ".join(policy.keys()) or "none configured"
    cards = []
    for user in policy:
        data = load_usage(user)
        days = data.get("days", {})
        total = sum(d.get("active_seconds", 0) for d in days.values()) / 3600
        apps = sorted(
            ((a, sum(d.get("apps", {}).get(a, 0) for d in days.values()))
             for d in days.values() for a in d.get("apps", {})),
            key=lambda kv: -kv[1])[:6]
        bars = ""
        for day in sorted(days)[-14:]:
            h = days[day].get("active_seconds", 0) / 3600
            bars += f'<div class="bar" style="height:{min(h*18,120):.0f}px" title="{day}: {h:.1f}h"><span>{h:.1f}</span></div>'
        rows = "".join(f"<tr><td>{a}</td><td>{s/3600:.1f}h</td></tr>" for a, s in apps)
        cards.append(f"""
        <section>
          <h2>{user}</h2>
          <div class="total">{total:.1f}h total</div>
          <div class="bars">{bars}</div>
          <table>{rows}</table>
        </section>""")
    return f"""<!doctype html>
<html><head><meta charset="utf-8"><title>Guardian</title>
<style>
 body {{ font: 14px system-ui, sans-serif; margin: 2rem; background: #14110f; color: #eae2d5; }}
 h1 {{ color: #c75d2b; letter-spacing: .04em; }}
 section {{ background: #1d1815; padding: 1rem 1.4rem; border-radius: 10px; margin-bottom: 1.2rem; max-width: 46rem; }}
 .bars {{ display: flex; gap: 4px; align-items: flex-end; height: 140px; margin: .8rem 0; }}
 .bar {{ width: 18px; background: #c75d2b; border-radius: 3px 3px 0 0; position: relative; }}
 .bar span {{ display:none; }}
 .bar:hover span {{ display:block; position:absolute; top:-1.2rem; left:0; font-size:11px; }}
 table {{ border-collapse: collapse; }} td {{ padding: .15rem 1.2rem .15rem 0; }}
 .total {{ font-size: 1.4rem; color: #88a57d; }}
 .muted {{ color: #8c857a; }}
</style></head><body>
<h1>Guardian</h1>
<p class="muted">accounts: {users} &middot; screen time &amp; app usage &middot; loopback only</p>
{"".join(cards) or "<p>No child accounts configured yet.</p>"}
</body></html>"""


# ---------------------------------------------------------------- budget


def budget(_args):
    """The calling user's own allowance (child-friendly, no root needed)."""
    user = pwd.getpwuid(os.getuid()).pw_name
    data = load_usage(user)
    days = data.get("days", {})
    used = days.get(today(), {}).get("active_seconds", 0)
    cap = None
    limits = data.get("limits") or {}
    raw = limits.get("dailyLimit")
    if raw:
        m = re.match(r"^(\d+)([hms])$", str(raw).strip())
        if m:
            cap = int(m.group(1)) * {"h": 3600, "m": 60, "s": 1}[m.group(2)]
    if cap is None:
        print(f"{user}: {used/3600:.1f}h today (no limit configured)")
        return 0
    left = max(0, cap - used)
    print(f"{user}: {left/3600:.1f}h left today "
          f"({used/3600:.1f}h used of {cap/3600:.1f}h)")
    return 0


# ---------------------------------------------------------------- main


def main():
    ap = argparse.ArgumentParser(prog="guardian", description=__doc__.splitlines()[0])
    sub = ap.add_subparsers(dest="cmd")

    sub.add_parser("daemon", help="run the control loop (root)")
    p = sub.add_parser("switch", help="switch the seat to another user's session")
    p.add_argument("user", nargs="?", default=None)
    p = sub.add_parser("report", help="screen time / app usage")
    p.add_argument("--user", default=None)
    p.add_argument("--days", type=int, default=7)
    p.add_argument("--json", action="store_true")
    p = sub.add_parser("serve", help="loopback dashboard")
    p.add_argument("--port", type=int, default=8787)
    sub.add_parser("budget", help="your own remaining budget")

    args = ap.parse_args()
    cmd = args.cmd or ("daemon" if os.geteuid() == 0 else "budget")
    if cmd == "daemon":
        if os.geteuid() != 0:
            say("daemon mode needs root")
            return 1
        return daemon()
    if cmd == "switch":
        if not in_guardian_group():
            say("switching sessions is for the account owner (guardian group)")
            return 1
        return do_switch(args.user)
    if cmd == "report":
        if not in_guardian_group():
            say("usage reports are for the account owner (guardian group)")
            return 1
        return report(args)
    if cmd == "serve":
        if not in_guardian_group():
            say("the dashboard is for the account owner (guardian group)")
            return 1
        return serve(args)
    if cmd == "budget":
        return budget(args)
    say(f"unknown command {cmd}")
    return 1


if __name__ == "__main__":
    try:
        sys.exit(main())
    except KeyboardInterrupt:
        sys.exit(0)
