# AI Character Platform — backend

Proprietary Go backend for the platform described in
`~/Downloads/AI Character Platform_ Consolidated Dev Plan (v3).md`.
Runs against the local Postgres and the existing Ollama GPU.

## Why it is shaped this way

The platform is proprietary end to end, and the front-end is served by the
backend itself, so there is no AGPL boundary anywhere in the shipped product:

```
user browser  →  Go platform backend  (proprietary)
                 serves the web app on /  ·  /v1/chat/completions
                 auth · usage gate · coin ledger · memory · routing
                     │
        ┌────────────┼─────────────┬──────────────┐
   Ollama (GPU)  Postgres 17   embed sidecar   rerank sidecar
     RP +          facts,        :8090          :8091
   extraction     vectors       Qwen3-Emb      bge-reranker
```

SillyTavern used to sit in front of this as an AGPL *client*. It has been
removed: nothing about the backend needed it, and keeping a second front-end
meant two code paths for the same gate. Remote access used to be owned by the
SillyTavern module too, which would have made deleting it an outage on the
phone; that now lives in `modules/remote-access.nix`.

## Layout

| Path | What it is |
| --- | --- |
| `platform/cmd/platform` | service entrypoint |
| `platform/internal/config` | env config; selects mock vs real adapters |
| `platform/internal/domain` | shared types (coins are `int64`, never floats) |
| `platform/internal/store` | Postgres + embedded migrations |
| `platform/internal/adapters` | **ports**: ads, payments, geo, model backend |
| `platform/internal/adapters/mock` | deterministic mocks for development |
| `platform/internal/adapters/ollamaback` | real inference on the local GPU |
| `platform/internal/auth` | PBKDF2 passwords, opaque hashed session tokens |
| `platform/internal/gate` | the WS4 usage gate |
| `platform/internal/api` | HTTP surface, incl. OpenAI-compatible streaming |
| `memory-worker/worker.py` | WS2 L2 summary + L3 triple extraction |
| `nixos/modules/platform.nix` | declares Postgres, the service, the timer |

Language split: **Go** for the request path (throughput, cheap replicas,
static typing), **Python** for the ML/offline memory layer (that is where the
extraction ecosystem exists), **Postgres** for state.

## Running it

Already declared in `~/nixos/configuration.nix` via `myPlatform.enable`.

```bash
sudo nixos-rebuild switch --flake ~/nixos#nixos
systemctl status platform postgresql platform-memory-worker.timer
curl -s localhost:8088/healthz            # {"status":"ok"}
```

Quick tour:

```bash
B=http://127.0.0.1:8088
TOK=$(curl -s -X POST $B/api/auth/register -H 'Content-Type: application/json' \
  -d '{"email":"you@example.com","password":"supersecret123","display_name":"You","country":"US"}' \
  | python3 -c 'import json,sys;print(json.load(sys.stdin)["token"])')

# a real completion through the local GPU
curl -s -X POST $B/v1/chat/completions -H "Authorization: Bearer $TOK" \
  -H 'Content-Type: application/json' \
  -d '{"model":"lightweight","messages":[{"role":"user","content":"hello"}]}'
```

## API

| Method | Path | Purpose |
| --- | --- | --- |
| `POST` | `/api/auth/register` `/login` `/logout` | accounts, bearer tokens |
| `GET` | `/api/me` `/api/me/usage` `/api/me/ledger` | identity, gate state, audit trail |
| `POST` | `/api/me/coins/earn` | ad / streak / share rewards |
| `POST` | `/api/me/ads/issue` | **mock only** — mints a rewarded-view token |
| `POST` | `/api/me/subscription` | tier upgrade (mock payments) |
| `GET` | `/api/models` | models with `heavy` flag and coin cost |
| `GET` | `/api/characters` `/api/characters/{id}` | the user's own characters |
| `POST` | `/api/characters/import` | card + optional transcript, idempotent by content hash |
| `GET`/`POST` | `/api/conversations` | history |
| `GET` | `/api/conversations/{id}/messages` | turns (ownership-scoped) |
| `GET`/`DELETE` | `/api/memory/cards[/{id}]` | Memory Cards UI (WS2) |
| `GET` | `/api/ad/checkpoint` | whether an ad break is payable |
| `POST` | `/api/ad/checkpoints/{id}/complete` | grade a watch, pay once, record one impression |
| `GET` | `/api/me/ad-rewards` | completed checkpoints with impression evidence |
| `POST` | `/v1/chat/completions` | **the pipe** — OpenAI-compatible, SSE streaming |
| `GET` | `/` | the embedded web app |

