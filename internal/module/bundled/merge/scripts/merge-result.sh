#!/usr/bin/env bash
# merge-result.sh — land each extracted repo's run branch on its base branch as
# one squashed commit, then delete the run branch.
#
# The base branch is the run context's run_base_branch (one name for every
# repo) or, without it, chosen per repo: the local main, else whatever the repo
# has checked out.
#
# Per repo (needs git 2.38+ for merge-tree --write-tree):
#   tree=$(git merge-tree --write-tree --merge-base=<run base> <base tip> <run branch>)
#   new=$(git commit-tree $tree -p <base tip>)
#   git merge --ff-only $new          # base checked out in the project dir
#   git update-ref <base> $new <old>  # otherwise; the checkout is not touched
# Nothing is checked out except that fast-forward. If the base moved in
# between, the merge is recomputed. A base known only as origin/<branch> gets a
# local branch at the landed commit; nothing is fetched or pushed. Publishes
# merged_sha.
#
# Conflict (merge-tree exits 1): nothing lands. The script creates ONE worktree
# at the base tip, runs `git merge --squash <run branch>` there to leave the
# conflicts in files, publishes worktree_path / base_branch /
# merge_conflict_repo and ends with result "conflict". The workflow then runs
# the fix-merge agent and collect-fix.sh, which parks the agent's commit under
# refs/cloche/merge-fix/<branch> and removes the worktree; this script runs
# again and lands that commit instead of the run branch. This is the only case
# a worktree is created, and every repo lands only once none conflicts.
#
# Only git objects are read from the run branch. The daemon's worktree
# (.gitworktrees/cloche/<suffix>), if any, is removed and never read.
set -euo pipefail
. "$(dirname "${BASH_SOURCE[0]}")/lib.sh"

MAX_ATTEMPTS="${CLOCHE_MERGE_MAX_ATTEMPTS:-5}"
MAX_FIX_ROUNDS="${CLOCHE_MERGE_MAX_FIX_ROUNDS:-3}"

export GIT_AUTHOR_NAME="${CLOCHE_GIT_AUTHOR_NAME:-cloche}"
export GIT_AUTHOR_EMAIL="${CLOCHE_GIT_AUTHOR_EMAIL:-cloche@local}"
export GIT_COMMITTER_NAME="${CLOCHE_GIT_AUTHOR_NAME:-cloche}"
export GIT_COMMITTER_EMAIL="${CLOCHE_GIT_AUTHOR_EMAIL:-cloche@local}"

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

# check_repo runs the merge without landing it and sets STATE (clean|conflict)
# and SRC (the ref to land: the agent's parked fix commit if there is one that
# still merges cleanly, else the run branch). Used up front so a conflict in
# one repo is dealt with before any repo lands.
check_repo() {
  local repo="$1" branch="$2" base_branch="$3"
  local base_tip run_tip mb rc fix
  fix=$(fix_ref "$branch")
  base_tip=$(target_tip "$repo" "$base_branch") || return 1
  SRC="refs/heads/$branch"
  if git -C "$repo" rev-parse --verify -q "$fix" >/dev/null; then SRC="$fix"; fi
  while :; do
    run_tip=$(git -C "$repo" rev-parse --verify "$SRC^{commit}")
    mb=$(git -C "$repo" merge-base "$base_tip" "$run_tip") || {
      echo "error: $branch shares no history with $base_branch" >&2
      return 1
    }
    # The same symlink gate guards what the agent will see and what lands.
    refuse_unsafe_symlinks "$repo" "$mb" "$run_tip" || return 1
    rc=0
    merge_base_args "$mb"
    git -C "$repo" merge-tree --write-tree ${MT_BASE[@]+"${MT_BASE[@]}"} "$base_tip" "$run_tip" >/dev/null || rc=$?
    case "$rc" in
      0) STATE=clean; return 0 ;;
      1)
        if [ "$SRC" = "$fix" ]; then
          # The base moved into a conflict with the resolution: start over.
          git -C "$repo" update-ref -d "$fix"
          SRC="refs/heads/$branch"
          continue
        fi
        STATE=conflict
        return 0
        ;;
      *) echo "error: git merge-tree failed (exit $rc); needs git 2.38+" >&2; return 1 ;;
    esac
  done
}

