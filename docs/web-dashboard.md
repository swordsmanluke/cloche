# Web Dashboard

The web dashboard is a browser UI for monitoring and managing Cloche runs — a single-page
console shell with live task tracking, without needing the CLI.

## Enabling the Dashboard

`cloche init` creates `~/.config/cloche/config` with the dashboard enabled on
`localhost:8080` by default. Start the daemon and open `http://localhost:8080`.

To enable it manually, set `http` in `~/.config/cloche/config`:

```toml
[daemon]
http = "localhost:8080"
```

Or pass it as an environment variable:

```
CLOCHE_HTTP=localhost:8080 cloched
```

The dashboard is not started if `http` is unset (and `CLOCHE_HTTP` is not set).
Choose any available port. For a specific interface:

```toml
[daemon]
http = "127.0.0.1:8080"
```

The Status page's Disk widget turns to the warning colour when the filesystem holding the
daemon's data directory is more than 90% used. Change the threshold with `disk_alert_percent`
under `[daemon]` in `~/.config/cloche/config`.

### Trends history and alert thresholds

While it runs, the daemon samples its slots and the machine every minute into `cloche.db` and
keeps 180 days. The Trends page draws its Engine capacity and Host charts from these samples;
a section with none says since when they have been collected. The dotted threshold lines are
set under `[daemon]` in `~/.config/cloche/config` and read when the daemon starts:

| Key | Card | Default |
|---|---|---|
| `slots_alert` | Slots busy | the slot limit |
| `queue_alert` | Queue depth | the slot limit |
| `wait_alert` | Wait for a slot (duration, e.g. `"10m"`) | `"5m"` |
| `disk_alert_percent` | Disk used (also the Status page warning) | `90` |
| `cpu_alert_percent` | CPU | `90` |
| `memory_alert_percent` | Memory used | `90` |
| `load_alert` | Load | the CPU core count |

A zero, or a `wait_alert` that is not a positive duration, means the default.

The CLI command `cloche health` needs the daemon's HTTP address, since it talks
to the daemon's HTTP API. It uses `CLOCHE_HTTP`, falling back to `[daemon] http` in
`~/.config/cloche/config`, and errors only if neither is set. `cloche tasks` falls back to `localhost:8080` when `CLOCHE_HTTP`
is unset.

