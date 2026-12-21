#!/usr/bin/env bash
# read.sh — Contract: kv question_ids -> out answers_path. Shared by the collect
# step of ask and by read-answer. Writes answers-<first id>.json into the run's
# temp directory: one {id, prompt, selected, other, text, author} per id, in
# order, the same file the saga module writes. Fails, writing nothing, when any
# id is unanswered.
#
# Answers come from the run's own task address (`cloche mail check --json`) and
# are kept in the answer store (lib.sh), so every value is exact and an answer
# read earlier is still found.
set -euo pipefail
here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=lib.sh
. "$here/lib.sh"

ids="$(question_ids)"
[ -n "$ids" ] || { echo "error: question_ids is empty" >&2; exit 1; }
rel="$(run_temp_dir)"
dir="$CLOCHE_PROJECT_DIR/$rel"

stage="$(mktemp -d "$(dirname -- "$dir")/.mail-answers-XXXXXX")"
trap 'rm -rf "$stage"' EXIT

store_answers || exit 1
store="$(answer_store)"
for id in $ids; do
  [ -s "$store/$id.json" ] || { echo "error: no answer for question $id" >&2; exit 1; }
  cat -- "$store/$id.json" >> "$stage/picked"
done

jq -s . "$stage/picked" > "$stage/answers.json"
chmod 0644 "$stage/answers.json" # a container user reads it
name="answers-$(head -n1 <<<"$ids").json"
if ! mv_err="$(mv -fT -- "$stage/answers.json" "$dir/$name" 2>&1)" &&
  ! mv -fh -- "$stage/answers.json" "$dir/$name"; then
  echo "error: cannot write $rel/$name: $mv_err" >&2
  exit 1
fi
cloche set answers_path "$rel/$name"
echo "Wrote $rel/$name"
