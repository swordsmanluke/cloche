#!/usr/bin/env bash
# merge-result.sh — land each extracted repo's run branch on its base branch as
# one squashed commit, then delete the run branch.
#
# Per repo (needs git 2.38+ for merge-tree --write-tree):
#   tree=$(git merge-tree --write-tree --merge-base=<run base> <base tip> <run branch>)
#   new=$(git commit-tree $tree -p <base tip>)
#   git merge --ff-only $new          # in the project dir
# Nothing is checked out except that fast-forward. If the base moved in
# between, the merge is recomputed. Publishes merged_sha.
#
# Only git objects are read from the run branch. The daemon's worktree
# (.gitworktrees/cloche/<suffix>), if any, is removed and never read.
set -euo pipefail
. "$(dirname "${BASH_SOURCE[0]}")/lib.sh"

MAX_ATTEMPTS="${CLOCHE_MERGE_MAX_ATTEMPTS:-5}"

export GIT_AUTHOR_NAME="${CLOCHE_GIT_AUTHOR_NAME:-cloche}"
export GIT_AUTHOR_EMAIL="${CLOCHE_GIT_AUTHOR_EMAIL:-cloche@local}"
export GIT_COMMITTER_NAME="${CLOCHE_GIT_AUTHOR_NAME:-cloche}"
export GIT_COMMITTER_EMAIL="${CLOCHE_GIT_AUTHOR_EMAIL:-cloche@local}"

# fakeFixMerge is the MOCKED conflict path.
# TODO(wrapped_cloche-yx7.2): replace with the real path: create a worktree at
# the base tip, `git merge --squash`, publish worktree_path/base_branch, run the
# fix-merge agent step, land its commit, remove the worktree.
fakeFixMerge() {
  echo "error: merge conflict in $1 ($2 into $3): conflict handling not implemented; branch $2 preserved for review" >&2
  return 1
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

restore_stash() {
  local repo="$1"
  if git -C "$repo" stash pop -q; then
    return 0
  fi
  local conflicted
  conflicted=$(git -C "$repo" diff --name-only --diff-filter=U)
  if [ -z "$conflicted" ]; then
    echo "warning: could not restore stashed files — stash entry kept" >&2
    return 1
  fi
  echo "warning: stash pop conflicted on: $(echo "$conflicted" | tr '\n' ' ')— keeping stashed version" >&2
  echo "$conflicted" | git -C "$repo" checkout --theirs --pathspec-from-file=- --
  git -C "$repo" reset -q
  git -C "$repo" stash drop -q
}

# check_repo runs the merge without landing it. Sets nothing; exit 0 = clean.
# Used up front so a conflict in one repo fails the run before any repo lands.
check_repo() {
  local repo="$1" branch="$2" base_branch="$3"
  local base_tip run_tip mb rc=0
  base_tip=$(git -C "$repo" rev-parse --verify HEAD)
  run_tip=$(git -C "$repo" rev-parse --verify "refs/heads/$branch^{commit}")
  mb=$(git -C "$repo" merge-base "$base_tip" "$run_tip") || {
    echo "error: $branch shares no history with $base_branch" >&2
    return 1
  }
  merge_base_args "$mb"
  git -C "$repo" merge-tree --write-tree ${MT_BASE[@]+"${MT_BASE[@]}"} "$base_tip" "$run_tip" >/dev/null || rc=$?
  case "$rc" in
    0) refuse_unsafe_symlinks "$repo" "$mb" "$run_tip" ;;
    1) fakeFixMerge "$repo" "$branch" "$base_branch" ;;
    *) echo "error: git merge-tree failed (exit $rc); needs git 2.38+" >&2; return 1 ;;
  esac
}

