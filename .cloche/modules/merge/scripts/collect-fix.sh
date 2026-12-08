#!/usr/bin/env bash
# collect-fix.sh — runs after the fix-merge agent. Verifies the agent's work in
# the conflict worktree is one commit on the base tip with no conflict markers
# or unsafe symlinks, parks it under refs/cloche/merge-fix/<branch> and removes
# the worktree. merge-result.sh then lands that commit as the squashed commit.
# On any problem the worktree is removed, the base branch is untouched and the
# run branch is kept.
set -euo pipefail
. "$(dirname "${BASH_SOURCE[0]}")/lib.sh"

export GIT_AUTHOR_NAME="${CLOCHE_GIT_AUTHOR_NAME:-cloche}"
export GIT_AUTHOR_EMAIL="${CLOCHE_GIT_AUTHOR_EMAIL:-cloche@local}"
export GIT_COMMITTER_NAME="${CLOCHE_GIT_AUTHOR_NAME:-cloche}"
export GIT_COMMITTER_EMAIL="${CLOCHE_GIT_AUTHOR_EMAIL:-cloche@local}"

target=$(cloche get merge_conflict_repo 2>/dev/null || true)
[ -n "$target" ] || { echo "error: merge_conflict_repo not set; no conflict to collect" >&2; exit 1; }
[ "$target" = "-" ] && target=""

repo="" branch=""
repos=$(resolve_repos) || exit 1
while IFS='|' read -r name path b; do
  if [ "$name" = "$target" ]; then repo=$path branch=$b; fi
done <<<"$repos"
[ -n "$branch" ] || { echo "error: no repo '$target' in run context" >&2; exit 1; }

wt=$(module_worktree "$repo" "$branch")
fail() {
  echo "error: $1; branch $branch preserved for review" >&2
  remove_module_worktree "$repo" "$branch"
  exit 1
}
[ -d "$wt" ] && [ ! -L "$wt" ] || fail "conflict worktree $wt is missing"

run_base=$(read_run_base_branch) || fail "cannot tell which branch the run lands on"
if [ -n "$run_base" ] || has_local_main "$repo"; then
  base_tip=$(target_tip "$repo" "${run_base:-main}") || fail "base branch ${run_base:-main} is gone"
else
  base_tip=$(git -C "$repo" rev-parse --verify HEAD)
fi

# The agent should have committed. If it only staged the resolution, commit it
# for them rather than lose the work.
if [ -n "$(git -C "$wt" diff --name-only --diff-filter=U)" ]; then
  fail "conflicts are still unresolved in the worktree"
fi
if [ -n "$(git -C "$wt" status --porcelain --untracked-files=no)" ]; then
  git -C "$wt" commit -q -m "Merge $branch (conflicts resolved)" || fail "could not commit the resolution"
fi

fixed=$(git -C "$wt" rev-parse --verify "HEAD^{commit}")
git -C "$repo" merge-base --is-ancestor "$fixed" "$base_tip" && fail "the fix-merge agent made no commit"
# One commit directly on a commit the base branch descends from (the base may
# have moved since the worktree was made; landing recomputes against the tip).
parents=$(git -C "$repo" rev-list --parents -n1 "$fixed")
set -- $parents
[ "$#" -eq 2 ] || fail "the resolution must be exactly one commit on the base tip"
git -C "$repo" merge-base --is-ancestor "$2" "$base_tip" || fail "the resolution is not based on the base branch"

# No leftover conflict markers on lines the resolution added.
if git -C "$repo" diff -U0 "$2" "$fixed" | grep -qE '^\+(<<<<<<< |>>>>>>> |=======$)'; then
  fail "conflict markers remain in the resolution"
fi
refuse_unsafe_symlinks "$repo" "$2" "$fixed" || fail "unsafe symlink in the resolution"

git -C "$repo" update-ref "$(fix_ref "$branch")" "$fixed"
remove_module_worktree "$repo" "$branch"
echo "Collected resolution $fixed for $branch"
