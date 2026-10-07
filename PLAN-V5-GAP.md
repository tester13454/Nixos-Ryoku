# Plan v5 gap audit

Audited against `AI Character Platform_ Consolidated Dev Plan (v5).md`
(`/home/mst/Downloads/`), 2026-10-05.

Every row below was verified by reading code, not by trusting comments. Where a
comment claimed something the code did not do, that is called out.

## Read this first

The deployed system is **not** the platform v5 describes. It is a character-chat
client built around import, discovery and storylines — roughly WS10 and WS6,
plus part of WS2, plus a recommendation layer the plan never asked for. The
monetisation, subscription and training halves of the plan are essentially
unstarted.

Two structural findings dominated the audit, and both are the same shape of bug:

1. **Primitives built, edge missing.** `inference-load.nix` had real two-threshold
   hysteresis that printed JSON nobody read. `APIRateLimit` was configured and
   never constructed. `CompletionRequest.Prefix` was documented as *the* prefix-cache
   mechanism and read by no adapter. `keepAlive` was declared and never referenced.
   Four WS3 items failed on one absent wire.
2. **Whole surfaces never started.** WS5, WS7, WS8, WS13, WS14, and all of WS12's
   platform surfaces.

## Deliberate divergences — do not "fix" these

Confirmed intentional. The plan text is stale.

| Item | Plan | Actual | Why it stays |
| --- | --- | --- | --- |
| Model band | 9B–12B | 8B + **14B** | 14B is a deliberate quality tier; `rp-8b` stays default |
| Turn beyond daily cap | 1 coin | **5** coins | `gate.go` `beyondCost = CoinPerAdBase / 2` |

## Closed since the audit

| Gap | Fix |
| --- | --- |
| Card budget wasted on empty fields | The budget is now divided among *populated* fields, so a card with no personality/scenario donates that slice to its example dialogue |
| Example dialogue cut head-only | `sampleExample` keeps head *and* tail, cut on exchange boundaries, with the elision marked. A character's register is usually most settled at the end, which is what head-only truncation threw away |
| Card budget too small to carry a voice | 20% -> 32%, with history 60% -> 48% so the envelope stays at 0.80. Raw turns are the cheaper loss because the memory engine summarises them |
| Lorebook stored but never sent | Parsed and injected in the plan's position (after the card, before recall), with world-info keyword scanning. A keyed entry is spent only when the fiction mentions it |
| No prompt-injection sanitisation (WS10 §5) | Role markers and the product's own control markers are stripped from every card field; system-bearing fields are fenced. `ImportRemoteCard` is the single funnel for every provider path |
| Imports unthrottled (WS10 §5) | Per-user, per-day allowance (`rate_limits`), claimed before any parsing work and released if the import fails |
| L2 summary accumulated instead of compacting | Each pass folds the previous summary forward and supersedes it. One active summary per conversation, enforced by a data invariant |
| L2 fired every 6 messages | 30 new messages per pass, matching the plan's "every 30 turns" intent closely enough to stop the summariser being called constantly |
| E2E flakiness in production | Positional websocket frame reads replaced with a predicate waiter. Frame order is not a contract |
| Lorebook budgeted *beside* the card (WS8 §2 / prompt budget) | The lorebook now draws from the same static pool as the card. It used to be 25% of the card budget *added on top*, which put a character that ships a world book at 0.32 + 0.08 + 0.15 + 0.48 = **1.03** of the window. It needed a populated lorebook to overflow, so a character without one passed and the bug read as a non-issue |
| Envelope held only as a sum of hopeful budgets | The transcript is now budgeted against the window **minus what the static side actually measured**, plus a 256-token reply reserve. Independent per-block shares could collectively exceed the window and nothing reconciled them |
| No final check on the assembled prompt | `enforceWindow` measures the finished prompt and sheds transcript turns until it fits. Only transcript turns are shed -- the character block is never truncated, and if it alone is over the window the prompt is returned as-is so the backend rejects it rather than the character silently disappearing |
| New UI strings shipped as message IDs | The deploy ran `lingui compile` without ever running `lingui extract`. Compile only reads what is already in the `.po` files, so anything written since the last extract fell back to rendering its **message id** -- the Privacy page shipped showing `r_M22oYn7kld` where "Download my data" should be. It built cleanly and passed tsc, eslint and every test, because the strings are only wrong on screen. `lingui extract --overwrite` now runs in the deploy script |
| Consent columns missing from non-primary read paths (WS8 §2) | `consent_training`, `consent_version`, `consent_at`, `region`, `age_verified` were added to the account but `region` was nullable and scanned into a plain string, so every *existing* row failed to load. Region is now `NOT NULL DEFAULT ''`, and all read paths round-trip the set |

