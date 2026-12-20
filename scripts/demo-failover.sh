#!/usr/bin/env bash
# Run from a checkout with Bash, Docker Compose, curl and jq.
set -euo pipefail
cd "$(dirname "$0")/.."
project="inference-demo-$(date +%s)-$$"
export GATEWAY_PORT=0 HEARTBEAT_TIMEOUT=5s COMPOSE_PROFILES=''
compose() { docker compose -p "$project" -f compose.yaml -f deploy/demo.yaml "$@"; }
trap 'compose down --volumes --rmi local' EXIT
compose up --build -d gateway mock mock-second
origin="http://$(compose port gateway 8080)"
registry() { curl -fsS --max-time 2 "$origin/internal/v1/workers"; }
await_state() {
  for ((i=0; i<60; i++)); do
    if registry | jq -e --arg state "$1" '(.ready == (if $state == "READY" then 2 else 1 end)) and any(.workers[]?; .id == "worker-2" and .state == $state)' >/dev/null; then return; fi
    sleep 0.25
  done
  echo "Timed out waiting for worker-2: $1" >&2; return 1
}
chat() { curl -fsS --max-time 10 "$origin/v1/chat/completions" -H 'Content-Type: application/json' -d '{"model":"mock","messages":[{"role":"user","content":"demo"}]}' | jq -er '.choices[0].message.content'; }
snapshot() { registry | jq -c '[.workers[] | {id,state,in_flight}]'; curl -fsS "$origin/metrics" | grep '^inference_worker_seconds_count'; }
await_state READY
chat; chat; snapshot
compose kill mock-second
await_state UNHEALTHY
chat; chat; snapshot
compose start mock-second
await_state READY
chat; chat; snapshot
