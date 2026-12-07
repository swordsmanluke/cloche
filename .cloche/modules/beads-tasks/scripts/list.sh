#!/usr/bin/env bash
# list.sh — Write truly ready tasks as JSONL to a file and publish its path as
# the tasks_path output of the list-tasks contract.
# A task is ready when:
#   1. bd considers it ready (open, not blocked/deferred)
#   2. It carries the "ready" label (so tickets can exist without being run)
#   3. All its closed dependencies have a succeeded cloche run
# A task with exactly one base:<branch> label also gets "base_branch". With
# several it gets none, and the daemon rejects it from the labels.
set -uo pipefail

out="$PWD/.cloche/runs/list-tasks.jsonl"
mkdir -p "$(dirname "$out")"
: > "$out"
cloche set tasks_path "$out"

# bd ready --json outputs a JSON array of ready tasks (open + in_progress).
# Filter to only open tasks — in_progress means already claimed by a run.
# Epics are containers for child tasks, not dispatchable work.
# Only tasks labelled "ready" are handed out.
json=$(bd ready --json 2>/dev/null | jq '[.[] | select(.status == "open" and .issue_type != "epic" and ((.labels // []) | index("ready")))]') || json="[]"

if [ "$json" = "[]" ] || [ -z "$json" ]; then
  exit 0
fi

task_count=$(echo "$json" | jq 'length')

for (( i=0; i<task_count; i++ )); do
  task=$(echo "$json" | jq -c ".[$i]"' | [(.labels // [])[] | select(startswith("base:")) | ltrimstr("base:")] as $bases
    | if ($bases | length) == 1 then .base_branch = $bases[0] else . end')
  task_id=$(echo "$json" | jq -r ".[$i].id")

  # Get closed dependency IDs
  deps=$(bd show "$task_id" --json 2>/dev/null \
    | jq -r '.[0].dependencies[]? | select(.status == "closed") | .id' 2>/dev/null) || deps=""

  ready=true
  if [ -n "$deps" ]; then
    while IFS= read -r dep_id; do
      [ -z "$dep_id" ] && continue
      count=$(cloche list --all --issue "$dep_id" --state succeeded 2>/dev/null | grep -c "succeeded" || true)
      if [ "$count" -eq 0 ]; then
        ready=false
        break
      fi
    done <<< "$deps"
  fi

  if [ "$ready" = true ]; then
    echo "$task" >> "$out"
  fi
done
