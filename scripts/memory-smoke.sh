#!/usr/bin/env bash
# End-to-end check of the memory pipeline against the running stack.
#
#   1  semantic supersession   "alex lives in Lisbon" -> "alex moved to Berlin"
#   2  pgvector embeddings     vectors stored + real cosine retrieval
#   3  incremental re-extraction  the watermark re-fires as the chat grows
#
# Needs no root: Postgres trusts the local socket, and the worker is invoked
# through its systemd wrapper rather than started as a unit.
#
# A note on what is asserted here. Extraction is done by a 7B local model, so
# *which* triples it produces varies between runs -- one pass emitted
# "lives in | to Berlin", another emitted nothing at all for the same input.
# Assertions on model output are therefore a coin flip. What is deterministic
# is the ledger logic underneath, so those invariants are driven through the
# worker's own upsert_facts() and asserted exactly; the model path is exercised
# end-to-end for the watermark and its output reported for information.
# Deterministic coverage of the same rules lives in test_relations.py,
# test_memory_integration.py and internal/store/store_memory_test.go.
#
# Usage:  ./scripts/memory-smoke.sh
set -uo pipefail

BASE="${BASE:-http://127.0.0.1:8088}"
PSQL="psql postgres:///platform?host=/run/postgresql&user=platform -tA"
WORKER_DIR="${WORKER_DIR:-$(cd "$(dirname "$0")/.." && pwd)/memory-worker}"
EMAIL="smoke-$(date +%s)-$$@test.local"
PASS="correct-horse-battery"
PASS_N=0
FAIL_N=0

say()  { printf '\n\033[1m%s\033[0m\n' "$*"; }
ok()   { PASS_N=$((PASS_N+1)); printf '  \033[32mPASS\033[0m %s\n' "$*"; }
bad()  { FAIL_N=$((FAIL_N+1)); printf '  \033[31mFAIL\033[0m %s\n' "$*"; }
check(){ if [ "$2" = "$3" ]; then ok "$1 ($2)"; else bad "$1 (got '$2', want '$3')"; fi; }
note() { printf '  \033[90m..\033[0m %s\n' "$*"; }

# A Python with psycopg3, needed to call the worker's own upsert path. Falls back
# to the same nix-shell environment the worker is built with. Kept as an array:
# the nix expression contains spaces and quotes, so a plain string would be
# word-split into nonsense.
PY=(python3)
if ! python3 -c 'import psycopg' 2>/dev/null; then
  PY=(nix shell --impure --expr 'with import <nixpkgs> {}; python3.withPackages (ps: [ ps.psycopg ps.httpx ])' -c python3)
fi

say "Preflight"
curl -sf "$BASE/healthz" >/dev/null && ok "platform healthy" || { bad "platform unreachable at $BASE"; exit 1; }
$PSQL -c "SELECT 1 FROM pg_extension WHERE extname='vector'" | grep -q 1 \
  && ok "pgvector installed" || bad "pgvector missing - run the rebuild first"

# One extraction pass, through the deployed wrapper.
#
# `systemctl show -p ExecStart` prints the path twice (once in `path=`, once in
# `argv[]=`), so the match must be narrowed to a single line -- otherwise
# $wrapper holds a two-line string and the executable test always fails.
run_worker() {
  local wrapper
  for _ in 1 2; do
    wrapper=$(systemctl show platform-memory-worker.service -p ExecStart --value \
      | grep -oE '/nix/store/[a-z0-9]+-memory-worker' | head -1)
    if [ -n "$wrapper" ] && [ -x "$wrapper" ]; then
      MEM_DB_URL="postgres:///platform?host=/run/postgresql&user=platform" \
        "$wrapper" 2>&1 | sed 's/^/    | /'
      return 0
    fi
    systemctl daemon-reload 2>/dev/null
  done
  bad "could not resolve the memory-worker wrapper (got '${wrapper}')"
  return 1
}

# Fold triples in through the worker's real code path, bypassing the model.
# Arguments are "subject|predicate|object".
upsert_facts() {
  MEM_DB_URL="postgres:///platform?host=/run/postgresql&user=platform" \
  "${PY[@]}" - "$USER_ID" "$CONV" "$WORKER_DIR" "$@" <<'PYEOF' 2>&1 | sed 's/^/    | /'
import os, sys
sys.path.insert(0, sys.argv[3])
import psycopg, worker
uid, conv = sys.argv[1], sys.argv[2]
triples = [tuple(a.split("|")) for a in sys.argv[4:]]
with psycopg.connect(os.environ["MEM_DB_URL"]) as conn:
    written, skipped, retired, _cards = worker.upsert_facts(conn, uid, None, conv, triples)
    print(f"written={written} duplicate={skipped} retired={retired}")
PYEOF
}

