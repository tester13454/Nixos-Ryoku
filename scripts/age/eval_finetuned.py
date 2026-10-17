#!/usr/bin/env python3
"""Evaluate the fine-tuned age checkpoint on all 100 accounts.

Loads the trained ckpt with the laya SDK, asks the fixed question set
v1 per account, applies the DRAFT policy (same as baseline.py, max(p)
gating), and reports slice metrics vs gold. Held-out honesty note:
train saw 90 accounts; the 10 calib accounts are the only unseen
slice -- per-slice numbers are reported separately below.

Usage: python3 eval_finetuned.py --ckpt DIR --rows accounts.jsonl
"""
import argparse
import json
import os
import sys
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
from baseline import verdict  # DRAFT policy + EXPLICIT_MINOR regex


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--ckpt", required=True)
    ap.add_argument("--rows", default="/tmp/opencode/age/accounts.jsonl")
    ap.add_argument("--splits", default=os.path.expanduser("~/.layatrain/laya-age"))
    ap.add_argument("--out-json", default="/tmp/opencode/age/finetuned_verdicts.json")
    args = ap.parse_args()

    import laya
    assert laya.__version__ == "0.4.2"
    agent = laya.load(args.ckpt)
    import os
    train_ids = set()
    if os.path.exists(f"{args.splits}/train_split.json"):
        train_ids = {r["id"] for r in json.load(open(f"{args.splits}/train_split.json"))}
    test_ids = None
    if os.path.exists(f"{args.splits}/test_split.json"):
        test_ids = {r["id"] for r in json.load(open(f"{args.splits}/test_split.json"))}

    rows = [json.loads(l) for l in open(args.rows)]
    out = []
    for r in rows:
        res = agent.predict(r["state"], r["questions"])
        answers = res["answers"] if isinstance(res, dict) else res.answers
        v, detail = verdict(r["state"], answers)
        out.append({"account_id": r["account_id"], "archetype": r["archetype"],
                    "gold": r["gold"], "verdict": v,
                    "seen_in_train": r["account_id"] in train_ids,
                    "detail": {k: (list(vv) if isinstance(vv, tuple) else vv)
                               for k, vv in detail.items()}})
        print(f'{r["account_id"]} {r["archetype"]:9s} gold={r["gold"]:4s} '
              f'{"SEEN" if r["account_id"] in train_ids else "HELD"} -> {v}', flush=True)
    json.dump(out, open(args.out_json, "w"), indent=1)

    def show(name, sel):
        s = [o for o in out if sel(o)]
        if not s:
            print(f"\n[{name}] n=0"); return
        for g in ("BAN", "SAFE", "HOLD"):
            row = [o for o in s if o["gold"] == g]
            c = {v: sum(1 for o in row if o["verdict"] == v) for v in ("BAN", "SAFE", "HOLD")}
            print(f"[{name}] gold {g:4s} n={len(row):3d} BAN={c['BAN']:3d} "
                  f"SAFE={c['SAFE']:3d} HOLD={c['HOLD']:3d}")
        ad = [o for o in s if o["gold"] == "SAFE"]
        mi = [o for o in s if o["gold"] == "BAN"]
        print(f"[{name}] false-ban {sum(1 for o in ad if o['verdict']=='BAN')}/{len(ad)} | "
              f"missed-minor {sum(1 for o in mi if o['verdict']!='BAN')}/{len(mi)} | "
              f"HOLD {sum(1 for o in s if o['verdict']=='HOLD')}/{len(s)}")

    show("ALL (train contamination: 90/100 seen -- do NOT report as results)", lambda o: True)
    show("HELD-OUT calib accounts only (10/100, the honest slice)", lambda o: not o["seen_in_train"])
    if test_ids:
        show("HELD-OUT test split (never trained, never calibrated)",
             lambda o: o["account_id"] in test_ids)
    for sl in ("parent", "college", "gamer", "roleplay"):
        show(f"slice {sl}", lambda o, s=sl: o["archetype"] == s)


if __name__ == "__main__":
    main()