Measured on a card with a 300-exchange dialogue: exchanges reaching the model
went 24 -> 68 (head-only, larger budget) -> 62 spanning 0..299 (sampled, both
ends present). Slightly fewer, but the tail is now covered.

### Consent (WS8 §2) — landed this pass

Unbundled, versioned, withdrawable, default false.

- `CurrentConsentVersion` is stored alongside the flag. "Agreed" without knowing
  to which notice is not consent, so `SetConsent` refuses a version it does not
  recognise rather than silently correcting it to the current one.
- Withdrawal clears `consent_at` as well as the flag. A timestamp left behind
  keeps implying a live agreement.
- `TrainingEligible` is one function that the training pipeline asks, not a
  column. It requires consent **and** a recorded version **and** a verified age,
  and excludes BYOK (`power`) and Temporal Memory, both of which promise their
  data is not used for training. A half-written consent (flag set, version null)
  fails closed.
- `GET/POST /api/me/consent`, `GET /api/me/data`, `POST /api/me/data-requests`.
- Export assembles account, conversations, messages, memory cards, coin ledger
  and prior requests into one document per request, so a fresh account gets a
  complete answer without waiting on a queue.
- Export and deletion are **queued**, not performed inline: both are irreversible
  from the owner's side, and the plan asks for an auditable trail. `data_requests`
  is the receipt.
- Settings UI reads the notice text from the server rather than shipping its own
  copy, and re-reads the stored state after every write instead of patching
  locally -- a control showing a state the server never accepted is the failure
  mode that matters here.

Three bugs found by the tests written alongside it, none of which review would
have caught: nullable `region` breaking every existing account read; consent
silently granted when the client sent no version; and `enforceWindow` deleting
the character block, because `roleOf` returns `""` for a system message and the
guard tested for a role that is not `"system"` rather than for a role that is.

Two fail-open bugs were caught by tests written during this pass rather than by
review: a lorebook whose keys were all too short became *permanently active*,
and binary junk was accepted as an always-on lorebook entry.

## Fixed earlier

| Area | Was | Now |
| --- | --- | --- |
| Ad coin earn | No daily cap; unlimited tokens → unlimited coins | `PLATFORM_AD_EARN_LIMIT` (default 3/day), claim released on credit failure |
| Geo tier precedence | Peer IP overrode store country, so VPN roaming could only raise a tier | Store country pins the tier; IP is the fallback only |
| Geo source | Ad earn used store country, turn billing used IP | Both via `gate.GeoTier` |
| Checkpoint credit | Hardcoded 1.0 multiplier — full price in every market | Geo multiplier applied |
| API rate limiting | `APIRateLimit` configured, never constructed | Limiter built and applied to completions, imports, coins, subscription, checkpoints |
| Quiet hours | Static env flag; detector output discarded | Detector publishes a verdict on a 60s timer; gate reads it with a 300s staleness ceiling |
| Model residency | `keepAlive` dead option; `Prefix` field read by nobody | `OLLAMA_KEEP_ALIVE=300s` + per-request `keep_alive`; `Prefix` replaced by a real `KeepAlive` field |
| E2E suite | 5 failures from test-data pollution and mock-only assertions | 188 checks green against **both** the isolated mock DB and production |

Two fail-open bugs were caught by tests written during this pass, not by review:
a verdict file missing its `busy` key decoded to "idle" (granting the larger
allowance), and a whitespace-only store country blocked the IP fallback.

## Numeric scorecard

| Target | Plan | Actual | Match |
| --- | --- | --- | --- |
| Free turns/day | 50–75, **dynamic from GPU load** | 60, static | range, not dynamic |
| Checkpoint interval | 15–20 | 15 | yes |
| Heavy turn / group turn | 2 / 5 | 2 / 5 | yes |
| Coins per ad (A/B/C) | 10 / 6 / 3 | 10 / 6 / 3 | yes |
| Ad minimum watch | 30s | **3s** | no |
| Checkpoint grants | 20 turns | **0** | no |
| Checkpoint earns | 15s ad | 3s | no |
| Streak | chain, +5/day | +5 flat, once/day, no chain | partial |
| Theme / lorebook pin / memory pin | 25 / 10 / 10 coins | not implemented | no |

