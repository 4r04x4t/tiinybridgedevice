#!/usr/bin/env bash
set -euo pipefail
# Host-side helper for sharded GGUF repos (never run on the 24.9 MB OpenWrt router).
# Uses only curl + awk/grep + llama-gguf-split + tiiny-bridge (shell tools only).
# Usage: ./scripts/gguf-merge-import.sh <owner/repo> [quant-substring] [bridge_url]
REPO="${1:?usage: $0 <owner/repo> [quant] [bridge_url]}"
QUANT="${2:-Q4_K_M}"
BRIDGE_URL="${3:-http://192.168.1.1:11435}"
WORKDIR="$(mktemp -d)"
trap 'rm -rf "$WORKDIR"' EXIT

echo "Fetching shard list for $REPO ($QUANT)..."
FILES="$(curl -fsSL "https://huggingface.co/api/models/$REPO" \
  | grep -oE '"rfilename":"[^"]+\.gguf"' \
  | sed -E 's/^"rfilename":"([^"]+)"$/\1/' \
  | grep -i "$QUANT" \
  | sort -u)"

if [ -z "$FILES" ]; then
  echo "No GGUF files matching $QUANT in $REPO" >&2
  exit 1
fi

for fn in $FILES; do
  echo "Downloading $fn..."
  curl -fL "https://huggingface.co/$REPO/resolve/main/$fn" -o "$WORKDIR/$(basename "$fn")"
done

FIRST="$(ls "$WORKDIR"/*-00001-of-*.gguf | head -n1)"
MERGED="$WORKDIR/merged.gguf"
llama-gguf-split --merge "$FIRST" "$MERGED"
NAME="hf.co/${REPO}:${QUANT}"
tiiny-bridge --cli --url "$BRIDGE_URL" hf-upload "$MERGED" "$NAME"
