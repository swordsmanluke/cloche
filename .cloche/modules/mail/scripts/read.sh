#!/usr/bin/env bash
# read.sh — Contract: kv question_ids -> out answers_path. Shared by the collect
# step of ask and by read-answer. Writes answers-<first id>.json into the run's
# temp directory: one {id, prompt, selected, other, text, author} per id, in
# order, the same file the saga module writes. Fails, writing nothing, when any
# id is unanswered.
#
# `cloche mail show` prints text, so the Answers block is parsed back: the
# selected labels are split at ", ", so a label holding that text reads as two.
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

for msg in $(messages_of "$ids"); do
  shown="$(cloche mail show "$msg")" || { echo "error: cloche mail show $msg failed" >&2; exit 1; }
  answer_lines <<<"$shown" >> "$stage/lines"
done
touch "$stage/lines"

# One entry per answered question: an "  <id>  <prompt>" line opens it, the
# "    key: value" lines fill it, and any other line continues the last value.
jq -R -s -c '
  reduce (split("\n")[]) as $l ({done: [], cur: null, key: null};
    if ($l | test("^  [^ ]")) then
      (if .cur then .done += [.cur] else . end)
      | ($l | capture("^  (?<id>[^ ]+)(  (?<prompt>.*))?$")) as $m
      | .cur = {id: $m.id, prompt: ($m.prompt // ""), selected: "", other: "", text: "", author: ""}
      | .key = "prompt"
    elif (.cur != null and ($l | test("^    (selected|other|text|by): "))) then
      ($l | capture("^    (?<k>[a-z]+): (?<v>.*)$")) as $m
      | .key = ({selected: "selected", other: "other", text: "text", by: "author"}[$m.k])
      | .cur[.key] = $m.v
    elif (.cur != null and .key != null and $l != "") then
      .cur[.key] += "\n" + ($l | sub("^    "; ""))
    else . end)
  | (.done + (if .cur then [.cur] else [] end))
  | map(.selected |= (if . == "" then [] else split(", ") end))
  | .[]' "$stage/lines" > "$stage/entries"

for id in $ids; do
  entry="$(jq -c --arg id "$id" 'select(.id == $id) | select(.selected != [] or .other != "" or .text != "")' "$stage/entries" | tail -n1)"
  [ -n "$entry" ] || { echo "error: no answer for question $id" >&2; exit 1; }
  printf '%s\n' "$entry" >> "$stage/picked"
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
