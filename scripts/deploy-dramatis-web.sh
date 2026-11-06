#!/usr/bin/env bash
# Deploy the Dramatis web client: build, secret-scan, install, activate.
#
# Usage: scripts/deploy-dramatis-web.sh [--no-restart]
#
# The build bakes VITE_HOST/VITE_API_URL from the environment (defaults suit
# this host). The install is atomic: a new versioned directory plus a symlink
# swap, with the previous tree kept for one rollback.
set -euo pipefail

UI_REPO="${UI_REPO:-$HOME/Projects/character-platform-ui}"
INSTALL_ROOT="${INSTALL_ROOT:-/var/lib/dramatis}"
VITE_HOST="${VITE_HOST:-nixos.unicorn-mixolydian.ts.net}"
# The API URL must be absolute: the client's HTTP layer builds requests with
# new URL(base + path), which throws on a relative base.
VITE_API_URL="${VITE_API_URL:-https://$VITE_HOST/api/stoat}"
# AdSense. The publisher id is public by design -- it ships in the page source
# and is not a secret. VITE_ADSENSE_SLOT is only needed for a manually placed
# unit; leave it empty to run auto ads off the loader alone.
VITE_ADSENSE_CLIENT="${VITE_ADSENSE_CLIENT:-ca-pub-7648561853621540}"
VITE_ADSENSE_SLOT="${VITE_ADSENSE_SLOT:-}"
RESTART=1
if [ "${1:-}" = "--no-restart" ]; then RESTART=0; fi

cd "$UI_REPO"
UI_REV="$(git rev-parse --short HEAD 2>/dev/null || echo no-vcs)-dirty-$(git status --short 2>/dev/null | wc -l)"

# The repo pins packageManager to a pnpm 11 build, which pnpm 12 would satisfy by
# fetching its own copy into ~/.local/share/pnpm. That copy is dynamically linked
# and cannot execute on NixOS without the stub loader, so the build died before it
# started. The Nix pnpm on PATH is a working store build, so use this one instead
# of downloading a second.
export npm_config_manage_package_manager_versions=false

echo "==> building client (rev $UI_REV)"
pnpm --filter stoat.js build
pnpm --filter solid-livekit-components build
# Extract before compiling.
#
# `lingui compile` only reads what is already in the .po files, so any string
# added since the last extract is simply absent from the catalog. The macro then
# falls back to rendering the *message id*, and the UI shows things like
# "r_M22oYn7kld" where a label should be. The page still builds and still passes
# every check -- the strings are only wrong on screen -- which is why this was
# easy to miss. Extraction has to be part of the deploy, not a thing someone
# remembers to run after writing UI.
pnpm --filter client exec lingui extract --overwrite
# A catalog that fails to *compile* does not stop the build: lingui reports it and
# carries on, so the locale silently falls back to English for every string it
# held. Three locales had been shipping that way -- Arabic, Swedish and Albanian
# -- because a translator had localised the ICU *keywords* (`plural` written in
# Arabic, `flertal` for Swedish), which ICU does not allow. Nothing failed, no
# test noticed, and the only symptom was untranslated text in three languages.
#
# `--strict` is not the fix: it also fails on *missing* translations, and most
# locales are incomplete, so it would make the deploy impossible. The precise
# signal is the "Compilation error for" line, which is what actually means a
# catalog cannot be built -- as opposed to merely being unfinished.
LINGUI_LOG="$(mktemp)"
pnpm --filter client exec lingui compile --typescript 2>&1 | tee "$LINGUI_LOG"
if grep -q "Compilation error for" "$LINGUI_LOG"; then
  echo "==> refusing to deploy: a translation catalog does not compile"
  grep -B 2 "Compilation error for" "$LINGUI_LOG" | head -40
  rm -f "$LINGUI_LOG"
  exit 1
fi
rm -f "$LINGUI_LOG"
# A bare `lingui compile` (no --typescript) also drops a CommonJS messages.js
# beside every catalog. Vite resolves .js ahead of .ts, so those stale files
# shadow the generated modules and the build dies on "messages is not
# exported". Drop them rather than let one poison a later build.
find packages/client/components/i18n/catalogs -name 'messages.js' -delete
pnpm --filter client exec node scripts/copyAssets.mjs
pnpm --filter client exec panda codegen
VITE_HOST="$VITE_HOST" VITE_API_URL="$VITE_API_URL" \
  VITE_ADSENSE_CLIENT="$VITE_ADSENSE_CLIENT" VITE_ADSENSE_SLOT="$VITE_ADSENSE_SLOT" \
  pnpm --filter client exec vite build

DIST="packages/client/dist"
echo "==> secret-scanning $DIST"
SCAN_FAIL=0
check() { # <pattern> <label>
  if grep -rIl "$1" "$DIST" 2>/dev/null | grep -q .; then
    echo "SCAN FAIL: $2"
    SCAN_FAIL=1
  fi
}
check "stoatinternal\.com" "private Stoat infra URL"
check "127\.0\.0\.1:809\|localhost:809\|:11434" "internal service URL"
check "PLATFORM_TOKEN_SECRET\|sk-ant-\|ghp_" "secret pattern"
if grep -rl "\.map$" "$DIST"/assets/*.js 2>/dev/null | grep -q .; then
  echo "SCAN FAIL: source maps referenced by bundles"
  SCAN_FAIL=1
fi
if find "$DIST" -name "*.js.map" | grep -q .; then
  echo "SCAN FAIL: source map files shipped"
  SCAN_FAIL=1
fi
[ "$SCAN_FAIL" -eq 0 ] || { echo "secret scan failed"; exit 1; }
echo "    scan clean"

# This script is invoked under sudo, so the build runs as root and leaves dist
# root-owned. That silently breaks the next local `vite build` -- vite cannot
# clear its own outDir -- and the failure looks like an unrelated bundling error.
# Hand the tree back to whoever invoked sudo.
if [ -n "${SUDO_USER:-}" ]; then
  chown -R "$SUDO_USER" "$DIST" 2>/dev/null || true
fi

HASH="$(find "$DIST" -type f | sort | xargs sha256sum | sha256sum | cut -c1-16)"
DEST="$INSTALL_ROOT/dist-$HASH"
echo "==> installing $DEST"
sudo mkdir -p "$INSTALL_ROOT"
if [ ! -d "$DEST" ]; then
  sudo cp -r "$DIST" "$DEST"
fi
echo "$UI_REV $HASH $(date -u +%FT%TZ)" | sudo tee "$DEST/.deploy-manifest" >/dev/null
PREV="$(readlink "$INSTALL_ROOT/dist" 2>/dev/null || true)"
sudo ln -sfn "$DEST" "$INSTALL_ROOT/dist"
echo "$PREV" | sudo tee "$INSTALL_ROOT/.previous" >/dev/null
echo "    active: $(readlink "$INSTALL_ROOT/dist") (was ${PREV:-none})"

if [ "$RESTART" -eq 1 ]; then
  echo "==> restarting platform"
  sudo systemctl restart platform
  sleep 2
  curl -sf http://127.0.0.1:8088/healthz >/dev/null && echo "    platform healthy"
  curl -sf http://127.0.0.1:8088/ -o /dev/null -w "    webapp %{http_code}\n"
fi
