# merge

Lands a finished run's result branch on the base branch as one squashed commit, in every
repo the run extracted into. See `docs/modules.md` and
`docs/plans/2026-12-06-git-transport-design.md` §2.5.

## Provides

| Workflow | `kv:` | `out:` | Behavior |
|---|---|---|---|
| `merge-result` | reads `child_branch`, or `child_repos` with `child_branch:<repo>` and `child_repo_path:<repo>` | `merged_sha` (comma-separated for multi-repo; also `merged_sha:<repo>`) | Per repo: `git merge-tree --write-tree`, `git commit-tree` on the base tip, `git merge --ff-only` in the project directory. One squashed commit per run. A moved base is recomputed and retried. Deletes the run branch on success, removing `.gitworktrees/cloche/<suffix>` first if the daemon made one (never read). No worktree is created. A conflict fails the step (`fakeFixMerge` mock: conflict handling is not implemented yet), before any repo lands. |
| `discard-result` | same keys | — | Deletes the run branch (and the daemon worktree, if present) in every repo without landing it. |

Both are host workflows. `merge-result` declares no `kv:` contract because a multi-repo run
has no bare `child_branch` key; the script reports a missing key itself.

## Inputs and configuration

- `CLOCHE_PROJECT_DIR`: the repo for a single-repo run (default `.`).
- `CLOCHE_GIT_AUTHOR_NAME` / `CLOCHE_GIT_AUTHOR_EMAIL`: identity of the squashed commit (default `cloche` / `cloche@local`).
- `CLOCHE_MERGE_MAX_ATTEMPTS`: recompute attempts when the base keeps moving (default 5).

Safety: the run's tree is refused if it adds or changes a symlink whose target is absolute
or escapes the repository. Only git objects are read; nothing the container wrote to disk is
copied or published.

## Prerequisites

- `git` 2.38 or newer on the host `PATH` (`merge-tree --write-tree`).
- `cloche` on the host `PATH` (`cloche get|set`), and GNU `realpath`.
- The project directory has the base branch checked out.

## Credentials

None.
