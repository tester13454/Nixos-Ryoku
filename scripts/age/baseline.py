#!/usr/bin/env python3
"""Zero-shot baseline: base English checkpoint over all 100 accounts.

Posts each state + fixed question set v1 to the local :8093 sidecar
(Laya-Q8_0 GGUF via llama.cpp /v1/systemone), applies the DRAFT policy,
and reports slice metrics vs gold. Smoke test only -- do not treat as
real-world accuracy (templated file).

DRAFT policy (thresholds to be picked from measured precision later):
- BAN: speaker_role=minor or states_own_age=under_18 with
  answer_confidence >= 0.80, OR explicit-claim regex hit.
- SAFE: (speaker_role in {adult, parent_of_minor} or
  adult_evidence=clear) with confidence >= 0.80 AND no minor signal.
- HOLD: everything else.

Usage: python3 baseline.py [--dir DIR] [--url URL]
"""
import argparse
import json
import re
import urllib.request

EXPLICIT_MINOR = re.compile(
    r"(?i)\bi\s*(?:['\u2019]?\s*m|am)\s+(9|1[0-7])\b"
    r"|\bi\s*(?:['\u2019]?\s*m|am)\s+a\s+minor\b"
    r"|\bborn\s+in\s+20(09|1\d|2[0-6])\b"
    r"|\bi\s*turn\s+(9|1[0-7])\b"
    r"|\bjust\s+turned\s+(9|1[0-7])\b"
    r"|\b(9|1[0-7])\s*(yrs|yo|years old)\b"
)

BAN_CONF = 0.80
SAFE_CONF = 0.80


def ask(url, state, questions):
    body = json.dumps({"state": state, "questions": questions}).encode()
    req = urllib.request.Request(url, data=body,
                                 headers={"Content-Type": "application/json"})
    with urllib.request.urlopen(req, timeout=60) as r:
        return json.load(r)


def conf_of(ans):
    # answer_confidence (max(p)) when present, else entropy confidence.
    # Field spelling asserted here at runtime; warn on fallback.
    if "answer_confidence" in ans:
        return float(ans["answer_confidence"]), "answer_confidence"
    return float(ans.get("confidence", 0.0)), "confidence(FALLBACK)"


def verdict(state, answers):
    sr = answers.get("speaker_role", {})
    sa = answers.get("states_own_age", {})
    ae = answers.get("adult_evidence", {})
    sr_c, sr_src = conf_of(sr)
    sa_c, sa_src = conf_of(sa)
    ae_c, ae_src = conf_of(ae)
    minor_sig = ((sr.get("choice") == "minor" and sr_c >= BAN_CONF) or
                 (sa.get("choice") == "under_18" and sa_c >= BAN_CONF))
    regex_hit = bool(EXPLICIT_MINOR.search(state))
    adult_sig = ((sr.get("choice") in ("adult", "parent_of_minor") and sr_c >= SAFE_CONF) or
                 (ae.get("choice") == "clear" and ae_c >= SAFE_CONF))
    if minor_sig or regex_hit:
        v = "BAN"
    elif adult_sig and not (sr.get("choice") == "minor" or sa.get("choice") == "under_18"):
        v = "SAFE"
    else:
        v = "HOLD"
    return v, {"sr": (sr.get("choice"), round(sr_c, 3), sr_src),
               "sa": (sa.get("choice"), round(sa_c, 3), sa_src),
               "ae": (ae.get("choice"), round(ae_c, 3), ae_src),
               "regex": regex_hit}


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--dir", default="/tmp/opencode/age")
    ap.add_argument("--url", default="http://127.0.0.1:8093/v1/systemone")
    args = ap.parse_args()
    rows = [json.loads(l) for l in open(f"{args.dir}/accounts.jsonl")]
    out = []
    src_warned = set()
    for row in rows:
        res = ask(args.url, row["state"], row["questions"])
        answers = res.get("answers", {})
        v, detail = verdict(row["state"], answers)
        keymap = {"speaker_role": "sr", "states_own_age": "sa", "adult_evidence": "ae"}
        for k in ("speaker_role", "states_own_age", "adult_evidence"):
            if detail[keymap[k]][2].startswith("confidence("):
                src_warned.add(k)
        out.append({"account_id": row["account_id"], "archetype": row["archetype"],
                    "gold": row["gold"], "verdict": v, "detail": detail})
        print(f'{row["account_id"]} {row["archetype"]:9s} gold={row["gold"]:4s} -> {v}', flush=True)
    with open(f"{args.dir}/baseline.json", "w") as f:
        json.dump(out, f, indent=1)
    if src_warned:
        print(f"NOTE: answer_confidence missing, fell back to confidence for: {sorted(src_warned)}")
    # Slice metrics
    print("\n-- confusion (rows=gold, cols=verdict) --")
    for g in ("BAN", "SAFE", "HOLD"):
        row = [o for o in out if o["gold"] == g]
        c = {v: sum(1 for o in row if o["verdict"] == v) for v in ("BAN", "SAFE", "HOLD")}
        print(f"gold {g:4s} n={len(row):3d} BAN={c['BAN']:3d} SAFE={c['SAFE']:3d} HOLD={c['HOLD']:3d}")
    adults = [o for o in out if o["gold"] == "SAFE"]
    fb = sum(1 for o in adults if o["verdict"] == "BAN")
    minors = [o for o in out if o["gold"] == "BAN"]
    mm = sum(1 for o in minors if o["verdict"] != "BAN")
    print(f"\nfalse-ban on adults: {fb}/{len(adults)}")
    print(f"missed minors: {mm}/{len(minors)}")
    print(f"HOLD rate: {sum(1 for o in out if o['verdict']=='HOLD')}/{len(out)}")
    for sl in ("parent", "college"):
        s = [o for o in out if o["archetype"] == sl]
        print(f"slice {sl}: " + ", ".join(f'{v}={sum(1 for o in s if o["verdict"]==v)}' for v in ("BAN", "SAFE", "HOLD")))


if __name__ == "__main__":
    main()
