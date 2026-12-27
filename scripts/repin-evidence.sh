#!/usr/bin/env bash
# One-shot evidence repin: wait for any running verify.sh, then rescore once on a
# frozen tree. The evidence files are their own inputs, so the writers must not overlap.
set -uo pipefail
cd "$(dirname "$0")/.."

while pgrep -f 'bash scripts/verify.sh' >/dev/null 2>&1; do sleep 10; done
sleep 3

go run ./scripts/finalgate > /tmp/fg-final.txt 2>&1
rc=$?
echo "FINALGATE_EXIT=$rc" >> /tmp/fg-final.txt

if grep -q '^VERDICT' /tmp/fg-final.txt; then
  awk '/^VERDICT/{print; exit} {print}' /tmp/fg-final.txt \
    > scripts/finalgate/evidence/FINALGATE-CURRENT.txt
fi

go run ./scripts/verifykit/cmd/evidencecheck >> /tmp/fg-final.txt 2>&1
rc=$?
echo "EVIDENCECHECK_EXIT=$rc" >> /tmp/fg-final.txt
