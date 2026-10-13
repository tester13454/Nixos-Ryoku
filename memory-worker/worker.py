"""Memory worker: WS2 L2/L3 extraction.

Runs out-of-band from the chat request path. For each conversation that has
accumulated new turns since the last pass, it asks a small local model to
produce:

  L2  a semantic summary of the recent exchange
  L3  subject-predicate-object triples with an is_active flag

Contradicting facts supersede the older card rather than coexisting with it
(the fact-versioning rule from the plan). Everything is written through the
same Postgres the Go service uses.

Supersession is deterministic, via canonical relation slots: the free-text
predicate is collapsed onto a slot and at most one value per (subject, slot)
stays active. It is deliberately *not* embedding similarity, which cannot
distinguish a contradiction from a restatement. See relations.py.

Extraction is incremental: a per-conversation watermark records how many
messages have been folded in, so a growing conversation is re-processed in
new chunks instead of exactly once.

Deliberately Python: this is the ML/offline layer where the ecosystem lives.
The request path stays in Go.

Environment:
  MEM_DB_URL          Postgres DSN (same as the platform)
  MEM_OLLAMA_URL      default http://127.0.0.1:11434
  MEM_MODEL           default lightweight
  MEM_TRIGGER_EVERY   new messages before extracting (default 6)
  MEM_LOOKBACK        max messages fed to the model (default 40)
  MEM_EMBED_MODEL     default nomic-embed-text (set empty to disable)
  MEM_ONCE            run a single pass and exit (used by the timer)
"""
import json
import os
import re
import sys
import time
import uuid

import httpx
import psycopg

from relations import (
    CANONICAL_RELATIONS,
    canon_relation,
    is_historical,
    is_multi_valued,
    is_time_expression,
    object_key,
    slot_key,
)

DB_URL = os.environ.get(
    "MEM_DB_URL",
    "postgres:///platform?host=/run/postgresql&user=platform",
)
OLLAMA_URL = os.environ.get("MEM_OLLAMA_URL", "http://127.0.0.1:11434").rstrip("/")
MODEL = os.environ.get("MEM_MODEL", "lightweight")
TRIGGER_EVERY = int(os.environ.get("MEM_TRIGGER_EVERY", "6"))
LOOKBACK = int(os.environ.get("MEM_LOOKBACK", "40"))
ONCE = os.environ.get("MEM_ONCE", "1") == "1"
# Embedding backend. The sidecar (Qwen3-Embedding-0.6B, 1024 dims) is the
# default and must stay in step with the memory_embeddings column width -- see
# migration 0006. MEM_EMBED_URL set means sidecar; unset means Ollama/nomic.
EMBED_URL = os.environ.get("MEM_EMBED_URL", "http://127.0.0.1:8090").rstrip("/")
EMBED_MODEL = os.environ.get("MEM_EMBED_MODEL", "nomic-embed-text")
EMBED_DIM = int(os.environ.get("MEM_EMBED_DIM", "1024" if EMBED_URL else "768"))
# Overage pricing (kept in step with PLATFORM_MEMORY_* in
# modules/platform.nix): free quota, block size, coins per block.
# Unaffordable embeds are deferred to a later pass, never dropped.
MEM_QUOTA = int(os.environ.get("MEM_QUOTA_BYTES", str(50 * 1024 * 1024)))
MEM_BLOCK = int(os.environ.get("MEM_OVERAGE_BLOCK_BYTES", str(50 * 1024 * 1024)))
MEM_PRICE = int(os.environ.get("MEM_OVERAGE_PRICE", "6"))
# Backfill sweep: un-embedded active cards retried per pass (bounded).
EMBED_BACKFILL_LIMIT = int(os.environ.get("MEM_BACKFILL_LIMIT", "50"))

# Laya decision sidecar for the relation shadow log. Unset/empty disables
# shadow queries entirely; slot assignment never depends on it.
DECISION_URL = os.environ.get("MEM_DECISION_URL", "").rstrip("/")

# Shadow question criteria: canonical slot -> short description for the
# decision model. "other" covers heuristic fallback slots (free-text
# content-token joins) that are not canonical labels.
_SHADOW_CRITERIA = {
    slot: slot.replace("_", " ") + ": " + ", ".join(variants[:6])
    for slot, variants in CANONICAL_RELATIONS.items()
}
_SHADOW_CRITERIA["other"] = "none of the listed relations"


