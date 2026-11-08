#!/usr/bin/env bash
# End-to-end verification of the Phase 1, 2 and 5 fixes against the live stack.
#
# Each check corresponds to a defect that was live in the service:
#   P1.1  model allowlist: an unadvertised model must not reach inference
#   P1.2  coin minting: streak/share must be capped, not repeatable
#   P1.3  IDOR: another user's transcript must be unreadable by UUID
#   P1.4  write IDOR: another user's conversation must not accept turns
#   P1.5  rate limiting: repeated logins must eventually be refused
#   P1.6  CORS: a preflight from the MagicDNS origin works, others do not
#   P2.1  character import + idempotent re-import
#   P2.2  imported history must not trigger N extraction passes
#   P5.1  checkpoint lifecycle, grading, and one-impression-per-break
#   P5.2  a checkpoint must not be completable twice
#
# Needs no root. Usage: ./scripts/phase-verify.sh
set -uo pipefail

BASE="${BASE:-http://127.0.0.1:8088}"
REPO="$(cd "$(dirname "$0")/.." && pwd)"
PSQL="psql postgres:///platform?host=/run/postgresql&user=platform -tA"
ORIGIN="${ORIGIN:-https://nixos.unicorn-mixolydian.ts.net}"
PASS_N=0
FAIL_N=0

say()  { printf '\n\033[1m%s\033[0m\n' "$*"; }
ok()   { PASS_N=$((PASS_N+1)); printf '  \033[32mPASS\033[0m %s\n' "$*"; }
bad()  { FAIL_N=$((FAIL_N+1)); printf '  \033[31mFAIL\033[0m %s\n' "$*"; }
check(){ if [ "$2" = "$3" ]; then ok "$1 ($2)"; else bad "$1 (got '$2', want '$3')"; fi; }

# Register returns "<token>|<user_id>".
#
# Retries on 429: every request here comes from loopback, so all of it shares
# one rate-limit bucket. If a previous run exhausted the credential budget, the
# window has to elapse before new accounts can be created.
register() {
  local email="$1" tries=0 body=""
  while [ "$tries" -lt 40 ]; do
    body=$(curl -s -X POST "$BASE/api/auth/register" -H 'Content-Type: application/json' \
      -d "{\"email\":\"$email\",\"password\":\"correct-horse-battery\",\"display_name\":\"t\"}")
    case "$body" in
      *'"token"'*) echo "$body" | python3 -c 'import json,sys; d=json.load(sys.stdin); print(d["token"]+"|"+d["user"]["id"])'; return 0 ;;
      *too\ many*|*429*) sleep 10; tries=$((tries+1)) ;;
      *) echo "register failed: $body" >&2; return 1 ;;
    esac
  done
  echo "register kept getting 429; credential rate limit not clearing" >&2
  return 1
}

# completion <token> <model> <conversation_id> -> http code, body
completion() {
  local token="$1" model="$2" conv="${3:-}" extra="${4:-}"
  local body
  body=$(python3 -c '
import json,sys
m={"model":sys.argv[1],"stream":False,"messages":[{"role":"user","content":"hello there friend"}],
   "metadata":{"conversation_id":sys.argv[2]}}
print(json.dumps(m))' "$model" "$conv")
  curl -s -o /tmp/opencode/comp.json -w '%{http_code}' -X POST "$BASE/v1/chat/completions" \
    -H "Authorization: Bearer $token" -H 'Content-Type: application/json' \
    ${extra:+-H "$extra"} -d "$body"
}

STAMP="$(date +%s)-$$"

say "P1.1 - model allowlist closes the heavy-gate bypass"
A=$(register "p1a-$STAMP@t.local"); TOK_A="${A%%|*}"; UID_A="${A##*|}"
B=$(register "p1b-$STAMP@t.local"); TOK_B="${B%%|*}"; UID_B="${B##*|}"

# The aliases are the ones the gate prices; a base tag behind an alias would
# previously have bought identical heavy inference for free.
#
# A free account has no coins, so an advertised *heavy* model is correctly
# refused with 402 by the gate. What matters here is that it got past
# validation: 400 would mean the allowlist rejected it, 402 means the allowlist
# accepted it and the coin gate did the refusing.
CODE=$(completion "$TOK_A" storyweaver)
check "advertised heavy model passes validation (402 = gate, not 400)" "$CODE" "402"
CODE=$(completion "$TOK_A" lightweight)
check "advertised light model served" "$CODE" "200"
CODE=$(completion "$TOK_A" "HammerAI/mythomax-l2:latest")
check "unadvertised model refused" "$CODE" "400"
REASON=$(python3 -c '
import json
try: print(json.load(open("/tmp/opencode/comp.json"))["error"]["message"])
except Exception: print("")')
case "$REASON" in
  *"not available"*) ok "refusal names the model as unavailable" ;;
  *) bad "unexpected refusal message: '$REASON'" ;;
esac

say "P1.2 - coin earn is capped, not repeatable"
C1=$(curl -s -o /dev/null -w '%{http_code}' -X POST "$BASE/api/me/coins/earn" \
  -H "Authorization: Bearer $TOK_A" -H 'Content-Type: application/json' \
  -d '{"source":"streak"}')
