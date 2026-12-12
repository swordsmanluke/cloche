#!/usr/bin/env bash
# wait.sh — the poll step of ask: prints the "answered" result when no id is open.
set -euo pipefail
exec 2>&1
for id in $(cloche get question_ids); do
  qa-stub answered "$id" || exit 0
done
echo "CLOCHE_RESULT:answered"
