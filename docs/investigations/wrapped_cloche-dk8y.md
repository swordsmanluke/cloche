# Report: why does wrapped_cloche-ixd3 keep failing at step "unknown"? (task wrapped_cloche-dk8y)

## Question
Task ixd3 failed 3 consecutive attempts; latest run 5fkx-main, error `step "dev" returned "fail"`, signal key `cloche / wrapped_cloche-ixd3:unknown`.

## What I looked at
- `/workspace/.cloche/runs/dxjn-main/task.md`. `rulings.md` does NOT exist, so there were no rulings to apply.
- `/workspace/.cloche/runs/`, `.cloche/output/`: only this investigation's own files. No run 5fkx-main, no logs, no step captures, no run DB for ixd3 (`find / -name '*5fkx*'` and `grep -rl ixd3` found nothing).
- `repos/cloche/internal/adapters/grpc/server.go` (`repeatFailureSignal`, `signalRepeatFailure`, `loadAttemptSteps`, ~5890-6000)
- `repos/cloche/internal/attention/repeatfail.go` (`TaskFailureStreak`, `failedStep`, `lastFailingStep`)
- `repos/cloche/internal/host/runner.go` (`describeStepFailure`, ~1160-1180)
- `repos/cloche/internal/domain/run.go` (`FindFirstFailedStep`)

## Findings
1. **"unknown" is not a workflow step. It is a placeholder.** `repeatFailureSignal` sets `step = "unknown"` when `FailureStreak.FailedStep == ""`. That is the signal's wording, not a finding about the failure.
2. **The real failing step is already known: `dev`.** The error text `step "dev" returned "fail"` comes from `describeStepFailure` (runner.go), which uses `run.FindFirstFailedStep()` on the host run. So the host run did record a failed `dev` step when it completed. The signal path never saw that step.
3. **Why the signal path missed it (code-level cause).** `TaskFailureStreak` gets runs from `ListRunsByProject`, and those listings carry no `StepExecutions`. `lastFailingStep` therefore returns "". `signalRepeatFailure` tries to repair this via `loadAttemptSteps`, which reads the capture store. If that returns nothing, `FailedStep` stays empty. Reasons it could return nothing: `s.captures == nil`, no capture rows with a non-empty `Result`, or the failing step living in a run not reachable through ParentRunID. Which one happened for 5fkx-main I could not determine.
4. **A second gap.** `FailureStreak.Error` already holds `step "dev" returned "fail"`, but nothing falls back to it when `FailedStep` is empty.
5. **Why `dev` itself fails** (the actual root cause of the 3 failures): NOT DETERMINED. The `dev` step is an agent/script step that returned `fail`. The needed evidence (run 5fkx-main's step output, `.cloche/runs/ixd3`, the two earlier attempts) is not present in this workspace. The repo HEAD commit (`e766036` "a dispatcher sends tasks that change no behaviour past the BDD gates") hints at recent gate changes, but I have no evidence linking it to ixd3.

## Recommendation
- Treat "unknown" as a reporting defect. Fix it with a small change: when `FailedStep == ""`, fall back to the step name quoted in the run's error message (or have the host runner persist the failed step on the run). The signal then reads `...:dev` and points at the right place.
  - Trade-off: parsing a quoted name out of an error string is brittle. Storing `FailedStep` on the run is cleaner but touches the schema.
  - Changing the key also changes signal dedup identity. Existing `:unknown` signals won't match new `:dev` ones.
- To diagnose ixd3 itself, someone with host access must run `cloche` against the project (for example `cloche list --runs` and the log for run 5fkx-main and the two earlier attempts) and read the `dev` step's output. That needs the host DB, which this sandbox lacks. I did not spawn a task for it because it can't run from here either.

## Not determined
- The root cause of the `dev` failures.
- Which of the capture-loading cases in finding 3 applied.
- Whether the earlier two attempts failed at the same step.
