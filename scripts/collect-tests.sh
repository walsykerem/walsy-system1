#!/usr/bin/env bash
set -euo pipefail

for t in dirname find mktemp; do
  command -v "$t" >/dev/null 2>&1 || { echo "collect-tests: missing required tool: $t" >&2; exit 1; }
done

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
dest="$root/tests/testdata"
check=0
[ "${1:-}" = "--check" ] && check=1

rel_link() {
  local rel="$1" dir="${1%/*}" ups=""
  if [ "$dir" != "$rel" ]; then
    local part
    IFS='/' read -r -a parts <<<"$dir"
    for part in "${parts[@]}"; do ups="../$ups"; done
  fi
  printf '%s' "${ups}tests/testdata/$rel"
}

list="$(mktemp)"
scan="$(mktemp)"
trap 'rm -f "$list" "$scan"' EXIT
if ! find "$root" -name '*_test.go' -not -path "$root/.git/*" -not -path "$dest/*" -print0 > "$list"; then
  echo "test layout: find failed" >&2
  exit 1
fi

while IFS= read -r -d '' src; do
  rel="${src#"$root"/}"
  target="$dest/$rel"
  link="$(rel_link "$rel")"
  if [ -L "$src" ]; then
    [ "$(readlink "$src")" = "$link" ] || { echo "test layout: wrong symlink: $rel" >&2; exit 1; }
    [ -f "$target" ] || { echo "test layout: missing target: $rel" >&2; exit 1; }
    continue
  fi
  if [ "$check" -eq 1 ]; then
    echo "test layout: real test file outside tests/testdata: $rel" >&2
    exit 1
  fi
  mkdir -p "$(dirname "$target")"
  mv "$src" "$target"
  ln -s "$link" "$src"
done < "$list"

if [ "$check" -eq 1 ]; then
  if ! find "$dest" -name '*_test.go' -print0 > "$scan"; then
    echo "test layout: find failed" >&2
    exit 1
  fi
  while IFS= read -r -d '' target; do
    rel="${target#"$dest"/}"
    src="$root/$rel"
    link="$(rel_link "$rel")"
    if [ ! -L "$src" ] || [ "$(readlink "$src")" != "$link" ]; then
      echo "test layout: orphan test file in tests/testdata: $rel" >&2
      exit 1
    fi
  done < "$scan"
fi