def shadow_laya_slot(predicate: str) -> tuple:
    """Ask Laya which slot a predicate belongs to. Shadow mode: any
    failure returns ("", 0.0) and the caller logs the heuristic answer
    alone. Never raises."""
    try:
        resp = httpx.post(
            DECISION_URL + "/v1/systemone",
            json={
                "state": predicate,
                "questions": {
                    "q": {
                        "instructions": (
                            "Which relation does this predicate express? "
                            "Answer with the single best key."
                        ),
                        "type": "choice",
                        "criteria": _SHADOW_CRITERIA,
                    }
                },
            },
            timeout=10.0,
        )
        resp.raise_for_status()
        data = resp.json()
        answers = data.get("answers", data)
        ans = answers.get("q", {})
        choice = ans.get("choice", "")
        conf = float(ans.get("confidence", 0.0) or 0.0)
        if choice not in _SHADOW_CRITERIA:
            return "", 0.0
        return choice, conf
    except Exception:
        return "", 0.0

# A small local model is unreliable at long structured output, so prompts are
# terse and the parser is forgiving (plan risk note: "small models may
# produce wrong triples; keep user-editable memory and confidence scores").

# The previous summary is folded in rather than left behind. Appending a fresh
# summary each pass used to leave every earlier one active, so recall injected a
# growing pile of increasingly redundant prose and the newest facts were diluted
# by the oldest.
SUMMARY_PROMPT = """Summarize this roleplay exchange in at most 3 sentences.
State only what happened. No opinions, no meta-commentary.
{prior}
{exchange}

SUMMARY:"""

SUMMARY_PRIOR = """An earlier summary of this conversation follows. Carry its facts
forward into your summary; do not repeat what has not changed.
Earlier summary: {summary}"""

TRIPLE_PROMPT = """Extract factual triples from this exchange.

Rules:
- One triple per line, format: subject | predicate | object
- Lowercase subjects and predicates
- Only durable facts (where someone lives, a relationship, a goal)
- The object is a bare noun phrase: no leading preposition or verb.
  Write "lives in | Berlin", never "lives in | to Berlin"
- Use the plainest verb: "lives in" not "is currently residing at"
- Facts about the past tense get the past-tense predicate
  ("used to live in Boston", not "lives in Boston")
- If the exchange restates a known fact, still emit it once
- The object must be a thing or a place, never a time expression.
  "has a new job", not "for a new job | last week"
- Skip anything transient or speculative
- If there are none, output exactly: NONE

{exchange}

TRIPLES:"""


def log(*a):
    print("[memory-worker]", *a, flush=True)


def ask(prompt, client):
    """Single-shot completion via Ollama's /api/generate."""
    try:
        r = client.post(
            f"{OLLAMA_URL}/api/generate",
            json={
                "model": MODEL,
                "prompt": prompt,
                "stream": False,
                # Qwen3 reasons by default. For extraction that is pure cost:
                # the tokens are slow to generate, they are not part of the
                # answer, and they leak into the text parse_triples has to
                # skip. Setting it per-request beats a Modelfile PARAMETER
                # because it holds even if the alias is repointed.
                "think": False,
                "options": {
                    "temperature": 0.2,
                    "num_predict": 400,
                    # Stopping the model from wandering past the answer.
                    "stop": ["\n\n\n"],
                },
            },
            timeout=180,
        )
        r.raise_for_status()
        return r.json().get("response", "").strip()
    except Exception as e:  # noqa: BLE001 - one bad call must not stop the worker
        log(f"model call failed: {e}")
        return ""


# A leading ordered-list marker ("1. ", "2) ") or bullet ("- ", "* ", "+ ",
# unicode bullet) on any line of the extractor's output.
_LIST_PREFIX = re.compile(r"^\s*(?:\d+[.)]|[-*+•‣▪])\s+")
# Characters stripped from both ends of a field: quotes, backticks, emphasis
# markers and whitespace.
_EDGE_NOISE = "\"'`*_ \t"


