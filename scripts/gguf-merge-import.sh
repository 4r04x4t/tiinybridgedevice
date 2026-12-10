#!/usr/bin/env bash
set -euo pipefail
# Host-side helper for sharded GGUF repos (never run on the 24.9 MB OpenWrt router).
# Uses only curl + awk/grep + llama-gguf-split (shell tools only).
# It downloads the shards and merges them into one file. It does NOT import
# the result: the bridge has no upload path for local GGUF files, so publish
# the merged file as a single-file GGUF repository and pull that one.
# Usage: ./scripts/gguf-merge-import.sh <owner/repo> [quant-substring] [output.gguf]
REPO="${1:?usage: $0 <owner/repo> [quant] [output.gguf]}"
QUANT="${2:-Q4_K_M}"
OUT="${3:-$PWD/$(printf '%s' "$REPO" | tr '/' '_')-$QUANT.gguf}"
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

# One file name per line: read them whole, so a name with spaces or glob characters is
# neither split nor expanded by the shell.
while IFS= read -r fn; do
  [ -n "$fn" ] || continue
  echo "Downloading $fn..."
  curl -fL "https://huggingface.co/$REPO/resolve/main/$fn" -o "$WORKDIR/$(basename -- "$fn")"
done <<< "$FILES"

FIRST=""
for candidate in "$WORKDIR"/*-00001-of-*.gguf; do
  if [ -f "$candidate" ]; then
    FIRST="$candidate"
    break
  fi
done
if [ -z "$FIRST" ]; then
  echo "No first shard (*-00001-of-*.gguf) was downloaded for $QUANT" >&2
  exit 1
fi
llama-gguf-split --merge "$FIRST" "$OUT"
echo "Merged GGUF written to $OUT"
echo "Not imported: publish it as a single-file GGUF repository, then run" >&2
echo "  tiiny-bridge --cli hf-pull hf.co/<owner>/<repo>" >&2