`/v1/chat/completions` accepts a `metadata` object with `conversation_id`,
`character_id`, `group_chat` and `prefix`. `prefix` is the static block for
cache-friendly layout (WS3 §3): put the system prompt, card and lorebook
there so the cacheable part is identical across turns.

## Economics that are implemented

- **Daily soft cap** (`PLATFORM_DAILY_TURN_CAP`, default 60) and **ad
  checkpoints** every N turns. The cap is server-side config, not a client
  flag, so it cannot be bypassed.
- **Heavy models cost coins** (`storyweaver`/`empath` = 2 by default);
  refusal returns HTTP **402** with the gate's reason.
- **Ad rewards** are server-verified and **idempotent**: a replayed token
  returns 409, so coins cannot be farmed.
- **Geo tiers** scale payout (A=1.0, B=0.6, C=0.3). Unknown country
  deliberately falls to B, not the highest tier.
- **Append-only ledger** with balance, reason, source, tier and multiplier on
  every row. Corrections are compensating rows; nothing is updated.
- **Atomic debits**: a guarded `UPDATE ... WHERE coins >= $1` means a
  turn can never overdraw, even under concurrency.
- **Quiet hours** lift caps (implemented as a flag; load-based detection is
  later work).
- **Streak is once a day and share is capped** (`PLATFORM_SHARE_EARN_LIMIT`,
  default 3), claimed atomically. Previously `POST /api/me/coins/earn` had no
  idempotency key, no cap and no rate limit, so looping it minted unlimited
  coins — and coins are what buy the heavy-model bypass.
- **Model allowlist**: a model the backend does not advertise is refused with
  400. The gate classifies "heavy" by exact alias match, so without this a
  caller could name the base Ollama tag behind a paid alias and get identical
  heavy inference for free.
- **Rate limiting** on the credential endpoints, which run 120k-iteration
  PBKDF2 unauthenticated.
- **Ad checkpoints** are real objects: at most one live per user, completion is
  a guarded state transition so a replay pays nothing, and the impression is
  recorded only for an attempt that passed grading.

## Testing

```bash
cd ~/nixos/platform && go test ./...
```

Covers password hashing/salting, token randomness, HMAC verification, ad
replay rejection, cross-user token theft, and geo multiplier ordering. One
real bug was caught this way: unknown country defaulted to the **US** tier,
which paid out full eCPM for unpriced traffic.

## Clients

One: the first-party web app, **served by this process on `/`**. It calls the API
with relative paths, so it is same-origin and needs no CORS entry at all.

```
internal/api/webapp/   index.html · app.js · style.css (embedded via go:embed)
```

`PLATFORM_CORS_ORIGINS` is retained as an explicit allowlist defaulting to empty,
for the case where the API is exposed to a genuinely different origin.

## Models

Four roles, deliberately separate. Conflating them was a measured mistake.

| Alias | Model | Role |
| --- | --- | --- |
| `lightweight` | llama-3-lumimaid-8b (RP fine-tune) | **default** RP and chat |
| `assistant` | openhermes-2.5-mistral-7b | literal, non-embellishing assistant |
| `memextract` | gemma4:e4b | memory extraction only, structured output |
| `storyweaver` / `empath` | mythomax-l2-13b / psyfighter-13b | richer RP, opt-in and metered |

