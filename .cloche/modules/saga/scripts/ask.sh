#!/usr/bin/env bash
# ask.sh — the post step of ask and ask-async. Contract: kv questions_file ->
# out question_ids (one id per line, in order). Posts the whole file as one
# `saga ask` batch. Project: $SAGA_PROJECT (bind settings). Feature: the file's
# backend.feature, else $SAGA_FEATURE. A bad file is refused before saga runs.
#
# --reuse (the blocking ask): a later attempt of the task asking the identical
# file gets the ids already posted, and nothing is posted.
set -euo pipefail
reuse="${1:-}"
here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=lib.sh
. "$here/lib.sh"

source_file="$(cloche get questions_file)"
private="$(mktemp -d)"
trap 'rm -rf "$private"' EXIT
file="$private/questions.json"
copy_question_file "$source_file" "$file"
validate_question_file "$file"

project="${SAGA_PROJECT:-}"
feature="$(jq -r '.backend.feature // empty' "$file")"
feature="${feature:-${SAGA_FEATURE:-}}"
if [ -z "$project" ]; then
  echo "error: SAGA_PROJECT is not set: use 'bind qa = saga { env.SAGA_PROJECT = \"...\" }'" >&2
  exit 1
fi
if [ -z "$feature" ]; then
  echo "error: no saga feature: set backend.feature in the questions file or SAGA_FEATURE" >&2
  exit 1
fi

# Saga's batch file is the question file without cloche's opaque backend settings.
batch="$private/batch.json"
jq 'del(.backend)' "$file" > "$batch"
want="$(jq '.questions | length' "$batch")"

record=""
if [ "$reuse" = --reuse ]; then
  record="$(asked_record "$file")"
fi
if [ -n "$record" ]; then
  ids="$(recorded_ids "$record" "$want")"
  if [ -n "$ids" ]; then
    # Now this attempt's: a second identical ask in it posts anew.
    record_ids "$record" "$ids" || echo "warning: cannot update the record of the ids" >&2
    cloche set question_ids "$ids"
    echo "Reusing $want question(s) an earlier attempt asked; nothing posted"
    exit 0
  fi
fi

# Doc and attach paths are relative to the project, so a batch with any runs
# saga from there; otherwise saga keeps the directory the step started in. A
# relative SAGA_BIN (one with a slash) is resolved against the start directory
# first, so the cd cannot change what it names.
saga_bin="$SAGA_BIN"
case "$saga_bin" in
  /*) ;;
  */*) saga_bin="$PWD/$saga_bin" ;;
esac
run_dir="$PWD"
if jq -e '[.docs, (.questions[]? | .docs, .attach)] | any(. != null)' "$batch" >/dev/null; then
  run_dir="$CLOCHE_PROJECT_DIR"
fi
out="$(cd -- "$run_dir" && "$saga_bin" ask -p "$project" -f "$feature" --file "$batch" --json)" || {
  echo "error: saga ask failed" >&2
  exit 1
}
ids="$(printf '%s' "$out" | jq -r '.questions[]? | if type == "object" then .id else . end' 2>/dev/null || true)"
got="$(printf '%s' "$ids" | grep -c . || true)"
if [ "$got" -ne "$want" ]; then
  echo "error: saga returned $got question ids for $want questions:" >&2
  printf '%s\n' "$out" >&2
  exit 1
fi
# Recorded first, so the ids survive anything that fails from here on. The
# questions are posted either way, so a failed record does not fail the ask.
if [ -n "$record" ] && ! record_ids "$record" "$ids"; then
  echo "warning: cannot record the ids; a later attempt will ask again" >&2
fi
cloche set question_ids "$ids"
echo "Asked $got question(s) in $project/$feature"
