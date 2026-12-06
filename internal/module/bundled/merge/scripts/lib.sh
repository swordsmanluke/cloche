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

# module_worktree prints the path of the worktree the module creates for a
# conflicting run branch. It lives apart from the daemon's .gitworktrees/cloche
# so the two never collide.
module_worktree() {
  printf '%s/.gitworktrees/merge/%s\n' "$1" "${2#cloche/}"
}

# fix_ref names the ref that holds the agent's resolution commit between the
# collect-fix step and the landing pass (the worktree is gone by then).
fix_ref() { printf 'refs/cloche/merge-fix/%s\n' "$1"; }

# remove_module_worktree removes the conflict worktree the module made, if any.
# Like the daemon's, it is only ever removed, never read; a symlink in its
# place is unlinked, not followed.
remove_module_worktree() {
  local repo="$1" branch="$2" dir
  dir=$(module_worktree "$repo" "$branch")
  if [ -L "$dir" ]; then
    rm -f "$dir"
  elif [ -e "$dir" ]; then
    git -C "$repo" worktree remove --force "$dir" 2>/dev/null || rm -rf "$dir"
  fi
  git -C "$repo" worktree prune 2>/dev/null || true
}

# merge-tree takes --merge-base only from git 2.40; on 2.38/2.39 it computes
# the same base itself, so the explicit pin is used when available.
HAS_MT_MERGE_BASE=0
if git merge-tree -h 2>&1 | grep -q -- '--merge-base'; then HAS_MT_MERGE_BASE=1; fi

# merge_base_args sets MT_BASE to pin merge base $1 when git supports it.
merge_base_args() {
  MT_BASE=()
  if [ "$HAS_MT_MERGE_BASE" -eq 1 ]; then MT_BASE=(--merge-base="$1"); fi
}

# refuse_unsafe_symlinks fails if the run added or changed a symlink whose
# target is absolute or escapes the repository (req-a308: container-written
# links must never point at host files). Reads tree entries only; nothing
# container-written is opened.
refuse_unsafe_symlinks() {
  local repo="$1" from="$2" to="$3"
  local meta path mode sha target resolved dir
  while IFS= read -r -d '' meta && IFS= read -r -d '' path; do
    mode=${meta:8:6}
    [ "$mode" = "120000" ] || continue
    sha=$(echo "$meta" | awk '{print $4}')
    target=$(git -C "$repo" cat-file blob "$sha")
    dir=$(dirname "/r/$path")
    case "$target" in
      /*) resolved="" ;;
      *) resolved=$(realpath -m -- "$dir/$target") ;;
    esac
    case "$resolved" in
      /r/*) ;;
      *)
        echo "error: refusing symlink $path -> $target (points outside the repository)" >&2
        return 1
        ;;
    esac
  done < <(git -C "$repo" diff-tree -r -z --no-renames --diff-filter=AMT "$from" "$to")
}