# Embed the active facts through the worker's own path. Which facts the model
# extracts varies per run, so the facts under test are embedded explicitly --
# otherwise a run where the extractor returns nothing leaves no vectors to
# retrieve against and the pgvector assertions below become meaningless.
ensure_embeddings() {
  MEM_DB_URL="postgres:///platform?host=/run/postgresql&user=platform" \
  "${PY[@]}" - "$USER_ID" "$WORKER_DIR" <<'PYEOF' 2>&1 | sed 's/^/    | /'
import os, sys
sys.path.insert(0, sys.argv[2])
import psycopg, worker, httpx
with psycopg.connect(os.environ["MEM_DB_URL"]) as conn:
    with conn.cursor() as cur:
        cur.execute(
            "SELECT id::text, content FROM memory_cards "
            "WHERE user_id=%s AND is_active AND layer='L3'", (sys.argv[1],))
        cards = cur.fetchall()
    with httpx.Client() as client:
        n = worker.store_embeddings(conn, cards, client)
    print(f"embedded={n} of {len(cards)} active fact(s)")
PYEOF
}

# Send $2 conversation turns containing $3.
send_turns() {
  local conv="$1" n="$2" text="$3" i body
  for i in $(seq 1 "$n"); do
    body=$(python3 -c '
import json,sys
print(json.dumps({
  "model": "lightweight",
  "stream": False,
  "messages": [{"role":"user","content":sys.argv[1]}],
  "metadata": {"conversation_id": sys.argv[2]},
}))' "$text" "$conv")
    curl -sf -X POST "$BASE/v1/chat/completions" \
      -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
      -d "$body" >/dev/null || { bad "completions call failed"; return 1; }
  done
}

# Register, retrying on 429.
#
# Credential requests are rate limited per peer address, and every request from
# these scripts shares loopback. If phase-verify.sh (or an earlier run) drained
# the bucket, the window has to elapse before a new account can be created.
register() {
  local email="$1" tries=0 body=""
  while [ "$tries" -lt 40 ]; do
    body=$(curl -s -X POST "$BASE/api/auth/register" -H 'Content-Type: application/json' \
      -d "{\"email\":\"$email\",\"password\":\"$PASS\",\"display_name\":\"smoke\"}")
    case "$body" in
      *'"token"'*) echo "$body" | python3 -c 'import json,sys; print(json.load(sys.stdin)["token"])'; return 0 ;;
      *too\ many*|*429*) sleep 10; tries=$((tries+1)) ;;
      *) echo "registration failed: $body" >&2; return 1 ;;
    esac
  done
  echo "registration kept getting 429; credential rate limit not clearing" >&2
  return 1
}

TOKEN=$(register "$EMAIL")
[ -n "$TOKEN" ] && ok "registered $EMAIL" || { bad "registration failed"; exit 1; }

CONV=$(curl -sf -X POST "$BASE/api/conversations" -H "Authorization: Bearer $TOKEN" \
  -H 'Content-Type: application/json' -d '{"title":"smoke"}' \
  | python3 -c 'import json,sys; print(json.load(sys.stdin)["id"])')
ok "conversation ${CONV:0:8}"
USER_ID=$($PSQL -c "SELECT user_id FROM conversations WHERE id='$CONV'")

