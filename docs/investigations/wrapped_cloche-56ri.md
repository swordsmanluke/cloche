# Report: why task wrapped_cloche-naq7 "keeps failing at step unknown"

## Question
Task wrapped_cloche-56ri asks why task `wrapped_cloche-naq7` has failed 3 consecutive attempts, with the latest failure "at step unknown" (run vytn-main, error `step "dev" returned "fail"`).

This has two parts:
1. Why is the step reported as "unknown"? This is answerable from code.
2. Why does `dev` fail for naq7? This is not answerable from what I could see (see "Could not determine").

Note: `rulings.md` did not exist in the run dir, so there were no rulings to apply. Only `task.md` was present.

## What I looked at
- `/workspace/.cloche/runs/h7s0-main/task.md`
- `/workspace/.cloche/runs/` and `/workspace/.cloche/output/`. There is no `vytn-main` run dir, and no sqlite db was found with `find / -name "*.db" -path "*cloche*"`.
- `repos/cloche/internal/adapters/grpc/server.go` (`signalRepeatFailure` ~5869, `repeatFailureSignal` ~5900)
- `repos/cloche/internal/attention/repeatfail.go` (`TaskFailureStreak`, `failedStep`, `lastFailingStep`)
- `repos/cloche/internal/adapters/sqlite/store.go` (`scanRun` ~499, `ListRunsByProject` ~611)
- `repos/cloche/internal/host/runner.go` (`describeStepFailure` ~1160), `internal/host/loop.go` (`onAttemptFailed`, ~1064)
- `internal/adapters/web/handler.go` ~1040 and `handler_task_detail.go` ~79 (how other code gets steps)
- Tests: `internal/attention/repeatfail_test.go`, `internal/adapters/grpc/repeatfail_test.go`

## Findings

### 1. "unknown" is a bug in the signal path, not a real step name
- `Loop` calls `signalRepeatFailure` when an attempt fails (`loop.go:1064`).
- `signalRepeatFailure` loads runs with `store.ListRunsByProject` and calls `attention.TaskFailureStreak`.
- `TaskFailureStreak` derives `FailedStep` from `Run.StepExecutions` via `lastFailingStep` (`repeatfail.go:87-97`).
- `repeatFailureSignal` substitutes `"unknown"` when `FailedStep == ""` (`server.go:~5908`).
- The sqlite `scanRun` never populates `StepExecutions`. `runSelectCols` reads only the `runs` table, and no non-test code in the sqlite adapter assigns `StepExecutions`. The comment in `web/handler.go:1040` confirms "GetRun never populates" it. Other code reads steps through `CaptureStore.GetCaptures`.
- So in production `lastFailingStep` always returns `""`, and every repeat-failure signal gets step "unknown".
- The unit tests hand-build runs with `StepExecutions` set (`attention/repeatfail_test.go:15-60`) and the grpc test passes a pre-built streak, so nothing covers the real store path. That is why the bug went unnoticed.
- The error text is correct because it is built differently. `describeStepFailure` runs in the runner on the in-memory run, so `step "dev" returned "fail"` is accurate. The step name is therefore known: `dev`.

### 2. Consequences
- Signal key is `taskID + ":" + step`, so it is always `naq7:unknown`. The intended "one find-out-why task per (task, failed step) pair" dedup is degraded to one per task. A task that later fails at a different step will not get a new task.
- Titles and evidence are misleading ("keeps failing at step unknown"), as seen in this task.
- The self-loop guard (`repeatFailureTitlePrefix`) is title-based and unaffected.

### 3. Why `dev` fails for naq7
Not determinable from this environment (see below). The only evidence is that the host run's `dev` step returned `fail` three attempts in a row.

## Recommendation
Fix the step derivation by populating step data for the runs used in the streak. Options:
- **A (preferred):** in `signalRepeatFailure`, after computing the streak's latest run and its descendants, load captures with `CaptureStore.GetCaptures(runID)`. Merge them the way the web layer does (`mergeCaptures`), and compute the failed step from that. This keeps `ListRunsByProject` cheap. Only the latest attempt's runs need loading. It requires `ClocheServer` to expose the capture store (it already serves GetStatus StepExecutions at `server.go:3372`).
- **B:** make `ListRunsByProject` join step_executions. This is simple but it costs every caller, and the code comments say this list is already expensive for large histories. Not recommended.
- **C:** use `run.ErrorMessage`, which already contains `step "dev" returned "fail"`, as a fallback to parse the step. This is brittle and only a stopgap.

Add a test that goes through a real sqlite store (or a fake that mimics it by leaving `StepExecutions` empty), so the production shape is covered.

Trade-off of A: one extra query per failure at threshold only. The signal fires only when the streak count equals the threshold, so cost is negligible.

## Could not determine
- The actual cause of naq7's `dev` failures. Run `vytn-main` and the earlier two attempts are not present in the workspace (`.cloche/runs` has no such dir, no run DB found). Needs `cloche logs vytn-main` / the run's step output on the host. I spawned an investigate task for that.
- Whether the `dev` failure is itself related to this bug. I found no link: the bug only affects signal labelling.
