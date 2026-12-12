#!/usr/bin/env bash
set -euo pipefail

root=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
app_dir="$root/internal/app"
tag='//go:build archive'

# These files define helpers used by untagged tests. Keep them in the default build.
keep_default=(
  sim_f1_f2_test.go
  sim_f5_f6_test.go
  sim_fa1_fa2_test.go
  sim_fa7_fa8_test.go
  sim_fa9_fa10_test.go
  sim_ff1_yc5_test.go
  sim_gap_pool_test.go
  sim_m2_m3_test.go
  sim_q1_q2_test.go
  sim_receipt_rotation_test.go
  sim_write_failed_teardown_test.go
)

changed=0
while IFS= read -r file; do
  base=${file##*/}
  keep=0
  for name in "${keep_default[@]}"; do
    if [ "$base" = "$name" ]; then keep=1; break; fi
  done
  if [ "$keep" -eq 1 ]; then
    if [ "$(head -n 1 "$file" | tr -d '\r')" = "$tag" ]; then
      tail -n +3 "$file" > "$file.tmp" && mv "$file.tmp" "$file"
      printf 'kept in default build %s\n' "${file#"$root"/}"
    fi
    continue
  fi
  if [ "$(head -n 1 "$file" | tr -d '\r')" = "$tag" ]; then
    continue
  fi

  tmp=$(mktemp "${file}.archive.XXXXXX")
  {
    printf '%s\n\n' "$tag"
    cat "$file"
  } > "$tmp"
  cat "$tmp" > "$file"
  rm -f "$tmp"

  changed=$((changed + 1))
  printf 'tagged %s\n' "${file#"$root"/}"
done < <(find "$app_dir" -maxdepth 1 -type f \( -name 'sim_*_test.go' -o -name 'fix*_test.go' \) -print | LC_ALL=C sort)

printf 'changed=%d\n' "$changed"
