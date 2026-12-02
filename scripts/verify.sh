#!/usr/bin/env bash
set -euo pipefail

cd "$(dirname "$0")/.."

echo "== 1/10 gofmt =="
unformatted="$(gofmt -l ./cmd ./internal ./scripts)"
if [ -n "$unformatted" ]; then
  echo "gofmt needed for:" >&2
  echo "$unformatted" >&2
  exit 1
fi

echo "== 2/10 go vet =="
CGO_ENABLED=0 go vet ./...

echo "== 3/10 go build =="
CGO_ENABLED=0 go build -trimpath -buildvcs=false -o walsy-system1 ./cmd/walsy-system1

echo "== 4/10 go test -race =="
# The race detector needs cgo; do not inherit an ambient CGO_ENABLED=0.
CGO_ENABLED=1 go test -race -count=1 ./...
# The root package test count, so the evidence file can carry the number a
# claim quotes instead of the claim counting test functions on its own.
echo "app test functions: $(grep -h '^func Test' internal/app/*_test.go | wc -l | tr -d ' ')"

echo "== 5/10 lrecon digest =="
if [ -z "${LRECON:-}" ]; then
  LRECON="$(command -v lrecon || true)"
fi
if [ -z "$LRECON" ]; then
  echo "lrecon not found: install walsyrea lrecon or set LRECON" >&2
  exit 1
fi
RECON="${TMPDIR:-/tmp}/walsy_verify_lrecon.json"
"$LRECON" --json ./walsy-system1 > "$RECON"
go run ./scripts/recondigest "$RECON"

echo "== 6/10 non-ascii scan =="
files=()
for f in internal/app/*.go internal/app/web/* cmd/*/*.go scripts/*.go scripts/*/*.go; do
  [ -e "$f" ] || continue
  files+=("$f")
done
go run ./scripts/asciiscan "${files[@]}"

echo "== 7/10 subpackage vet =="
CGO_ENABLED=0 go vet ./scripts/...

echo "== 8/10 decision_items signature =="
shasum -a 256 -c decision_items.json.sha256.sig

echo "== 9/10 release gate =="
go run ./scripts/releasegate -so-final-complete 0.8

echo "== 10/10 verdict =="
echo "PASS"