### Memory Cards UI and L1 (WS2 §5, §1) — landed this pass

The cards were stored, recalled and budgeted, and a user could list and delete
them but not create or edit one, and nothing in the shipped client showed them at
all. Now:

- `POST /api/memory/cards`, `PUT /api/memory/cards/{id}`, and a list scoped by
  **conversation** as well as character.
- Hand-editing is confined to `L1`. L2 summaries and L3 triples are derived state:
  an in-place edit would be overwritten by the next compaction pass, so the write
  is refused (403) rather than accepted and silently lost. An edit also cannot
  change a card's layer, which would let a hand-written summary pass as an engine
  inference.
- Cards are capped at 400 characters. A card is a sentence the user chose to keep;
  approaching a paragraph is the transcript's job.
- The overlay is opened from the channel header and shows every layer, with the
  engine-written ones read-only **and the reason stated** rather than hidden. A
  card the character recalls that the user cannot see or delete is the failure
  mode this overlay exists to prevent.
- Ownership is in the `WHERE` clause, not checked first, so there is no window
  between the check and the write.
- **L1 is capped at 18 messages.** The plan's episodic buffer is "the last 15-20
  raw messages", a cap on *messages*. Token budgeting alone did not implement it:
  forty two-word messages cost almost nothing against an 8k window, so the whole
  transcript passed and the older part never got summarised out of the way. The
  reserved opening turn costs a slot rather than overriding the cap.

Three bugs found in this pass, all invisible to the build and the test suite:

- `Conversation` filtered on `conversations.deleted_at`, a column the table does
  not have. It compiled, built, passed every test, and answered 500 for every
  request in production. A lookup reachable only through a route needs its own test.
- The client holds a **compat** channel id, and the route only accepted a platform
  id. Worse, the fallback could not fire: comparing a compat id against a uuid
  column is a *type* error, not "no such row", so it never returned `ErrNotFound`
  and the retry was unreachable. Resolution is now decided by shape first.
- `TextField`'s `onInput` is a DOM handler, so passing the setter straight through
  stored an `Event` in the signal and everything downstream called `.trim()` on it.
  Found only because the browser test asserted on the visible result.

### WS13 feedback and training store — foundation landed this pass

The pieces the rest of WS13 depends on. The pipeline above them does not exist.

- **A separate training database, with no join keys.** Its own pool, its own DSN,
  its own role. `engagement_events` could not be reused: its `user_id` is a hard
  foreign key to `users(id)`, which is the opposite of the requirement. A test
  asserts that no written row contains the account id anywhere.
- **Rotating pseudonymous subject.** An HMAC over `(pepper, rotation, user_id)`,
  truncated to 16 bytes, rotating monthly. An HMAC rather than a hash because a
  hash of a known user id is reversible by enumeration. The pepper is required —
  the store refuses to open without one, checked *before* connecting so a missing
  key reports as configuration rather than as a connection error — and is supplied
  as a file so it never enters the process environment.
  Derivable from `(user, time)` rather than looked up, because the account database
  cannot be joined to this one.
- **Eligibility gate.** Every WS13 §1 exclusion is an independent bar, each able to
  exclude alone: consent, a recorded notice version, verified age, not BYOK or
  Temporal, own card, not moderation-flagged. It reuses `store.TrainingEligible`
  so "consented" has one definition rather than two that can drift.
- **PII scrubber.** Regex floor for emails, URLs, IPs, cards (Luhn-checked, so
  order numbers survive), phones, handles, addresses and payment amounts, plus
  persona and account-name substitution. Tested in both directions: what must be
  removed, and what must *not* be ("the siege began in 1492"). A display name that
  is an ordinary word is skipped rather than blanking the transcript. Idempotent,
  and paragraph structure survives.
- **Capture is off by default** and needs both a DSN and `PLATFORM_TRAINING_ENABLED`.
- **Consent changes and delete-my-data reach the training store.** Deletion sweeps
  the current *and previous* rotation window — deleting "my data" while leaving last
  month's rows behind because the id rotated would be a promise that fails silently.
- **`POST /api/messages/{id}/feedback`** records the rating together with the takes
  the reader moved away from, because "this reply was good" is not a preference pair
  without the losing side.

**Not built, and the reasoning is the useful part:**
- Dataset builds, lineage, governance, moderation filter, dedupe, language ID —
  none of it. There is nothing to build them over yet beyond raw captured rows.
