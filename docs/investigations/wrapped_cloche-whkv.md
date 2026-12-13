# Report: why does wrapped_cloche-epsu keep failing at `land`?

## Question
Task wrapped_cloche-whkv: wrapped_cloche-epsu failed 3 consecutive attempts; latest run z6i0-main, error `step "land" returned "fail"`, reported step "unknown".

## What I looked at
- `/workspace/.cloche/runs/qw6v-main/task.md` (the bd output above). `rulings.md` does not exist, so there are no rulings.
- `/workspace/.cloche/runs/`, `/workspace/.cloche/output/`: no run z6i0-main, no logs, no KV, no task/epsu data. Only this run's own files are present.
- `git for-each-ref` in `/workspace/repos/cloche`: no `task/*epsu*` branch and no `refs/cloche/carry/*`. `grep -rl epsu` over the repo finds nothing. `bd` and `.beads` are not available.
- `/workspace/.cloche/main.cloche`: `land:fail -> unclaim`, so every land failure resets the task to open and it is retried. The error text names only the step, not the cause.
- `/workspace/.cloche/scripts/land-task.sh` and `scripts/lib/land-local.sh`: every `exit 1` path is a candidate cause.

## Findings
1. **The actual cause cannot be determined from this environment.** The land script's stdout and stderr (`exec 2>&1`) would show it, and that log is not here.
2. The "step unknown" label is a reporting gap. The signal carries only "step land returned fail", with no script output.
3. Ways `land` exits non-zero, in script order. Each prints a distinct message, so the log identifies which one:
   - `branch $branch does not exist` (result_branch KV is stale or the branch was deleted).
   - `changes nothing relative to main` (the squash is empty). This repeats forever if the work is already on main or the branch has no net diff.
   - `REBASE CONFLICT`. For `code` tasks the work is saved as a carry bundle and replayed next attempt. For non-code tasks (investigate, design, review) there is no carry, so it conflicts on every attempt. That is a likely cause of repeated failure.
   - `built on a stale tree` (deletes or reverts relative to the fork point). This is deterministic on retry.
   - `go vet ./...` does not compile on top of main. This is deterministic until the branch changes or main is fixed.
   - Duplicate godog step text, which gets a carry with instructions.
   - New `godog.ErrPending` steps.
   - `could not fast-forward local main; uncommitted changes in repos/cloche are in the way`. A dirty shared checkout makes every land fail until it is cleaned.
   - `main kept moving` after 3 tries.
   - Environment failures under `set -uo pipefail` plus the ERR trap, which prints `FATAL: ... line N`: `bd`, `jq`, `bumpver` or `go` missing, or no creds.
4. Most of these are deterministic, so retrying without changing anything fails the same way. The three failures are consistent with one persistent cause, such as vet failure, stale tree, empty squash, non-code conflict or a dirty checkout.

## Recommendation
Read the `land` step log for run z6i0-main, for example `cloche status`/`cloche logs` on the host, or the run's `output/` directory. The first `error:`, `REBASE CONFLICT` or `FATAL:` line gives the cause. Then:
- vet, stale or duplicate-step failures: the dev task must be fixed or replayed.
- Dirty checkout: clean `repos/cloche`.
- Empty squash: close the task manually.

Trade-off for a tooling fix: have `unclaim.sh` or the failure signal include the last lines of the land output and the real failing step. This costs a small change, and the next stuck task becomes diagnosable without host access. It is not an urgent product change.

## Could not determine
- The actual failure reason, the task type and the attempts' logs.
- Whether any carry bundle or task branch exists. The host holds that state, not this container.

I could not re-check any of this against the failing run.
