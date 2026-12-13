# Report: repeat-failure signal "unknown" step (wrapped_cloche-qlgl)

## Question
Does current main still title a repeat-failure signal "keeps failing at step unknown" when the latest failed attempt's run error is `step "dev" returned "fail"`? Or was ixd3's signal only wrong because the daemon (built from 3.50.18) predates the fix g686 (3.50.31)?

## Answer
**Already fixed on main. Only a daemon rebuild is needed. No task spawned.**

Main is at 3.50.49 (`git log`: `d611623 Version 3.50.49`), which is later than 3.50.31. The fix is `loadAttemptSteps` plus its call in `signalRepeatFailure` (`internal/adapters/grpc/server.go:5920`, `:5948`).
- The commit hash 04fee2cd could not be checked. The checkout has one commit, so `git cat-file`/`git log` can't find it. The code is in the tree, so I can't name the commit.
- I did not see the daemon's actual build. It is assumed to be 3.50.18, as the task says.

## What I looked at
- `internal/adapters/grpc/server.go` (`signalRepeatFailure`, `loadAttemptSteps`, `repeatFailureSignal`): when the streak's `FailedStep` is empty, it loads completed step captures (`Result != ""`) for the host run and its descendants.
- `internal/attention/repeatfail.go`: `FailedStep` is the deepest failing child step, else the host's last step with a failing result.
- `internal/host/runner.go`:
  - `describeStepFailure` (~1160) builds `step "dev" returned "fail"` from the host run's own `StepExecutions`.
  - So the host run did have a `dev` step with result `fail`.
  - Those steps are saved as captures twice: live in `hostStatusHandler.OnStepStart`/`OnStepComplete` (~1317-1360) and again at run end (~391-398).
  - A host run that fails at a sub-workflow step therefore has captures with `dev`=`fail`.
- Existing scenarios `features/repeat_failure_step_name.feature` and `repeat_failure_step.feature` cover the capture path.

## Reproduction (on main, in a scratch copy `/tmp/clo`, repo untouched)
I added a temporary test in `internal/adapters/grpc`. It used a real sqlite store and `NewClocheServerWithCaptures`, three failed attempts (the default threshold is 3), and a host run with `ErrorMessage = step "dev" returned "fail"`. Run with `GOPROXY=off go test ./internal/adapters/grpc -run TestIxd3 -v`. Results:

| Stored data | Key | Title |
|---|---|---|
| host captures `dev`=fail only | `T:dev` | Find out why task T keeps failing at step dev |
| host captures `dev`=fail + failed child run, no child captures | `T:dev` | ...step dev |
| host captures `dev`=fail + child captures `test`=fail | `T:test` | ...step test |
| no captures at all | `T:unknown` | ...step unknown |

So the ixd3 case, with the captures a real host run holds, gives `T:dev` and a title naming dev.

## Residual gap (not a reason to act now)
- The only route to `unknown` is a failed attempt with no capture rows. Then `ErrorMessage` is ignored, though it names the step.
- I found no evidence that this happens in practice for host runs, because `runner.go` always writes captures.
- If the user still sees `unknown` after rebuilding the daemon, that would point to missing captures. That would be a different bug, and the `ErrorMessage` fallback in the task's "What" section would only mask it.

## Not determined
- The daemon's build version, and whether ixd3's captures actually existed in its store.
- The fix commit hash (history is squashed).
- I did not run the repo's full test suite. The `features` package takes more than 10 minutes, and the one run I tried failed for reasons I did not look into.

## Recommendation
Rebuild and restart the daemon (>= 3.50.31) and close qlgl. Spawn nothing. If `unknown` recurs on a current daemon, investigate the capture store for that run before adding the `ErrorMessage` fallback.