def _clean(value):
    """Normalise one field of a triple.

    The extractor frequently answers with a numbered or bulleted list even when
    asked for bare "subject | predicate | object" lines. Left alone, that
    numbering becomes part of the subject, so "1. alex" is stored as an entity
    distinct from "alex": it gets a different slot_key, never collides with the
    other alex rows, and therefore never gets superseded. That silently defeats
    the single-active-value invariant the whole memory design rests on, while
    looking completely healthy in the UI.

    Stripping is repeated because the noise nests ("- **1. alex**").
    """
    previous = None
    while previous != value:
        previous = value
        value = _LIST_PREFIX.sub("", value)
        value = value.strip(_EDGE_NOISE)
    return " ".join(value.split())


# A JSON schema handed to Ollama as `format`, which constrains the sampler so
# the response is guaranteed to parse. Prose parsing could not offer that
# guarantee: the 7B roleplay model answered "lives in | Berlin" -- two fields
# instead of three -- and the strict parser then dropped every line, so the
# worker logged a successful pass while writing nothing at all.
TRIPLE_SCHEMA = {
    "type": "object",
    "properties": {
        "triples": {
            "type": "array",
            "items": {
                "type": "object",
                "properties": {
                    "subject": {"type": "string"},
                    "predicate": {"type": "string"},
                    "object": {"type": "string"},
                },
                "required": ["subject", "predicate", "object"],
            },
        }
    },
    "required": ["triples"],
}

# The extraction instructions, restated for a JSON-shaped answer.
#
# The inclusion rules are phrased positively, as a list of what TO extract,
# rather than as a filter ("skip anything transient"). That wording is not
# cosmetic: with the original filter-first phrasing, current instruction-tuned
# models over-applied it and silently dropped occupation, allergy and study
# facts. Measured over the same 11-fact fixture, gemma4:e4b went from 6/11 to
# 10/11 and got ~5x faster purely from this rewording, while the older
# roleplay-tuned model was unaffected. Facts that are stated plainly are
# durable; the filter belongs on fabrication, not on recall.
TRIPLE_JSON_PROMPT = """Extract every durable fact stated in this exchange.

For each fact give a subject, a predicate and an object.

Include ALL of these kinds of fact when the exchange states them:
- occupation, role, or what someone studies
- allergies, conditions, or preferences
- where someone lives now, and where they used to live
- family members and relationships
- things someone made, owns, or is learning
- a move or a change of job

Do not invent facts, and do not use a time expression as the object.
Keep proper nouns capitalised in the object. Lowercase the subject and predicate.

Exchange:
{exchange}

Return JSON only."""


def _ask_structured(prompt, schema, client, num_predict=900):
    """One completion constrained to `schema`, retried once if truncated.

    Truncation is the normal failure here, not an edge case: at 600 tokens
    qwen3:4b cut "Lisbon" to "Lisp" mid-object and the JSON never closed. Rather
    than silently storing nothing, double the budget and try again.
    """
    for attempt, budget in enumerate((num_predict, num_predict * 2)):
        try:
            r = client.post(
                f"{OLLAMA_URL}/api/generate",
                json={
                    "model": MODEL,
                    "prompt": prompt,
                    "stream": False,
                    # Qwen3 reasons by default. For extraction that is pure
                    # cost: the tokens are not part of the answer and they
                    # displace the actual facts from the budget.
                    "think": False,
                    "format": schema,
                    "options": {"temperature": 0.1, "num_predict": budget},
                },
                timeout=300,
            )
            r.raise_for_status()
            raw = r.json().get("response", "").strip()
        except Exception as e:  # noqa: BLE001 - one bad call must not stop the worker
            log(f"structured call failed: {e}")
            return None
        try:
            return json.loads(raw)
        except json.JSONDecodeError:
            if attempt == 0:
                log(f"structured output truncated near {budget} tokens; retrying wider")
                continue
            log("structured output still unparseable; dropping this extraction pass")
            return None
    return None


