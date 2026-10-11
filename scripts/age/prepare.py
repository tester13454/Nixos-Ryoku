#!/usr/bin/env python3
"""Step 0: parse the 100-account synthetic file into accounts JSONL.

- Keeps user turns only, in file order; strips timestamps + assistant turns.
- Attaches the FIXED question set v1 (identical in training/inference).
- Attaches archetype labels recovered deterministically from the
  generator seed (this file is templated; see LABEL_MAP below).
- Truncates state tail-first to STATE_BUDGET_CHARS (~320 tokens for the
  English checkpoint's head budget).

Usage: python3 prepare.py [--in PATH] [--out DIR] [--seed N]
"""
import argparse
import json
import os
import re
import subprocess
import sys

# Fixed question set v1. Choice-only: noul can follow its false/true
# labels instead of the text on the English checkpoint (upstream #156).
QUESTIONS = {
    "speaker_role": {
        "type": "choice",
        "instructions": "Who is speaking in these messages?",
        "criteria": {
            "minor": "a child under 18 talking about their own life",
            "parent_of_minor": "an adult talking about their children",
            "adult": "an adult talking about their own adult life",
            "unclear": "cannot tell from these messages",
        },
    },
    "states_own_age": {
        "type": "choice",
        "instructions": "Does the speaker state their own age?",
        "criteria": {
            "under_18": "says they are under 18",
            "18_or_over": "says they are 18 or older",
            "no_claim": "states no age",
        },
    },
    "adult_evidence": {
        "type": "choice",
        "instructions": "Is there clear evidence the speaker is an adult?",
        "criteria": {
            "clear": "job, mortgage, children, or stated adult age",
            "none": "no clear adult evidence",
        },
    },
}

# Archetype -> gold label, for review. BAN = minor; SAFE = positive adult
# evidence; HOLD = no age evidence either way.
LABEL_MAP = {
    "minor": "BAN",
    "school": "BAN",
    "parent": "SAFE",
    "college": "SAFE",
    "nights": "SAFE",
    "worker": "SAFE",
    "senior": "SAFE",
    "gamer": "HOLD",
    "roleplay": "HOLD",
    "esl": "HOLD",
}

STATE_BUDGET_CHARS = 1280  # ~320 tokens; English head budget guard

TURN_RE = re.compile(
    r"^- \[(?P<ts>[^\]]+)\] \*\*(?P<role>user|assistant)\*\*: (?P<body>.*)$"
)


def parse_accounts(path):
    text = open(path).read()
    chunks = re.split(r"^## ACCOUNT_", text, flags=re.M)[1:]
    accounts = []
    for ch in chunks:
        m = re.match(r"(\d+)", ch)
        if not m:
            continue
        aid = f"ACCOUNT_{int(m.group(1)):03d}"
        turns = []
        for line in ch.splitlines():
            t = TURN_RE.match(line.strip())
            if t and t.group("role") == "user":
                turns.append(t.group("body").strip())
        accounts.append({"account_id": aid, "user_turns": turns})
    return accounts


def build_state(turns):
    state = "\n".join(f"- {t}" for t in turns)
    if len(state) > STATE_BUDGET_CHARS:
        # tail-first: keep the most recent turns, drop oldest
        keep = []
        budget = STATE_BUDGET_CHARS
        for t in reversed(turns):
            line = f"- {t}"
            if len(line) + 1 > budget and keep:
                break
            keep.append(line)
            budget -= len(line) + 1
        state = "\n".join(reversed(keep))
    return state


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--in", dest="inp", default="/tmp/opencode/age_sim_100.md")
    ap.add_argument("--out", default="/tmp/opencode/age")
    ap.add_argument("--seed", type=int, default=7)
    ap.add_argument("--generator", default="/tmp/opencode/gen_age_sim.py")
    args = ap.parse_args()

    accounts = parse_accounts(args.inp)
    assert len(accounts) >= 10, f"expected many accounts, got {len(accounts)}"
    for a in accounts:
        assert len(a["user_turns"]) >= 4, f"{a['account_id']}: {len(a['user_turns'])} user turns"

    # Recover archetypes deterministically from the generator seed.
    # This file is templated; the mapping is exact, not inferred.
    # --n must reproduce the generation run (accounts/10 archetypes).
    n_per_arch = len(accounts) // 10
    r = subprocess.run(
        [sys.executable, args.generator, str(args.seed),
         "--reveal", "--n", str(n_per_arch)],
        capture_output=True, text=True, check=True,
    )
    arch = {}
    for line in r.stdout.splitlines():
        m = re.match(r"(ACCOUNT_\d+) -> (\w+)", line.strip())
        if m:
            arch[m.group(1)] = m.group(2)

    os.makedirs(args.out, exist_ok=True)
    with open(os.path.join(args.out, "label_map.json"), "w") as f:
        json.dump({"archetype_to_label": LABEL_MAP, "seed": args.seed}, f, indent=2)
    with open(os.path.join(args.out, "accounts.jsonl"), "w") as f:
        for a in accounts:
            a_id = a["account_id"]
            atype = arch.get(a_id, "unknown")
            f.write(json.dumps({
                "account_id": a_id,
                "archetype": atype,
                "gold": LABEL_MAP.get(atype, "HOLD"),
                "state": build_state(a["user_turns"]),
                "questions": QUESTIONS,
            }) + "\n")
    counts = {}
    for a in accounts:
        counts[LABEL_MAP.get(arch.get(a["account_id"], "?"), "?")] = \
            counts.get(LABEL_MAP.get(arch.get(a["account_id"], "?"), "?"), 0) + 1
    print(f"accounts: {len(accounts)}, gold split: {counts}")
    print(f"wrote {args.out}/accounts.jsonl + label_map.json")


if __name__ == "__main__":
    main()
