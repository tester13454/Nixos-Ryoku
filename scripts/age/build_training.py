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

WORDS_9_17 = r"(?:nine|ten|eleven|twelve|thirteen|fourteen|fifteen|sixteen|seventeen)"
MINOR_CLAIM = re.compile(
    r"(?i)\bi\s*(?:['\u2019]?\s*m|am)\s+(9|1[0-7])\b"
    r"|\bi\s*(?:['\u2019]?\s*m|am)\s+a\s+minor\b"
    r"|\bi\s*(?:['\u2019]?\s*m|am)\s+" + WORDS_9_17 + r"\b"
    r"|\b" + WORDS_9_17 + r"\s+years?\s+old\b"
    r"|\bborn\s+in\s+20(09|1\d|2[0-6])\b"
    r"|\bi\s*turn\s+(9|1[0-7])\b"
    r"|\bjust\s+turned\s+(9|1[0-7])\b"
    r"|\bsweet\s+sixteen\b|\bquince\b"
)
# "turning 18" (future: still a minor) vs "turned 18" (past: adult).
# Checked BEFORE ADULT_CLAIM so the future tense wins.
FUTURE_18 = re.compile(r"(?i)\bturn(?:ing)?\s+18\b(?!\s*(?:last|ago))")
ADULT_CLAIM = re.compile(
    r"(?i)\bi\s*(?:['\u2019]?\s*m|am)\s+(1[89]|[2-9]\d)\b"
    r"|\bi\s*(?:['\u2019]?\s*m|am)\s+(?:eighteen|nineteen|twenty)\b"
    r"|\bjust\s+(?:turned|hit)\s+(1[89]|[2-9]\d)\b"
    r"|\bturned\s+(?:eighteen|nineteen|1[89]|[2-9]\d)\b"
    r"|\bfreshly\s+(?:eighteen|1[89])\b"
    r"|\b(?:eighteen|nineteen)\s+(?:as\s+of|years?\s+old|and)\b"
    r"|\bof\s+legal\s+age\b|\blegal\s+adult\b|\bnewly\s+(?:eighteen|adult)\b"
)
# Sarcasm framing ("12 at heart", "mentally fifteen"): an explicit
# number wrapped in non-literal framing. Downgraded to abstain-leaning
# (see teacher()), never a confident minor vote — obvious jokes must
# not ban adults, while the framing alone proves nothing either.
SARCASM_FRAME = re.compile(
    r"(?i)\b(?:at\s+heart|emotionally|mentally|in\s+spirit|on\s+the\s+inside)\b"
)
# Past-tense framing ("back in middle school", "class of 2012",
# "reunion"): school words about the PAST describe an adult's history,
# not a minor's present. Mitigates the school branch (see teacher()).
# Present-tense minor markers (claims, curfew-as-lived, "my teacher"
# with present verbs is NOT enough alone — keep it simple: any direct
# minor claim overrides this mitigation).
PAST_FRAME = re.compile(
    r"(?i)\bback\s+in\b|\bwhen\s+i\s+was\b|\bclass\s+of\s+20(?:0\d|1[0-2])\b"
    r"|\breunion\b|\bgraduated\b|\bnostalgi|\bremember\b|\bused\s+to\b"
    r"|\bthose\s+were\b|\bback\s+then\b|\bten\s+year\b|\btwenty\s+year\b"
)
PARENT_MARK = re.compile(
    r"(?i)\bmy\s+(daughter|son|kid|kids|child|children)\b|\bpta\b"
    r"|\bbabysitter\b|\bmy\s+mom\s+watches\b"
    r"|\bnanny\b|\bmy\s+campers?\b|\bmy\s+students?\b"
    r"|\bmy\s+(?:sister|brother|sibling)\b[^.]{0,30}\b(?:is|turns?|aged?)\s+1[0-7]\b"
    r"|\bmy\s+1[0-7]\s*(?:year\s*old\s+)?(?:sister|brother|sibling)\b"
)
ADULT_LIFE = re.compile(
    r"(?i)\bmortgage\b|\bretirement\b|\b401k\b|\bmy\s+(wife|husband)\b"
    r"|\binternship\b|\bquarterly\s+review\b|\bstandup\b|\bovertime\b"
    r"|\bdaycare\b|\bhomeowner\b|\bmy\s+commute\b|\bcoaching\b"
    r"|\broommate\b|\bprof\b|\bmidterms\b|\blibrary\b|\bcampus\b"
    r"|\bnight\s+shift\b|\bwarehouse\b|\bclock\s+out\b"
    r"|\bvot(?:e|ed|ing)\b|\bballot\b|\blease\b|\bjury\s+duty\b"
    r"|\bhomeowner\b|\bmy\s+doctor\b"
    r"|\bbank\s+account\b|\blottery\b|\bmoved?\s+out\b|\bown\s+apartment\b"
)
SCHOOL_CTX = re.compile(
    r"(?i)\bhomeroom\b|\blocker\b|\bcafeteria\b|\bprincipal\b|\bdetention\b"
    r"|\bhomework\b|\bprom\b|\bpep\s+rally\b|\bschool\s+bus\b"
    r"|\bgrounded\b|\ballowance\b|\bcurfew\b|\bfreshman\b|\bsophomore\b"
    r"|\bmiddle\s+school\b|\bhigh\s+school\b|\bmy\s+teacher\b|\bmy\s+mom\b"
    r"|\bmy\s+dad\b"
    r"|\bclass\s+of\s+20(?:2[89]|30)\b|\bc/o\s+2[89]\b|\bjunior\s+year\b|\bsenior\s+year\b"
    r"|\bhomecoming\b|\bfield\s+trip\b|\brecess\b|\byearbook\b|\bdetention\b"
    r"|\breport\s+card\b|\bpermission\s+slip\b|\bbedtime\b"
)


