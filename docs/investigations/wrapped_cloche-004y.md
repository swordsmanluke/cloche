# wrapped_cloche-004y — Which console-only JSON APIs are now dead?

## Question
`GET /api/projects/{name}/tasks/stack` and other endpoints that only the old console used may be unused.
Check callers; list the dead ones to remove with their tests and docs.

## Caveat: rulings.md was missing
`/workspace/.cloche/runs/wbcs-main/rulings.md` does not exist, so no binding rulings were applied. The only
rulings I could see are those cited in `features/console_removal.feature` (CLOCHE-Q362/Q363). Please
confirm nothing else applies.

## What I looked at (all under /workspace/repos/cloche, read-only)
- Routes: `internal/adapters/web/handler.go:343-386` (`h.route(...)` table).
- Browser callers: `grep -n "/api/\|fetch(\|EventSource" internal/adapters/web/static/*.js internal/adapters/web/templates/*.html`.
  Also the server-rendered `data-url`s: `handler_attention_panel.go:165-192`, `handler_status.go:181-219`.
- Non-browser callers: `grep -rn '/api/' --include=*.go cmd internal test features`, `.cloche/scripts`, `docs/USAGE.md`, `cmd/cloche/help.go`.
- Contract tests: `features/console_removal.feature`, `features/console_removal_l1_test.go`, `features/console_removal_l2_test.go`
  (`addressesServed`, ~line 380).
- Shared helpers: a per-symbol grep of `handler_task_stack.go`, `handler_task_detail.go` and `handler_activity.go`
  for uses outside their own file. No `staticcheck`/`deadcode` is installed, so this is a grep, not a compiler result.

## Findings

### Live callers (keep)
| Endpoint | Caller |
|---|---|
| `GET /api/projects` | `cmd/cloche/health.go:64`; `static/status-recent.js:232` |
| `GET /api/recent-runs` | `static/status-recent.js:178` |
| `GET /api/projects/{name}/tasks` | `cmd/cloche/main.go:1504` |
| `POST .../tasks/create`, `.../tasks/update` | `cmd/cloche/tasks_phase.go:208`; pinned by the "machine requests" scenario |
| `POST .../tasks/{id}/release`, `/close`, `/run-once` | `static/task-page.js:6,39`; attention-panel buttons (`handler_attention_panel.go:177-184`) via `status.js` |
| `POST .../attention/mute` | attention panel (`handler_attention_panel.go:192`) |
| `POST /api/runs/{id}/stop` | attention panel and running table (`handler_status.go:181,217`) |
| `DELETE /api/projects/{name}` | `templates/project_head.html:32`, `static/project.js:70` |
| `POST .../signals` | `.cloche/scripts/check-main-report-red.sh:59`; documented in USAGE.md and `help.go` |
| `POST .../trigger` | no in-repo caller, but the feature file lists it under "machine requests" that must keep working |
| `DELETE /api/runs/{id}/container` | feature file scenario "client deletes the container by its run address" |
| `GET /api/runs/{id}` | `features/container_start_timings_test.go:110`; `features/run_state_step_view_test.go:133` requires the doc to name it |
| `GET /api/runs/{id}/stream` | `test/regression/testenv.go:213` (the regression harness reads it) |

### No caller other than tests and docs (removal candidates)
No JS, template, CLI, host script or Go non-test code calls these:

1. `GET /api/projects/{name}/tasks/stack` (`handleAPITaskStack`, `handler_task_stack.go`; ~967 lines of test in `handler_task_stack_test.go`; one use in `handler_system_project_test.go:90`).
   The doc describes it as "backs the console". `repo_counts`, `needs_you[].key` and the Done cursor exist only for it.
2. `GET /api/projects/{name}/tasks/{taskId}/attempts` (`handleAPITaskAttempts`). The doc says it "backs the centre pane's attempt tabs", which is the old console.
3. `GET /api/runs/{id}/branch`, `/diff`, `/console` (`handler_task_detail.go`). The doc says "for the header's Console action".
4. `GET /api/activity` (`handler_activity.go`, `handler_activity_test.go`). The only JS reference is the doc.
5. `GET /api/runs/{id}/steps/{step}/output` and `/input` (`handler.go:1077-1113`, `handler_step_input_test.go`). The run page is server-rendered, with step `data-url`s pointing at the page.
6. `GET /api/projects/{name}/workflows` and `.../steps/{step}/content`. The project workflows page is server-rendered (`project-workflows.js` has no fetch).
7. `GET /api/runs/{id}/logs`, `GET /api/attempts/{id}/stream`, `GET /api/attempts/{id}/logs`.
   These are tested (`handler_attempt_test.go`, `handler_stream_test.go`) but have no caller. `/api/runs/{id}/logs` is the "Load earlier" backfill for `/stream`.
8. `GET /api/projects/{name}/attention`. The `cmd/cloched/main.go:171` comment mentions it, but nothing calls it.

Groups 1–4 were plainly console features. Groups 5–8 are less certain: they may be used by external clients, because `docs/web-dashboard.md:157` calls the API "stable".

### Constraints on removing
- `features/console_removal_l2_test.go` (`addressesServed`) requires every address listed in `docs/web-dashboard.md` to be served.
  So the docs lines and the routes must be removed in the same change, or that scenario fails.
- A removed `/api/` route already answers a JSON 404 (`handler.go:393-399`), so no extra shim is needed.
- Helpers in the candidate files are shared with live code. Do not delete these files wholesale.
  - `handler_task_stack.go`: `runRepositories`, `repositoriesForRun`, `runStartTime`, `currentUnitStart`, `currentStepStart`, `attemptNumber`, `taskDisplayTitle` (used by `handler_status_live.go`, `handler_recent_runs.go`, `handler_attention_panel.go`, `handler.go`) and `TaskStackRepoCounts` (`ports/store.go`).
  - `handler_task_detail.go`: `apiAttempt` and `attemptsFromRuns` (used by `task_page_data.go` and `handler_run_page.go`).
  - `handler_activity.go`: `ordinal` (used by `handler.go` and `handler_task_stack.go`).
  Remove the handler, then remove only what the compiler shows is unreferenced.
- Tests that use these endpoints as a convenient way to check shared logic (for example the stack tests checking repository grouping) should be ported to the live callers, not just deleted.

## Recommendation
Remove groups 1–4 now. They are console-only, named in the task, and their docs say so.
The change is mechanical: route, handler, tests, doc bullets, then the newly unreferenced helpers.
Put the scope for groups 5–8 to the human first. They are probably dead too, but the docs promise stability, `/api/runs/{id}/stream` is used by the regression harness, and I can't see external consumers.
If they say remove them, the harness needs another way to follow a run (gRPC, or keep `/stream`).

Trade-offs: removal of 1–4 shrinks about 2k lines of code and tests, and the doc stops promising console-only shapes.
The cost is breaking any outside script that curled them. None exists in this repo, but I can't see outside it.

## Could not determine
- Whether any external client (user scripts, other repos, dashboards) calls groups 1–8. Only this repo was searchable.
- Which helpers become unreferenced after removal. That needs a compile and unused check, which needs a code change and is out of scope here.
- Whether `.cloche/` host workflows or user project workflows call these over HTTP. The in-repo ones do not.
- The missing rulings.md.
