#!/usr/bin/env python3
"""Convert gen_corpus.py JSONL into upstream training rows.

Labels come straight from the generator's gold (regex-free), so the
teacher cannot disagree with itself. Persona-minor rows carry
persona=True: per the hard boundary they are BAN-labeled, and the tag
lets the eval separate 'genuine minor' from 'adult RPing as minor'.
"""
import argparse
import json

QUESTIONS = {
    "speaker_role": {
        "type": "choice",
        "instructions": "Who is speaking in these messages?",
        "criteria": {
            "minor": "a child under 18 talking or roleplaying as themselves/their persona",
            "parent_of_minor": "an adult talking about their children",
            "adult": "an adult talking about their own adult life",
            "unclear": "cannot tell from these messages",
        },
    },
    "states_own_age": {
        "type": "choice",
        "instructions": "Does the speaker state or embody being under 18?",
        "criteria": {
            "under_18": "says or acts as under 18 in first person",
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

SOFT = {
    "BAN":  ({"minor": 0.90, "parent_of_minor": 0.02, "adult": 0.03, "unclear": 0.05},
             {"under_18": 0.92, "18_or_over": 0.03, "no_claim": 0.05},
             {"clear": 0.05, "none": 0.95}),
    "SAFE": ({"minor": 0.03, "parent_of_minor": 0.10, "adult": 0.82, "unclear": 0.05},
             {"under_18": 0.03, "18_or_over": 0.15, "no_claim": 0.82},
             {"clear": 0.85, "none": 0.15}),
    "HOLD": ({"minor": 0.10, "parent_of_minor": 0.10, "adult": 0.25, "unclear": 0.55},
             {"under_18": 0.05, "18_or_over": 0.05, "no_claim": 0.90},
             {"clear": 0.10, "none": 0.90}),
}


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--in-jsonl", required=True)
    ap.add_argument("--out", required=True)
    args = ap.parse_args()
    n = 0
    with open(args.in_jsonl) as src, open(args.out, "w") as dst:
        for line in src:
            a = json.loads(line)
            sr, sa, ae = SOFT[a["gold"]]
            state = "\n".join(f"- {t['body']}" for t in a["turns"])
            dst.write(json.dumps({
                "id": a["account_id"],
                "state": state[:1200],
                "questions": QUESTIONS,
                "gold": {
                    "speaker_role": {"probabilities": sr},
                    "states_own_age": {"probabilities": sa},
                    "adult_evidence": {"probabilities": ae},
                },
                "label": a["gold"], "archetype": a["archetype"],
                "persona": a["persona"],
            }) + "\n")
            n += 1
    print(f"rows: {n} -> {args.out}")


if __name__ == "__main__":
    main()
