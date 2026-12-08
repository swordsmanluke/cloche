# merge

Lands a finished run's result branch on the base branch as one squashed commit, in every
repo the run extracted into. See `docs/modules.md` and
`docs/plans/2026-12-06-git-transport-design.md` §2.5.

## Provides

| Workflow | `kv:` | `out:` | Behavior |
|---|---|---|---|
| `merge-result` | reads `child_branch`, or `child_repos` with `child_branch:<repo>` and `child_repo_path:<repo>`; optionally `run_base_branch` | `merged_sha` (comma-separated for multi-repo; also `merged_sha:<repo>`) | Per repo: `git merge-tree --write-tree`, `git commit-tree` on the base tip, then moves the [base branch](#base-branch). One squashed commit per run. A moved base is recomputed and retried. Deletes the run branch on success, removing `.gitworktrees/cloche/<suffix>` first if the daemon made one (never read). No worktree for a clean merge. A conflict (`merge-tree` exits 1) lands nothing yet: the module creates the only worktree it ever makes, at `<repo>/.gitworktrees/merge/<suffix>` on the base tip, runs `git merge --squash <run branch>` there to leave the conflicts in files, publishes `worktree_path`, `base_branch` and `merge_conflict_repo`, and runs its `fix-merge` agent step (`prompts/fix-merge.md`, agent `claude`). `collect-fix` then checks the agent made one commit on the base with no conflict markers or unsafe symlinks, parks it under `refs/cloche/merge-fix/<branch>` and removes the worktree; `merge-result` re-runs and lands that commit as the one squashed commit. Every repo lands only once none conflicts, so a failed fix (worktree removed, base untouched, run branch kept) leaves all repos unchanged. |
| `discard-result` | same keys | — | Deletes the run branch, the daemon worktree and the module's conflict worktree (and parked resolution), if present, in every repo without landing it. |

Both are host workflows. `merge-result` declares no `kv:` contract because a multi-repo run
has no bare `child_branch` key; the script reports a missing key itself.

## Base branch

The run context key `run_base_branch` names one branch that every repo of the run lands on.
The daemon sets it for runs with a base branch (`cloche run --base`, a task's stored base).
Without it, each repo lands on its local `main`, or if it has none on the branch it has
checked out (a detached HEAD is then refused).
`base_branch` is not an input: the module publishes it on a conflict.

| The branch named by `run_base_branch` | What happens |
|---|---|
| is checked out in the repo | Uncommitted changes are stashed, `git merge --ff-only`, stash restored. |
| is not checked out in the repo (HEAD may be detached) | Only the ref moves (`git update-ref` compare-and-swap). The checkout, index and uncommitted files are not touched. |
| exists only as `origin/<branch>` | A local branch is created at the landed commit, on top of `origin/<branch>`. Nothing is fetched or pushed. |
| exists neither locally nor on origin, or is checked out in another worktree | The step fails, no repo lands and the run branches are kept. |

## Inputs and configuration

- `CLOCHE_PROJECT_DIR`: the repo for a single-repo run (default `.`).
- `CLOCHE_GIT_AUTHOR_NAME` / `CLOCHE_GIT_AUTHOR_EMAIL`: identity of the squashed commit (default `cloche` / `cloche@local`).
- `CLOCHE_MERGE_MAX_FIX_ROUNDS`: fix-merge rounds per run before giving up (default 3).
- `CLOCHE_MERGE_MAX_ATTEMPTS`: recompute attempts when the base keeps moving (default 5).

Safety: the run's tree is refused if it adds or changes a symlink whose target is absolute
or escapes the repository. Only git objects are read; nothing the container wrote to disk is
copied or published.

## Prerequisites

- `git` 2.38 or newer on the host `PATH` (`merge-tree --write-tree`).
- `claude` on the host `PATH` for the `fix-merge` agent step (conflicts only).
- `cloche` on the host `PATH` (`cloche get|set`), and GNU `realpath`.
- Without `run_base_branch`, a repo with no local `main` has the base branch checked out.

## Credentials

None.
