# 5. How Changes Land

The agent works on a *copy* of your project inside the container. Getting its
changes back onto your branch is the daemon's job plus one generated script —
you never create branches or worktrees yourself.

## What the daemon does automatically

Around every container sub-workflow (the `develop` step in `main`):

1. **Before**: creates a branch `cloche/<attempt>-<container>` and a matching
   git worktree at `.gitworktrees/cloche/<suffix>`, and publishes the branch
   name in the KV store as `child_branch` (plus `child_run_id`).
2. **After**: copies the container's `/workspace` into that worktree and
   commits it on the branch.
3. **On success**: removes the worktree. **On failure**: keeps it, so you can
   inspect exactly what the agent produced.

So by the time the `merge` step runs, the agent's work is already a committed
branch in your repo.

## What merge-result does

`merge-result` is a slot filled by the `merge` module vendored in
`.cloche/modules/merge` (bound in `host.cloche`). It reads the branch and never
checks anything out except the fast-forward of a checked-out base branch:

1. Reads `child_branch` (or `child_repos` plus the per-repo keys) from the KV
   store.
2. Merges the run branch into the base branch's tip in memory
   (`git merge-tree --write-tree`), and records the result as **one squashed
   commit** on top of that tip.
3. Moves the base branch to it. If the base branch moved in the meantime, it
   recomputes and retries.
4. Deletes the run branch (and the daemon's worktree, if there is one), and
   publishes `merged_sha`.

A run that extracted into several repos lands in each of them.

The [base branch](../USAGE.md#task-base-branch) is the one named
by `cloche run --base` or by the task (`base_branch` field, `base:` label, or the value stored
on it for `cloche run --issue`). With none it is your local `main`, even if you have another
branch checked out; a repo with no local `main` uses the checked-out branch. If the target is
not checked out, only its ref moves and your checkout is left alone. An older vendored
`merge` module does not follow these rules; [update it](../USAGE.md#task-base-branch).

## When the merge conflicts

`merge-result` fails and keeps the run branch, so the workflow unclaims the task
and stops the loop for a human. (Automatic conflict resolution is coming to the
module; until then resolve it by hand: `git merge --squash cloche/<suffix>`.)

On the failure path of `develop`, `discard-result` deletes the run branch
without landing it.

## Debugging a failed run

The run branch is kept when the merge fails. `git log cloche/<suffix>` shows
what the agent committed; `git branch -D cloche/<suffix>` clears it once you're
done. If the daemon still left a worktree under `.gitworktrees/cloche/`,
`git worktree remove --force` removes it.

**Next:** [6. Swapping the task tracker](6-swapping-the-task-tracker.md)
