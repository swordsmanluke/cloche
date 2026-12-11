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

# read_run_base_branch prints the branch the run context names as the landing
# target (KV run_base_branch, one name for every repo), or nothing when the key
# is not set. Any other read failure is an error: carrying on would land on
# the default branch instead. (base_branch is a different key: the module's own
# output on a conflict, never an input.)
read_run_base_branch() {
  local value err errfile rc=0
  errfile=$(mktemp) || return 1
  value=$(cloche get run_base_branch 2>"$errfile") || rc=$?
  err=$(cat "$errfile")
  rm -f "$errfile"
  if [ "$rc" -ne 0 ]; then
    case "$err" in
      *"key not found"*) return 0 ;;
    esac
    echo "error: could not read run_base_branch: $err" >&2
    return 1
  fi
  [ -n "$value" ] || return 0
  # check-ref-format accepts refs/heads/-x and refs/heads/HEAD, which
  # `git branch` refuses.
  if [[ "$value" == -* || "$value" == HEAD ]] || ! git check-ref-format "refs/heads/$value"; then
    echo "error: run_base_branch '$value' is not a valid branch name" >&2
    return 1
  fi
  printf '%s\n' "$value"
}

# has_local_main succeeds if the repo has a local main, the base of a run that
# names none; without one the base is the checked-out branch. origin/main alone
# does not count.
has_local_main() {
  git -C "$1" rev-parse --verify -q "refs/heads/main^{commit}" >/dev/null
}

# target_tip prints the commit the target branch is at: the local branch, else
# origin/<branch> as last fetched (nothing is fetched here).
target_tip() {
  local repo="$1" target="$2"
  git -C "$repo" rev-parse --verify -q "refs/heads/$target^{commit}" ||
    git -C "$repo" rev-parse --verify -q "refs/remotes/origin/$target^{commit}" || {
    echo "error: base branch $target does not exist in $repo: no local branch or origin/$target" >&2
    return 1
  }
}

# checked_out_here succeeds if the repo's own checkout is on the target branch.
checked_out_here() {
  [ "$(git -C "$1" symbolic-ref -q HEAD)" = "refs/heads/$2" ]
}

# refuse_other_worktree fails if a worktree other than the repo's own checkout
# has the target branch: moving the ref would leave its files behind.
refuse_other_worktree() {
  local repo="$1" target="$2" own list line wt=""
  own=$(git -C "$repo" rev-parse --show-toplevel) || return 1
  list=$(git -C "$repo" worktree list --porcelain) || return 1
  while IFS= read -r line; do
    case "$line" in
      "worktree "*) wt=${line#worktree } ;;
      "branch refs/heads/$target")
        if [ "$wt" != "$own" ]; then
          echo "error: base branch $target is checked out in another worktree ($wt)" >&2
          return 1
        fi
        ;;
    esac
  done <<<"$list"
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


# commit_messages <repo> <range> <bullet> [skip-prefix]
# Prints each commit in <range> (oldest first) as "<bullet><subject>" followed by
# its body indented two spaces, so squashing keeps the messages, not just subjects.
# Commits whose subject starts with <skip-prefix> are left out.
commit_messages() {
  git -C "$1" log --reverse --format='%s%x1f%b%x1e' "$2" | awk -v pre="$3" -v skip="${4:-}" '
    BEGIN { RS = "\036"; FS = "\037" }
    { sub(/^\n+/, "", $1); if ($1 == "" || (skip != "" && index($1, skip) == 1)) next
      print pre $1; sub(/\n+$/, "", $2); n = split($2, l, "\n")
      for (i = 1; i <= n; i++) print (l[i] == "" ? "" : "  " l[i]) }'
}
