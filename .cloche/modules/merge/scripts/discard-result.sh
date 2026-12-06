#!/usr/bin/env bash
# discard-result.sh — delete the run branch in every extracted repo, removing
# the daemon's worktree first if one exists. Missing branches are not errors.
set -euo pipefail
. "$(dirname "${BASH_SOURCE[0]}")/lib.sh"

repos=$(resolve_repos) || exit 1
while IFS='|' read -r name path branch; do
  [ -n "$branch" ] || continue
  remove_daemon_worktree "$path" "$branch"
  if git -C "$path" rev-parse --verify -q "refs/heads/$branch" >/dev/null; then
    git -C "$path" branch -D "$branch" >/dev/null
  fi
  echo "Discarded $branch${name:+ ($name)}"
done <<<"$repos"
