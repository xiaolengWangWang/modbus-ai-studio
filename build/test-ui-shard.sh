#!/usr/bin/env bash
set -euo pipefail
shard="${1:?shard number required}"
total="${2:?shard count required}"
[[ "$shard" =~ ^[1-9][0-9]*$ && "$total" =~ ^[1-9][0-9]*$ ]]
(( shard <= total ))
list=$(mktemp)
trap 'rm -f "$list"' EXIT
go test -race -list '^(Test|Example|Fuzz)' ./internal/ui > "$list"
names=$(grep -E '^(Test|Example|Fuzz)[^[:space:]]*$' "$list" | LC_ALL=C sort -u)
count=$(printf '%s\n' "$names" | wc -l | tr -d ' ')
(( count >= total ))
selected=$(printf '%s\n' "$names" | awk -v s="$shard" -v n="$total" '(NR-1)%n==s-1')
test -n "$selected"
if [[ -n "${MODBUS_AI_SNAPSHOT:-}" ]]; then
  printf '%s\n' "$names" > "$MODBUS_AI_SNAPSHOT/all-tests.txt"
  printf '%s\n' "$selected" > "$MODBUS_AI_SNAPSHOT/shard-tests.txt"
fi
pattern=$(printf '%s\n' "$selected" | paste -sd '|' -)
echo "UI shard $shard/$total: $(printf '%s\n' "$selected" | wc -l | tr -d ' ') of $count tests"
go test -race -count=1 -timeout 25m -run "^($pattern)$" ./internal/ui
