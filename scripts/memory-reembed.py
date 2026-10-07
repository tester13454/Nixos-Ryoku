#!/usr/bin/env python3
"""Re-embed every memory card with the llama.cpp sidecar.

Run after applying migration 0006, which widens memory_embeddings.embedding to
vector(1024) and nulls the old nomic vectors. Until this completes, recall
returns nothing for those cards -- RecallMemoryCards inner-joins the embeddings
table and skips NULLs, which is the safe direction: a missing vector degrades
gracefully, a wrong-width one errors on the cast.

Idempotent. Cards that already carry a vector at the current dimension are left
alone unless --force is given, so it is cheap to re-run after an interrupted
pass.

Usage:
    memory-reembed.py                    # dry run, reports the plan
    memory-reembed.py --apply            # write
    memory-reembed.py --apply --force    # re-embed even cards that have vectors
"""

import argparse
import json
import os
import sys
import urllib.error
import urllib.request

import psycopg

DB_URL = os.environ.get(
    "MEM_DB_URL", "postgres:///platform?host=/run/postgresql&user=platform"
)
EMBED_URL = os.environ.get("MEM_EMBED_URL", "http://127.0.0.1:8090").rstrip("/")

# llama-server is sized for short inputs and a single slot. Batches larger than
# this are queued rather than run concurrently, so a big backfill would just
# build a backlog and time out.
BATCH = 16


def embed(texts):
    body = json.dumps({"input": texts}).encode()
    req = urllib.request.Request(
        EMBED_URL + "/v1/embeddings", body, {"Content-Type": "application/json"}
    )
    with urllib.request.urlopen(req, timeout=300) as resp:
        payload = json.loads(resp.read())
    return [d["embedding"] for d in payload["data"]]


def literal(vec):
    return "[" + ",".join(f"{x:g}" for x in vec) + "]"


def card_text(row):
    """The same text the worker embeds, so re-embedding is consistent."""
    _id, _uid, layer, subject, predicate, obj, content = row
    if subject and predicate and obj:
        return f"{subject} {predicate} {obj}".strip()
    return (content or "").strip()


def main():
    ap = argparse.ArgumentParser(description=__doc__)
    ap.add_argument("--apply", action="store_true")
    ap.add_argument("--force", action="store_true",
                    help="re-embed cards that already have a vector")
    args = ap.parse_args()

    with psycopg.connect(DB_URL) as conn, conn.cursor() as cur:
        if args.force:
            cur.execute(
                """
                SELECT c.id::text, c.user_id::text, c.layer, c.subject,
                       c.predicate, c.object, c.content
                  FROM memory_cards c
                  WHERE c.is_active AND c.layer = 'L3'
                    AND (c.subject <> '' OR c.content <> '')
                 ORDER BY c.created_at
                """
            )
        else:
            cur.execute(
                """
                SELECT c.id::text, c.user_id::text, c.layer, c.subject,
                       c.predicate, c.object, c.content
                  FROM memory_cards c
                  LEFT JOIN memory_embeddings e ON e.card_id = c.id
                 WHERE c.is_active AND c.layer = 'L3'
                   AND (e.embedding IS NULL
                        OR NOT EXISTS (SELECT 1 FROM memory_embeddings x
                                        WHERE x.card_id = c.id))
                   AND (c.subject <> '' OR c.content <> '')
                 ORDER BY c.created_at
                """
            )
        rows = cur.fetchall()

    if not rows:
        print("nothing to do: every active L3 card has a vector at this dimension")
        return 0

    print(f"{len(rows)} card(s) to embed via {EMBED_URL}")
    texts = [card_text(r) for r in rows]
    blank = [i for i, t in enumerate(texts) if not t]
    if blank:
        print(f"  {len(blank)} card(s) have no text and will be skipped")

    todo = [i for i in range(len(texts)) if texts[i]]
    if not args.apply:
        print(f"\ndry run; would embed {len(todo)} card(s) in "
              f"{-(-len(todo) // BATCH)} batch(es). pass --apply to write")
        return 0

    written = skipped = 0
    with psycopg.connect(DB_URL) as conn, conn.cursor() as cur:
        for start in range(0, len(todo), BATCH):
            idxs = todo[start:start + BATCH]
            try:
                vecs = embed([texts[i] for i in idxs])
            except urllib.error.URLError as e:
                print(f"  embed failed at offset {start}: {e}", file=sys.stderr)
                conn.commit()
                break
            if len(vecs) != len(idxs):
                print(f"  expected {len(idxs)} vectors, got {len(vecs)}; stopping",
                      file=sys.stderr)
                conn.commit()
                break
            for i, vec in zip(idxs, vecs):
                if len(vec) != 1024:
                    print(f"  card {rows[i][0][:8]}: got {len(vec)} dims, expected 1024;"
                          " is the sidecar serving the model this column expects?",
                          file=sys.stderr)
                    skipped += 1
                    continue
                cur.execute(
                    """INSERT INTO memory_embeddings (card_id, user_id, embedding, updated_at)
                       VALUES (%s,%s,%s, now())
                       ON CONFLICT (card_id) DO UPDATE
                          SET embedding = EXCLUDED.embedding, updated_at = now()""",
                    (rows[i][0], rows[i][1], literal(vec)),
                )
                written += 1
            conn.commit()
            print(f"  {written}/{len(todo)} embedded")

    print(f"done: {written} written, {skipped} skipped")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
