#!/usr/bin/env bash
set -euo pipefail

# The verdict line is printed by this script, not by the caller: the release
# gate refuses a transcript whose EXIT line it cannot check.
trap 'echo "EXIT=$?"' EXIT

# Stage 4 counts grep output; a missing tool would turn that count into an
# error that reads as "0 test functions" while the script carries on. find
# feeds stage 6's source list, so its failure must not shrink the scan.
for t in go gofmt grep wc tr dirname find; do
  command -v "$t" >/dev/null 2>&1 || { echo "verify: missing required tool: $t" >&2; exit 1; }
done

cd "$(dirname "$0")/.."

skipped=""

echo "== 1/10 gofmt =="
./scripts/collect-tests.sh --check
unformatted="$(gofmt -l ./cmd ./internal ./scripts)"
if [ -n "$unformatted" ]; then
  echo "gofmt needed for:" >&2
  echo "$unformatted" >&2
  exit 1
fi

echo "== 2/10 go vet =="
CGO_ENABLED=0 go vet ./...

echo "== 3/10 go build =="
# An ambient -tags (e.g. sqlite_fts5) rewrites build info and changes the bytes
# the digest pins. Empty GOFLAGS does not clear a go env -w value, so force an
# empty tag set here.
# Verification must not overwrite the shipped walsy-system1 artifact: its
# sha256 is pinned by walsy-system1.digest.json and the K13 evidence.
build_bin="$(mktemp "${TMPDIR:-/tmp}/walsy-system1-build.XXXXXX")"
GOFLAGS='-tags=' CGO_ENABLED=0 go build -trimpath -buildvcs=false -o "$build_bin" ./cmd/walsy-system1
rm -f "$build_bin"

echo "== 4/10 go test -race =="
# The race detector needs cgo; do not inherit an ambient CGO_ENABLED=0. Stage 3
# pins the tag set, so these do too: an ambient -tags would test a different
# file set than the binary just built.
CGO_ENABLED=1 GOFLAGS='-tags=' go test -race -count=1 -timeout 60m ./...
GOFLAGS='-tags=' go test -tags archive ./internal/app -count=1
# The root package test count, so the evidence file can carry the number a
# claim quotes instead of the claim counting test functions on its own.
app_tests="$(grep -h '^func Test' internal/app/*_test.go | wc -l | tr -d ' ')"
case "$app_tests" in
  ''|*[!0-9]*) echo "invalid app test function count: $app_tests" >&2; exit 1 ;;
esac
echo "app test functions: $app_tests"
echo "inputs sha256: $(go run ./scripts/releasegate -app-input-digest)"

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
  # Any lrecon binary could print a made-up digest, so require the caller to pin
  # the exact tool it trusts.
  if [ -z "${LRECON_SHA256:-}" ]; then
    echo "LRECON_SHA256 must pin the lrecon binary (any lrecon can print a fake digest)" >&2
    exit 1
  fi
  if command -v sha256sum >/dev/null 2>&1; then
    lrecon_sum="$(sha256sum "$LRECON" | cut -d' ' -f1)"
  else
    lrecon_sum="$(shasum -a 256 "$LRECON" | cut -d' ' -f1)"
  fi
  if [ "$lrecon_sum" != "$LRECON_SHA256" ]; then
    echo "lrecon binary sha256 $lrecon_sum != pinned LRECON_SHA256 $LRECON_SHA256" >&2
    exit 1
  fi
  # A predictable path lets a planted symlink capture the write and race a
  # crafted report past recondigest.
  RECON="$(mktemp "${TMPDIR:-/tmp}/walsy_verify_lrecon.XXXXXX")"
  # Digest the build stage 3 just made, not whatever sits at the repo root: a
  # leftover artifact from an earlier build would pass for the wrong bytes.
  lrecon_bin="$(mktemp "${TMPDIR:-/tmp}/walsy-system1-lrecon.XXXXXX")"
  GOFLAGS='-tags=' CGO_ENABLED=0 go build -trimpath -buildvcs=false -o "$lrecon_bin" ./cmd/walsy-system1
  "$LRECON" --json "$lrecon_bin" > "$RECON"
  rm -f "$lrecon_bin"
  report="$(go run ./scripts/recondigest "$RECON")"
  rm -f "$RECON"
  got="$(printf '%s\n' "$report" | sed -n 's/^lrecon digest: //p' | head -1)"
  kind="$(printf '%s\n' "$report" | sed -n 's/^lrecon kind: //p' | head -1)"
  want="$(go run ./scripts/recondigest --manifest walsy-system1.digest.json)"
  if [ "$got" != "$want" ]; then
    echo "lrecon digest $got != manifest $want" >&2
    exit 1
  fi
  echo "lrecon digest: $got"
  echo "lrecon kind: $kind"
  echo "lrecon digest matches manifest"
fi

echo "== 6/10 non-ascii scan =="
scripts_go_files=()
while IFS= read -r -d '' f; do
  scripts_go_files+=("$f")
done < <(find -L scripts -type f -name '*.go' -print0)
files=()
for f in internal/app/*.go internal/app/web/* cmd/*/*.go "${scripts_go_files[@]}"; do
  [ -e "$f" ] || { echo "scan source missing: $f" >&2; exit 1; }
  files+=("$f")
done
go run ./scripts/asciiscan "${files[@]}"

echo "== 7/10 subpackage vet =="
# Same tag pin as stages 3 and 4: vet must see the files the build sees.
CGO_ENABLED=0 GOFLAGS='-tags=' go vet ./scripts/...

echo "== 8/10 decision_items checksum =="
if command -v sha256sum >/dev/null 2>&1; then sha256sum -c decision_items.json.sha256.sig; else shasum -a 256 -c decision_items.json.sha256.sig; fi
# Read-only pin check: it cannot rewrite evidence and fails only when a clean
# tree's claim text no longer matches the recorded finalgate pin.
./scripts/evidence-refresh.sh

echo "== 9/10 release gate =="
# Opt-in: the release gate needs RELEASE_APPROVAL, a config m1_approval_owner,
# m1_approval_tag and m1_approval_digest. The compiled default endpoint also
# needs EVREN_API_KEY; a validated WALSY_SO_ENDPOINT override is keyless.
if [ "${WALSY_VERIFY_RELEASE:-0}" != "1" ]; then
  skipped="$skipped 9"
  echo "SKIP 9/10: set WALSY_VERIFY_RELEASE=1 with RELEASE_APPROVAL and a config m1_approval_owner (compiled default endpoint also needs EVREN_API_KEY; validated override is keyless; M1 approval is pending)"
else
  go run ./scripts/releasegate -so-final-complete 0.8
fi

echo "== 10/10 verdict =="
# Name the skips next to the verdict: a bare PASS read as 10/10 hid two
# opt-in stages that a fresh clone never runs.
# The denominator is every stage that ran, the verdict stage included, so
# PASS 8/10 with two skips means eight of ten stages passed, not eight checks:
# verifykit.VerifyVerdict enforces passed+skips == 10 as an identity.
count=0
for s in $skipped; do count=$((count+1)); done
if [ "$count" -gt 0 ]; then
  echo "PASS $((10 - count))/10, skipped: $skipped"
else
  echo "PASS 10/10"
fi
