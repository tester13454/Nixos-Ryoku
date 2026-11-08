#!/usr/bin/env bash
# dump-nix.sh — combine every .nix file in this repo into one .txt for sharing.
# Scrubs usernames and disk identifiers (<user>, <uuid>, <device> placeholders).
set -euo pipefail

REPO_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
USER_NAME="$(id -un)"
OUT="$REPO_DIR/nixos-dump.txt"

mapfile -t FILES < <(
  find "$REPO_DIR" -type f -name '*.nix' \
    -not -path '*/.git/*' -not -path '*/result/*' | sort
)

if (( ${#FILES[@]} == 0 )); then
  echo "no .nix files found in $REPO_DIR" >&2
  exit 1
fi

sanitize() {
  sed -E \
    -e "s|/home/${USER_NAME}|/home/<user>|g" \
    -e "s|\\b${USER_NAME}\\b|<user>|g" \
    -e 's#/dev/disk/by-(uuid|id)/[^"]+#/dev/disk/by-\1/<id>#g' \
    -e 's|\b[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}\b|<uuid>|g' \
    -e 's|\b[0-9A-F]{4}-[0-9A-F]{4}\b|<uuid>|g' \
    -e 's|\b[0-9A-Fa-f]{2}(:[0-9A-Fa-f]{2}){5}\b|<mac>|g' \
    -e 's#\b(nvme[0-9]+n[0-9]+(p[0-9]+)?|sd[a-z]+[0-9]*|vd[a-z]+[0-9]*|hd[a-z]+[0-9]+|mmcblk[0-9]+(p[0-9]+)?)\b#<device>#g'
}

{
  echo "================================================================================"
  echo " NixOS config dump"
  echo " generated: $(date -u '+%Y-%m-%d %H:%M UTC')"
  echo " files: ${#FILES[@]} (.nix only)"
  echo " scrubbed: <user> = username, <uuid>/<id> = disk ids, <device> = block devs, <mac> = hardware addresses"
  echo "================================================================================"
  echo
  echo "CONTENTS:"
  i=1
  for f in "${FILES[@]}"; do
    printf '%3d. %s\n' "$i" "${f#"$REPO_DIR"/}"
    ((i++))
  done
  echo

  for f in "${FILES[@]}"; do
    rel="${f#"$REPO_DIR"/}"
    echo
    echo "================================================================================"
    echo "FILE: $rel"
    echo "================================================================================"
    sanitize < "$f"
  done
} > "$OUT"

lines=$(wc -l < "$OUT")
size=$(du -h "$OUT" | cut -f1)
echo "wrote $OUT (${#FILES[@]} files, $lines lines, $size)"