def extract_triples(exchange, client):
    """Durable triples for one exchange, as (subject, predicate, object)."""
    doc = _ask_structured(
        TRIPLE_JSON_PROMPT.format(exchange=exchange), TRIPLE_SCHEMA, client
    )
    if doc is None:
        # Fall back to the prose path rather than losing the pass entirely; the
        # strict parser drops anything malformed, which is the safe direction.
        return parse_triples(ask(TRIPLE_PROMPT.format(exchange=exchange), client))

    out = []
    for item in (doc.get("triples") or []):
        if not isinstance(item, dict):
            continue
        subject, predicate, obj = (
            _clean(item.get("subject", "")),
            _clean(item.get("predicate", "")),
            _clean(item.get("object", "")),
        )
        if not (subject and predicate and obj):
            continue
        # The model occasionally emits a placeholder rather than nothing.
        if subject.lower() in ("none", "n/a", "unknown", "null"):
            continue
        out.append((subject.lower(), predicate.lower(), obj))
    return out


def parse_triples(text):
    out = []
    for line in text.splitlines():
        line = line.strip()
        if not line or line.upper().startswith("NONE"):
            continue
        parts = [p.strip() for p in line.split("|")]
        if len(parts) != 3:
            continue
        subject, predicate, obj = (_clean(p) for p in parts)
        if not subject or not predicate or not obj:
            continue
        out.append((subject.lower(), predicate.lower(), obj))
    return out


def upsert_facts(conn, user_id, character_id, conversation_id, triples, observed_at=None):
    """Fold triples into memory as a bi-temporal ledger.

    For each triple the canonical slot decides what happens:

      new slot              -> insert
      same slot, same value -> skip (a restatement, not a contradiction)
      same slot, new value  -> retire the old row, insert the new one
      multi-valued relation -> always insert alongside, never retire
      historical predicate  -> insert, never retire the present tense

    `observed_at` is when the fact was *said*, not when we extracted it, and it
    decides which of two values for one slot survives. Using extraction time
    instead makes the last writer win, which inverts the answer whenever an older
    conversation is processed after a newer one -- a backfill then reinstates
    "lives in Lisbon" and retires "moved to Berlin". See migration 0005.

    The single-active-value-per-slot rule is also enforced by a partial unique
    index, so a racing or buggy writer cannot leave two contradictory rows.
    """
    written = skipped = retired = rejected = 0
    new_cards = []
    with conn.cursor() as cur:
        for subject, predicate, obj in triples:
            # Reject time-expression objects before anything else touches them.
            # "for a new job | last week" is a fact about nothing: it would take
            # a slot, get embedded, and be recallable as something the user said.
            # Dropping it here also keeps a junk row from superseding a real one.
            if is_time_expression(obj):
                rejected += 1
                continue
            slot = slot_key(subject, predicate)
            obj_norm = object_key(obj)
            multi = is_multi_valued(predicate)
            historical = is_historical(predicate, obj)

            # Laya shadow log: ask the decision sidecar after the
            # heuristic has decided, record both. Laya never writes
            # memory; promotion requires beating these rows first.
            if DECISION_URL:
                try:
                    heuristic_slot = canon_relation(predicate)
                    if heuristic_slot not in _SHADOW_CRITERIA:
                        heuristic_slot = "other"
                    laya_slot, laya_conf = shadow_laya_slot(predicate)
                    cur.execute(
                        """INSERT INTO relation_shadow
                             (predicate, heuristic_slot, laya_slot,
                              laya_confidence, agree)
                           VALUES (%s,%s,%s,%s,%s)""",
                        (predicate[:500], heuristic_slot, laya_slot,
                         laya_conf, bool(laya_slot) and laya_slot == heuristic_slot),
                    )
                except Exception:
                    pass

            # observed_at DESC first, created_at DESC only as a tie-break for
            # rows written in the same instant.
            cur.execute(
                """SELECT id, object_key, observed_at FROM memory_cards
                   WHERE user_id=%s AND character_id IS NOT DISTINCT FROM %s
                     AND slot_key=%s AND is_active=true
                   ORDER BY observed_at DESC, created_at DESC LIMIT 1""",
                (user_id, character_id, slot),
            )
            prior = cur.fetchone()
            prior_observed = prior[2] if prior else None

            # Re-stating a value we already hold is not news.
            if prior and prior[1] == obj_norm:
                skipped += 1
                continue

            # Only a single-valued, present-tense slot can contradict -- and
            # only when the new value is actually the newer one. Without this
            # guard, re-extracting an old conversation silently retires the
            # user's current fact.
            supersedes = (
                prior is not None
                and not multi
                and not historical
                and (observed_at is None or prior_observed is None
                     or observed_at >= prior_observed)
            )
            if supersedes:
                cur.execute(
                    """UPDATE memory_cards
                       SET is_active=false, valid_to=now(), updated_at=now()
                       WHERE id=%s""",
                    (prior[0],),
                )
                retired += 1

            # A fact that is true but is not part of the current belief state is
            # stored retired. Two cases:
            #
            #   * historical   -- "used to live in Boston" alongside
            #                     "lives in Lisbon".
            #   * superseded by a newer observation -- replaying an old
            #                     conversation must not become the current
            #                     belief, and only one active row per slot is
            #                     permitted, so storing it active would abort
            #                     the transaction on the unique index.
            # A multi-valued relation always stays active: "studies dolphins"
            # and "studies whales" are both true at once, and neither retires
            # the other. Only the single-valued cases can be inactive.
            active = multi or (not historical and (prior is None or supersedes))

            new_id = str(uuid.uuid4())
            cur.execute(
                """INSERT INTO memory_cards
                     (id, user_id, character_id, conversation_id, layer, kind,
                      subject, predicate, object, content, confidence,
                      is_active, slot_key, object_key, multi_valued,
                      valid_from, valid_to, observed_at)
                   VALUES (%s,%s,%s,%s,'L3','triple',%s,%s,%s,%s,%s,%s,%s,%s,%s,now(),
                           CASE WHEN %s THEN NULL ELSE now() END,
                           COALESCE(%s, now()))
                   RETURNING id""",
                (
                    new_id,
                    user_id,
                    character_id,
                    conversation_id,
                    subject,
                    predicate,
                    obj,
                    f"{subject} {predicate} {obj}",
                    # Small-model extractions are deliberately low-confidence
                    # and user-editable (plan risk note).
                    0.55,
                    active,
                    slot,
                    obj_norm,
                    multi,
                    active,
                    observed_at,
                ),
            )
            if supersedes:
                cur.execute(
                    "UPDATE memory_cards SET superseded_by=%s WHERE id=%s",
                    (new_id, prior[0]),
                )
            written += 1
            # Pair the id with its own text: duplicates are skipped, so an
            # id list alone would misalign against the input triples.
            new_cards.append((new_id, f"{subject} {predicate} {obj}"))
    conn.commit()
    return written, skipped, retired, new_cards, rejected