# prepare_conflict creates the one on-demand worktree at the base tip, leaves
# the squashed conflicting merge in its files and publishes what the agent
# needs. The worktree is the only thing in the module that checks files out.
prepare_conflict() {
  local repo="$1" branch="$2" base_branch="$3" name="$4"
  local wt base_tip rounds rc=0
  rounds=$(cloche get merge_fix_rounds 2>/dev/null || echo 0)
  if [ "$rounds" -ge "$MAX_FIX_ROUNDS" ]; then
    echo "error: conflicts persist after $rounds fix-merge rounds; branch $branch preserved for review" >&2
    return 1
  fi
  cloche set merge_fix_rounds "$((rounds + 1))" >/dev/null

  wt=$(module_worktree "$repo" "$branch")
  remove_module_worktree "$repo" "$branch"
  mkdir -p "$(dirname "$wt")"
  base_tip=$(target_tip "$repo" "$base_branch") || return 1
  git -C "$repo" worktree add -q --detach "$wt" "$base_tip" >&2
  git -C "$wt" merge --squash "refs/heads/$branch" >&2 || rc=$?
  if [ "$rc" -ne 0 ] && [ -z "$(git -C "$wt" diff --name-only --diff-filter=U)" ]; then
    echo "error: git merge --squash failed (exit $rc) without leaving conflicts" >&2
    remove_module_worktree "$repo" "$branch"
    return 1
  fi
  cloche set worktree_path "$wt" >/dev/null
  cloche set base_branch "$base_branch" >/dev/null
  cloche set merge_conflict_repo "${name:--}" >/dev/null
  echo "Merge conflict in ${name:-$repo} ($branch into $base_branch); worktree at $wt" >&2
}

# move_base moves the base branch to $3 and succeeds only if it did. $4 is
# the local branch's value the merge was computed from ("" if there was none),
# $5 is 1 if the repo's checkout is on the base branch.
move_base() {
  local repo="$1" base_branch="$2" new="$3" old="$4" here="$5"
  if [ "$here" -eq 1 ]; then
    # Let git move the files along with the ref.
    if ! checked_out_here "$repo" "$base_branch"; then
      echo "error: $repo is no longer on $base_branch" >&2
      return 1
    fi
    git -C "$repo" merge --ff-only -q "$new" >/dev/null
  else
    # Compare-and-swap on the ref alone; an empty $old means "must not exist".
    refuse_other_worktree "$repo" "$base_branch" || return 1
    if checked_out_here "$repo" "$base_branch"; then
      echo "error: $base_branch was checked out in $repo during the merge" >&2
      return 1
    fi
    git -C "$repo" update-ref "refs/heads/$base_branch" "$new" "$old"
  fi
}

# local_value prints the local branch's commit, or nothing if there is none.
local_value() {
  git -C "$1" rev-parse --verify -q "refs/heads/$2^{commit}" || true
}

# keep_base prints the base tip when there is nothing to add to it. A base
# known only on origin ($4 empty) still becomes a local branch.
keep_base() {
  local repo="$1" base_branch="$2" tip="$3" old="$4" here="$5"
  [ -n "$old" ] || move_base "$repo" "$base_branch" "$tip" "" "$here" >&2 || return 1
  echo "$tip"
}

# land_repo lands one repo and prints the landed SHA on stdout.
land_repo() {
  local repo="$1" branch="$2" base_branch="$3" src="$4" here="$5"
  local attempt old base_tip run_tip mb out rc tree new msg err
  for ((attempt = 1; attempt <= MAX_ATTEMPTS; attempt++)); do
    old=$(local_value "$repo" "$base_branch")
    base_tip=${old:-$(target_tip "$repo" "$base_branch")} || return 1
    run_tip=$(git -C "$repo" rev-parse --verify "$src^{commit}")
    if git -C "$repo" merge-base --is-ancestor "$run_tip" "$base_tip"; then
      keep_base "$repo" "$base_branch" "$base_tip" "$old" "$here" # nothing to land
      return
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
      1)
        echo "error: $branch now conflicts with $base_branch; rerun merge-result" >&2
        return 1
        ;;
      *) echo "error: git merge-tree failed (exit $rc); needs git 2.38+" >&2; return 1 ;;
    esac
    tree=${out%%$'\n'*}
    refuse_unsafe_symlinks "$repo" "$mb" "$run_tip" >&2 || return 1
    if [ "$tree" = "$(git -C "$repo" rev-parse "$base_tip^{tree}")" ]; then
      keep_base "$repo" "$base_branch" "$base_tip" "$old" "$here" # the run changed nothing
      return
    fi
    if [ "$src" = "refs/heads/$branch" ]; then
      msg=$(printf 'Merge %s\n\n%s\n' "$branch" "$(git -C "$repo" log --reverse --format='* %s' "$mb..$run_tip")")
    else
      # The agent's resolution: keep its message, name the branch it resolved.
      msg=$(printf 'Merge %s (conflicts resolved)\n\n%s\n' "$branch" "$(git -C "$repo" log -1 --format=%B "$run_tip")")
    fi
    new=$(git -C "$repo" commit-tree "$tree" -p "$base_tip" -m "$msg")
    if err=$(move_base "$repo" "$base_branch" "$new" "$old" "$here" 2>&1); then
      echo "$new"
      return 0
    fi
    if [ "$(local_value "$repo" "$base_branch")" = "$old" ]; then
      echo "error: could not move $base_branch (local changes in the way?)" >&2
      echo "$err" >&2
      return 1
    fi
    echo "base branch moved (attempt $attempt/$MAX_ATTEMPTS); recomputing" >&2
  done
  echo "error: base branch kept moving; gave up after $MAX_ATTEMPTS attempts" >&2
  return 1
}