- NER is not implemented. The scrubber is a regex floor plus name substitution, and
  a determined name in unusual formatting survives it. The user-facing wording stays
  "de-identified", never "anonymous", which is what this actually supports.
- The **imported-history** and **moderation-flagged** exclusions have no producer:
  there is no chat-history import path and `conversations` has no moderation column.
  Both are left `false` and the fields exist so a future producer cannot forget the
  check. Treating "we cannot tell" as excluded would block all capture, which is not
  what the plan asks for.
- Thumbs up/down UI, reason chips and the implicit chosen-vs-rejected signal from
  the variant substrate **are now wired**:
  - Thumbs on every assistant reply; a thumb-down opens the plan's six reason
    chips. They are optional -- the rating stands on its own.
  - `POST /api/messages/{id}/feedback` requires rating ±1, so zero cannot be
    reached by a client rating badly.
  - `POST /api/messages/{id}/preference` records chosen-over-rejected with **no
    verdict**. Kept as a separate route because it is a different fact: stepping
    between takes is a preference, not an opinion about either reply, and folding
    it into a rating would put a signal in the dataset the reader never gave. The
    rating column accepts 0 for exactly this and nothing else.
  - The rating carries the *rejected* takes' text, resolved server-side from ids.
    "This reply was good" teaches nothing about what it was better than; a
    preference pair needs the losing side.
  - The response says whether the row was captured for training, and why not when
    it was not, so the UI is never implying a collection that did not happen.
  - Rating a reader's own message is refused.

### A pre-existing i18n defect found on the way

Three locales -- **Arabic, Swedish, Albanian** -- had catalogs that did not
compile, because translators had localised the ICU *keywords*: `plural` written in
Arabic, `flertal` for Swedish. ICU keywords are syntax and cannot be localised.

A catalog that fails to compile does not stop the build. lingui reports it and
carries on, so each of those locales was silently falling back to English for
every string it held -- no failing test, no error in the deploy's exit status, and
the only symptom was untranslated text in three languages. The keywords are now
correct with each language's text preserved (verified: zero translations lost), and
the deploy **refuses to continue** when any catalog fails to compile.

`--strict` is deliberately not used for this: it also fails on *missing*
translations, and most locales are incomplete, so it would make deploying
impossible. The guard triggers on the "Compilation error for" line, which is what
actually means a catalog cannot be built.
- The training database and role are **not provisioned**. Capture is off by
  default, and provisioning a database nobody writes to left two failing units:
  `initialScript` only runs on a first Postgres init, so an existing install never
  created the role the guard unit then tried to revoke from.

### Four UI bugs reported from the browser, and what each turned out to be

**1. Rating a reply appeared to do nothing.** The rating was correct, and the API
call was made — but the selected state lived only inside the hover toolbar, which
is `display:none` until the message is hovered. Moving the pointer away to look at
the result made the rating disappear, which reads as a dead button. The rating now
lives in a module-level store keyed by message id (so it survives the toolbar being
unmounted) and is drawn as a badge next to the timestamp, which persists.

**2. Deleting a character left a ghost until a reload.** Two faults stacked.
`useLocation()` inside a modal returns a *fallback path*, because modals render in a
portal outside the router's context — so the "am I looking at this server?" guard
silently never fired, the server was removed while the reader was still on its
channel, and the router resolved a route for a character that no longer existed.
The URL landed on a dead `/` that only a reload escaped. Fixed by reading
`window.location.pathname` *before* the request, navigating away, and making the
local teardown best-effort. Verified: URL now lands on `/app` and the rail updates
without a reload.

There is a **residual console error** during that teardown, in Solid's own
`cleanNode`. It predates this fix, is not caused by it, and did not stop the app
from being usable afterwards, but it is not root-caused and should not be called
solved.

**3. "No character icon" — not fixed, because the cause is ambiguous and worth
confirming.** The rail avatars measure 42×42, so they are not distorted; they are
squircles by design. What *is* true is that characters on this instance have **no
avatar image at all**, so every one of them falls back to a letter — in the rail,
in the member list, and in the message header alike. If the missing icon is meant
to be a default character glyph rather than an initial, that is a small change, but
it should be confirmed rather than guessed at.