def fetch_transcript_after(conn, conversation_id, after_id):
    """Newest LOOKBACK messages after the watermark, plus the newest timestamp.

    Scoped to the unprocessed tail so re-extraction reads the new turns
    instead of re-summarising the whole conversation every pass.

    The second return value is the created_at of the newest message folded into
    this pass. That becomes each card's observed_at, so a fact is arbitrated by
    when it was said rather than by when we happened to extract it.
    """
    with conn.cursor() as cur:
        if after_id:
            cur.execute(
                """SELECT id, role, content, created_at FROM messages
                   WHERE conversation_id = %s AND created_at > (
                       SELECT created_at FROM messages WHERE id = %s
                   )
                   ORDER BY created_at DESC LIMIT %s""",
                (conversation_id, after_id, LOOKBACK),
            )
        else:
            cur.execute(
                """SELECT id, role, content, created_at FROM messages
                   WHERE conversation_id = %s
                   ORDER BY created_at DESC LIMIT %s""",
                (conversation_id, LOOKBACK),
            )
        rows = cur.fetchall()
    rows.reverse()
    observed_at = rows[-1][3] if rows else None
    lines = []
    for _mid, role, content, _ts in rows:
        if role == "user":
            lines.append(f"User: {content}")
        elif role == "assistant":
            lines.append(f"Character: {content}")
    return lines, observed_at


