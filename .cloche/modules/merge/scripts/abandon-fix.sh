#!/usr/bin/env bash
# abandon-fix.sh — failure path of the conflict flow: remove the conflict
# worktree and any parked resolution. The base branch is untouched and the run
# branch is kept for review (discard-result deletes it).
set -euo pipefail
. "$(dirname "${BASH_SOURCE[0]}")/lib.sh"

repos=$(resolve_repos) || exit 1
while IFS='|' read -r name path branch; do
  [ -n "$branch" ] || continue
  remove_module_worktree "$path" "$branch"
  git -C "$path" update-ref -d "$(fix_ref "$branch")" 2>/dev/null || true
done <<<"$repos"
echo "Conflict worktree removed; run branch kept"
