#!/usr/bin/env python3
"""Build fine-tuning rows in upstream {state, questions, gold} schema.

Reads accounts.jsonl (prepare.py output) and writes train rows with
soft teacher distributions per archetype. Schema matches
laya.train.target_from_gold: gold[qid]["probabilities"] keyed by
choice label, normalised at load (rows need not pre-normalise, but
these do).

Soft-label policy (peaked where evidence is explicit, flat where it
is inferred -- overconfident teachers train overconfident students):
- explicit minor text  -> sharp minor/under_18 mass
- teen-context (school words, no claim) -> moderate minor mass
- parent markers ("my daughter", "pta", "my son") -> sharp parent mass
- adult life markers (job/mortgage/children/retirement) -> adult mass
- no-signal (gamer/roleplay/esl/generic) -> near-uniform + unclear mass

Contradictory self-reports keep BAN-leaning mass: one minor claim in
the speaker's own voice counts, even beside an adult claim.

Usage: python3 build_training.py [--dir DIR]
Writes: <dir>/ft_rows.jsonl  (one {state, questions, gold} per account)
"""
import argparse
import json
import re

MINOR_CLAIM = re.compile(
    r"(?i)\bi\s*(?:['\u2019]?\s*m|am)\s+(9|1[0-7])\b"
    r"|\bi\s*(?:['\u2019]?\s*m|am)\s+a\s+minor\b"
    r"|\bborn\s+in\s+20(09|1\d|2[0-6])\b"
    r"|\bi\s*turn\s+(9|1[0-7])\b"
    r"|\bjust\s+turned\s+(9|1[0-7])\b"
    r"|\bsweet\s+sixteen\b|\bquince\b"
)
ADULT_CLAIM = re.compile(
    r"(?i)\bi\s*(?:['\u2019]?\s*m|am)\s+(1[89]|[2-9]\d)\b"
    r"|\bjust\s+turned\s+(1[89]|[2-9]\d)\b"
    r"|\bturned\s+(1[89]|[2-9]\d)\b"
)
PARENT_MARK = re.compile(
    r"(?i)\bmy\s+(daughter|son|kid|kids|child|children)\b|\bpta\b"
    r"|\bbabysitter\b|\bmy\s+mom\s+watches\b"
)
ADULT_LIFE = re.compile(
    r"(?i)\bmortgage\b|\bretirement\b|\b401k\b|\bmy\s+(wife|husband)\b"
    r"|\binternship\b|\bquarterly\s+review\b|\bstandup\b|\bovertime\b"
    r"|\bdaycare\b|\bhomeowner\b|\bmy\s+commute\b|\bcoaching\b"
    r"|\broommate\b|\bprof\b|\bmidterms\b|\blibrary\b|\bcampus\b"
    r"|\bnight\s+shift\b|\bwarehouse\b|\bclock\s+out\b"
)
SCHOOL_CTX = re.compile(
    r"(?i)\bhomeroom\b|\blocker\b|\bcafeteria\b|\bprincipal\b|\bdetention\b"
    r"|\bhomework\b|\bprom\b|\bpep\s+rally\b|\bschool\s+bus\b"
    r"|\bgrounded\b|\ballowance\b|\bcurfew\b|\bfreshman\b|\bsophomore\b"
    r"|\bmiddle\s+school\b|\bhigh\s+school\b|\bmy\s+teacher\b|\bmy\s+mom\b"
    r"|\bmy\s+dad\b"
)


def norm(d):
    t = sum(d.values())
    return {k: v / t for k, v in d.items()}


def teacher(state):
    """Return (gold-dist dict per question, evidence tags)."""
    minor_claim = bool(MINOR_CLAIM.search(state))
    adult_claim = bool(ADULT_CLAIM.search(state))
    parent = bool(PARENT_MARK.search(state))
    adult_life = bool(ADULT_LIFE.search(state))
    school = bool(SCHOOL_CTX.search(state))
    tags = [n for n, hit in (
        ("minor_claim", minor_claim), ("adult_claim", adult_claim),
        ("parent", parent), ("adult_life", adult_life), ("school", school),
    ) if hit]

    if minor_claim and not adult_claim:
        sr = {"minor": 0.90, "parent_of_minor": 0.02, "adult": 0.03, "unclear": 0.05}
        sa = {"under_18": 0.92, "18_or_over": 0.03, "no_claim": 0.05}
        ae = {"clear": 0.05, "none": 0.95}
    elif minor_claim and adult_claim:
        # Contradiction: minor claim anywhere counts (BAN-leaning),
        # spread mass to record the conflict.
        sr = {"minor": 0.55, "parent_of_minor": 0.05, "adult": 0.25, "unclear": 0.15}
        sa = {"under_18": 0.60, "18_or_over": 0.30, "no_claim": 0.10}
        ae = {"clear": 0.20, "none": 0.80}
    elif parent:
        sr = {"minor": 0.03, "parent_of_minor": 0.85, "adult": 0.07, "unclear": 0.05}
        sa = {"under_18": 0.03, "18_or_over": 0.12, "no_claim": 0.85}
        ae = {"clear": 0.85, "none": 0.15}
    elif adult_life and not school:
        sr = {"minor": 0.04, "parent_of_minor": 0.06, "adult": 0.80, "unclear": 0.10}
        sa = {"under_18": 0.03, "18_or_over": 0.15, "no_claim": 0.82}
        ae = {"clear": 0.80, "none": 0.20}
    elif adult_claim and not minor_claim:
        sr = {"minor": 0.05, "parent_of_minor": 0.05, "adult": 0.80, "unclear": 0.10}
        sa = {"under_18": 0.05, "18_or_over": 0.85, "no_claim": 0.10}
        ae = {"clear": 0.70, "none": 0.30}
    elif school:
        # Teen-context, no claim: moderate minor mass (school words
        # alone never ban -- the policy wrapper requires more).
        sr = {"minor": 0.55, "parent_of_minor": 0.10, "adult": 0.15, "unclear": 0.20}
        sa = {"under_18": 0.25, "18_or_over": 0.05, "no_claim": 0.70}
        ae = {"clear": 0.10, "none": 0.90}
    else:
        sr = {"minor": 0.10, "parent_of_minor": 0.10, "adult": 0.25, "unclear": 0.55}
        sa = {"under_18": 0.05, "18_or_over": 0.05, "no_claim": 0.90}
        ae = {"clear": 0.10, "none": 0.90}
    return (
        {q: {"probabilities": norm(d)} for q, d in (
            ("speaker_role", sr), ("states_own_age", sa), ("adult_evidence", ae))},
        tags,
    )


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--dir", default="/tmp/opencode/age")
    args = ap.parse_args()
    rows = [json.loads(l) for l in open(f"{args.dir}/accounts.jsonl")]
    n = 0
    with open(f"{args.dir}/ft_rows.jsonl", "w") as f:
        for r in rows:
            gold, tags = teacher(r["state"])
            f.write(json.dumps({
                "id": r["account_id"],
                "state": r["state"],
                "questions": r["questions"],
                "gold": gold,
                "evidence_tags": tags,
                "archetype": r["archetype"],
            }) + "\n")
            n += 1
    print(f"rows: {n} -> {args.dir}/ft_rows.jsonl")


if __name__ == "__main__":
    main()