# land_repo lands one repo and prints the landed SHA on stdout.
land_repo() {
  local repo="$1" branch="$2" base_branch="$3"
  local attempt base_tip run_tip mb out rc tree new msg
  for ((attempt = 1; attempt <= MAX_ATTEMPTS; attempt++)); do
    base_tip=$(git -C "$repo" rev-parse --verify HEAD)
    run_tip=$(git -C "$repo" rev-parse --verify "refs/heads/$branch^{commit}")
    if git -C "$repo" merge-base --is-ancestor "$run_tip" "$base_tip"; then
      echo "$base_tip" # nothing to land
      return 0
    fi
    mb=$(git -C "$repo" merge-base "$base_tip" "$run_tip") || {
      echo "error: $branch shares no history with $base_branch" >&2
      return 1
    }
    rc=0
    merge_base_args "$mb"
    out=$(git -C "$repo" merge-tree --write-tree ${MT_BASE[@]+"${MT_BASE[@]}"} "$base_tip" "$run_tip") || rc=$?
    case "$rc" in
      0) ;;
      1) fakeFixMerge "$repo" "$branch" "$base_branch" >&2 || return 1 ;;
      *) echo "error: git merge-tree failed (exit $rc); needs git 2.38+" >&2; return 1 ;;
    esac
    tree=${out%%$'\n'*}
    refuse_unsafe_symlinks "$repo" "$mb" "$run_tip" >&2 || return 1
    if [ "$tree" = "$(git -C "$repo" rev-parse "$base_tip^{tree}")" ]; then
      echo "$base_tip" # the run changed nothing relative to the base
      return 0
    fi
    msg=$(printf 'Merge %s\n\n%s\n' "$branch" "$(git -C "$repo" log --reverse --format='* %s' "$mb..$run_tip")")
    new=$(git -C "$repo" commit-tree "$tree" -p "$base_tip" -m "$msg")
    if git -C "$repo" merge --ff-only -q "$new" >/dev/null 2>&1; then
      echo "$new"
      return 0
    fi
    if [ "$(git -C "$repo" rev-parse HEAD)" = "$base_tip" ]; then
      echo "error: fast-forward of $base_branch failed (local changes in the way?)" >&2
      git -C "$repo" merge --ff-only "$new" >&2 || true
      return 1
    fi
    echo "base branch moved (attempt $attempt/$MAX_ATTEMPTS); recomputing" >&2
  done
  echo "error: base branch kept moving; gave up after $MAX_ATTEMPTS attempts" >&2
  return 1
}

repos=$(resolve_repos) || exit 1

# Pass 1: validate every repo before landing any.
while IFS='|' read -r name path branch; do
  if ! git -C "$path" rev-parse --verify -q "refs/heads/$branch" >/dev/null; then
    echo "error: branch $branch does not exist in $path" >&2
    exit 1
  fi
  base_branch=$(git -C "$path" symbolic-ref --short -q HEAD) || {
    echo "error: $path has a detached HEAD; check out the base branch" >&2
    exit 1
  }
  check_repo "$path" "$branch" "$base_branch" || exit 1
done <<<"$repos"

# Pass 2: land.
shas=()
while IFS='|' read -r name path branch; do
  base_branch=$(git -C "$path" symbolic-ref --short HEAD)

  # Local uncommitted state would otherwise block the fast-forward.
  stashed=0
  tag="cloche/merge-result: $branch"
  if git -C "$path" stash push --include-untracked -q -m "$tag" >/dev/null 2>&1 &&
    git -C "$path" stash list | grep -qF "$tag"; then
    stashed=1
  fi

  rc=0
  sha=$(land_repo "$path" "$branch" "$base_branch") || rc=$?
  if [ "$stashed" -eq 1 ]; then
    restore_stash "$path" || true
  fi
  [ "$rc" -eq 0 ] || exit 1

  remove_daemon_worktree "$path" "$branch"
  git -C "$path" branch -D "$branch" >/dev/null 2>&1 || echo "warning: could not delete branch $branch" >&2
  echo "Merged $branch into $base_branch ($sha)${name:+ [$name]}"
  if [ -n "$name" ]; then
    cloche set "merged_sha:$name" "$sha" >/dev/null || echo "warning: could not publish merged_sha:$name" >&2
  fi
  shas+=("$sha")
done <<<"$repos"

merged=$(IFS=,; echo "${shas[*]}")
cloche set merged_sha "$merged"