`lightweight` was OpenHermes 2.5 until a side-by-side on one character scene
showed it could not roleplay at all: no `*action*` markup, generic assistant
prose. qwen3.5:9b wrote better sentences but addressed the user by the
*character's* name mid-reply. lumimaid-8b stayed in character and paced to the
scene, so it took the default slot. All three are kept because they are
genuinely different, not as fallbacks.

`memextract` is a separate model because extraction and RP want opposite
behaviour: extraction wants literal structured output, RP wants embellishment.
It is also separate in VRAM terms — with two Ollama models resident, Ollama
silently offloads one to CPU (observed 52%/48%), which is slow enough to look
like a hang.

### Retrieval

Two llama.cpp sidecars, because Ollama 0.34.2 has no `/v1/rerank` at all:

| Port | Model | Job |
| --- | --- | --- |
| 8090 | Qwen3-Embedding-0.6B (1024-dim) | bi-encoder candidate generation |
| 8091 | bge-reranker-v2-m3 | cross-encoder rerank of the top 20 |

A turn runs: embed the user message → vector search 20 → rerank → inject the
best 5 as a system message between the character sheet and the transcript.
Measured ~200ms for the rerank, ~8ms to embed. The reranker is load-bearing
rather than cosmetic: for "where does maya live?" the vector search puts
`maya lives in Porto` first but only just, and the cross-encoder separates it
decisively from `alex lives in Lisbon` (+5.06 vs −5.94).

`PLATFORM_EMBED_BACKEND` must agree with the width stored in
`memory_embeddings`. It is explicit config rather than inferred because
nomic-via-Ollama is 768-dim and Qwen3 is 1024-dim, and a mismatch fails every
recall on the vector cast rather than degrading.

### Laya: built, measured, not adopted

The llama.cpp master pin builds and `/v1/systemone` serves Laya with calibrated
probabilities. The classifier is not good enough yet: scored against the same
labels `relations.py` uses, it gets 1/6 to 4/6 depending on prompt shape, and
every failure is a location ("alex lives in Lisbon", "alex moved to Berlin"),
both classified "occupation". `relations.py` gets 6/6 deterministically with no
model call. The unit, model pin and fetch are all in place, disabled, for when a
fine-tuned predicate→slot checkpoint exists.

## Testing

```bash
# Go: unit + DB-backed integration (creates and drops a scratch database)
cd ~/nixos/platform && go test ./... -race

# Memory worker: canonical slots, then the ledger against a real database
cd ~/nixos/memory-worker
nix shell --impure --expr 'with import <nixpkgs> {}; python3.withPackages (ps: [ ps.psycopg ps.httpx ])' \
  -c python3 test_relations.py
nix shell --impure --expr 'with import <nixpkgs> {}; python3.withPackages (ps: [ ps.psycopg ps.httpx ])' \
  -c python3 test_memory_integration.py

# End to end against the running stack (no root needed)
cd ~/nixos
./scripts/memory-smoke.sh    # the three original memory gaps
./scripts/phase-verify.sh    # access control, economy, checkpoints, CORS

# The Anubis policy, against the real binary
./scripts/anubis-check.sh "$(nix eval --raw nixpkgs#anubis.outPath)"

# Retrieval: prove the three models coexist with the chat model, and that the
# reranker still returns sensible logits. Needs a clean GPU, so it refuses to
# run while the production sidecars are up rather than reporting numbers that
# are really measuring contention.
sudo systemctl stop llama-sidecar-embed llama-sidecar-rerank
./scripts/sidecar-coexistence.sh lightweight
sudo systemctl start llama-sidecar-embed llama-sidecar-rerank

# Memory maintenance. Both default to a dry run.
./scripts/memory-slot-backfill.py           # re-slot legacy rows, reconcile slots
./scripts/memory-reembed.py                # re-embed after a dimension change
```

### Migrations must be idempotent

