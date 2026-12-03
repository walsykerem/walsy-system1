#!/usr/bin/env bash
set -euo pipefail

cd "$(dirname "$0")/.."

# audit.jsonl is exercised only through tests that set HOME to their own TempDir.
# This script never reads or writes the real audit file; HOME is redirected.
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT

export HOME="$tmp"
export CGO_ENABLED=0
export GOCACHE="${GOCACHE:-$tmp/gocache}"

# -run exits 0 when nothing matches, so a renamed test would silently pass.
# Capture the log, then require five top-level PASS lines. Subtest PASS lines
# are indented, so anchoring at column 0 stops one test's subtests from
# standing in for another test's missing name.
# Anchored: an unanchored alternative matches a lookalike name such as
# TestAuditRotatesAtCapV2, so a renamed test could still reach the PASS count.
if ! out="$(go test -count=1 -v -run '^(TestRelayLogRecordsOutcomeWithoutPayload|TestBridgeLogsBothDirections|TestAuditRotatesAtCap|TestItem2APILogsFromAuditJSONL|TestLogsSheetRendersRecordedCall)$' ./internal/app 2>&1)"; then
	printf '%s\n' "$out"
	echo "checker-audit: go test failed" >&2
	exit 1
fi
printf '%s\n' "$out"
passes="$(printf '%s\n' "$out" | grep -c '^--- PASS: Test' || true)"
# `grep -c` prints nothing when grep is missing or fails; `[ "" -lt 5 ]` errors
# inside `if`, so the script would fall through to AUDIT-OK with zero passes.
case "$passes" in
'' | *[!0-9]*)
	echo "checker-audit: could not count passing tests" >&2
	exit 1
	;;
esac
if [ "$passes" -lt 5 ]; then
	echo "checker-audit: expected 5 named tests to pass, saw $passes" >&2
	exit 1
fi

echo AUDIT-OK