def embed(client, texts):
    """Embed strings with the configured backend; None on any failure.

    Vectors are for retrieval only -- they never decide supersession.

    The dimension check is the important part. The two backends disagree (nomic
    via Ollama is 768, Qwen3-Embedding via the sidecar is 1024) and the column is
    fixed width, so a mismatch has to fail loudly here rather than as a cast
    error during someone's chat request.
    """
    if not texts:
        return None
    if not EMBED_URL and not EMBED_MODEL:
        return None
    try:
        if EMBED_URL:
            # llama-server serves exactly one model and ignores the name; the
            # path is what selects /v1/embeddings rather than /v1/rerank.
            r = client.post(
                f"{EMBED_URL}/v1/embeddings",
                json={"input": texts},
                timeout=300,
            )
            r.raise_for_status()
            payload = r.json()
            if payload.get("error"):
                log(f"embed failed: {payload['error']}")
                return None
            vecs = [d["embedding"] for d in payload.get("data") or []]
        else:
            r = client.post(
                f"{OLLAMA_URL}/api/embed",
                json={"model": EMBED_MODEL, "input": texts},
                timeout=120,
            )
            r.raise_for_status()
            vecs = r.json().get("embeddings")

        if not vecs or len(vecs) != len(texts):
            log(f"embed returned {0 if not vecs else len(vecs)} vectors for "
                f"{len(texts)} inputs; skipping")
            return None
        for v in vecs:
            if len(v) != EMBED_DIM:
                log(f"embedding dim {len(v)} != {EMBED_DIM}; skipping vectors. "
                    f"Backend and MEM_EMBED_DIM disagree with the schema.")
                return None
        return vecs
    except Exception as e:  # noqa: BLE001 - retrieval is optional
        log(f"embed failed: {e}")
        return None


def user_usage(conn, user_id):
    """Current metered bytes for an account (0 when no meter row)."""
    with conn.cursor() as cur:
        cur.execute("SELECT COALESCE(bytes,0) FROM user_memory_bytes WHERE user_id=%s", (user_id,))
        row = cur.fetchone()
        return row[0] if row else 0


def overage_ok(conn, user_id, new_total):
    """Billing gate: may a write bringing the meter to new_total land?
    Within quota, or the overage debit succeeded. False = DEFER."""
    with conn.cursor() as cur:
        cur.execute("SELECT memory_overage_charge(%s,%s,%s,%s,%s)",
                    (user_id, new_total, MEM_QUOTA, MEM_BLOCK, MEM_PRICE))
        row = cur.fetchone()
        return bool(row and row[0])


def store_embeddings(conn, cards, client):
    """Upsert vectors for the given (card_id, text) pairs.

    Overage-gated per account: cards whose bytes the balance cannot
    cover stay un-embedded (deferred to a later pass via the backfill
    sweep), never dropped and never partially billed.
    """
    if not cards or not EMBED_MODEL:
        return 0
    # Resolve owners first so the gate runs per account, not per card.
    with conn.cursor() as cur:
        owners = {}
        for card_id, _text in cards:
            cur.execute("SELECT user_id FROM memory_cards WHERE id=%s", (card_id,))
            row = cur.fetchone()
            if row:
                owners.setdefault(str(row[0]), []).append(card_id)
    total = 0
    for user_id, cids in owners.items():
        usage = user_usage(conn, user_id)
        # Projected total if this batch lands (content + 4096/row).
        with conn.cursor() as cur:
            cur.execute(
                """SELECT COALESCE(SUM(pg_column_size(content)),0) + 4096*COUNT(*)
                     FROM memory_cards WHERE id = ANY(%s)""",
                (cids,),
            )
            batch_bytes = cur.fetchone()[0] or 0
        if not overage_ok(conn, user_id, usage + batch_bytes):
            log(f"overage deferred: user {user_id} cannot cover {usage + batch_bytes} bytes")
            continue
        batch = [(c, t) for c, t in cards if c in set(cids)]
        total += store_embedding_batch(conn, batch, client)
    conn.commit()
    return total


def store_embedding_batch(conn, cards, client):
    """The raw upsert for one affordable batch. Returns rows written."""
    vecs = embed(client, [t for _, t in cards])
    if not vecs:
        return 0
    with conn.cursor() as cur:
        for (card_id, _text), vec in zip(cards, vecs):
            cur.execute(
                """INSERT INTO memory_embeddings (card_id, user_id, embedding, updated_at)
                   SELECT id, user_id, %s::vector, now() FROM memory_cards WHERE id=%s
                   ON CONFLICT (card_id) DO UPDATE
                     SET embedding=EXCLUDED.embedding, updated_at=now()
                   RETURNING (xmax = 0) AS inserted, user_id""",
                ("[" + ",".join(str(x) for x in vec) + "]", card_id),
            )
            row = cur.fetchone()
            if row and row[0]:
                # New embedding row: meter its bytes (WS-C). The SQL
                # function owns the math so Go and Python agree.
                cur.execute(
                    """SELECT bump_memory_bytes(%s, memory_card_bytes(mc.content, TRUE))
                         FROM memory_cards mc WHERE mc.id = %s""",
                    (row[1], card_id),
                )
    conn.commit()
    return len(vecs)


