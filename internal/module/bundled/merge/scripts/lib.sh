#!/usr/bin/env bash
# lib.sh — shared helpers for the merge module scripts. Sourced, not run.

# resolve_repos prints one "name|path|branch" line per repo the run
# extracted into. Multi-repo runs publish child_repos plus per-repo keys; a
# single-repo run publishes child_branch and lands in CLOCHE_PROJECT_DIR.
resolve_repos() {
  local project_dir="${CLOCHE_PROJECT_DIR:-.}"
  local names name branch path
  names=$(cloche get child_repos 2>/dev/null || true)
  if [ -n "$names" ]; then
    local IFS=','
    for name in $names; do
      [ -n "$name" ] || continue
      branch=$(cloche get "child_branch:$name" 2>/dev/null || true)
      path=$(cloche get "child_repo_path:$name" 2>/dev/null || true)
      if [ -z "$branch" ] || [ -z "$path" ]; then
        echo "error: child_branch:$name or child_repo_path:$name missing from run context" >&2
        return 1
      fi
      printf '%s|%s|%s\n' "$name" "$path" "$branch"
    done
    return 0
  fi
  branch=$(cloche get child_branch 2>/dev/null || true)
  if [ -z "$branch" ]; then
    local run_id
    run_id=$(cloche get child_run_id 2>/dev/null || true)
    if [ -z "$run_id" ]; then
      echo "error: neither child_branch nor child_run_id found in run context" >&2
      return 1
    fi
    branch="cloche/${run_id}"
  fi
  printf '%s|%s|%s\n' "" "$project_dir" "$branch"
}

# remove_daemon_worktree removes .gitworktrees/cloche/<suffix> if the daemon
# created one. The directory is only ever removed, never read: its contents
# are container-written. A symlink in its place is unlinked, not followed.
remove_daemon_worktree() {
  local repo="$1" branch="$2"
  local dir="$repo/.gitworktrees/cloche/${branch#cloche/}"
  if [ -L "$dir" ]; then
    rm -f "$dir"
  elif [ -e "$dir" ]; then
    git -C "$repo" worktree remove --force "$dir" 2>/dev/null || rm -rf "$dir"
  fi
  git -C "$repo" worktree prune 2>/dev/null || true
}
