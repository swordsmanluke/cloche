#!/usr/bin/env bash
# discard-result.sh — delete the run branch in every extracted repo, removing
# the daemon's worktree and the module's conflict worktree first if they exist. Missing branches are not errors.
set -euo pipefail
. "$(dirname "${BASH_SOURCE[0]}")/lib.sh"

repos=$(resolve_repos) || exit 1
while IFS='|' read -r name path branch; do
  [ -n "$branch" ] || continue
  remove_daemon_worktree "$path" "$branch"
  remove_module_worktree "$path" "$branch"
  git -C "$path" update-ref -d "$(fix_ref "$branch")" 2>/dev/null || true
  if git -C "$path" rev-parse --verify -q "refs/heads/$branch" >/dev/null; then
    git -C "$path" branch -D "$branch" >/dev/null
  fi
  echo "Discarded $branch${name:+ ($name)}"
done <<<"$repos"
