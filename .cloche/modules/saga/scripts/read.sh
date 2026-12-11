#!/usr/bin/env bash
# read.sh — Contract: kv question_ids -> out answers_path. Shared by the collect
# step of ask and by read-answer. Writes answers-<first id>.json into the run's
# temp directory: one {id, prompt, selected, other, text, author} per id, in
# order. The ruling in force; a human's answer is preferred over an agent's.
# Fails, writing nothing, when any id is unanswered.
set -euo pipefail
here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=lib.sh
. "$here/lib.sh"

ids="$(question_ids)"
[ -n "$ids" ] || { echo "error: question_ids is empty" >&2; exit 1; }
rel="$(run_temp_dir)"
dir="$CLOCHE_PROJECT_DIR/$rel"

# Staged beside the run directory, not in it: containers mount only the run
# directory, and being on the same filesystem makes the move below a rename.
stage="$(mktemp -d "$(dirname -- "$dir")/.saga-answers-XXXXXX")"
trap 'rm -rf "$stage"' EXIT

for id in $ids; do
  json="$(saga_show "$id")" || { echo "error: saga show $id failed" >&2; exit 1; }
  # Human first, else the latest answer; deprecated answers are not in force.
  # An answer may carry "select" (1-based option positions), free text typed
  # under "Other" ("other") and/or a note ("text"); one with none of them is no
  # answer.
  entry="$(printf '%s' "$json" | jq -c --arg id "$id" '
    def author: (.author | if type == "object" then .kind else . end) // "";
    def state: (.status | if type == "object" then .state else . end) // "";
    . as $q
    | [(.answers // [])[] | select(state != "deprecated")]
    | ((map(select(author == "human")) | last) // last)
    | select(. != null)
    | {id: $id,
       prompt: ($q.prompt // ""),
       selected: [(.select // [])[] as $p | ($q.options // [])[] | select(.position == $p) | .label],
       other: (.other // ""),
       text: (.text // ""),
       author: author}
    | select(.selected != [] or .other != "" or .text != "")')" ||
    { echo "error: unparseable saga show output for $id" >&2; exit 1; }
  [ -n "$entry" ] || { echo "error: no answer for question $id" >&2; exit 1; }
  printf '%s\n' "$entry" >> "$stage/entries"
done

jq -s . "$stage/entries" > "$stage/answers.json"
chmod 0644 "$stage/answers.json" # a container user reads it
name="answers-$(head -n1 <<<"$ids").json"
# Rename into place: whatever is at the destination (a planted symlink, say) is
# replaced, never written through. -T (GNU) and -h (BSD) keep mv from following
# a link to a directory.
if ! mv_err="$(mv -fT -- "$stage/answers.json" "$dir/$name" 2>&1)" &&
  ! mv -fh -- "$stage/answers.json" "$dir/$name"; then
  echo "error: cannot write $rel/$name: $mv_err" >&2
  exit 1
fi
cloche set answers_path "$rel/$name"
echo "Wrote $rel/$name"
