#!/usr/bin/env bash
set -euo pipefail

cd "$(dirname "$0")"

# Load .env if present, without overriding variables already set by the caller
if [ -f .env ]; then
  while IFS= read -r line || [ -n "$line" ]; do
    line="${line%$'\r'}"
    case "$line" in
      ''|\#*) continue ;;
    esac
    key="${line%%=*}"
    val="${line#*=}"
    key="$(printf '%s' "$key" | sed 's/^[[:space:]]*//;s/[[:space:]]*$//')"
    [ -z "$key" ] && continue
    case "$val" in
      \"*\") val="${val#\"}"; val="${val%\"}" ;;
      \'*\') val="${val#\'}"; val="${val%\'}" ;;
    esac
    if ! declare -p "$key" >/dev/null 2>&1; then
      export "$key=$val"
    fi
  done < .env
fi

PORT="${PORT:-8080}"
WEB_PORT="${WEB_PORT:-3000}"
export PORT WEB_PORT
export NEXT_PUBLIC_API_BASE="${NEXT_PUBLIC_API_BASE:-http://localhost:${PORT}}"
export NEXT_PUBLIC_WS_BASE="${NEXT_PUBLIC_WS_BASE:-ws://localhost:${PORT}/ws}"

mkdir -p bin
go build -o bin/server ./cmd/server

./bin/server &
SERVER_PID=$!
cleanup() {
  kill "$SERVER_PID" 2>/dev/null || true
  wait "$SERVER_PID" 2>/dev/null || true
}
trap cleanup EXIT INT TERM

cd web
if [ ! -d node_modules ]; then
  npm install
fi

echo "Server: http://localhost:${PORT}/healthz"
echo "Web:    http://localhost:${WEB_PORT}"
npm run dev -- -p "$WEB_PORT"