If the configured port is unavailable when the daemon starts (e.g. still held by a
previous daemon that hasn't fully exited), the daemon does not give up on the dashboard —
it retries the bind with exponential backoff (1s up to 30s) until it succeeds or the
daemon shuts down. While down, the dashboard's status is visible via `cloche status` and
`cloche health` instead of just failing to connect.

---

## Project pages and the console

Each project has its own pages under `/{project}`, reached from the System page's Projects
table, a project name on Status, or a breadcrumb. They share the site header and a project
header: breadcrumb **System / project**, the name, a **Loop** pill with **Stop loop** /
**Start loop**, the project directory, and **Remove project** (which asks for confirmation,
then deletes the daemon's records of the project; files are untouched, and the daemon
refuses while the loop or a run is active). Three tabs follow, each with a count and its own
URL:

- **Tasks** (`/{project}`, `/{project}/{task}`) — the console described below: a task stack
  and a centre pane.
- **Workflows** (`/{project}/workflows`) — see [Workflows](#workflows).
- **Modules** (`/{project}/modules`) — not built yet.

The System pseudo-project (`/_system`) groups tasks and runs with no owning project, e.g. a
`cloche run` invoked outside a registered project. It has only the console: no loop,
removal or tabs.

### Repo sub-tabs

A project declaring more than one `[[repositories]]` entry in `.cloche/config.toml` gets a
row at the top of the console: a small "repo" label, an **all repos**
pseudo-tab (the default — today's merged view), then one sub-tab per configured
repository, each carrying running-count/attention badges.
Selecting a repo sub-tab scopes the task stack to that repo only — the other repos' rows
are removed from the stack entirely, not merely labelled. Legacy projects (no
`[[repositories]]`, or exactly one — the auto-seeded implicit default) render no sub-tab
row at all.

Which sub-tab a task appears under is decided by `internal/domain.ResolveRunRepositories`
(see the `[[repositories]]` reference in [USAGE.md](USAGE.md#repositories-1)), not just
the workflow's own single-repo `repos` declaration — a host workflow that declares no
`repos` at all (the documented default: "gets every configured repository") can still be
attributed to the repos it actually touches, via a step's `repository` config key or the
repos a container sub-workflow extracted results into, and a workflow declaring more than
one `repos` entry is attributed to all of them. A task can therefore appear under more
than one repo sub-tab at once; **all repos** always shows the union. A task matching none
of these rules is unattributed — it still appears under **all repos** only, and is folded
into that tab's counts as a separate "unattributed" figure rather than silently missing
from every named sub-tab.

### Task stack

The left rail groups the active project's tasks — **Needs you**, **Running**, **Queued**,
**Done** (with a **Load earlier** button paging further into history) — from
`GET /api/projects/{slug}/tasks/stack`. **Needs you** and **Queued** are omitted
entirely when empty, reappearing on the next poll as soon as they have rows.
**Running** and **Done** always stay visible, with a dash placeholder when empty
and a count of `0` in the header — Running as the always-on "nothing running"
signal, Done since it's the paginated group users expect to keep finding in the
same place. Done has no age cutoff — it shows every completed task, newest
first, a page (default 25, max 100 via `page_size`) at a time — and its opaque
`cursor` is stable across requests, keyed on completion time plus task ID so
entries with the same completion timestamp neither repeat nor drop across pages.

Clicking the **Done** header (or pressing Enter/Space on it) collapses its rows,
leaving the header and count visible; the caret rotates to show state. The
collapsed state persists to `localStorage` (falling back to expanded if storage
throws) and survives poll re-renders. Collapsed Done rows drop out of `j`/`k`
navigation order, and selection moves off a Done row if its group collapses
while selected; opening a Done task directly by URL re-expands the group.

A **Running** row's elapsed time measures the current retry's current step — the most
recent of the task's active run start, its most recently (re)dispatched active child run,
and the currently executing step — restarting at zero on every retry rather than growing
across the whole task; the cumulative time since the task's first attempt is still
available as the row's tooltip.

A run waiting at a `poll` step (state `waiting`) stays in **Running** rather than getting
a group of its own — its row's step label reads `waiting · poll <step> · last poll <n>
ago · <count> polls` (degrading to `waiting · poll <step>`, or bare `waiting`, if poll
bookkeeping or the step name isn't available) in place of the usual current-step name.

It polls every few seconds using conditional GET
(`ETag`/`If-None-Match`), so a poll with nothing new costs a 304 rather than a re-render;
when something *has* changed, only the affected rows update in place.

Click a row (or select it with `j`/`k` and press Enter) to open it in the centre pane.

### Centre pane

Shows the selected task's full detail:

- **Header** — task ID, a state pill (running / needs you / queued / succeeded / failed /
  parked — parked also shows how long the run has been parked, e.g. "parked · 12m"; a run
  waiting at a `poll` step shows "waiting" instead of "running"), the
  title, and state-dependent actions: running (including waiting) → Console (raw container output), Workflow
  (step/wire summary), Cancel; done → Open branch, Diff, Delete container; queued → Cancel;
  parked → Cancel. A needs-you task's actions come from the attention item's own `actions`
  list (see below) rather than a fixed set per state.
- **Needs-you why-line and compare view** — when the selected task's attention kind is
  `stale-claim` or `repeat-failure`, a one-sentence why-line (the attention item's
  `reason`) appears under the header, and the log area defaults to a compare view: one
  column per failed attempt (the last three; older ones are not yet individually
  selectable), each showing the failing step's log trimmed to start at its first
  failure-looking line, fetched from `GET /api/runs/{id}/steps/{step}/output` using the
  `failed_step` named on each attempt (`GET /api/projects/{slug}/tasks/{taskId}/attempts`).
  Press `c` to toggle back to the ordinary single-attempt log, and again to return to the
  compare view. Available actions, driven by the item's `actions` list: **Release claim**
  (`POST .../tasks/{taskId}/release`), **Close in tracker** (`POST .../tasks/{taskId}/close`
  — runs the project's `close-task`/`cancel-task` host workflow contract; disabled with a
  hint when the project defines neither), and **Run once…** (`POST
  .../tasks/{taskId}/run-once` with a chosen workflow name and optional prompt — dispatches
  a single attempt outside the orchestration loop). A `builtin-failures` item instead offers
  **Mute** (`POST /api/projects/{slug}/attention/mute`), which permanently suppresses that
  workflow's repeated-failure item. All four actions refresh the task stack in place
  (`GET .../tasks/stack`) rather than reloading the page.
- **Facts row** — a merged key/value block capped at two rows regardless of how many facts
  a run has. The lead row is labeled "run" (value: the top-level run ID) unless the task
  has more than one attempt, in which case it's labeled "attempt" and its value leads with
  a group of attempt chips (attempt number + short run ID; outcome and duration are in the
  chip's tooltip; the current attempt and any failed attempts are colored distinctly;
  `Shift+[` and `Shift+]` switch between them). Either way the lead row also carries child
  run IDs, container ID and state, token usage per agent, a "container start-up" part per
  container start (normal or locked, total and per-phase durations: snapshot, freshness,
  egress, create, copy, overrides/auth, start, running check, AgentReady; absent when none
  were recorded), and the prompt file and git revision used. A second "status" row folds in the retry reason (on a retried attempt),
  error message, and timing. Backed by `GET /api/projects/{slug}/tasks/{taskId}/attempts`
  for the attempt list and `GET /api/runs/{id}` for the selected attempt's detail.
- **Step strip** — one horizontal segment per step of the top-level run, with a spawned
  child run's steps inlined immediately after the workflow step that spawned them (the
  flattened-run tree already used by `GET /api/runs/{id}`) — the parent segment gets a `↳`
  marker and its children render shaded and indented in the same strip. Only one segment is
  "focal" — the running step if one is live, else the first failed step — with a filled
  background and a permanently visible result dot and duration; every other segment shows
  just its dot and name, with the duration surfaced via a native tooltip and revealed
  in-place on hover/focus. Poll steps also show their last poll time and count. The live
  (or selected) segment is highlighted. Clicking a segment scopes the log below to that
  step: a client-side filter over the already-streaming lines, matched by `run_id` +
  `step_name` (every SSE line carries the id of the run that published it, so a step name
  shared between a host run and a container run it dispatched isn't ambiguous); scoping a
  workflow step that spawned a child run (e.g. "develop") also includes every line
  published under that child run's id, regardless of which of its steps produced them. Only
  when the stream has no lines for the scope yet (a completed step whose broadcast history
  was already cleared, or a step reconnected to after a page reload) does it fall back to
  fetching the archived output (`GET /api/runs/{id}/steps/{step}/output`); once fetched,
  the archive stays merged ahead of the live stream rather than replacing it. Clicking the
  segment again clears the scope.
- **Log** — full pane width, topped by a status band (not toolbar-style controls): a scope
  chip (`log`, or `log · <step name> ✕` when scoped — clicking it clears the scope), a type
  filter as chips (all/llm/script/status), a click-to-toggle live/follow indicator, and a
  right-aligned line count, wrap toggle, and `g`/`G` (scroll to top/bottom) hint. Unscoped,
  the pane is an SSE stream (`GET /api/attempts/{id}/stream`) with a replay of the last
  ~1000 lines and "load earlier" paging (`GET /api/attempts/{id}/logs`). Every line keeps
  its timestamp, type, and originating step, and its content is colorized by a simple
  classifier (tool-call markers, pass/fail/warning keywords, and step-transition
  success/failure); a single line longer than 4000 characters is truncated with a
  "[show more]" toggle so one oversized stream-JSON line can't dominate layout cost. The
  live indicator reads "● live" (plus "· following" while follow is on — click it to
  toggle), "complete" once an explicit `done` event closes the stream, or "disconnected"
  on an SSE error — a dropped connection isn't treated as completion, since the browser's
  `EventSource` retries automatically and the server resumes from the client's last
  received line (via the SSE `Last-Event-ID` header) rather than replaying from the start;
  if the gap exceeds the server's retained history it sends a `reset` event instead, and
  the client discards its buffer and rebuilds from the fresh replay that follows. The
  client also bounds its own in-memory buffer (~5000 lines / ~8MB of content, oldest
  first) so a very long-running attempt can't grow the tab without limit — trimmed lines
  are still fetchable via "Load earlier", which reports how many were trimmed. When the
  run is parked (see below), the log pane is replaced by the help-thread panel instead.

#### Parked pane

When the selected task's run is parked awaiting a help-thread reply, the step strip freezes
on the step that parked (a distinct dot color) and the log pane is replaced by the thread
panel: the agent's question and any prior exchanges (`GET /api/runs/{id}/thread`, resolved
from the run's parked thread), and a reply box. Submitting the reply box posts to
`POST /api/runs/{id}/thread/reply`, which the daemon serves through the same `ReplyThread`
RPC handler `cloche threads reply` uses — including resuming the run if the reply is what
it was waiting on. The centre pane keeps polling while parked, so once the run resumes the
step strip, facts, and log pane pick back up automatically.

### Routing

URLs follow `/{project-slug}` and `/{project-slug}/{task-id}`. Selecting a project or task
updates the URL via `history.pushState` without a page reload; browser back/forward works
as expected. Attempt and step-scope selection are client-side state, not reflected in the
URL yet.

For a multi-repo project (see Repo sub-tabs above), a repo segment can appear between the
project slug and the task ID: `/{project-slug}/{repo}/{task-id}`. Omitting the repo segment
is a synonym for "all repos" — `/{project-slug}` and `/{project-slug}/all` are equivalent,
and `/{project-slug}/{task-id}` (the legacy shape) keeps working unchanged, since a segment
is only ever read as a repo when it exactly matches one of the project's configured repo
names. `/{project-slug}/{repo}` alone is a bookmarkable link to that repo's scoped stack
with no task selected.

The pre-console URLs (`/projects/{name}[/runs]`, `/runs[/{id}]`, `/tasks/{id}`,
`/failed-tasks`) redirect into the new scheme for one release before being removed.
`GET /` is the redesign's Status page and no longer serves the console: the console lives
only at `/{project-slug}`. `/trends` and `/system` are the Trends and System pages. Status
shows the Running table and queued rows from live daemon state (see
[`docs/design/ui-pages.md`](design/ui-pages.md)); its other sections and the Trends and System
pages render a placeholder under the new header (see [Redesign pages](#redesign-pages)). `/runs` and `/failed-tasks` redirect to `/`.

### Redesign pages

`/` (Status), `/trends` (Trends) and `/system` (System) are the pages of the redesign in
`docs/design/web-redesign.md`. They share one header — the `cloche` wordmark and a nav of
Status, Trends and System, the current item bold with a 2px accent underline and
`aria-current="page"` — and the shared classes in `static/style.css` (`.btn`, `.lnk`,
`.pill`, `.panel`, `.row`, `.mono`, `.num`), all scoped to the `.rd` root so the console's
own `.btn` and `.mono` keep their sizes. The console has no header and no link to these
pages; it shares only the colour tokens. The page bodies are placeholders for now.
The System pseudo-project's console lives at `/_system`. A project in a directory named
`trends`, `system` or `_system` gets the suffixed slug `parent--base` (for example
`/acme--trends`), the form used for duplicate names, so those three paths always belong to
the pages and the System console. Old links to `/system` for either of them change.

### Keyboard

| Key | Action |
|-----|--------|
| `j` / `k` | Move the stack selection down / up |
| `Enter` | Open the selected task in the centre pane |
| `Esc` | Close an open overlay, else return to the stack (clears the centre pane) |
| `a` | Open the activity stream |
| `[` / `]` | Scope the log to the previous / next step, crossing into child-run steps and wrapping at the ends |
| `Shift+[` / `Shift+]` | Switch to the previous / next attempt |
| `g` / `G` | Scroll the log to the top / bottom |
| `f` | Toggle following the live log to its newest line |
| `r` | Release your claim on the open needs-you task (when available); otherwise cycles the repo sub-tabs (multi-repo projects only) |
| `Shift+R` | Jump straight to the "all repos" sub-tab (multi-repo projects only) |
| `x` | Close the open needs-you task in the tracker (when available) |
| `c` | Toggle the needs-you compare view / single-attempt log when one is open |
| `d` | Toggle compact / comfortable density |
| `?` | Toggle the keyboard shortcuts overlay |

Shortcuts only fire on bare keys (or Shift chords, e.g. `Shift+[`, `Shift+R`). Any
Cmd/Ctrl/Alt chord is left untouched so the browser or OS handles it instead.

The shortcuts overlay also shows a small performance readout (buffered stream lines vs.
lines actually rendered in the DOM, log-stream reconnect count, and the last coalesced
render time) — a way to diagnose a slow or frozen tab after the fact without attaching
devtools mid-incident.

### Foot bar

Shows a one-line activity ticker on the left and a short, contextual set of key hints in
the middle — the ticker is the only real content, so it gets the width; the hints are
chrome that changes with the selected task's state rather than always listing every
shortcut (the full list stays behind `?`). A running task shows `j`/`k`, `[`/`]` step,
`⇧[`/`⇧]` attempt, `f`, `a`; a needs-you task shows `j`/`k`, `[`/`]` step, `⇧[`/`⇧]`
attempt, and whichever of `r`/`x` its attention item actually offers; anything else falls
back to a short baseline. `g`/`G` and the log type filter live in the log bar instead,
since they act on the log pane, not the task. The daemon's version sits to the right of
the key hints, baked into the page at render time (it doesn't change during the page's
lifetime, so it renders once at boot rather than polling).

### Background tabs

While the console tab is hidden (`document.visibilityState`), all polling (stack, ticker,
projects, and the detail pane's own poll) pauses; switching back triggers one
immediate refresh of each rather than waiting for the next interval. If the tab stays
hidden for more than 5 minutes, the open detail log stream is closed outright rather than
left running unattended; returning to the tab opens a fresh stream and replays from
scratch, same as a first load — affordable because the server's retained history is
capped (see above), unlike the resume-from-last-line path a mere network drop takes.

A **density** toggle button sits at the right of the foot bar, next to the key hints,
switching the console between "Comfortable" (default) and "Compact" spacing/font size —
also bound to the `d` key. The choice persists across sessions in `localStorage`
(`cloche:density`), falling back to Comfortable whenever storage is unavailable (e.g.
private browsing).

The ticker packs as many of the most recent `activity_log` events for the active project
as fit on the line (newest first, polled from `GET /api/activity` every 5s), each prefixed
with its `HH:MM:SS` time and separated by ` · `, with failed entries coloured red. Repeated
events with the same signature (project,
kind, workflow, step, outcome) on the same day collapse into one line with an ordinal
count, e.g. `intent-scan failed · 8th today`, reusing the day-scoped grouping approach
from the built-in-failure-summary grouping (see `computeBuiltinFailures` in
`internal/attention/attention.go`).

Clicking the ticker (or pressing `a`) expands it into a scrollable activity stream
overlay, with filters for **This project** / **All projects** and **Failures only**. The
stream is always a bounded tail (never the full `activity_log` table): the first page
covers today plus a fixed page size, and a **Load earlier** button pages further into
history via an opaque cursor (an `activity_log` row ID), the same pattern the task
stack's "Done" group uses for its own cursor.

### Workflows

The Workflows tab has a **Container / Host / Modules** toggle, a tab per workflow, the
`.cloche` file's path and revision, and **View source**. The graph scrolls sideways inside
its panel; prompt and script steps are coloured differently and wires are labelled with
their result names. Select a step (click, or Tab to it and press Enter) to see its results,
timeout, prompt or script with line numbers, and a link to Trends.

It shows the workflows in the project's `.cloche/*.cloche` files and the ones its installed
modules export; built-in workflows are not listed. Contents are read from the working tree.
Revisions are the last commit that changed each file, marked **+ uncommitted changes** when the
file differs from it, or **not committed**. Tabs are in the order the files were added to git.

A file that is missing, cannot be parsed, or links outside the project (or module) directory is
named, with what to do about it, instead of being shown.

**Results by revision** opens Trends for the project and workflow. Trends lists only workflows
that have runs, and shows all workflows for one that has none.

Retained containers are managed on the System page. The Requirements and Ledger views are
no longer in the dashboard; their JSON endpoints remain.

---

## JSON API

The dashboard's JSON endpoints remain stable and are also used by the CLI
(`cloche health`, `cloche tasks`, etc.):

- `GET /api/projects` — per-project health, active-run count, attention count
  (`attention_count`/`attention_computed_at`, read from the background attention cache —
  see `internal/attention.Cache` — rather than computed per request), and `loop_running`/
  `latest_run_at`.
  Also includes the synthetic `_system` project (see Project pages above) once any project-less
  task or run exists; omitted otherwise, and always omitted when the request passes
  `?project=`. `repositories: [{name, path}]` lists every `[[repositories]]` entry declared
  for the project (omitted for a legacy project); the console only renders the repo
  sub-tab row when there is more than one.
- `GET /api/projects/{name}/attention` — the full "Needs you" item list for one project
  plus `computed_at`, from the same cache; `computed_at` is empty for a project that
  hasn't been refreshed yet.
- `GET /api/projects/{name}/tasks` — the orchestration loop's live task snapshot.
- `GET /api/projects/{name}/tasks/stack` — the grouped, bounded task stack (see above).
  Each entry carries a `repository` (the `RepositoryConfig.Name` its run was dispatched
  against; omitted for legacy runs). `?repo=<name>` (or `?repo=all`/omitted) scopes every
  group to one repo; `repo_counts` always reports the full, unscoped per-repo aggregate
  (`needs_you`/`running`/`queued`/`done` counts) regardless of the current `?repo=` scope,
  so the console can badge every repo sub-tab from one response.
- `GET /api/projects/{name}/tasks/{taskId}/attempts` — a task's attempts (oldest first),
  each with its run ID, outcome, duration, retry reason, and the step it itself failed at
  (`failed_step`) — backs the centre pane's attempt tabs and the needs-you compare view.
- `POST /api/projects/{name}/tasks/{taskId}/release` — releases a stale claim back to open.
- `POST /api/projects/{name}/tasks/{taskId}/close` — runs the project's `close-task`/
  `cancel-task` host workflow contract for the task; `501` with a `hint` when neither is
  defined.
- `POST /api/projects/{name}/tasks/{taskId}/run-once` — dispatches a single attempt of a
  named workflow (and optional prompt) for the task, outside the orchestration loop.
- `POST /api/projects/{name}/attention/mute` — mutes a "Needs you" item by its `key`
  (see `GET .../tasks/stack`'s `needs_you[].key`); currently only meaningful for
  `builtin-failures` items.
- `GET /api/projects/{name}/loop/status`, `POST /loop/stop`, `POST /trigger` — loop control.
- `GET /api/projects/{name}/loop/occupancy`, `GET /api/projects/occupancy` — concurrency
  slots and queue depth, per-project and all-projects.
- `GET /api/projects/{name}/usage` — token burn rate and 24h totals.
- `GET /api/runs/{id}`, `GET /api/runs/{id}/stream` — run detail (steps, child runs,
  container state, per-agent token totals, `container_starts` start-up timings, prompt file/git revision) and live SSE log
  streaming.
- `GET /api/runs/{id}/steps/{step}/output` — a single step's raw output, for the step strip.
- `GET /api/runs/{id}/thread`, `POST /api/runs/{id}/thread/reply` — the help thread a parked
  run is awaiting a reply on, and posting a reply (same path as `cloche threads reply`,
  including resuming the run). 404 when the run isn't parked.
- `GET /api/runs/{id}/branch`, `GET /api/runs/{id}/diff` — the run's extracted result
  branch(es) and their diff against the run's base revision.
- `GET /api/runs/{id}/console` — the raw (unparsed) container log, for the header's Console
  action.
- `GET /api/attempts/{id}/stream`, `GET /api/attempts/{id}/logs` — SSE streaming and
  paginated log lines across an attempt's host run and any spawned child runs.
- `GET /api/activity` — the activity ticker/stream (see Foot bar above), filtered by
  `?project=<slug>` (all projects when omitted; `_system` for just the synthetic System
  project) and `?failures_only=1`, paged via `?before=<cursor>&limit=<n>`.
- `GET /api/projects/{name}/intent/...` — intent requirements, domains, and scan control.
- `GET /api/projects/{name}/workflows`, `GET .../workflows/{workflow}/steps/{step}/content` —
  workflow structure and step content.
- `GET /api/projects/{name}/containers`, `DELETE .../containers`, `DELETE /api/runs/{id}/container` —
  per-task retained-container listing (with size/age), project-scoped clean-up, and
  per-container delete.
- `GET /api/projects/{name}/ledger` — pass rate over time, mean attempts/tokens to
  success, per-prompt-file revision outcomes, and requirement-injection
  cross-references; `backfill_pending: true` while the historical
  prompt-revision backfill hasn't reached this project yet.

These are unchanged by the console-shell rework; only the HTML pages that used to render
around them were replaced.