check "first streak claim" "$C1" "200"
C2=$(curl -s -o /dev/null -w '%{http_code}' -X POST "$BASE/api/me/coins/earn" \
  -H "Authorization: Bearer $TOK_A" -H 'Content-Type: application/json' \
  -d '{"source":"streak"}')
check "second streak claim refused" "$C2" "409"
SHARE_OK=0
for i in 1 2 3 4 5 6; do
  code=$(curl -s -o /dev/null -w '%{http_code}' -X POST "$BASE/api/me/coins/earn" \
    -H "Authorization: Bearer $TOK_A" -H 'Content-Type: application/json' \
    -d '{"source":"share"}')
  [ "$code" = "200" ] && SHARE_OK=$((SHARE_OK+1))
done
check "share claims stop at the daily cap" "$SHARE_OK" "3"

say "P1.3 - a stranger cannot read a transcript by UUID"
CONV=$(curl -sf -X POST "$BASE/api/conversations" -H "Authorization: Bearer $TOK_A" \
  -H 'Content-Type: application/json' -d '{"title":"ownership"}' \
  | python3 -c 'import json,sys; print(json.load(sys.stdin)["id"])')
completion "$TOK_A" lightweight "$CONV" >/dev/null
check "owner reads their own messages" \
  "$(curl -s -o /dev/null -w '%{http_code}' "$BASE/api/conversations/$CONV/messages" -H "Authorization: Bearer $TOK_A")" "200"
check "stranger is refused (404, not 403)" \
  "$(curl -s -o /dev/null -w '%{http_code}' "$BASE/api/conversations/$CONV/messages" -H "Authorization: Bearer $TOK_B")" "404"

say "P1.4 - a stranger cannot append to a transcript"
CODE=$(completion "$TOK_B" lightweight "$CONV")
check "stranger's turn rejected" "$CODE" "404"
FOREIGN=$($PSQL -c "SELECT count(*) FROM messages m JOIN conversations c ON c.id=m.conversation_id WHERE c.id='$CONV' AND m.role='user'")
check "no foreign turn was written" "$FOREIGN" "1"

say "P1.6 - CORS is an explicit allowlist"
check "preflight from the tailnet origin" \
  "$(curl -s -o /dev/null -w '%{http_code}' -X OPTIONS "$BASE/api/me" -H "Origin: $ORIGIN" -H 'Access-Control-Request-Method: GET')" "204"
check "preflight from an unknown origin refused" \
  "$(curl -s -o /dev/null -w '%{http_code}' -X OPTIONS "$BASE/api/me" -H 'Origin: https://evil.example' -H 'Access-Control-Request-Method: GET')" "403"
ALLOW=$(curl -s -D- -o /dev/null -X OPTIONS "$BASE/api/me" -H "Origin: $ORIGIN" \
  -H 'Access-Control-Request-Method: GET' | tr -d '\r' | grep -i '^access-control-allow-origin:' | cut -d' ' -f2)
check "allow-origin echoes the request origin" "$ALLOW" "$ORIGIN"

say "P2.1 - character import is idempotent"
PAYLOAD='{"source":"local","character_card":{"name":"Test Import","description":"d","personality":"p","scenario":"s","first_mes":"g","tags":["a"],"content_rating":"unknown"},"imported_history":[]}'
I1=$(curl -sf -X POST "$BASE/api/characters/import" -H "Authorization: Bearer $TOK_A" \
  -H 'Content-Type: application/json' -d "$PAYLOAD")
CHAR1=$(echo "$I1" | python3 -c 'import json,sys; print(json.load(sys.stdin)["character"]["id"])')
I2=$(curl -sf -X POST "$BASE/api/characters/import" -H "Authorization: Bearer $TOK_A" \
  -H 'Content-Type: application/json' -d "$PAYLOAD")
CHAR2=$(echo "$I2" | python3 -c 'import json,sys; print(json.load(sys.stdin)["character"]["id"])')
check "re-import updates in place" "$CHAR1" "$CHAR2"
CNT=$($PSQL -c "SELECT count(*) FROM characters WHERE user_id='$UID_A' AND name='Test Import'")
check "exactly one character row" "$CNT" "1"
check "stranger sees none of it" \
  "$(curl -s "$BASE/api/characters" -H "Authorization: Bearer $TOK_B" | python3 -c 'import json,sys; print(len(json.load(sys.stdin)["characters"]))')" "0"