# --- Gap 1: a contradiction, stated two different ways -----------------------
say "Gap 1 - supersede across phrasings"
upsert_facts "alex|lives in|Lisbon"
FIRST=$($PSQL -c "SELECT count(*) FROM memory_cards
  WHERE user_id='$USER_ID' AND slot_key LIKE '%|location' AND object ILIKE '%lisbon%' AND is_active")
check "Lisbon stored as active fact" "$FIRST" "1"

# The whole point: "moved to" is a different predicate from "lives in", but the
# same slot, so the old value must not survive alongside the new one.
upsert_facts "alex|moved to|Berlin"
ACTIVE=$($PSQL -c "SELECT string_agg(object,'|') FROM memory_cards
  WHERE user_id='$USER_ID' AND slot_key LIKE '%|location' AND is_active")
check "only Berlin active in the location slot" "$ACTIVE" "Berlin"

RETIRED=$($PSQL -c "SELECT coalesce(bool_and(NOT is_active
                    AND valid_to IS NOT NULL AND superseded_by IS NOT NULL), false)
  FROM memory_cards
  WHERE user_id='$USER_ID' AND slot_key LIKE '%|location' AND object ILIKE '%lisbon%'")
check "prior Lisbon value retired with lineage" "$RETIRED" "t"

upsert_facts "alex|lives in|Berlin"
AGAIN=$($PSQL -c "SELECT count(*) FROM memory_cards
  WHERE user_id='$USER_ID' AND slot_key LIKE '%|location' AND is_active")
check "restating the same value adds no row" "$AGAIN" "1"

# --- Multi-valued relations stay additive ------------------------------------
say "Multi-valued relations are additive"
upsert_facts "alex|studies|dolphins" "alex|studies|whales"
MULTI=$($PSQL -c "SELECT count(*) FROM memory_cards
  WHERE user_id='$USER_ID' AND slot_key LIKE '%|multi:studies%' AND is_active")
check "both 'studies' facts active" "$MULTI" "2"

# --- Historical facts do not displace the present tense ----------------------
say "Historical facts are kept, not promoted"
upsert_facts "alex|lived in|Boston"
STILL=$($PSQL -c "SELECT count(*) FROM memory_cards
  WHERE user_id='$USER_ID' AND slot_key LIKE '%|location' AND is_active
    AND object ILIKE '%berlin%'")
check "Berlin still the current location" "$STILL" "1"
KEPT=$($PSQL -c "SELECT count(*) FROM memory_cards
  WHERE user_id='$USER_ID' AND object ILIKE '%boston%'")
check "Boston retained for as-of queries" "$KEPT" "1"
HIST_ACTIVE=$($PSQL -c "SELECT count(*) FROM memory_cards
  WHERE user_id='$USER_ID' AND object ILIKE '%boston%' AND is_active")
check "Boston stored as history, not current state" "$HIST_ACTIVE" "0"

# --- Gap 3: incremental re-extraction, driven by real turns ------------------
say "Gap 3 - the watermark re-fires as the chat grows"
send_turns "$CONV" 4 "My friend Alex lives in Lisbon, in Portugal near the river."
run_worker
RUNS=$($PSQL -c "SELECT coalesce(runs,0) FROM memory_state WHERE conversation_id='$CONV'")
check "first extraction pass recorded" "$RUNS" "1"

# Same conversation, same fact: a second pass must not duplicate the ledger.
DUPES=$($PSQL -c "SELECT count(*) FROM memory_cards
  WHERE user_id='$USER_ID' AND slot_key LIKE '%|location' AND is_active")
check "model pass did not contradict the existing fact" "$DUPES" "1"

send_turns "$CONV" 4 "Update: Alex moved to Berlin last week for a new job."
run_worker
RUNS2=$($PSQL -c "SELECT coalesce(runs,0) FROM memory_state WHERE conversation_id='$CONV'")
check "watermark advanced to two passes" "$RUNS2" "2"
note "model-extracted facts this run:"
$PSQL -c "SELECT '    ' || subject || ' | ' || predicate || ' | ' || object
          FROM memory_cards WHERE conversation_id='$CONV' AND layer='L3'
          ORDER BY created_at" | head -20

# --- Gap 2: vectors ---------------------------------------------------------
say "Gap 2 - pgvector retrieval"
ensure_embeddings
VECS=$($PSQL -c "SELECT count(*) FROM memory_embeddings WHERE user_id='$USER_ID'")
if [ "$VECS" -ge 2 ]; then
  ok "$VECS embedding(s) stored"

  # Both sides must be vectors: comparing card text with <=> is a type error,
  # and distance against a zero vector is undefined.
  NEAR=$($PSQL -c "SELECT c2.content, round((e2.embedding <=> e1.embedding)::numeric, 3)
    FROM memory_embeddings e1
    JOIN memory_cards c1 ON c1.id = e1.card_id
    JOIN memory_embeddings e2 ON e2.user_id = e1.user_id AND e2.card_id <> e1.card_id
    JOIN memory_cards c2 ON c2.id = e2.card_id
    WHERE e1.user_id='$USER_ID' AND c1.slot_key LIKE '%|location' AND c1.is_active
    ORDER BY e2.embedding <=> e1.embedding
    LIMIT 1" 2>/dev/null)
  [ -n "$NEAR" ] && ok "cosine nearest-neighbour works ($NEAR)" \
                 || bad "cosine nearest-neighbour returned nothing"

  # The two "studies" facts share a topic, so they should sit closer together
  # than either does to the unrelated location fact.
  PAIR=$($PSQL -c "WITH s AS (
      SELECT e1.embedding AS a, e2.embedding AS b
      FROM memory_embeddings e1
      JOIN memory_embeddings e2 ON e2.card_id > e1.card_id
      JOIN memory_cards c1 ON c1.id = e1.card_id
      JOIN memory_cards c2 ON c2.id = e2.card_id
      WHERE e1.user_id='$USER_ID' AND e2.user_id='$USER_ID'
        AND c1.slot_key LIKE '%|multi:studies%'
        AND c2.slot_key LIKE '%|multi:studies%'
    ), l AS (
      SELECT e.embedding AS v
      FROM memory_embeddings e JOIN memory_cards c ON c.id=e.card_id
      WHERE e.user_id='$USER_ID' AND c.slot_key LIKE '%|location' AND c.is_active
    )
    SELECT round(min((s.a <=> s.b))::numeric, 3)
         < round(min((l.v <=> s.a))::numeric, 3)
    FROM s CROSS JOIN l" 2>/dev/null)
  check "same-topic facts nearer than cross-topic" "$PAIR" "t"
else
  bad "expected >=2 embeddings, got $VECS - check the worker log for embed failures"
fi

say "Summary"
printf '  %d passed, %d failed\n\n' "$PASS_N" "$FAIL_N"
printf '  Inspect everything for this conversation:\n'
printf "    psql postgres:///platform?host=/run/postgresql&user=platform -c \\\n"
printf "      \"SELECT layer,subject,predicate,object,is_active,slot_key\n"
printf "         FROM memory_cards WHERE conversation_id='%s' ORDER BY created_at;\"\n\n" "$CONV"
[ "$FAIL_N" -eq 0 ]
