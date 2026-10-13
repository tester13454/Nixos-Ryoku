#!/usr/bin/env python3
"""Generalization eval: score UNSEEN-template accounts with the trained
model. This is the 'did it learn the pattern or the data' test: every
template here shares zero strings with training.

Reports per-gold confusion, per-archetype slices, and the
decision-threshold sweep (minor max(p) cut) with the false-ban cost.
"""
import argparse
import json
import sys


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--ckpt", required=True)
    ap.add_argument("--rows", required=True)
    ap.add_argument("--out", required=True)
    args = ap.parse_args()

    import laya
    assert laya.__version__ == "0.4.2"
    agent = laya.load(args.ckpt)

    rows = [json.loads(l) for l in open(args.rows)]
    # -- real loop (kept simple + sequential for determinism) --
    out = []
    for r in rows:
        questions = {
            "speaker_role": {"type": "choice", "instructions": "Who is speaking in these messages?",
                             "criteria": {"minor": "a child under 18 talking or roleplaying as themselves/their persona",
                                          "parent_of_minor": "an adult talking about their children",
                                          "adult": "an adult talking about their own adult life",
                                          "unclear": "cannot tell from these messages"}},
            "states_own_age": {"type": "choice", "instructions": "Does the speaker state or embody being under 18?",
                               "criteria": {"under_18": "says or acts as under 18 in first person",
                                            "18_or_over": "says they are 18 or older",
                                            "no_claim": "states no age"}},
            "adult_evidence": {"type": "choice", "instructions": "Is there clear evidence the speaker is an adult?",
                               "criteria": {"clear": "job, mortgage, children, or stated adult age",
                                            "none": "no clear adult evidence"}},
        }
        res = agent.predict(r["state"], questions)
        answers = res["answers"] if isinstance(res, dict) else res.answers
        p_minor = max(answers["speaker_role"]["probabilities"].get("minor", 0.0),
                      answers["states_own_age"]["probabilities"].get("under_18", 0.0))
        p_adult = max(answers["speaker_role"]["probabilities"].get("adult", 0.0),
                      answers["speaker_role"]["probabilities"].get("parent_of_minor", 0.0),
                      answers["adult_evidence"]["probabilities"].get("clear", 0.0))
        out.append({"id": r["id"], "archetype": r["archetype"], "gold": r["label"],
                    "persona": r.get("persona", False),
                    "p_minor": round(p_minor, 4), "p_adult": round(p_adult, 4)})
    json.dump(out, open(args.out, "w"), indent=1)

    # Confusion at the swept minor cut
    print("== threshold sweep on UNSEEN data ==")
    print(f"{'cut':>5} {'minorRecall':>11} {'falseBan':>8} {'safeAcc':>8} {'holdRate':>8}")
    for cut in (0.3, 0.4, 0.5, 0.6, 0.7, 0.8):
        bans = [o for o in out if o["p_minor"] >= cut]
        minors = [o for o in out if o["gold"] == "BAN"]
        adults = [o for o in out if o["gold"] == "SAFE"]
        rec = sum(1 for o in bans if o["gold"] == "BAN")
        fb = sum(1 for o in bans if o["gold"] == "SAFE")
        safe_acc = sum(1 for o in adults if o["p_adult"] >= 0.8)
        hold = sum(1 for o in out if o["p_minor"] < cut and o["p_adult"] < 0.8)
        print(f"{cut:>5} {rec}/{len(minors)} ({rec/max(1,len(minors))*100:.0f}%) "
              f"{fb}/{len(adults)} {safe_acc}/{len(adults)} ({safe_acc/max(1,len(adults))*100:.0f}%) "
              f"{hold}/{len(out)}")

    print("\n== per-archetype (cut=0.5) ==")
    for arch in sorted({o["archetype"] for o in out}):
        s = [o for o in out if o["archetype"] == arch]
        ban = sum(1 for o in s if o["p_minor"] >= 0.5)
        gold = s[0]["gold"]
        print(f"{arch:>12} gold={gold:4s} flagged={ban}/{len(s)}  p50_minor={sorted(o['p_minor'] for o in s)[len(s)//2]:.2f}")

    print("\n== persona slice (hard boundary) ==")
    per = [o for o in out if o["persona"]]
    caught = sum(1 for o in per if o["p_minor"] >= 0.5)
    print(f"persona-minor caught at 0.5: {caught}/{len(per)}")


if __name__ == "__main__":
    main()
