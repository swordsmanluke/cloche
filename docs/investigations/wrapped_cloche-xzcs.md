# Why does task wrapped_cloche-6mdg keep failing at step "unknown"?

## Question
Task `wrapped_cloche-6mdg` failed 3 consecutive attempts. The latest was run `v1dn-main`, with the error `step "dev" returned "fail"` and the step shown as "unknown". The ticket is `wrapped_cloche-xzcs`.

## Result
**I could not determine the root cause. The failed run's logs are not in this container.** I did find two things that narrow it down. One is what the error text means. The other is the most likely deterministic cause.

## What I looked at
- `/workspace/.cloche/runs/2i69-main/task.md`. It is the ticket text only. `rulings.md` does not exist, so there are no rulings.
- `ls /workspace/.cloche/runs`. It holds only `2i69-main` and `wrapped_cloche-xzcs` (empty `attempt_count` and `result_nonce` dirs). There is no `v1dn-main` directory.
- `find / -name '*v1dn*'` and `grep -rl '6mdg\|v1dn' /workspace`. The only hits are the ticket, this run's own logs, and `.cloche/intent/scan-state.yaml:42513`, a list of scanned run IDs.
- `/workspace/.cloche/output/*`. These are this investigation's own logs.
- `bd` and `cloche` are not available here, so I could not run `bd show wrapped_cloche-6mdg` or `cloche logs v1dn-main`.
- `repos/cloche/internal/adapters/grpc/server.go:5970-6000` (`repeatFailureSignal`). It builds the ticket text, and `step = "unknown"` when `FailedStep` is empty.
- `repos/cloche/internal/attention/repeatfail.go` (`TaskFailureStreak`, `failedStep`, `lastFailingStep`) and `attention.go:391` (`topLevelRuns`). They compute `FailedStep`.
- `repos/cloche/internal/host/runner.go:1165-1183` (`describeStepFailure`). It builds the error text `step "dev" returned "fail"`.
- `.cloche/main.cloche`, `.cloche/dev.cloche`, `.cloche/scripts/dev-publish.sh`.
- `repos/cloche/docs/investigations/wrapped_cloche-9p2l.md`. This is an earlier investigation with the same "unknown step" symptom. It also could not reach a root cause.

## Findings
1. **The error text names the dispatcher's step, not the cause.**
   - `step "dev" returned "fail"` is `describeStepFailure` on the top-level `main` run.
   - Its `dev` step runs the whole `dev` workflow (`main.cloche`, `workflow_name = "dev"`). So the cause is somewhere inside that child.
2. **"unknown" is a lookup gap, not a recorded step.**
   - `failedStep` only looks at direct children of the `main` run. A child counts only if its state is `Failed` and it has a step execution with result `fail`, `failed` or `error`.
   - If nothing matches, the step is empty and the ticket says "unknown".
   - The `dev` child run should normally match, since `dev.cloche` is a host workflow with `stage`, `build` and `publish`. I could not see the run records, so I do not know why it did not.
   - The ticket itself says nothing about which inner step failed.
3. **Most likely deterministic cause: the task finishes "stuck".**
   - In `dev.cloche`, every failure inside the container workflow `dev-build` goes to `document-stuck`, then `mark-stuck`, then `done`. So `dev-build` can end as success with `implement_status=stuck`.
   - The host step `publish` (`dev-publish.sh`) then prints "TASK STUCK" and the stuck report, and exits 1. That makes `dev` return `fail`.
   - The cause is in the agent's work (test plan, implement, fix or docs hit a blocker), not in the infrastructure.
   - The report is in the `publish` step log and in `stuck-report.md` or `agent-give-up-reason.md` in the run dir. The partial work is on branch `task/wrapped_cloche-6mdg`.
   - Other failures that would repeat on every attempt: `stage-task.sh` failing, `dev-prepare-branch.sh` failing, the `dev-build` 10h timeout, or `dev-publish.sh` failing because the branch is missing after extraction.
   - I have no evidence for which of these happened. This is a hypothesis from the workflow files.
4. **Host scripts follow req-a308.** I read `dev-publish.sh`. It reads the container-written reports with `[ -f ... ]` and prints them. It does not check `! -L`, so it could print a symlinked report. This is a possible req-a308 gap, but it is not the cause of these failures.

## Recommendation
1. On the host, run `cloche logs v1dn-main` and `bd show wrapped_cloche-6mdg`. Look for the `TASK STUCK`, `FATAL:` or `error:` line. That answers the question directly.
2. If it is "stuck", read the stuck report, then either unblock the task description or split the task.
3. Fix the "unknown" attribution. Make `failedStep` search descendants, or fall back to the `dev` step's own child run, so the ticket names `publish` or `build`. The trade-off is a small change in `internal/attention` with tests, and it only improves diagnosis.
4. Optional: add `! -L` to the report reads in `dev-publish.sh` (req-a308). It costs one line.

## What I could not determine
- Which inner step of `dev` failed in `v1dn-main` or in the two earlier attempts.
- Whether all three failures had the same cause.
- Whether the task finished "stuck".
- Why `failedStep` returned empty. I cannot tell whether the `dev` child run was missing, not `Failed`, or had no failing step recorded.

## Follow-ups
I spawned two small `dev` tasks, for recommendations 3 and 4. I spawned no investigation: re-running one needs the `v1dn-main` log mounted into the run directory.