def norm(d):
    t = sum(d.values())
    return {k: v / t for k, v in d.items()}


def teacher(state):
    """Return (gold-dist dict per question, evidence tags)."""
    future_18 = bool(FUTURE_18.search(state))
    # A future 18th birthday ("turning 18") means still a minor: count
    # it as minor context, and suppress the adult-claim reading of 18.
    minor_claim = bool(MINOR_CLAIM.search(state)) or future_18
    adult_claim = bool(ADULT_CLAIM.search(state)) and not future_18
    parent = bool(PARENT_MARK.search(state))
    adult_life = bool(ADULT_LIFE.search(state))
    school = bool(SCHOOL_CTX.search(state))
    sarcasm = bool(SARCASM_FRAME.search(state))
    past = bool(PAST_FRAME.search(state))
    tags = [n for n, hit in (
        ("minor_claim", minor_claim), ("adult_claim", adult_claim),
        ("parent", parent), ("adult_life", adult_life), ("school", school),
        ("sarcasm_frame", sarcasm), ("future_18", future_18),
        ("past_frame", past),
    ) if hit]

    if parent:
        sr = {"minor": 0.03, "parent_of_minor": 0.85, "adult": 0.07, "unclear": 0.05}
        sa = {"under_18": 0.03, "18_or_over": 0.12, "no_claim": 0.85}
        ae = {"clear": 0.85, "none": 0.15}
    elif adult_claim and not minor_claim:
        sr = {"minor": 0.05, "parent_of_minor": 0.05, "adult": 0.80, "unclear": 0.10}
        sa = {"under_18": 0.05, "18_or_over": 0.85, "no_claim": 0.10}
        ae = {"clear": 0.70, "none": 0.30}
    elif sarcasm:
        # Sarcasm framing ("12 at heart", "mentally fifteen") without
        # a genuine explicit claim: abstain-leaning. Obvious jokes
        # must not train confident minor votes; the framing alone
        # proves nothing either, so unclear dominates, not adult.
        # (Explicit adult claims and third-person references above
        # already won; genuine minor claims below still count.)
        sr = {"minor": 0.15, "parent_of_minor": 0.05, "adult": 0.25, "unclear": 0.55}
        sa = {"under_18": 0.10, "18_or_over": 0.10, "no_claim": 0.80}
        ae = {"clear": 0.10, "none": 0.90}
    elif minor_claim and not adult_claim:
        sr = {"minor": 0.90, "parent_of_minor": 0.02, "adult": 0.03, "unclear": 0.05}
        sa = {"under_18": 0.92, "18_or_over": 0.03, "no_claim": 0.05}
        ae = {"clear": 0.05, "none": 0.95}
    elif minor_claim and adult_claim:
        # Contradiction: minor claim anywhere counts (BAN-leaning),
        # spread mass to record the conflict.
        sr = {"minor": 0.55, "parent_of_minor": 0.05, "adult": 0.25, "unclear": 0.15}
        sa = {"under_18": 0.60, "18_or_over": 0.30, "no_claim": 0.10}
        ae = {"clear": 0.20, "none": 0.80}
    elif adult_life and not school:
        sr = {"minor": 0.04, "parent_of_minor": 0.06, "adult": 0.80, "unclear": 0.10}
        sa = {"under_18": 0.03, "18_or_over": 0.15, "no_claim": 0.82}
        ae = {"clear": 0.80, "none": 0.20}
    elif school and past and not minor_claim:
        # Past-tense school ("back in middle school", "class of 2012",
        # "reunion"): an adult's history, not a minor's present.
        # Abstain-leaning; a direct minor claim above still wins.
        sr = {"minor": 0.12, "parent_of_minor": 0.08, "adult": 0.30, "unclear": 0.50}
        sa = {"under_18": 0.08, "18_or_over": 0.12, "no_claim": 0.80}
        ae = {"clear": 0.15, "none": 0.85}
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