**4. "New storyline" threw the reader back to Home first.** The modal navigated to
a bare `/channel/{id}`, dropping the server segment, so the route resolved outside
a server context and fell back to Home — hence re-entering the character and
clicking storyline a second time. It now derives the server from the current route
and switches channel in place. Verified: same server, new channel, no Home.

### Security findings — cross-tenant greeting leak and a paywall bypass

A black-box pass plus source review found four issues. Three are fixed and
verified against production; one is mitigated but not properly closed.

**Cross-tenant read of private card prose (severe).** `POST /api/conversations`
accepted `character_id` with no ownership check and then seeded the new
conversation from that character row, so naming another account's character UUID
returned that card's `first_mes` and `alternate_greetings` — a deterministic read
of somebody's private card, one UUID at a time. The group path in the same handler
had always checked; the direct path had not, and the implicit conversation created
by `/v1/chat/completions` took `metadata.character_id` with no check either.

Fixed in the store, not just the handler, because the store is what every caller
passes through — that is what the missing check was really about. `CreateConversation`
now verifies every referenced character. The greeting query is additionally scoped
by owner, so the one query that moves card prose out of the `characters` table
cannot read a row it should not.

`CharacterUsableBy` is deliberately *weaker* than `CharacterForUser`: a card with
no owning account is the shared catalogue and must stay chat-able, while a card
owned by someone else is refused. `CharacterForUser` stays strict, because it
answers "may this reader read this card" and loosening it would expose every
private card on the instance.

**Paywall bypass (severe).** With `PLATFORM_ADAPTER_PAYMENTS=mock`,
`POST /api/me/subscription` returned a subscription id and the handler wrote the
tier unconditionally. Anyone could self-upgrade to Temporal Memory — which the gate
treats as unlimited turns and heavy models at zero coin cost — without paying.
Coin purchases already had a `CoinsEnabled` gate; subscriptions had no equivalent.
Added one, plus a second check that refuses outright while the payment adapter is
mock, because a mock adapter takes no money by definition.

**Self-declared geo tier (moderate).** Two faults in one line: the adapter's second
argument is an *IP hint* and was being handed a country code from the request body,
and that same body value was stored as the permanent `store_country`, which the
gate prefers over the peer IP for the payout multiplier. Registering with
`{"country":"US"}` bought a lifetime A-tier valuation. Now resolved from the peer
address, and the returned country is only persisted if it is shaped like an
alpha-2 code — the mock echoes its input back, so passing an IP would otherwise
store `"127.0.0.1"` as a country and quietly break the multiplier lookup.

**Account enumeration (low, mitigated not fixed).** Register answered 409 for a
known address and 201 for a new one. Status and message are now identical. The
**residual is deliberate**: the bodies still differ, because a genuinely new
account receives a session token and an existing one cannot. Closing that needs
the verify-by-email flow, and issuing a token for an existing address to make the
bodies match would be an account takeover — a far worse outcome than the
enumeration.

### {{user}} resolves to a name the reader chose

Card text and memory cards can carry `{{user}}`, and the model is supposed to
turn it into the reader's name -- not into something derived from their account.
Previously `displayNameOf` fell back to the email address, so an address that
had never set a display name had its email spoken to the model on every turn,
including inside the memory block, which went into the prompt unexpanded so a
literal `{{user}}` could reach the model there too.

Now:

- A dedicated `username` column (migration 0018). Every new account gets the
  generic name; the reader can set their own from the Account page.
- `promptUserName` resolves it in order: the chosen username, then a
  non-email-looking display name, otherwise the generic name. The email address
  is *not* a fallback.
- Every block that reaches the prompt expands macros, including the memory
  block: "{{user}} was at the beach" comes out as "mst was at the beach".

### Roleplay sampling

`rp-8b` and `rp-14b` matched **no** sampling preset and were silently inheriting
the generic fallback. They now resolve to the roleplay profile, and the profile is
tunable from the Nix config without a rebuild:

| | was | now |
| --- | --- | --- |
| temperature | 0.9 | 0.9 |
| top_p / top_k / min_p | 0.92 / 40 / 0.05 | unchanged |
| repeat_penalty | 1.05 | **1.12** |
| repeat_last_n | 64 | **160** |
| max_tokens | 512 | **1024** |

On the requested temperature: the presets already ran at **0.9, which is more
creative than 0.7**. Lowering it to 0.7 would make replies *less* varied and more
predictable, not more. The lever that actually improves a roleplay turn is the
repetition penalty — the failure mode is the model re-phrasing one sentence until
it loops or drifts into writing a list, and temperature does not touch that.

