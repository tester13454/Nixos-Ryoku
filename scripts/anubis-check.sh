#!/usr/bin/env bash
# Empirical check of the Anubis policy in modules/platform-anubis.nix.
#
# Runs the real binary against the live platform and asserts the one property
# that matters: a non-browser client (SillyTavern's Node process) passes
# through, while a browser gets the proof-of-work challenge. Getting this
# backwards breaks every chat turn, so it is worth proving rather than assuming.
set -uo pipefail

A="${1:?usage: anubis-check.sh <anubis-binary>}"
DIR=/tmp/opencode/anubis-check
PORT=8099
rm -rf "$DIR"; mkdir -p "$DIR"

cat > "$DIR/policy.yaml" <<'EOF'
bots:
  - name: browser-clients
    user_agent_regex: "(?i:Mozilla)"
    action: CHALLENGE
    challenge:
      algorithm: fast
      difficulty: 2
  - name: allow-healthcheck
    user_agent_regex: "(?i:healthcheck|monitoring|uptime|kube-probe)"
    action: ALLOW
EOF
head -c 32 /dev/urandom | od -An -tx1 | tr -d ' \n' > "$DIR/key.hex"

setsid "$A/bin/anubis" \
  --bind="127.0.0.1:$PORT" --target=http://127.0.0.1:8088 \
  --policy-fname="$DIR/policy.yaml" --difficulty=2 \
  --cookie-expiration-time=24h \
  --ed25519-private-key-hex-file="$DIR/key.hex" \
  --jwt-restriction-header= --use-remote-address \
  --metrics-bind=127.0.0.1:0 --serve-robots-txt \
  </dev/null >"$DIR/log.txt" 2>&1 &
PID=$!
trap 'kill $PID 2>/dev/null' EXIT

for _ in $(seq 1 40); do
  ss -ltn 2>/dev/null | grep -q ":$PORT" && break
  sleep 0.25
done

if ! ss -ltn 2>/dev/null | grep -q ":$PORT"; then
  echo "anubis never bound to $PORT; log:"
  tail -5 "$DIR/log.txt"
  exit 1
fi

PASS_N=0; FAIL_N=0
ok()  { PASS_N=$((PASS_N+1)); printf '  PASS %s\n' "$*"; }
bad() { FAIL_N=$((FAIL_N+1)); printf '  FAIL %s\n' "$*"; }

# Node/CLI must be proxied through to the platform untouched.
CODE=$(curl -s -o "$DIR/node.txt" -w '%{http_code}' "http://127.0.0.1:$PORT/healthz" -A "node")
if [ "$CODE" = "200" ]; then ok "node client proxied to the platform ($CODE)"
else bad "node client got $CODE (want 200)"; head -c 200 "$DIR/node.txt"; echo; fi

# A browser must be challenged, not proxied.
CODE=$(curl -s -o "$DIR/browser.html" -w '%{http_code}' "http://127.0.0.1:$PORT/healthz" \
  -A "Mozilla/5.0 (X11; Linux x86_64)")
if grep -qi "not a bot\|challenge" "$DIR/browser.html"; then
  ok "browser challenged (status $CODE)"
else
  bad "browser was not challenged (status $CODE)"
fi

# The chat pipe specifically: this is what SillyTavern calls.
CODE=$(curl -s -o /dev/null -w '%{http_code}' -X POST "http://127.0.0.1:$PORT/v1/chat/completions" \
  -A "node" -H 'Content-Type: application/json' -d '{}')
if [ "$CODE" = "401" ]; then
  ok "node chat pipe reaches the platform and is refused on auth ($CODE), not challenged"
else
  bad "node chat pipe returned $CODE (want 401)"
fi

# No misconfiguration errors anywhere.
if grep -q "misconfiguration" "$DIR/log.txt"; then
  bad "anubis logged a misconfiguration error"
  grep -o '"err":"[^"]*"' "$DIR/log.txt" | sort -u | sed 's/^/       /'
else
  ok "no misconfiguration errors"
fi

printf '\n  %d passed, %d failed\n' "$PASS_N" "$FAIL_N"
[ "$FAIL_N" -eq 0 ]
