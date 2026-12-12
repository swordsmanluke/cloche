# Report: why does task wrapped_cloche-naq7 fail at step `dev` (run vytn-main)?

## Question
Task wrapped_cloche-r75p: inspect run `vytn-main` and the two earlier failed attempts of wrapped_cloche-naq7 (cloche logs / step outputs); find why step `dev` returns `fail` three times; report root cause and fix.

## Result: cannot be determined from this workspace
The task itself says "The host has run data this workspace lacks". Confirmed. The task has no `rulings.md` (none exists in the run dir), so there were no rulings to apply.

## What I looked at
- `/workspace/.cloche/runs/tyoj-main/task.md` is the only file there.
- `ls /workspace/.cloche/runs/`: only `tyoj-main` and `wrapped_cloche-r75p` (the latter holds just `attempt_count` and `result_nonce`). No `vytn-main`, and no dirs for the two earlier attempts.
- `find / -name '*vytn*' -o -name '*naq7*'` (excluding /proc): no hits.
- `/workspace/.cloche/output/` (`full.log`, `llm-investigate.log`, `calls/`): about 1 KB, only this investigate run's own logs. There is no `naq7` or `vytn` in them.
- `/workspace/.cloche/runs/h7s0-main/report.md`, which the task cites, does not exist here.
- `repos/cloche/docs/investigations/wrapped_cloche-56ri.md` is a prior report on the same incident. It reached the same limit: it explained the "unknown" label (sqlite `scanRun` never fills `StepExecutions`, so `lastFailingStep` returns "" and `repeatFailureSignal` substitutes "unknown") but could not find why `dev` fails.
- `grep -rn 'naq7\|vytn' repos/cloche`: only that prior report.

## What is known
- `dev` is the host workflow in `.cloche/dev.cloche`: `stage` (`.cloche/scripts/stage-task.sh`) -> `build` (container workflow `dev-build`) -> `publish` (`.cloche/scripts/dev-publish.sh`).
- The error `step "dev" returned "fail"` names the workflow's overall result. The inner step that actually failed (`stage`, `build` or `publish`) is not in that message. This is a reason the label gives no hint of the cause.
- `publish` fails when the container reported `implement_status=stuck` (the comment in `dev.cloche` says the help-needed report is printed to the log). Other possible failures are staging errors and container or build errors. I have no evidence for any of them.
- Three consecutive failures at the same step fits a deterministic cause: bad staging input, a task-specific contract or test failure, or an agent that is stuck. I did not verify this and it is not a finding.

## Recommendation
This needs the host, which has the run store. Someone with host access should run:
1. `cloche logs vytn-main`, and the same for the two earlier runs of naq7 (`cloche list` / `bd show wrapped_cloche-naq7` for ids).
2. Find which inner step (`stage`, `build` or `publish`) failed, and read that step's output. If it is `build`, look at the `dev-build` sub-steps (`test`, `fix`, `contract`, ...).
3. Check whether all three attempts failed at the same inner step with the same message. If they did, the fix is specific to the task or its inputs. If the messages differ, it is not one root cause.

I did not find a fix, because I did not find a cause. I will not guess one.

Trade-off: another investigate task here would hit the same wall. The data has to come from the host, either by running those commands there or by copying the run dirs and logs into `/workspace/.cloche/runs/`. I spawned no follow-up task for that reason. The "unknown" label bug is already covered by `docs/investigations/wrapped_cloche-56ri.md` and the h7s0 report.

## Could not determine
- Root cause of the three `dev` failures.
- Which inner step failed.
- Whether the three attempts share a cause.
