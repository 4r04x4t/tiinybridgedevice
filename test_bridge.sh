#!/usr/bin/env bash
set -euo pipefail

BRIDGE_URL="${BRIDGE_URL:-http://127.0.0.1:11435/v1}"
TIINY_API_KEY="${TIINY_API_KEY:-}"
MODEL="${MODEL:-Qwen/Qwen3-Coder-Next}"

if [[ -z "$TIINY_API_KEY" ]] && command -v tiiny >/dev/null 2>&1; then
  TIINY_API_KEY="$(tiiny auth key 2>/dev/null | awk '/API Key:/ {print $3}' || true)"
fi

AUTH_HEADER=()
if [[ -n "$TIINY_API_KEY" ]]; then
  AUTH_HEADER=(-H "Authorization: Bearer ${TIINY_API_KEY}")
fi

echo "1) Health check"
curl -sS "${BRIDGE_URL%/v1}/health" | jq .

echo "2) GET /v1/models (normalized OpenAI ListModels)"
curl -sS "${BRIDGE_URL}/models" "${AUTH_HEADER[@]}" | jq '{object, count: (.data | length), first: .data[0]}'

echo "3) POST /v1/chat/completions (non-stream)"
curl -sS "${BRIDGE_URL}/chat/completions" \
  "${AUTH_HEADER[@]}" \
  -H "Content-Type: application/json" \
  -d "{\"model\":\"${MODEL}\",\"messages\":[{\"role\":\"user\",\"content\":\"Reply with exactly: OK\"}],\"stream\":false}" | jq '{id, model, content: .choices[0].message.content}'

echo "4) POST /v1/responses (non-stream via bridge adapter)"
curl -sS "${BRIDGE_URL}/responses" \
  "${AUTH_HEADER[@]}" \
  -H "Content-Type: application/json" \
  -d "{\"model\":\"${MODEL}\",\"input\":\"Reply with exactly: OK\",\"stream\":false}" | jq '{id, object, status, output_text}'

echo "5) POST /v1/responses (SSE streaming)"
curl -sS -N "${BRIDGE_URL}/responses" \
  "${AUTH_HEADER[@]}" \
  -H "Content-Type: application/json" \
  -d "{\"model\":\"${MODEL}\",\"input\":\"Say hi in 3 words\",\"stream\":true}" | head -n 20