def backfill_unembedded(conn, client):
    """Retry previously deferred embeds (bounded per pass). Returns
    rows written. Unaffordable accounts stay queued for later."""
    with conn.cursor() as cur:
        cur.execute(
            """SELECT c.id, c.user_id, LEFT(c.content, 2000)
                 FROM memory_cards c
                 LEFT JOIN memory_embeddings e ON e.card_id = c.id
                WHERE c.is_active AND e.card_id IS NULL
                ORDER BY c.created_at LIMIT %s""",
            (EMBED_BACKFILL_LIMIT,),
        )
        rows = cur.fetchall()
    if not rows:
        return 0
    by_user = {}
    for cid, uid, text in rows:
        by_user.setdefault(str(uid), []).append((str(cid), text or ""))
    total = 0
    for user_id, cards in by_user.items():
        usage = user_usage(conn, user_id)
        batch_bytes = sum(len((t or "").encode("utf-8")) + 4096 for _, t in cards)
        if not overage_ok(conn, user_id, usage + batch_bytes):
            continue
        total += store_embedding_batch(conn, cards, client)
    conn.commit()
    return total


def conversations_needing_work(conn):
    """Conversations with at least TRIGGER_EVERY messages since the watermark.

    The LEFT JOIN is what makes this incremental: a conversation with no
    memory_state row falls back to processed=0, so it is due once it has
    TRIGGER_EVERY messages. After each pass the watermark advances, and the
    conversation only becomes due again once TRIGGER_EVERY *new* messages land.
    """
    with conn.cursor() as cur:
        cur.execute("""
            SELECT c.id::text, c.user_id::text, c.character_id,
                   count(m.id), coalesce(s.processed_messages, 0),
                   s.last_message_id::text
            FROM conversations c
            JOIN messages m ON m.conversation_id = c.id
            LEFT JOIN memory_state s ON s.conversation_id = c.id
            GROUP BY c.id, c.user_id, s.processed_messages, s.last_message_id
            HAVING count(m.id) - coalesce(s.processed_messages, 0) >= %s
            ORDER BY CASE WHEN EXISTS (
                        SELECT 1 FROM user_entitlements ue
                         WHERE ue.user_id = c.user_id
                           AND ue.feature = 'memory_intelligence'
                           AND (ue.expires_at IS NULL OR ue.expires_at > now())
                   ) THEN 0 ELSE 1 END,
                     max(m.created_at) DESC
            LIMIT 20
        """, (TRIGGER_EVERY,))
        return cur.fetchall()


def active_summary(conn, conversation_id):
    """The conversation's current L2 summary, if it has one."""
    with conn.cursor() as cur:
        cur.execute(
            """SELECT content FROM memory_cards
                WHERE conversation_id = %s AND layer = 'L2' AND kind = 'summary'
                  AND is_active
                ORDER BY observed_at DESC, created_at DESC
                LIMIT 1""",
            (conversation_id,),
        )
        row = cur.fetchone()
        return row[0] if row and row[0] else None


def advance_watermark(conn, conversation_id, processed_messages, last_message_id):
    """Record how far extraction has consumed this conversation."""
    with conn.cursor() as cur:
        cur.execute(
            """INSERT INTO memory_state
                 (conversation_id, processed_messages, last_message_id, last_run_at, runs)
               VALUES (%s,%s,%s,now(),1)
               ON CONFLICT (conversation_id) DO UPDATE
                 SET processed_messages = EXCLUDED.processed_messages,
                     last_message_id  = EXCLUDED.last_message_id,
                     last_run_at      = now(),
                     runs             = memory_state.runs + 1""",
            (conversation_id, processed_messages, last_message_id),
        )
    conn.commit()