say "P2.2 - an imported transcript does not trigger N extraction passes"
HIST=$(python3 -c '
import json
print(json.dumps({
 "source":"local",
 "character_card":{"name":"Bulk Import","description":"d","first_mes":"g","content_rating":"unknown"},
 "imported_history":[{"role":"user" if i%2==0 else "assistant","content":f"turn {i} about a long conversation"} for i in range(60)]
}))')
BI=$(curl -sf -X POST "$BASE/api/characters/import" -H "Authorization: Bearer $TOK_A" \
  -H 'Content-Type: application/json' -d "$HIST")
B_CONV=$(echo "$BI" | python3 -c 'import json,sys; print(json.load(sys.stdin)["conversation_id"])')
check "60 messages imported" "$(echo "$BI" | python3 -c 'import json,sys; print(json.load(sys.stdin)["messages"])')" "60"
WM=$($PSQL -c "SELECT processed_messages FROM memory_state WHERE conversation_id='$B_CONV'")
check "watermark pre-seeded to the message count" "$WM" "60"
# The worker must consider it already processed, not due.
DUE=$(MEM_DB_URL="postgres:///platform?host=/run/postgresql&user=platform" \
  nix shell --impure --expr 'with import <nixpkgs> {}; python3.withPackages (ps: [ ps.psycopg ps.httpx ])' \
  -c python3 -c "
import sys; sys.path.insert(0,'$REPO/memory-worker')
import psycopg, worker
with psycopg.connect('$BASE'.replace('http://','') and 'postgres:///platform?host=/run/postgresql&user=platform') as c:
    print(sum(1 for r in worker.conversations_needing_work(c) if r[0]=='$B_CONV'))
" 2>/dev/null)
check "imported conversation is not immediately due" "$DUE" "0"

say "P5.1 - checkpoint lifecycle and grading"
DUE_CP=$(curl -s "$BASE/api/ad/checkpoint" -H "Authorization: Bearer $TOK_A" \
  | python3 -c 'import json,sys; print(json.load(sys.stdin)["due"])')
check "no checkpoint due on a fresh account" "$DUE_CP" "False"

# Force one so the lifecycle can be exercised deterministically. The insert and
# the read are separate psql calls: a multi-statement -c returns "INSERT 0 1"
# alongside the rows, which would end up in the id.
$PSQL -c "INSERT INTO ad_checkpoints (id,user_id,reward_coins,reward_turns)
          VALUES (gen_random_uuid(),'$UID_A',10,0) ON CONFLICT DO NOTHING" >/dev/null
CP=$($PSQL -c "SELECT id::text FROM ad_checkpoints WHERE user_id='$UID_A' AND state='due' LIMIT 1")
check "checkpoint id resolved" "$(printf '%s' "$CP" | grep -cE '^[0-9a-f-]{36}$')" "1"
check "checkpoint readable" "$(curl -s "$BASE/api/ad/checkpoint" -H "Authorization: Bearer $TOK_A" | python3 -c 'import json,sys; print(json.load(sys.stdin)["due"])')" "True"

# A tab-switcher must not be paid.
CODE=$(curl -s -o /dev/null -w '%{http_code}' -X POST "$BASE/api/ad/checkpoints/$CP/complete" \
  -H "Authorization: Bearer $TOK_A" -H 'Content-Type: application/json' \
  -d '{"tab_visible":false,"watch_ms":9000,"focus_ratio":0.9,"viewable_ratio":0.8,"viewable_seconds":3}')
check "background tab refused" "$CODE" "422"

# A genuine watch is paid, and pays exactly once.
BODY='{"tab_visible":true,"watch_ms":9000,"focus_ratio":0.9,"viewable_ratio":0.8,"viewable_seconds":3,"network":"mock","creative_id":"c1"}'
CODE=$(curl -s -o /tmp/opencode/cp.json -w '%{http_code}' -X POST "$BASE/api/ad/checkpoints/$CP/complete" \
  -H "Authorization: Bearer $TOK_A" -H 'Content-Type: application/json' -d "$BODY")
check "genuine watch paid" "$CODE" "200"
AWARDED=$(python3 -c 'import json; print(json.load(open("/tmp/opencode/cp.json"))["awarded"])')
check "reward is the configured amount" "$AWARDED" "10"

say "P5.2 - a checkpoint pays once, and reports one impression"
CODE=$(curl -s -o /dev/null -w '%{http_code}' -X POST "$BASE/api/ad/checkpoints/$CP/complete" \
  -H "Authorization: Bearer $TOK_A" -H 'Content-Type: application/json' -d "$BODY")
check "replayed completion refused" "$CODE" "409"
IMP=$($PSQL -c "SELECT count(*) FROM ad_impressions WHERE checkpoint_id='$CP'")
check "exactly one impression recorded" "$IMP" "1"
HIST_ROWS=$(curl -s "$BASE/api/me/ad-rewards" -H "Authorization: Bearer $TOK_A" \
  | python3 -c 'import json,sys; print(len(json.load(sys.stdin)["rewards"]))')
check "reward history lists it once" "$HIST_ROWS" "1"

say "P1.5 - credential endpoints are rate limited (last: it exhausts the bucket)"
LIMITED=""
for i in $(seq 1 45); do
  code=$(curl -s -o /dev/null -w '%{http_code}' -X POST "$BASE/api/auth/login" \
    -H 'Content-Type: application/json' -d '{"email":"nobody@t.local","password":"wrong-password-here"}')
  if [ "$code" = "429" ]; then LIMITED=yes; break; fi
done
check "repeated logins eventually 429" "$LIMITED" "yes"

say "Summary"
printf '  %d passed, %d failed\n\n' "$PASS_N" "$FAIL_N"
[ "$FAIL_N" -eq 0 ]
