# Why does task wrapped_cloche-n2cz keep failing in `system-design`?

## Question
Task `wrapped_cloche-n2cz` failed 3 consecutive attempts. The latest was run `oasc-main`, with the error `step "system-design" returned "fail"` and the step reported as "unknown". The task is `wrapped_cloche-9p2l` (signal ticket).

## Result
**The root cause could not be determined from the evidence available in this container.** The report lists what is missing, what I checked, and how to get the answer.

## What I looked at
- `/workspace/.cloche/runs/ajrp-main/task.md`. It is the signal ticket text only.
- `/workspace/.cloche/runs/ajrp-main/rulings.md`. It does not exist, so there are no rulings.
- `ls /workspace/.cloche/runs/`. It holds only `ajrp-main` and `wrapped_cloche-9p2l`, which has `attempt_count` and `result_nonce` directories. There is no `oasc-main` and no earlier run directory.
- `find /workspace -name '*oasc*' -o -name '*n2cz*'` and `grep -rl n2cz`. There were no hits in the files or in `git log --all`.
- `/workspace/.cloche/output/*`. It holds only this investigation's own logs.
- `/workspace/.cloche/design/`. It does not exist, so there is no saved draft or `.base` file for n2cz.
- `bd`, `saga` and `cloche` are not installed here, so I could not run `bd show wrapped_cloche-n2cz` or `cloche logs`.
- `.cloche/design.cloche`, `scripts/design-stage.sh`, `design-submit.sh`, `route-task.sh`, `lib/task-state.sh`, `check-questions.sh` and `design-check.sh`. I read these to list how a `system-design` run can return `fail`.
- `repos/cloche/internal/adapters/grpc/server.go:5976`. This is where the step name falls back to `"unknown"`. I did not read it closely.

## Findings
1. **The "unknown" step means the failing step was not recorded.** The failure is attributed to the whole workflow (`system-design`) rather than to one of its steps. The run's own log is needed to see which step failed.
2. **In `system-design`, `fail` is not returned by `write` or `submit` alone.** `design.cloche` aborts on any failure, so a run can fail at any of these places:
   - **`stage`** (`design-stage.sh`). It dies if the task description lacks the `design-doc: docs/<path>.md` or `saga-feature: <slug>` lines, or if `saga`/`bd` calls fail. This would repeat on every attempt. It is the most likely cause of a deterministic 3x failure.
   - **`write`**, the container workflow. It fails if the agent gives up or returns `fail`, if `max_attempts = 8` is used up by rejected drafts or `asked` rounds, if `ask` fails (for example a Saga outage or no answer), or at the 3h/60m timeouts.
   - **`submit`** (`design-submit.sh`). It dies if `design.md` is missing, empty or a symlink, or if the doc changed on `main` since the draft started. That check compares `main:$doc` with `.cloche/design/<id>.base` and prints "changed on main since this draft started". A retry does not clear this, because the stale `<id>.md` and `.base` stay until someone deletes them. If the cause is a leftover `.base`, it would fail the same way on every attempt.
3. **The host scripts follow req-a308.** `design-submit.sh`, `lib/task-state.sh` (`spawn_import`), `design-check.sh` and `check-questions.sh` all check `-f` and `! -L` before using container-written files. I found nothing there that needs fixing.
4. **Routing probably worked.** The task reached `system-design`, so `route-task.sh` accepted its `workflow:system-design` label.

## Recommendation
Get the failed run's log, then triage by which step failed. The log lives on the host, not in this container:
- Run `cloche logs oasc-main`, or read the run directory, for the `FATAL:` or `error:` line. Every host script prints one.
- Run `bd show wrapped_cloche-n2cz` to check that the description has valid `design-doc:` and `saga-feature:` lines.
- Check whether `.cloche/design/wrapped_cloche-n2cz.{md,base}` exists on the host. If the failure is the "changed on main" error, merge by hand from the `.md` or delete both files to redo the round.

The trade-off is that deleting the draft files loses the earlier draft. Copy it out first.

## What I could not determine
- Which step of `oasc-main`, or of the two earlier attempts, failed.
- Whether the three failures had the same cause.
- The content of the n2cz description and labels.
- Whether a Saga or `bd` outage was involved.

## Follow-ups
I spawned none. The evidence supports no specific fix or `dev` task. A re-run of this investigation needs the `oasc-main` log mounted into the run directory.
