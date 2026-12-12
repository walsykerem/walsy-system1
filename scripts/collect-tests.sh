#!/usr/bin/env bash
set -euo pipefail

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
done < <(find "$root" -name '*_test.go' -not -path "$root/.git/*" -not -path "$dest/*" -print0)
