#!/usr/bin/env bash
set -euo pipefail

cd "$(dirname "$0")/.."

skipped=""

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
# GOFLAGS is forced empty: an ambient -tags (e.g. sqlite_fts5) rewrites build
# info and changes the bytes the digest pins.
GOFLAGS= CGO_ENABLED=0 go build -trimpath -buildvcs=false -o walsy-system1 ./cmd/walsy-system1

echo "== 4/10 go test -race =="
# The race detector needs cgo; do not inherit an ambient CGO_ENABLED=0.
CGO_ENABLED=1 go test -race -count=1 -timeout 60m ./...
# The root package test count, so the evidence file can carry the number a
# claim quotes instead of the claim counting test functions on its own.
echo "app test functions: $(grep -h '^func Test' internal/app/*_test.go | wc -l | tr -d ' ')"

echo "== 5/10 lrecon digest =="
# Opt-in: lrecon is a local walsyrea tool, so a fresh clone has no way to run it.
if [ "${WALSY_VERIFY_LRECON:-0}" != "1" ]; then
  skipped="$skipped 5"
  echo "SKIP 5/10: set WALSY_VERIFY_LRECON=1 (needs walsyrea lrecon or LRECON) to check the artifact digest"
else
  if [ -z "${LRECON:-}" ]; then
    LRECON="$(command -v lrecon || true)"
  fi
  if [ -z "$LRECON" ]; then
    echo "lrecon not found: install walsyrea lrecon or set LRECON" >&2
    exit 1
  fi
  RECON="${TMPDIR:-/tmp}/walsy_verify_lrecon.json"
  "$LRECON" --json ./walsy-system1 > "$RECON"
  got="$(go run ./scripts/recondigest "$RECON" | sed -n 's/^lrecon digest: //p' | head -1)"
  want="$(tr -d ' \n' < walsy-system1.digest.json | sed -n 's/.*"file_sha256":"\([0-9a-f]\{64\}\)".*/\1/p')"
  if [ -z "$want" ]; then
    echo "no file_sha256 in walsy-system1.digest.json" >&2
    exit 1
  fi
  if [ "$got" != "$want" ]; then
    echo "lrecon digest $got != manifest $want" >&2
    exit 1
  fi
  echo "lrecon digest: $got"
  echo "lrecon digest matches manifest"
fi

echo "== 6/10 non-ascii scan =="
files=()
for f in internal/app/*.go internal/app/web/* cmd/*/*.go scripts/*.go scripts/*/*.go; do
  [ -e "$f" ] || continue
  files+=("$f")
done
go run ./scripts/asciiscan "${files[@]}"

echo "== 7/10 subpackage vet =="
CGO_ENABLED=0 go vet ./scripts/...

echo "== 8/10 decision_items checksum =="
if command -v sha256sum >/dev/null 2>&1; then sha256sum -c decision_items.json.sha256.sig; else shasum -a 256 -c decision_items.json.sha256.sig; fi

echo "== 9/10 release gate =="
# Opt-in: the release gate needs RELEASE_APPROVAL, EVREN_API_KEY and a config
# m1_approval_owner, so a fresh clone cannot run it and must not pretend to.
if [ "${WALSY_VERIFY_RELEASE:-0}" != "1" ]; then
  skipped="$skipped 9"
  echo "SKIP 9/10: set WALSY_VERIFY_RELEASE=1 with RELEASE_APPROVAL, EVREN_API_KEY and a config m1_approval_owner (M1 approval is pending)"
else
  go run ./scripts/releasegate -so-final-complete 0.8
fi

echo "== 10/10 verdict =="
# Name the skips next to the verdict: a bare PASS read as 10/10 hid two
# opt-in stages that a fresh clone never runs.
count=0
for s in $skipped; do count=$((count+1)); done
if [ "$count" -gt 0 ]; then
  echo "PASS $((10 - count))/10, skipped:$skipped"
else
  echo "PASS 10/10"
fi
