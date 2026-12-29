#!/usr/bin/env bash
set -euo pipefail
shard="${1:?shard number required}"
total="${2:?shard count required}"
[[ "$total" =~ ^[1-9][0-9]*$ ]]
if [[ "$shard" != all ]]; then
  [[ "$shard" =~ ^[1-9][0-9]*$ ]]
  (( shard <= total ))
fi
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
# Compile and link once. The main matrix runs full go vet separately.
go test -c -race -o "$tmp/ui.test" ./internal/ui
# go test normally runs from the package directory; preserve that behavior.
cd internal/ui
"$tmp/ui.test" -test.list '^(Test|Example|Fuzz)' > "$tmp/list"
names=$(LC_ALL=C grep -E '^(Test|Example|Fuzz)[[:alnum:]_]+$' "$tmp/list" | LC_ALL=C sort -u)
count=$(printf '%s\n' "$names" | wc -l | tr -d ' ')
(( count >= total ))
run_shard() {
  local shard="$1" selected pattern log
  local MODBUS_AI_SNAPSHOT="${MODBUS_AI_SNAPSHOT:-}"
  if [[ -n "$MODBUS_AI_SNAPSHOT" ]]; then
    if [[ "$mode" == all ]]; then MODBUS_AI_SNAPSHOT="$MODBUS_AI_SNAPSHOT/shard-$shard"; fi
    mkdir -p "$MODBUS_AI_SNAPSHOT"
    export MODBUS_AI_SNAPSHOT
  fi
  selected=$(printf '%s\n' "$names" | awk -v s="$shard" -v n="$total" '(NR-1)%n==s-1')
  test -n "$selected"
  pattern=$(printf '%s\n' "$selected" | paste -sd '|' -)
  echo "UI shard $shard/$total: $(printf '%s\n' "$selected" | wc -l | tr -d ' ') of $count tests"
  if [[ -n "${MODBUS_AI_SNAPSHOT:-}" ]]; then
    printf '%s\n' "$names" > "$MODBUS_AI_SNAPSHOT/all-tests.txt"
    printf '%s\n' "$selected" > "$MODBUS_AI_SNAPSHOT/shard-tests.txt"
    log="$MODBUS_AI_SNAPSHOT/test-timing.log"
  else
    log="$tmp/test-timing-$shard.log"
  fi
  # Keep actual execution mandatory and capture individual timings, even on failure.
  # pipefail ensures a failed test process cannot be hidden by tee.
  "$tmp/ui.test" -test.count=1 -test.timeout=25m -test.paniconexit0 -test.v -test.run "^($pattern)$" | tee "$log"
}

mode=$shard
if [[ "$mode" != all ]]; then
  run_shard "$shard"
  exit 0
fi
# Two independent processes per wave. Report every failure, including the
# first in each pair, and preserve per-shard screenshots and timing logs.
status=0
for ((i=1; i<=total; i+=2)); do
  run_shard "$i" &
  first=$!
  if (( i < total )); then
    run_shard "$((i+1))" &
    second=$!
    wait "$second" || status=1
  fi
  wait "$first" || status=1
done
exit "$status"