## Workstream status

**WS1 model serving** — partial. Ollama (Vulkan) on one node, INT4 Q4_K_M, not
vLLM/SGLang and not FP8. There is a price gate, not a router; heavy models are
coin-gated but there is no free-pool/heavy-pool selection.

**WS2 memory** — Memory Cards UI and L1 cap landed this pass (see above). L3 is genuinely implemented and executes: the Python worker
writes real triples, retires conflicts via `is_active=false`, and embeds
1024-dim vectors (19 active / 31 rows live at audit time). L2 executes but fires
every **6 messages, not 30 turns**, uses `gemma4:e4b` (~4B, not 1B–3B), and
appends a new summary row each pass instead of compacting. L1 has no 15–20
message cap (token-budget windowing only). The memory block is merged but
**unbudgeted**. **Memory Cards UI is invisible to users** — it exists only in the
legacy embedded SPA, which is no longer served, and there is no edit endpoint
(GET and DELETE only). Soft Teaser: absent. Encryption at rest: absent.

**WS3 prefix caching** — now wired (`keep_alive`). Still missing: pre-warming by
popularity, route-by-prefix stickiness (single node), and all metrics (no
metrics subsystem exists). Prompt layout is static-first and correct, but
`{{user}}` and the display name are injected *into* the static block, which is
the pattern the spec forbids, and **lorebook is never sent to the model at all**
— it is stored and delegated to the client via `metadata.prefix`.

**WS4 economy** — see scorecard. `pool_ledger` and `data_requests` tables exist
with **zero Go code writing to either**. No device fingerprinting or anomaly
detection; no per-device limits of any kind.

**WS5 BYOK** — absent. No key storage; every completion is persisted, so
zero-log is impossible today even though the gate already treats BYOK tiers as
unlimited. No export tooling.

**WS6 group chat** — synchronous ordered fan-out, no persisted queue, no
backpressure. Each speaker does get its own card block, but nothing shares a
prefix across speakers.

**WS8 compliance** — absent. No consent toggle, no `consent_training` /
`consent_version` / `age_verified` fields, no delete-my-data or export endpoint.

**WS9 community pool** — quiet hours are now genuinely load-driven. Everything
else absent: no priority classes or preemption, no pool ledger writes, no
`own_cost`/`pool` tagging, no governor, no holiday event framework. The fairness
limits are request-count token buckets on auth endpoints only.

**WS10 import** — the strongest workstream. CCv2/v3 PNG parsing is real and
robust; private-by-default with a three-condition publication gate is well
reasoned. Missing: no `Importer` interface (a per-provider switch instead), no
JSONL, **no prompt-injection sanitisation** of imported card text, no image
scanning or metadata stripping, no per-user import rate limit, no ownership
attestation or DMCA path, no progress checklist.

**WS12 frontend** — none of the platform surfaces exist in `packages/client`:
no coins header, quiet badge, pool meter, memory state, subscription page, or any
of the four modals. Import is an inline row in Discover, not a modal.

**WS13 feedback/training** — absent. No thumbs up/down, no reason chips, no
training store, no PII scrubbing, no datasets or lineage, no governance. Note
that `engagement_events` is **discovery ranking, not training capture**, and its
`user_id` is a hard FK to `users(id)` — the exact opposite of the "no join keys"
requirement, so it cannot be repurposed.

**WS14 in-house models** — absent, correctly so: it depends on WS13 data that
does not exist.

## Suggested order for the remaining work

1. ~~**WS8 consent fields**~~ — **done**.
2. ~~**Memory Cards UI + L1 cap**~~ — **done** (the budgeted memory block landed
   with the prompt-envelope work).
3. ~~**WS13 feedback capture**~~ — foundation landed (separate training store,
   rotating subject, eligibility gate, PII scrubber, capture endpoint). The
   client UI, dataset builds and governance remain.
4. **WS7 metering** — `user_memory_bytes` and the overage formula with tests,
   before any real payment provider exists.
5. **WS5 BYOK** last: it needs a zero-log persistence path first, or the privacy
   claim is false.

## How to verify this audit

- `bash scripts/e2e-dramatis.sh` — isolated scratch DB, mock adapters.
- `node scripts/e2e-dramatis.mjs http://127.0.0.1:8088` — production, real Ollama.
  The suite now passes in both; assertions no longer depend on the mock backend.
- `cd platform && go test ./...`