#!/usr/bin/env bash
# ask.sh — Contract: kv questions_file -> out question_ids (one id per line).
set -euo pipefail
exec 2>&1
trap 'echo "error: ${BASH_SOURCE[0]} line $LINENO: $BASH_COMMAND"' ERR
file="$(cloche get questions_file)"
prompts="$(grep -o '"prompt" *: *"[^"]*"' "$file" | sed 's/^"prompt" *: *"//; s/"$//' || true)"
[ -n "$prompts" ] || { echo "error: no questions in $file"; exit 1; }
ids=""
while IFS= read -r prompt; do
  id="$(qa-stub create "$prompt")"
  ids="${ids:+$ids
}$id"
done <<<"$prompts"
cloche set question_ids "$ids"
