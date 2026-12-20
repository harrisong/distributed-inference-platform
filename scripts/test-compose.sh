#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
# Unique project and Docker-assigned port keep development containers untouched.
project="inference-test-$(date +%s)-$$"
export GATEWAY_PORT=0 HEARTBEAT_TIMEOUT=5s COMPOSE_PROFILES=''
compose() { docker compose -f compose.yaml -p "$project" "$@"; }
cleanup() {
  local status=$?
  if (( status != 0 )); then compose logs --tail 50 >&2 || true; fi
  compose down --volumes --rmi local
}
trap cleanup EXIT
compose up --build -d gateway mock
origin="http://$(compose port gateway 8080)"
await_state() {
  for ((attempt=0; attempt<40; attempt++)); do
    if curl -fsS --max-time 2 "$origin/internal/v1/workers" | jq -e --arg state "$1" '.workers[]? | select(.id=="worker-1" and .state==$state)' >/dev/null; then return; fi
    sleep 0.5
  done
  echo "worker did not reach $1" >&2; return 1
}
chat() {
  curl --max-time 10 -sS -H 'Content-Type: application/json' -d '{"model":"mock","messages":[{"role":"user","content":"hello"}]}' "$@" "$origin/v1/chat/completions"
}
await_state READY
chat -f | jq -e '.choices[0].message.content == "mock: hello"' >/dev/null
compose pause mock
await_state UNHEALTHY
test "$(chat -o /dev/null -w '%{http_code}')" = 503
compose unpause mock
await_state READY
chat -f | jq -e '.choices[0].message.content == "mock: hello"' >/dev/null
curl -fsS -X POST "$origin/internal/v1/workers/worker-1/drain"
await_state STOPPED
test "$(chat -o /dev/null -w '%{http_code}')" = 503
echo 'Compose smoke, heartbeat failure, recovery and drain passed.'
