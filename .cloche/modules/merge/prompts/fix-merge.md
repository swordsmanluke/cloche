# Fix Merge Conflicts

The merge module could not land the agent's result branch on the base branch
cleanly: the two conflict. It created a worktree at the base branch's tip and
ran `git merge --squash` there, so the conflicts are sitting in the files now.
Everything you need is filled in below from the run's key-value store via prompt
template variables:

- Worktree with the conflicts left in its files: {{ $worktree_path }}
- Base branch being merged into: {{ $base_branch }}

Do this:

1. Run `git -C {{ $worktree_path }} status` and list the unmerged paths
   (`git -C {{ $worktree_path }} diff --name-only --diff-filter=U`).

2. Resolve each conflicted file semantically: read both sides, understand what
   each change was for, and integrate them. Do not just pick one side and do not
   leave any `<<<<<<<`, `=======` or `>>>>>>>` markers. After editing each file
   run `git -C {{ $worktree_path }} add <file>`.

3. Run the project's build and tests in the worktree if they are quick and the
   conflict touched code.

4. Commit the resolution as ONE commit on top of the current HEAD:

   git -C {{ $worktree_path }} commit -m "<what the merged change does>"

Do not run `git merge --abort`, `git reset`, `git rebase` or `git checkout` of
another branch, do not create more than one commit, and do not touch any other
directory or branch. The module lands your commit as the squashed commit and
removes the worktree itself after you report success.

Report success when the resolution is committed; report fail if the conflicts
cannot be resolved. Nothing is changed on the base branch in that case.

## Reporting your result (required)

When you are completely done, print exactly one of these markers as the final line of your output:

- `CLOCHE_RESULT:{{ $result_nonce }}:success` — the task is complete (and tests pass, where applicable)
- `CLOCHE_RESULT:{{ $result_nonce }}:fail` — you could not complete the task

An agent that exits without printing a marker is treated as failed, regardless of what the prose says.