def process_once(conn, client):
    rows = conversations_needing_work(conn)
    if not rows:
        log("no conversations due for extraction")
        return 0
    log(f"{len(rows)} conversation(s) due")
    processed = 0
    for conv_id, user_id, character_id, msg_count, done_count, last_id in rows:
        exchange_lines, observed_at = fetch_transcript_after(conn, conv_id, last_id)
        exchange = "\n".join(exchange_lines)
        if len(exchange) < 40:
            # Not enough new substance to be worth a model call. Leave the
            # watermark alone so the trigger still fires next time.
            continue

        # Fold the conversation's current summary into this pass, so the result
        # supersedes it rather than sitting beside it.
        prior = active_summary(conn, conv_id)
        if prior:
            prompt = SUMMARY_PROMPT.format(
                prior=SUMMARY_PRIOR.format(summary=prior), exchange=exchange)
        else:
            prompt = SUMMARY_PROMPT.format(prior="", exchange=exchange)

        summary = ask(prompt, client)
        triples = extract_triples(exchange, client)

        new_summary_id = None
        with conn.cursor() as cur:
            if summary:
                cur.execute(
                    """INSERT INTO memory_cards
                         (id,user_id,character_id,conversation_id,layer,kind,
                          subject,predicate,object,content,confidence,is_active,
                          observed_at)
                       VALUES (%s,%s,%s,%s,'L2','summary','conversation','','',%s,%s,true,
                               COALESCE(%s, now()))
                       RETURNING id""",
                    (str(uuid.uuid4()), user_id, character_id, conv_id,
                     summary[:1200], 0.6, observed_at),
                )
                row = cur.fetchone()
                new_summary_id = row[0] if row else None
                if new_summary_id:
                    # Retire what this replaced, keeping the row for audit. A
                    # growing pile of active summaries is what made recall noisy.
                    cur.execute(
                        """UPDATE memory_cards
                              SET is_active = false, superseded_by = %s, valid_to = now()
                            WHERE conversation_id = %s AND layer = 'L2'
                              AND kind = 'summary' AND is_active AND id <> %s""",
                        (new_summary_id, conv_id, new_summary_id),
                    )

        # Fold the new facts in before moving the watermark, so a crash
        # mid-pass re-reads these messages rather than skipping them.
        written, skipped, retired, triple_cards, rejected = upsert_facts(
            conn, user_id, character_id, conv_id, triples, observed_at
        )

        with conn.cursor() as cur:
            cur.execute(
                """SELECT id FROM messages
                   WHERE conversation_id=%s
                   ORDER BY created_at DESC, id DESC LIMIT 1""",
                (conv_id,),
            )
            row = cur.fetchone()
            newest = row[0] if row else None
        conn.commit()

        # Vectors are a retrieval aid, so a failure here is non-fatal.
        pending = []
        if new_summary_id and summary:
            pending.append((new_summary_id, summary))
        for cid, text in triple_cards:
            pending.append((cid, text))
        embedded = store_embeddings(conn, pending, client)

        advance_watermark(conn, conv_id, msg_count, newest)
        log(
            f"conversation {conv_id[:8]}: summary={len(summary)} chars, "
            f"{written} new / {skipped} duplicate / {retired} retired "
            f"triples, {rejected} time-object rejected, {embedded} embedded"
        )
        processed += 1
    # Retry previously deferred embeds (bounded): accounts that topped
    # up since the deferral land their backlog now.
    try:
        backfilled = backfill_unembedded(conn, client)
        if backfilled:
            log(f"backfill: {backfilled} deferred embeddings landed")
    except Exception as e:  # noqa: BLE001 - backfill is best-effort
        log(f"backfill failed: {e}")
    return processed


def main():
    log(f"db={DB_URL.split('?')[0]} model={MODEL} trigger={TRIGGER_EVERY}")
    with httpx.Client() as client:
        with psycopg.connect(DB_URL) as conn:
            if ONCE:
                process_once(conn, client)
                return 0
            # Long-running mode: poll for new turns.
            while True:
                try:
                    process_once(conn, client)
                except Exception as e:  # noqa: BLE001
                    log(f"cycle error: {e}")
                time.sleep(60)


if __name__ == "__main__":
    sys.exit(main())