#!/usr/bin/env bash
set -euo pipefail

cd "$(dirname "$0")/.."
mkdir -p .audit
LOG=.audit/loop-verify.log
: > "$LOG"

run() {
  echo "== $1 ==" | tee -a "$LOG"
  shift
  "$@" >>"$LOG" 2>&1 || {
    tail -80 "$LOG" >&2
    exit 1
  }
}

run "gofmt" bash -c 'test -z "$(gofmt -l ./cmd ./internal ./scripts)"'
run "bash syntax" bash -n scripts/verify.sh
run "vet" env CGO_ENABLED=0 go vet ./...

for round in 1 2; do
  run "round $round plain tests" env CGO_ENABLED=0 go test -count=1 ./...
  run "round $round loop and e2e tests" env CGO_ENABLED=0 go test -count=1 -run 'LoopSim|LoopE2E|LoopTransport|LoopGuard|LoopCache|LoopHotpath|E2E' ./internal/app
  run "round $round scripts/verify.sh" bash scripts/verify.sh
done

echo "LOOP VERIFY OK" | tee -a "$LOG"