`Store.Migrate` re-applies **every** embedded migration on every boot, on the
assumption that they are idempotent. That is not a convention, it is a hard
requirement: an early version of `0006` ran `UPDATE memory_embeddings SET
embedding = NULL` unconditionally and silently wiped every vector in the table
on each deploy, degrading recall to "no memory" with nothing failing.

Destructive steps must therefore be guarded on the catalog state — see the
`DO $$ ... $$` block in `0006_embedding_dim_1024.sql`, which widens the column
only when it is not already the target width.

The DB-backed tests reproduce production boot ordering: a superuser installs
`vector` (it is not a `trusted` extension), then the application role migrates.

Several checks drive the worker's own `upsert_facts()` rather than the 7B
extractor, because *which* triples a small model emits varies between runs —
one pass produced `lives in | to Berlin`, another produced nothing for the same
input. Extraction quality is observed; the invariants are asserted.

## Known limitations

1. **Extraction quality is bounded by the local model.** `lightweight` is a 7B
   model and its triples are noisy: time expressions surface as objects
   (`for a new job | last week`) and junk predicates create unbounded `tok:`
   slots. The prompts are tuned against observed failures, but a stronger
   extractor is the real fix.
2. **Adapters are all mock.** Real ad-network, payment and geo providers are port
   interfaces with no implementation; unknown names fall back to mock rather
   than silently hitting a live account. The ad checkpoint therefore records
   presence evidence, not real impressions — a placeholder reports
   `viewable_ratio: 0` because claiming a view a div cannot measure would be
   fabrication.
3. **Quiet hours are a flag, not load detection.** There is now a load detector
   (`modules/inference-load.nix`, hysteresis across invocations so the verdict
   cannot flap), but nothing consumes its verdict yet.
4. **The corpus cannot rank embedding models.** 114 active cards across 16
   users, at most 16 per user, is far too small for a retrieval bake-off to
   distinguish anything — every model scores near-perfect. The embedding choice
   rests on published benchmarks plus a working end-to-end path, not on a local
   measurement, and that should be revisited once real usage accumulates.
5. **Recall is per-user and small.** With ~7 candidates per user the vector
   search is nearly a no-op; the reranker is doing most of the work. This is
   fine today and will need revisiting at scale.
6. **`observed_at` is per-conversation, not per-message.** A fact is stamped
   with the newest message time in the conversation that produced it, so two
   facts from the same conversation tie and are separated by a heuristic (a
   relocation outranks a bare residence). Message-level provenance is the real
   fix and is not implemented.
7. **No public ingress.** The service binds loopback and is reached over
   Tailscale. A launch needs TLS in front, and `myPlatform.anubis.enable` is
   off by default for exactly that reason.

## Supersession is deterministic, not embedding-based

Worth stating because the obvious design is the wrong one. Cosine similarity
separates a contradiction from a restatement at roughly chance (AUROC 0.59):
a value flip is a minimal edit, so a contradiction is *more* embedding-similar
to the original than a genuine paraphrase is. No threshold distinguishes them.

So `alex lives in Lisbon` / `alex moved to Berlin` is handled structurally:
`memory-worker/relations.py` collapses the predicate onto a canonical slot, and
a partial unique index enforces at most one active value per
`(user, character, slot)`. pgvector backs **retrieval only**.

Slot derivation lives in Python and is deliberately not reimplemented in Go —
two canonicalisations would drift. `Store.UpsertMemoryCard` therefore refuses
an L3 card with no `slot_key` rather than silently writing a row the unique
index excludes.

## Next

1. Real adapters behind the existing ports (ad network, payments, geo-IP).
2. Message-level provenance for `observed_at`, so intra-conversation slot
   arbitration stops relying on a heuristic.
3. A retrieval bake-off, once the corpus is big enough for one to mean anything.
4. Prefix-cache hit-rate metrics (llama.cpp already caches; it needs measuring).
5. Public ingress: TLS terminator, then `myPlatform.anubis.enable`.
6. A fine-tuned Laya checkpoint, at which point the decision sidecar turns on
   and `relations.py` becomes the fallback rather than the only path.
