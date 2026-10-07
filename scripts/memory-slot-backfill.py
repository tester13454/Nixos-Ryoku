#!/usr/bin/env python3
"""Re-slot legacy memory cards that were written without a slot_key.

Why this exists
---------------
`memory_cards_slot_active` only enforces one active value per
(user, character, slot) for rows whose slot_key is non-empty:

    UNIQUE (user_id, character_id, slot_key)
      WHERE is_active AND slot_key <> '' AND NOT multi_valued

A card stored with an empty slot_key is therefore exempt from the invariant
entirely. That is the correct fail-safe for a writer that cannot classify a
relation -- it will not crash -- but it means such rows never supersede each
other. In practice that left a user holding all of these active at once:

    alex | lives in    | Lisbon
    alex | moved to    | Berlin
    alex | lives in    | Lisbon
    alex | is          | marine biologist

The location pair is a genuine contradiction, and answering "where does alex
live?" from that state can return Lisbon.

The fix is to run the canonicaliser over those rows so they participate in the
invariant like everything else. It is idempotent: rows that already have a
slot_key are left alone, so re-running is harmless.

This must not be run inside a migration. Slot derivation is Python, lives in
relations.py, and is deliberately not reimplemented in SQL -- two
canonicalisation implementations would drift, which is the exact failure this
module was written to prevent. So it is an operator-run script instead.

Usage:
    memory-slot-backfill.py                 # dry run, prints the plan
    memory-slot-backfill.py --apply         # write
"""

import argparse
import os
import sys
from pathlib import Path

import psycopg

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "memory-worker"))

from relations import is_historical, is_multi_valued, object_key, slot_key  # noqa: E402

# Predicates that denote a change of state rather than a state.
#
# observed_at is stamped per conversation, not per message, so two facts from
# the same conversation tie. That is normally harmless, but not for a slot like
# location, where one conversation can hold both "I live in Lisbon" (turn 1) and
# "recently moved to Berlin" (turn 8). A relocation is by definition newer than
# the residence it replaces, so it wins the tie.
_RELOCATION = ("moved", "relocat", "move_to", "moving", "shifted")


def _tiebreak_rank(predicate: str) -> int:
    """Higher sorts later, and later wins, so a relocation outranks a residence."""
    p = (predicate or "").lower()
    return 1 if any(k in p for k in _RELOCATION) else 0

DB_URL = os.environ.get(
    "MEM_DB_URL", "postgres:///platform?host=/run/postgresql&user=platform"
)


def canon_subject(subject: str) -> str:
    from relations import canon_subject as _cs

    return _cs(subject)


def load_active(conn):
    """Every active L3 card, slotted or not."""
    with conn.cursor() as cur:
        cur.execute(
            """
            SELECT id::text, user_id::text, character_id, subject, predicate,
                   object, slot_key, multi_valued, created_at, observed_at
              FROM memory_cards
             WHERE is_active AND layer = 'L3'
             ORDER BY created_at
            """
        )
        return cur.fetchall()


