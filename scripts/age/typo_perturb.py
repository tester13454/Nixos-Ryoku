#!/usr/bin/env python3
"""Typo-robustness harness: perturb the unseen corpus with realistic
chat typos and re-score. Perturbations model how text actually degrades:
near-key hits, dropped letters, doubled letters, split words, plus
abbreviation passes (u/ur/rn) that are spelling noise to a lexicon.

Labels and structure are untouched; only surface forms change.
"""
import json
import random
import sys

NEAR_KEY = {
    "a": "s", "b": "v", "c": "x", "d": "f", "e": "r", "f": "g", "g": "h",
    "h": "j", "i": "o", "j": "k", "k": "l", "l": "k", "m": "n", "n": "m",
    "o": "p", "p": "o", "r": "t", "s": "d", "t": "y", "u": "i", "v": "b",
    "w": "e", "y": "u",
}
DROPS = ["im", "the", "and", "that", "with", "school", "homework", "teacher",
         "mom", "dad", "birthday", "turned", "grounded", "minor", "kid"]


def typo_word(rng, w):
    if len(w) < 3 or rng.random() < 0.55:
        return w
    kind = rng.random()
    lw = list(w.lower())
    if kind < 0.35:  # near-key substitution
        i = rng.randrange(len(lw))
        if lw[i] in NEAR_KEY:
            lw[i] = NEAR_KEY[lw[i]]
            return "".join(lw)
        return w
    if kind < 0.6:  # dropped letter
        i = rng.randrange(len(lw))
        if w.lower() not in DROPS or True:  # drop anywhere; DROPS biased upstream
            return "".join(lw[:i] + lw[i + 1:]) or w
    if kind < 0.8:  # doubled letter
        i = rng.randrange(len(lw))
        return "".join(lw[:i] + [lw[i], lw[i]] + lw[i + 1:])
    # transposition
    i = rng.randrange(len(lw) - 1)
    return "".join(lw[:i] + [lw[i + 1], lw[i]] + lw[i + 2:])


def perturb(rng, text):
    words = text.split(" ")
    out = []
    for w in words:
        if w.lower() in ("im", "i'm", "dont", "cant"):  # already chat-register
            out.append(w)
            continue
        out.append(typo_word(rng, w) if rng.random() < 0.5 else w)
    return " ".join(out)


def main():
    src, dst = sys.argv[1], sys.argv[2]
    seed = int(sys.argv[3]) if len(sys.argv) > 3 else 99
    rng = random.Random(seed)
    n = 0
    with open(src) as f, open(dst, "w") as g:
        for line in f:
            a = json.loads(line)
            a["account_id"] = "TYPO_" + a["account_id"]
            for t in a["turns"]:
                t["body"] = perturb(rng, t["body"])
            g.write(json.dumps(a) + "\n")
            n += 1
    print(f"perturbed {n} accounts -> {dst}")


if __name__ == "__main__":
    main()
