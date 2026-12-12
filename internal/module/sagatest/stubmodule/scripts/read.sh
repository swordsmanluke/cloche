#!/usr/bin/env bash
# read.sh — Contract: kv question_ids -> out answers_path: a JSON file of
# {id, prompt, selected, other, text, author} in the run's temp_file_dir. Exits
# non-zero when any id has no answer. A human answer wins over a judge answer.
set -euo pipefail
exec 2>&1
trap 'echo "error: ${BASH_SOURCE[0]} line $LINENO: $BASH_COMMAND"' ERR
rel=".cloche/runs/$CLOCHE_RUN_ID"
dir="$CLOCHE_PROJECT_DIR/$rel"
# Written outside the run directory and renamed into place.
tmp="$(mktemp "$(dirname "$dir")/.stub-answers-XXXXXX")"
trap 'rm -f "$tmp"' EXIT
ids="$(cloche get question_ids)"
sep="["
for id in $ids; do
  path="$(qa-stub answer-path "$id")"
  printf '%s{"id":"%s","prompt":"%s","selected":[],"other":"","text":"%s","author":"%s"}' \
    "$sep" "$id" "$(qa-stub prompt "$id")" "$(cat "$path")" "${path##*.}" >> "$tmp"
  sep=","
done
echo "]" >> "$tmp"
chmod 0644 "$tmp"
name="answers-$(head -n1 <<<"$ids").json"
mv -f "$tmp" "$dir/$name"
cloche set answers_path "$rel/$name"