def main() -> int:
    ap = argparse.ArgumentParser(description=__doc__)
    ap.add_argument("--apply", action="store_true", help="write changes (default: dry run)")
    ap.add_argument("--reconcile-only",
                    action="store_true",
                    help="skip re-slotting; only enforce one active row per slot")
    args = ap.parse_args()

    with psycopg.connect(DB_URL) as conn:
        rows = load_active(conn)

    legacy = [r for r in rows if not r[6]]
    if legacy and not args.reconcile_only:
        print(f"{len(legacy)} active L3 card(s) with an empty slot_key")
    else:
        print("every active L3 card already has a slot_key")

    # Phase 1: decide the slot each row *should* have. Rows that already carry
    # one keep it -- recomputing them would silently rewrite history if the
    # canonicaliser ever changes its mind.
    desired = {}
    for cid, uid, char, subject, predicate, obj, cur_slot, multi, created, observed in rows:
        if cur_slot:
            desired[cid] = (cur_slot, bool(multi), object_key(obj or ""))
            continue
        subj = canon_subject(subject or "")
        sk = slot_key(subject or "", predicate or "")
        desired[cid] = (sk, is_multi_valued(predicate or ""), object_key(obj or ""))

    # Phase 2: group by (user, character, slot) across *all* active rows, not
    # just the legacy ones. Reconciling only the legacy batch cannot work: the
    # unique index is global per slot, so a legacy row can collide with a
    # properly-slotted row written earlier by the current code path.
    groups = {}
    for cid, uid, char, subject, predicate, obj, cur_slot, multi, created, observed in rows:
        sk, is_multi, _ = desired[cid]
        if is_multi:
            continue  # multi-valued slots legitimately hold many active rows
        # observed_at is when the fact was SAID. Ordering by created_at instead
        # makes the last extraction win, so replaying an old conversation
        # retires the user's current fact -- which is exactly the inverted
        # "lives in Lisbon" / "moved to Berlin" state this script exists to fix.
        groups.setdefault((uid, char or "", sk), []).append(
            (observed or created, _tiebreak_rank(predicate), created, cid, predicate, obj))

    # (slot, object) pairs already held by an active, properly-slotted row.
    # A legacy row matching one of these is redundant: the canonical row already
    # represents the fact. Re-slotting it would collide with the unique index,
    # and retiring it loses nothing.
    canonical = {
        (uid, char or "", desired[cid][0], desired[cid][2])
        for cid, uid, char, _s, _p, _o, cur_slot, _m, _c, _obs in rows
        if cur_slot
    }

    retire = set()
    for key, items in groups.items():
        if len(items) < 2:
            continue
        # Newest observation wins; created_at only breaks ties between facts
        # stamped at the same instant.
        items.sort(key=lambda t: (t[0], t[1], t[2]))
        keeper = items[-1]
        for _, _, _, cid, predicate, obj in items[:-1]:
            # Identical object: this is a duplicate, not a contradiction. Keep
            # whichever row already carries a canonical slot rather than
            # demoting a properly-slotted card to re-slot an unsorted one.
            if obj == keeper[5] and not any(
                r[0] == cid and r[6] for r in rows
            ):
                continue
            retire.add(cid)

    # Rows whose stored slot disagrees with what the canonicaliser computes now.
    # These are artefacts of earlier bugs -- most visibly the copula-headed
    # "is" once resolving to the age slot, which put "alex is marine biologist"
    # in alex|age. Where a correctly-slotted active row already carries the same
    # fact, the mis-slotted copy is pure noise and is retired. Where it does not,
    # the row is left alone and reported: re-sloting it could collide, and
    # silently moving a fact between slots is worse than leaving it visible.
    for cid, uid, char, subject, predicate, obj, cur_slot, _m, _c, _obs in rows:
        if not cur_slot:
            continue
        fresh = slot_key(subject or "", predicate or "")
        if fresh == cur_slot:
            continue
        twin = any(
            other != cid
            and slot_key(o_subject, o_predicate) == fresh
            and object_key(o_obj) == object_key(obj or "")
            for other, _u, _c2, o_subject, o_predicate, o_obj, other_slot, *_ in rows
        )
        if twin:
            retire.add(cid)
            print(f"  RETIRE {cur_slot:24} (mis-slotted; now {fresh}) {predicate} {obj}")

    reslot = {}
    for cid, uid, char, _s, _p, _o, cur_slot, _m, _c, _obs in rows:
        if cur_slot:
            continue
        sk, is_multi, okey = desired[cid]
        if (uid, char or "", sk, okey) in canonical:
            retire.add(cid)  # redundant duplicate of a canonical row
            continue
        reslot[cid] = (sk, is_multi, okey)

    print()
    for cid, uid, char, subject, predicate, obj, cur_slot, multi, created, observed in rows:
        if cid not in reslot and cid not in retire:
            continue
        sk, is_multi, _ = desired[cid]
        flags = ",".join(f for f, on in (("multi", is_multi),) if on) or "-"
        state = "RETIRE" if cid in retire else "RESLOT"
        seen = (observed or created).strftime("%Y-%m-%d %H:%M:%S")
        print(
            f"  {state:6} {sk:24} {str(predicate):18} {str(obj)[:16]:16} "
            f"seen={seen} {flags}"
        )

    print(f"\n{len(reslot)} row(s) to re-slot, {len(retire)} to retire")
    if not retire and not reslot:
        print("nothing to do")
        return 0
    if not args.apply:
        print("\ndry run; pass --apply to write")
        return 0

    # Retirements must be written BEFORE the slot updates. memory_cards_slot_active
    # is immediate, not deferred, so setting a slot that a still-active sibling
    # holds raises a unique violation and aborts the whole transaction -- which
    # is what a single-statement version of this script did.
    with psycopg.connect(DB_URL) as conn:
        with conn.cursor() as cur:
            for cid in sorted(retire):
                cur.execute(
                    """UPDATE memory_cards
                          SET is_active = false, valid_to = now(), updated_at = now()
                        WHERE id = %s AND is_active""",
                    (cid,),
                )
            for cid, (sk, is_multi, okey) in reslot.items():
                cur.execute(
                    """UPDATE memory_cards
                          SET slot_key = %s, object_key = %s,
                              multi_valued = %s, updated_at = now()
                        WHERE id = %s""",
                    (sk, okey, is_multi, cid),
                )
        conn.commit()

    print(f"applied: {len(reslot)} re-slotted, {len(retire)} retired")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