repos=$(resolve_repos) || exit 1
run_base=$(read_run_base_branch) || exit 1

# Pass 1: validate every repo and find conflicts before landing any.
declare -a P_NAME P_PATH P_BRANCH P_BASE P_SRC P_STATE P_FROM_HEAD
i=0
while IFS='|' read -r name path branch; do
  if ! git -C "$path" rev-parse --verify -q "refs/heads/$branch" >/dev/null; then
    echo "error: branch $branch does not exist in $path" >&2
    exit 1
  fi
  from_head=0
  if [ -n "$run_base" ] || has_local_main "$path"; then
    base_branch=${run_base:-main}
    # Landing a branch on itself would then delete it with the run branch.
    if [ "$base_branch" = "$branch" ]; then
      echo "error: base branch $base_branch is the run branch itself" >&2
      exit 1
    fi
    refuse_other_worktree "$path" "$base_branch" || exit 1
  else
    from_head=1
    base_branch=$(git -C "$path" symbolic-ref --short -q HEAD) || {
      echo "error: $path has a detached HEAD; check out the base branch" >&2
      exit 1
    }
    base_branch=${base_branch#heads/} # --short keeps it if a tag has the name
  fi
  STATE="" SRC=""
  check_repo "$path" "$branch" "$base_branch" || exit 1
  P_NAME[i]=$name P_PATH[i]=$path P_BRANCH[i]=$branch P_BASE[i]=$base_branch P_SRC[i]=$SRC P_STATE[i]=$STATE P_FROM_HEAD[i]=$from_head
  i=$((i + 1))
done <<<"$repos"

# Conflict: set up the worktree for the first conflicting repo and hand over to
# the fix-merge agent. Nothing has landed; the workflow comes back here.
for ((j = 0; j < i; j++)); do
  if [ "${P_STATE[j]}" = conflict ]; then
    prepare_conflict "${P_PATH[j]}" "${P_BRANCH[j]}" "${P_BASE[j]}" "${P_NAME[j]}" || exit 1
    echo "CLOCHE_RESULT:conflict"
    exit 0
  fi
done

# Pass 2: land.
shas=()
for ((j = 0; j < i; j++)); do
  name=${P_NAME[j]} path=${P_PATH[j]} branch=${P_BRANCH[j]} base_branch=${P_BASE[j]}

  # A base that is not checked out here moves without touching the checkout.
  here=1
  if [ "${P_FROM_HEAD[j]}" -eq 0 ] && ! checked_out_here "$path" "$base_branch"; then
    here=0
  fi

  # Local uncommitted state would otherwise block the fast-forward.
  stashed=0
  tag="cloche/merge-result: $branch"
  if [ "$here" -eq 1 ] &&
    git -C "$path" stash push --include-untracked -q -m "$tag" >/dev/null 2>&1 &&
    git -C "$path" stash list | grep -qF "$tag"; then
    stashed=1
  fi

  rc=0
  sha=$(land_repo "$path" "$branch" "$base_branch" "${P_SRC[j]}" "$here") || rc=$?
  if [ "$stashed" -eq 1 ]; then
    restore_stash "$path" || true
  fi
  [ "$rc" -eq 0 ] || exit 1

  remove_daemon_worktree "$path" "$branch"
  remove_module_worktree "$path" "$branch"
  git -C "$path" update-ref -d "$(fix_ref "$branch")" 2>/dev/null || true
  git -C "$path" branch -D "$branch" >/dev/null 2>&1 || echo "warning: could not delete branch $branch" >&2
  echo "Merged $branch into $base_branch ($sha)${name:+ [$name]}"
  if [ -n "$name" ]; then
    cloche set "merged_sha:$name" "$sha" >/dev/null || echo "warning: could not publish merged_sha:$name" >&2
  fi
  shas+=("$sha")
done

merged=$(IFS=,; echo "${shas[*]}")
cloche set merged_sha "$merged"
