# Cloche: Web UI pages

The Cloche daemon serves a web interface for following the tasks Cloche is working on. The
design is in `docs/design/web-redesign.md`; this page lists the URLs and which are built.

| URL | Page | State |
|-----|------|-------|
| `/` | Status: engine strip, Needs attention, Running, Recent | Engine strip built on live daemon data; Running table and queued rows built (from real run data); Needs attention built on the attention cache of every project (see below); Recent panel built on real data from `/api/recent-runs` (see below) |
| `/trends` | Trends: grid of nine cards, pass rate by day | Pickers, nine cards (Work, Engine, Host) and pass rate by day built, from run history (sample data when there is none) and the samples the daemon records; cards link to `/trends/{measure}` detail pages, which come later |
| `/{project}/tasks/{task}/runs/{run}` | Run page: header, outcome banner, facts, Attempts table, Steps table and step detail | Built on real run data (steps, inputs, output, system log) |
| `/mail` | Mail: grid of mailbox cards (address, type, unread count, latest subject), a dashed New mailbox card, a New mail button, a search box (`?q=`); empty state when there is no mailbox (CLOCHE-A475, D19) | Built on the mail store, read-only. Cards link to `/mail/{mailbox}`; New mailbox is `/mail/new-mailbox` and New mail `/mail/new`. With `?q=` the cards give way to result rows (shared `.mail-list`/`.mail-row`: subject, mailbox, sender, age, unread dot) that link to `/mail/{mailbox}/{id}`; no match shows an empty state naming the query |
| `/mail/new-mailbox` | New mailbox: ← Mail link, name, type as two radio cards (General, Q&A; description and sketch each; note that the type cannot change), addresses as chips in one field (CLOCHE-A480, A481, A482) | POST creates and redirects to `/mail/{name}`; 400 on bad input (including the reserved names `new` and `new-mailbox`), 409 naming a taken name or address, form contents kept. No address is locked; none given means `@name`, as in `cloche mail create`. Shared `.mail-*` classes only |
| `/mail/new` | New mail: a page of its own with a ← Mail link; mailbox picker (general mailboxes only, pre-selected from `?mailbox=`, with "agents in … read it" beside a mailbox that projects read), subject, message, attachments, Cancel and Send (CLOCHE-A478) | Built. Sends through the mail store as a human sender and redirects (303) to `/mail/{mailbox}`; an error re-shows the form with what was typed |
| `/mail/{name}` | Mailbox page: message list left (unread dot, subject, sender, age, "expects a reply" pill), open message right: sender linked to task, run and step, body, attachments shown inline by kind (image, video, audio, sandboxed html; others download), Mark unread, Delete (confirms, naming the message), Delete mailbox (own confirmation page `/mail/{name}/delete`: names the mailbox and its message count; a mailbox with messages needs an explicit checkbox), reply box always open; empty state (CLOCHE-A475, A477, D14) | Built for general mailboxes (a Q&A mailbox lists without the reply box). `/mail/{name}/{id}` opens and marks read; `?show={id}` selects without marking. Mockup `mailbox-general.html`. At 720px and below the list stacks above the message |
| `/mail` | Mail: grid of mailbox cards (address, type, unread count, latest subject), a dashed New mailbox card, a New mail button; empty state when there is no mailbox (CLOCHE-A475) | Built on the mail store, read-only. Cards link to `/mail/{mailbox}`; New mailbox is `/mail/new-mailbox` and New mail `/mail/new` (later tickets, may 404). Search is built: see the row above |
| `/mail/{mailbox}`, `/mail/{mailbox}/{id}` | Mail, Q&A mailbox: the mailbox page lists batches only (title, sender, count, unread/answered, live refresh); a batch opens on its own full-width page with a breadcrumb, header (title, sender, age, "N of M answered" pill, context prose), one card per question (number/tick badge, prompt, detail; attachment left at ~3/5 and options + notes right, stacked below 720px), stacked option rows, a notes box on every question, and a fixed bottom bar (count, open questions, progress, Submit answers) while unanswered, Mark unread beside Submit answers there and, once answered, at the right end of the title row; answered batches show the same cards read-only (CLOCHE-A476, mockup `qa-batch-layout-c.html`) | Writes through `MailAnswerer`, files through `MailFileOpener`; attachments shown by kind: image, video and audio players with controls (range requests served), html framed `sandbox=""` under a no-script, no-network CSP, other files as download links. `static/mail-qa-progress.js` updates ticks, pill and bar; the form posts without it. Classes `qa-*`, `md`, `mail-img` in style.css use tokens only. General mailboxes 404 until their ticket |
| `/system` | System: daemon, projects, workflows, modules, containers, host | Header and Projects table built on live daemon data, with real loop start/stop; Retained containers built on the run store and Docker, with real deletes; Host built on live host readings. Workflows and modules are on the project pages |
| `/{project}` | Project page, Tasks tab: the Status page's Needs attention, Running and Recent sections for this project (`templates/task_sections.html`, `handler_project_tasks.go`) | Built |
| `/{project}/{repo}` | Project page, Tasks tab filtered to one repository (multi-repo projects only); any other second segment redirects to `/{project}/tasks/{task}` | Built |
| `/{project}/workflows` | Project page, Workflows tab: graph and step panel | Built on the project's files, modules and git history |
| `/{project}/modules` | Project page, Modules tab | Table with workflow chips, built on sample data (see below) |

The URLs were settled in CLOCHE-Q308.

## Project pages

`handler_project.go`, `templates/project_head.html` (the shared header) and `static/project.js`.
Every project page has the site header (no nav item current), the breadcrumb **System /
project**, the name as title with its Loop pill and "Stop loop" / "Start loop", the mono
directory, and **Remove project** alone at the far right of that row. The loop button is the
System page's form (`POST /system/projects/{slug}/loop`) with `return=project&tab=…`, so that
without the script it comes back to the same tab. Removal needs the script: a modal names the
project, then `DELETE /api/projects/{name}` and on success `/system`; a refusal (loop or run
active) is shown in the modal.

The tab row is Tasks | Workflows | Modules, each with a count; the current one is bold with the
accent underline. Tasks counts what is live (Needs attention, Running and queued), Workflows is the System table's count, Modules counts the installed modules. A repository
or task named `workflows` or `modules` cannot be opened as `/{project}/{name}`. The System
pseudo-project (`/_system`) has no project page; it redirects to System.

**Tasks** (`templates/project_tasks.html`, `static/project-tasks.js`) is the Status page's Needs attention, Running and Recent sections for the project (shared `templates/task_sections.html`), with the loading, empty, running-empty and error states and repo sub-tabs for multi-repository projects (`/{project}/{repo}`).

**Workflows** (`templates/project_workflows.html`, `static/project-workflows.js`, graph layout
from `static/workflow-dag.js`, always left to right) has the Container / Host / Modules toggle,
workflow tabs, file path and revision, View source (shows the `.cloche` file in the step panel's
source viewer; press again to return), the graph with a legend and a screen-reader list of every
wire, and the selected step's results, timeout, prompt or script, "Results by revision" link and
numbered source (folded after 14 lines). The entry step is selected at first.

The data (`project_workflows.go`) is read per request and embedded in the page as JSON:

| Shown | Source |
|-------|--------|
| Container, Host | Workflows of `.cloche/*.cloche`, ordered by when each file entered git history (uncommitted last, by name), then by position in the file |
| Modules | Every export of every installed module (`module.Load`) |
| Path @ revision | Last commit that changed the file (`Handler.fileRevision`), plus "uncommitted changes"; "not committed" without one |
| Wires, results | The declared wires and `collect`s; implicit timeout wires are left out |
| Timeout | The step's own, else the engine's default for its type |
| Prompt / script | `file("...")`, or for a command the first script it names under `.cloche/scripts/` or `$CLOCHE_MODULE_DIR`; otherwise the inline text |
| Results by revision | `/trends?project=…&workflow=…` |

Every file is read through `readWithin` (`project_files.go`): a regular text file of at most
256 KiB that is really inside the project directory, or the module's, after following symlinks.
A vendored module's directory must itself be inside the project. The step content API
(`/api/projects/{name}/workflows/{workflow}/steps/{step}/content`) reads files the same way.

Problems are said in place with a next action: no `.cloche` directory or no workflows (the tab is
replaced by the message), an unparsable file (a tab named after the file, marked "unreadable",
with its source; it is not counted), a missing or refused prompt or script (in the step panel),
and duplicate workflow names or modules that fail to load (a line above the graph).

**Modules** (`templates/project_modules.html`) is a table: Module (name, description), Provides
these workflows (chips), Bound (pill "All N bound" ok; "N of M" and "Not bound" muted) and
Requires (binaries then env vars). A chip links to
`/{project}/workflows?module=<module>&workflow=<name>`, which opens that graph under the Modules
toggle; a link that matches no module workflow shows the default view. The table scrolls inside
its panel (`--row-min: 800px`).

The rows are the modules `module.Load` finds (vendored and `path:`), by name, as many as the tab
counts. Name, description and chips (`exports`) come from `module.toml`; Requires is `requires`
then `credentials`, or a dash. With no modules the tab suggests `cloche module add`. If any module
cannot be loaded, the error and `cloche validate` replace the table (and the tab counts 0).

Bound counts the module's exports that the project's binds resolve to (`project_binds.go`, using
`module.Resolver`): binds in `project.cloche` and at file, workflow and step scope, group binds
included. Binds written inside modules do not count, nor does a bind that cannot take effect (one
overridden by a `bind!`, a file-scope bind in a file with no workflow) or does not resolve.

## System page

`/system` (`handler_system.go`, `templates/system.html`, `static/system.js`) shows the title with a
"Daemon running" pill and a `vX · up N · dashboard on host:port` line, then a **Projects N** panel:
columns Project (name, mono dir), Loop (pill: Running ok, Stopped warn), Right now, Concurrency
("N of M"), Task tracker, Workflows, and a 44px "Stop loop" / "Start loop" button whose aria-label
names the project. Idle projects (no work running) are hidden behind a "Show N idle projects"
button (`aria-expanded`); it is a GET form (`/system?idle=1`) that the script upgrades to an
in-place toggle. The loop buttons are POST forms (`POST /system/projects/{slug}/loop`, field
`action=start|stop`) that the script upgrades to a fetch and an in-place pill/label flip. The table
scrolls inside its panel (`--row-min: 920px`), so the page never overflows.

The data is read per request (`handler_system_source.go`):

| Cell | Source |
|------|--------|
| header | Version, uptime and listen address the daemon passes with `WithDaemonInfo` |
| Project | Every project the run store has runs for, named by its slug and linking to its project page; the directory is shown under `~` when it is in the daemon user's home |
| Loop | The daemon's loop status |
| Right now | "N running" (top-level pending or running runs, not counting `list-tasks`), "N queued" (loop occupancy, while the loop runs), "N parked" (top-level runs that are, or have a child that is, waiting or parked); else "idle", or "not picking up tasks" when the loop is stopped |
| Concurrency | Top-level host runs pending or running, of the running loop's cap, else of `[orchestration] concurrency` (default 1) |
| Task tracker | The module bound to `list-tasks`: "beads", "GitHub Issues", another module's name, "custom" (a project workflow) or "none" |
| Workflows | Workflows defined in the project's own `.cloche/*.cloche` files (no built-ins or module workflows); the project page's tab counts the same way |

Projects with work running sort first, then by name. The buttons use the daemon calls behind
`cloche loop` and `cloche loop stop`, without a confirmation: stopping halts new pickups only, and
runs in progress finish. Starting a loop that is already running does nothing. A failed toggle shows
the reason and the command to run; a store read failure shows the error with `cloche doctor` and a
reload link; with no projects the panel says how to add one (`cloche init`, then `cloche loop`).
### Retained containers and Host

Below Projects (`handler_system_resources.go`). **Host shows real readings** from the live
`HostResourcesSource` (`host_resources.go`), which `NewHandler` uses by default and `cmd/cloched` wires with the data dir. Disk and CPU percentages come from the one host probe instance the daemon shares with the Status strip and the Trends sampler, CPU is a cached figure the history sampler refreshes on its fixed cadence (the busy share since its previous sample); page views only read the cache and never move the baseline, so Status, System and Trends agree; disk and memory bytes from statfs and `/proc/meminfo`, load from `/proc/loadavg`, `cloche.db` from the data dir, run logs from each project's `.cloche/logs`. The run-log total is cached for 45s (a walk cut short by request cancellation is not cached; the cache lock is not held during the walk, so concurrent requests are not blocked behind it, though they may each walk once on a cold or expired cache). A reading that cannot be taken (disk bytes, memory, load) shows "unknown" rather than zeros. Nothing measures Docker images or container sizes, so neither is shown.

**Retained containers N** covers every project; the heading shows the count only. Columns Task (id,
with its project under it), Run, Kept because (`failed`, `cancelled`, `--keep-container`), Age,
"Delete…". Rows are oldest first (longest kept), ties by container id; the 4
oldest show, then "Show N more" / "Show fewer" (`/system?more=1` without the script). There is one
"Delete all for <project>…" button per project that has containers. Both deletes confirm first,
naming the container (a Docker id is cut to 12 characters) or project, and need the script:
`DELETE /system/containers/{container}` and `DELETE /system/projects/{slug}/containers` reply with
the redrawn section (`?more=1` keeps it open), or `{"error": ..., "section": ...}` so that a partly
failed "Delete all" still redraws. With nothing retained the section says why containers are kept
and links to Status.

The list (`handler_system_retained.go`, behind `RetainedContainerSource`) is scanned in the background (`retained_scanner.go`: at start, then every 30s; the page renders the latest result and shows a "Loading..." spinner until the first scan finishes, then polls `GET /system/retained`). Scans are numbered as they start and an older scan never replaces a newer result; each has a 60s timeout, and a failed or timed-out scan keeps the last good list and shows the error above it. A delete's rescan is not tied to the request. The daemon calls `Handler.Close` on shutdown. Each scan applies these rules:

| Rule | Detail |
|------|--------|
| Listed | One row per container id that a finished run is flagged as keeping. A container that a parked, waiting, pending or running run also refers to is left out, so it is never deleted |
| Kept because | From the newest of those runs: failed → `failed`, cancelled → `cancelled`, succeeded → `--keep-container` |
| Age | Since that run ended |
| Already gone | A plain `Inspect` says there is no such container: not listed. Deleting it only clears the run's kept flag |
| Delete fails | Including when Docker does not answer: the run stays flagged, the row stays and the error is shown |

A run records one container id. A host run that kept several containers is listed with the last one
it used only.

**Host** (`#host`, where the Status engine strip's Disk, CPU and Mem lead) links "30-day history" to
`/trends#host` and shows Disk (used of total, percent, a warn pill above `[daemon]
disk_alert_percent`, a meter with a text alternative, and the run logs / cloche.db breakdown), CPU, Memory and the 1, 5 and 15 minute load averages.

Each of the three sections reports its own read failure, with `cloche doctor` and a reload link.

## Shared header

Status, Trends, Projects, Mail and System share a header: the `cloche` wordmark, then the nav Status, Trends,
Projects, Mail, System. Mail carries the total unread count of all mailboxes in a `.pill p-warn` beside it when above zero, and nothing when zero (CLOCHE-A479); the count is drawn by the header template itself (`mailUnread`), so every page shows it. The current item is bold with a 2px accent underline and `aria-current="page"`; each
item is at least 44px tall and shows a focus ring on Tab. The project pages show it too, with
no item current (this supersedes CLOCHE-Q309, which kept it off the console).

Mail pages update without a reload (`static/mail-live.js`, the Projects pattern): every 5 seconds the
mailbox cards on `/mail`, the message list of a general mailbox, the batch list of a Q&A mailbox and the
header's Mail count (`#mail-nav-count`) are replaced from `/mail-live/cards`, `/mail-live/{name}/list`
and `/mail-live/nav`. Only list fragments are swapped, so an open reply box, an answer form, the open
message or batch, the New mail and New mailbox forms, scroll and focus are untouched, and a refresh never
marks mail read (D14). A failed poll keeps the page as it is and retries.

## Status page engine strip

One bordered line of link widgets under the title (`templates/engine_strip.html`, styles
`.strip*` in `static/style.css`): engine warnings, Loops (dot per loop, `N/M`), Slots (bar per
slot, `busy/total`, `+N queued`), Burn (sparkline, `k/h`, links to Trends), Today (bar per
finished run, `passed/finished`, links to Trends), Disk, CPU and Mem (40px meter and %), and
the daemon version at the far right. Every widget is an `<a>` with an `aria-label` stating the
whole fact ("4 of 5 loops running", "Disk 91% used, above the alert threshold"); the graphics
inside carry `role="img"` and the same label. Disk takes the warn colour when its percent is
above its alert threshold. On a host that cannot measure disk usage (Windows) the widget reads
"Disk unknown" (label "Disk usage unknown") with an empty meter, never "Disk 0%". The strip wraps below the desktop width, so the page never scrolls
sideways at 375px.

The Project and Group-by pickers sit at the right of the Status header. They are a GET form
(`?project=` and `?group=`); the values are kept in the URL and reflected in the selects.

Data comes from `EngineStatusSource` (`engine_status.go`); the daemon's source is
`liveEngineStatus` (`handler_engine_status.go`). Each figure and where it comes from:

| Widget | Figure |
|--------|--------|
| warnings | Sum of the attention items (the "Needs you" cache) of the picked projects |
| Loops | Picked projects (those with runs or an active loop); running = the loop is enabled |
| Slots | Sum of each picked loop's `MaxConcurrency`; busy = occupied slots; queued = its queue |
| Burn | Input + output tokens of agent steps that finished in the window, per hourly bucket: 24 buckets ending now, oldest first (the sparkline); the headline is the last bucket, i.e. the last 60 minutes. Runs are listed by start time, so a run that started over 24h ago is not counted |
| Today | Top-level runs that finished passed or failed since local midnight (cancelled runs are not counted); one bar per run, oldest first |
| Disk | Percent used of the filesystem holding the data directory (the directory of the daemon's database), as `df` reports it; "unknown" on Windows, where it is not measured. Warn when above `[daemon] disk_alert_percent` in the global config (default 90) |
| CPU | Busy share of the aggregate `/proc/stat` line as of the history sampler's last refresh (every minute, the share since its previous refresh). Page loads read this cached value and never move the baseline; the first load before any refresh samples 200ms apart, and a probe nobody refreshes re-samples itself once the cache is over two minutes old |
| Mem | (MemTotal - MemAvailable) / MemTotal from `/proc/meminfo` |
| version | The daemon's version |

The Project picker (project slugs, as in the console URLs) narrows warnings, Loops, Slots,
Today and Burn, and the Running and queued rows below. The Group-by picker groups the Running
rows: "Status" is one flat list, "Project" and "Workflow" give one headed group per value,
sorted by name. An unknown project shows an empty strip. CPU and Mem are for the host, so the
picker does not change them.

## Shared look

`static/style.css` holds the colour tokens (from the spec's Tokens table, used by the console
too) and the shared classes `.btn`, `.lnk`, `.pill` (`p-ok`, `p-warn`, `p-bad`, `p-info`,
`p-mute`), `.panel`, `.row`, `.mono` and `.num`. Pages use them and do not define their own.
`.panel` scrolls wide content on its own, so no page scrolls sideways from 375px to 1440px.
The classes apply under the `.rd` root only, so the console's own `.btn` and `.mono` keep their
sizes. Fonts (IBM Plex Sans and Mono) are served from `static/fonts`; nothing loads from
another host.

## Status page: Running section

`/` shows the section "Running N of M slots" (`handler_status.go`, `templates/status.html`,
`static/status.js`, the "Status page" block of `static/style.css`). It is one `.panel` of `.row`
grids; the grid has a 960px `--row-min`, so on a narrow screen the panel scrolls and the page does
not.

Columns: Task (title, then mono `id · project`), Workflow, Progress, Current step, In step (time in
the current step), Attempt, Tokens (right-aligned mono) and Cancel.

- **Progress** is a row of segments: done green, failed red and taller, current blue and wider, todo
  grey. The group is `role="img"` with `aria-label="Step 3 of 6"` (", 1 failed" is added when a step
  failed) and the same text shows under it, so it reads without colour. Each segment carries
  `data-state` and a title such as "Step 2: failed". The group is focusable.
- **Attempt** is a focusable pill: grey "First attempt", or warn "Retry · attempt N".
- **Cancel** is a `.btn` (44px). It asks "Cancel run for <task id>?" and acts only on OK, then
  posts to `POST /api/runs/{id}/stop`.
- **Queued** rows follow the running rows in the same panel: pill "Queued N", then
  `id · project · waiting 3m for a slot`, then Cancel. Cancel posts to the run's stop endpoint
  when the queued item is a resuming run, and otherwise to
  `POST /api/projects/{slug}/tasks/{id}/release` (the manual release path), which returns the task to open.
- **Empty**: when nothing runs and nothing is queued, the panel says so and links to "Review project
  loops" (`/system`).

Data (`handler_status_live.go`) comes from the daemon's loop occupancy per project: each busy slot is a
running row, `MaxConcurrency` summed over projects is M, and queued items are the queued rows (wait =
now minus `Since`). Every other top-level run in state `running` is a row too (started by hand, still
going after `cloche loop stop`, or with no project), after the slot rows and oldest first; child
container runs are not listed. These rows are marked `NoSlot` and do not count in N of "N of M slots".
A run with no project has no project link, and its task title is plain text. Each slot's run supplies the rest: title and attempt number from the task store
(attempt ordinal), workflow name, step segments from the workflow's steps (ordered breadth-first from
the entry step) against the run's step captures (current step = active step; a step that ever failed shows
failed; time in step from the open capture, else the run start), and tokens summed over the run and its
child container runs. Tests can override the source with `WithStatusRuns`.

## Status: Recent panel

`templates/status.html` and `static/status-recent.js` build the Recent panel from the spec
(Status item 4). Columns: Task (title, then mono `id · project`), Workflow, Outcome (pill and
note such as "on the retry" or "at develop > test"), Attempts, Duration, Tokens, Finished; the
last four are right-aligned mono. The table scrolls inside its `.panel` (its `--recent-min`
is 900px), so the page never overflows from 375px to 1440px. At 720px and below each row
stacks instead: task, workflow and outcome on their own lines, then the four numbers in one
line; the column header is hidden and the table does not scroll sideways.

- The header line reads "N finished since your last visit at HH:MM · M failed". The server
  counts every finished run after the last visit (the page sends it as `since`), so the count
  does not depend on how many rows are loaded, and the All / Failed only toggle does not
  change it. On a first visit there is no last visit, so the line is empty.
- A "Before your last visit" row (muted text on the page background) sits between new and
  earlier runs and is left out when either side is empty. Earlier titles use text-2.
- All / Failed only are buttons with `aria-pressed`; each press asks the server again
  (`failed=1`). "Load earlier" is a 44px button below the table that sends the last response's
  `cursor` as `before=`, appends the page and hides itself when the server sends no cursor.
- Empty: "No runs have finished yet" with a "Open a project to start a run" link to the first
  project's console (under Failed only: "No failed runs", pointing back to All). Error: "Recent
  runs could not be loaded" with a "Try again" button that repeats the failed request; a failed
  view is not stored as a visit.
- On a project's Tasks tab (scoped Recent) a title links to `/{project}/{task}`. When the API's
  `id` equals `runId` (the run has no task), it links to `/{project}/runs/{runId}` instead: the Run page of a task-less run, which shows the run alone (no task crumb or "Open task" action).
- The last-visit time is kept per browser in `localStorage` under `cloche.status.lastVisit`.
  It is read on load and written after the first successful render, so the next visit splits
  at this one. The server never stores it.

**API.** `GET /api/recent-runs` (`handler_recent_runs.go`) lists finished runs across all
projects, newest first: top-level succeeded/failed/cancelled runs, the set the task stack's Done
group uses, read by `FinishedRunStore` (`sqlite/finished_runs.go`). Query: `limit` (default 25, max
100), `failed=1`, `before=<cursor>`, `since=<RFC3339>`. Response: `runs`, `cursor` (present when
older runs remain) and, when `since` is given, `since: {finished, failed}` over all runs. A run
carries `id` (task ID), `runId`, `title`, `project`, `workflow`, `outcome` (passed, failed,
cancelled), `note`, `attempts`, `durationSec`, `tokens` (input plus output over its steps) and
`finishedAt`. The note is "on the retry" for a pass on attempt 2 or later, "at `workflow > step`"
for a failure, and "attempt N · retrying now" for a failure whose task has a newer attempt
running. Paging is keyed on (completed time in ms, run ID), so runs that finish together are not
skipped or repeated at a page boundary. A malformed `before` or `since` gets 400.

Tests: `console-status-recent.test.js` (`npm test`), `web-status-recent-layout.test.js`
(`npm run test:e2e`, needs Chromium), `handler_recent_runs_test.go`, `features/status_recent_runs.feature`.

## Trends page

`/trends` (`handler_trends.go`, `templates/trends.html`, the "Trends page" block of `static/style.css`).
It reads a `TrendsProvider`. The default is `liveTrends` (`trends_live.go`), computed from stored runs; it
answers with `sampleTrends` (`trends_sample.go`, the spec's sample numbers) only when no run finished in the two
periods it looks at. The "Sample data" pill shows only when the data has `Sample` set, together with a note
"No finished runs yet" and a link to `/system` as the next action. Tests override the source with `WithTrendsProvider`.

How `liveTrends` counts (`computeTrends` is the pure part, unit tested):

- A run counts when it is top-level, ended `succeeded` or `failed`, and matches the Project / Workflow pickers.
  Cancelled and child runs are left out. The period is the last N calendar days ending today; the previous period
  is the N days before it. A run belongs to the day it completed.
- Pass rate = passed runs / finished runs. Attempts per passed task = distinct attempts (by attempt ID) of each task
  that passed in the period, averaged. Median task duration is over finished runs. Tokens per passed task = tokens
  of passed runs (from step captures) divided by passed tasks. A task is the run's task ID, or the run itself when
  it has none. A KPI with no passed task is zero and shown as a dash.
- Pass rate by day leaves days with no finished run out of the line (`TrendsDay.NoData`).
- Changes come from git history of the files of the workflows that ran: the `.cloche` file defining the workflow,
  its `prompt = file(...)` files and the script named by a step's `run`. Each commit that has an older one before it is
  an edit, dated by its day. Before and after are the 7 days either side of that day. Verdict is "better" when both
  sides have runs and the pass rate rose by 5 points or more; otherwise "no clear change yet".
- The Project picker lists project directory slugs, the Workflow picker the workflows seen in the two periods.
- Step performance reads the same runs' step captures. A step belongs to its run's workflow, so the steps of a
  sub-workflow are listed under the workflow that dispatched it, and equally named steps of one run share a row.
  Skipped steps are left out. Median time and the sparkline are per execution; failure rate is the share ending
  `fail`, `error` or `timeout`; Tokens is the step's total in the period. Only steps that ran in the period are
  listed, in the order they first ran.
- Tokens by agent, per day: the agent's tokens in the runs that passed that day, divided by the passed tasks among
  them that used it. Tokens with no recorded agent (or `unattributed`) form the line `unknown`.
- Engine capacity and Host come from `ports.HistoryStore` (samples in a time range, `trends_history.go`;
  `WithHistoryStore`). The daemon records them every minute (`internal/history`, tables `history_*` in `cloche.db`)
  and keeps 180 days. Disk and memory "now" are the latest sample's.
    Samples whose disk could not be read (Windows) are marked unknown, left out of the disk trend and average, and
    "now" is the newest readable one; when none is readable the Disk used card reads "unknown", never a negative figure.
  - Concurrency is limited per orchestration loop, so a sample holds one entry per project with a running loop (or
    a run holding a slot). All projects adds up slots, limits and queues; "at the limit" is the share of samples
    with no free slot in any of them.
  - Slots busy counts pending and running host runs, as the Status page does. Queued is open tasks not yet
    assigned plus runs resuming after a poll step, from the latest task list the loop or the attention refresh read.
  - A wait runs from the first list that showed the task open (or from the end of its poll step) to its launch, so
    it is exact only to the attention refresh interval (60s).

- **Pickers** Project, Workflow and Period (7 / 30 / 90 days) are GET forms of `.btn` buttons with
  `aria-pressed` (44px tall). Query: `project`, `workflow`, `days` (default 30). An unknown value falls back to
  "all" (or 30). A line under them names the period: "Nov 10 to Dec 9, compared with the 30 days before".
- **Cards** (`handler_trends_cards.go`, `buildTrendsCards`, a pure function of `TrendsData`): nine cards under the
  headings Work (Pass rate, Median task duration, Attempts per passed task, Tokens per passed task), Engine (Engine
  capacity) and Host (Disk used, CPU, Memory used, Load average), in the order of the typed `Measure` constants
  (`pass-rate`, `duration`, `attempts`, `tokens`, `capacity`, `disk`, `cpu`, `memory`, `load`). Each card is one link to
  `/trends/{measure}` (404 until the detail pages exist) named "See breakdown of <label>"; it carries project,
  workflow and days, Host cards only days. A card has a label, a 28px value, a comparison line and a chart
  (`role="img"`, `aria-label` stating value and change). Work comparisons read "up from" / "down from" / "same as" the
  previous period; the arrow is decorative. A Work card with no passes shows a dash. The daily series of duration,
  attempts and tokens come from `computeTrends`; attempts and tokens are `NoData` on a day with no passed task, duration
  on a day with no finished run. Each card has a state: ok, empty (Work: "No finished runs in this period" and
  **Show 90 days**; Engine and Host: "collecting since") or error ("Could not load" and **Try again**, only for Engine
  and Host when the history store fails). A skeleton card (`aria-busy`) is the loading markup. Cards wrap in columns of
  at least 300px. A hint under the pickers says Engine and Host ignore the Workflow picker.
- **Pass rate by day**: an SVG line chart, 0 to 100%, `role="img"` with an `aria-label` such as "Pass rate by day,
  Nov 10 to Dec 9: rose from 71% to 79%. Dashed markers show edits: ...". Each edit inside the period is a dashed
  vertical line labelled "<file> edited". At 375px the chart (35rem minimum) scrolls inside its panel.
- The overview no longer shows the Changes table, Step performance or Tokens by agent (`TrendsData.Changes`, `Steps`
  and `Agents` are still computed for the detail pages).
- Engine capacity and Host cards use the dotted threshold line from the data: the sample uses the 5-slot limit, CPU
  90%, memory 90%, `disk_alert_percent` (default 90) for disk and the machine's CPU core count for load. Real data uses
  the same defaults. `[daemon]` keys override each one (see
  [the dashboard guide](../web-dashboard.md#trends-history-and-alert-thresholds)).
- The sample source gives the same numbers for every Project and Workflow choice.

## Old URLs

`/projects/{name}[/runs]`, `/runs/{id}` and `/tasks/{id}` redirect into the console. `/runs/{id}` goes to `/{project}/{task}` for a run with a task and to `/{project}/runs/{id}` (task-less Run page) otherwise.
`/runs` and `/failed-tasks` redirect to `/`.

## Known gaps

- A project in a directory named
  `trends`, `system` or `_system` opens at `/{parent}--{name}`, so it cannot shadow a page
  (CLOCHE-Q308).
- `/_system` redirects to `/system`.

## Status page: Needs attention

`templates/status.html` and `handler_status.go`. The panel header reads "Needs attention" with
the item count. Each row (`.panel` > `.row.attn-row`) has a 132px kind pill, a title with a
one-line reason, an age, and the actions that fit the kind:

Rows come from the attention cache (`AttentionProvider`, the same data as the console's "Needs
you"), read for every project the store lists, never computed on the request. The Project
picker limits the panel to one project. Rows are ordered longest-waiting first; the age is
"22m ago", "5h ago", "3 days" from the item's `Since`. The title is the task's title (else a
name for the item), and the reason line is prefixed `task · project ·` when there is a task.

Attention kinds map onto the design's row kinds (CLOCHE-Q312: kinds with no design row
reuse the nearest pill):

| Attention kind | Row | Pill | Controls |
|----------------|-----|------|----------|
| `repeat-failure` | Failed repeatedly | Failed N times (bad) | Compare attempts, then the item's Run once, Release claim, Close in tracker |
| `stale-claim` | Repeat failure | Repeat failure (warn) | the item's Run once, Release claim, Close in tracker |
| `builtin-failures` | Repeat failure | Repeat failure (warn) | Open latest, Mute |
| `long-poll` | Waiting | Waiting for you (info) | Cancel run |
| `budget` | System | System (warn) | Review containers |
| `mail` | Mail | Mail (warn) | Link: answer (Q&A batch) or open (reply expected) |

Mail rows (kind `mail`, pill "Mail", mockup `docs/design/mockups/agent-mail/status-needs-attention.html`)
list each open question batch in a Q&A mailbox (link "answer") and each general-mailbox thread
ending in a message that expects a reply and has none (link "open"), with the mailbox, subject,
how long it has waited and a link to it in its mailbox page. They count in the panel total and
vanish once answered or replied to. Mail is daemon-wide, so they show only when no Project is
picked (`buildMailAttentionRows`, `handler_attention_panel.go`).

Controls are drawn from the item's own `Actions`, so an item never offers what it cannot do;
`resume`, `retry` and `logs` have no control yet. There are no System rows for disk or
containers (CLOCHE-Q313): only a `budget` item produces one.

How each control works (`static/status.js`; the buttons carry `data-act`, `data-url`):

| Control | Request |
|---------|---------|
| Run once | Opens a Workflow text box on the row; `POST /api/projects/{p}/tasks/{t}/run-once` `{workflow}` |
| Release claim | Confirms; `POST /api/projects/{p}/tasks/{t}/release` |
| Close in tracker | Confirms; `POST /api/projects/{p}/tasks/{t}/close` |
| Cancel run | Confirms; `POST /api/runs/{id}/stop` |
| Mute | `POST /api/projects/{p}/attention/mute` `{key}` |

On success the page reloads, so the panel and the Running table show the new state. On failure
the row shows a message under its reason (`.attn-msg`, a polite live region) and its buttons
come back; a 501 reads "Not available: ..." and any other failure "Failed (status): ...".

The title links to the Task page (`/{project}/{task}`, the console) or the Run page
(`/runs/{id}`, which redirects to the run's page); items with neither
show plain text. Actions that change something are `.btn`, those that only navigate are `.lnk`;
both are at least 44px tall with a focus ring. Below 720px the row stacks (pill and age, then
title and reason, then actions) so nothing scrolls sideways. An empty list shows "Nothing needs
attention." and no buttons.

**Disabled until their pages exist (CLOCHE-Q314):** Compare attempts, Open latest and Review
containers are `disabled` with a `title` and `data-note` saying why. They become links when the
Task comparison, Run and System pages are built.

## Task page

`/{project}/tasks/{task}` (CLOCHE-Q322; `handleProjectSubpath` in `handler_task_detail.go`,
`templates/task.html`, "Task page" in `static/style.css`). It is routed from the
`/{name}/{taskID...}` catch-all because a `/{name}/tasks/{task}` pattern is ambiguous with
`/projects/{name}/runs`. It uses the shared header and the shared classes only.

Top to bottom: breadcrumb (Status / project / task id; the project opens its page); title and actions (Run once, Release
claim, Close in tracker); a banner (pill plus one sentence); a facts row (Task ID, Project,
Tracker with link, Workflow, First picked up, Total so far); then two columns that wrap to one
when narrower than about 970px. Left: Description (tracker text in a panel) and Attempts (Attempt, Run,
Started, Status pill plus failed step, Duration, Tokens; the Run id links to
`/{project}/tasks/{task}/runs/{runId}`, CLOCHE-Q323, and the Compare attempts button). Right:
Related tasks grouped Parent / Blocks / Same parent with a state pill, and History, a
timestamped list in which failures are in the bad colour.

Touch targets are 44px and everything has a focus ring; the attempts table scrolls inside its
panel, so the page does not scroll sideways from 375px to 1440px.

**Data (`buildTaskPage`, `task_page_data.go`):** the page is built per request from the run
store, the tracker snapshot (`TaskProvider.GetLoopTasks`) and the attention cache.

- *Unknown task:* no runs and not in the tracker snapshot, or an unknown project, gives a 404
  page ("Task not found") with a link back to Status.
- *Banner:* the attention item for the task if there is one (pill "Needs you", its reason, plus
  whether cloche holds the claim). Otherwise the latest attempt decides: running is "Running",
  waiting/parked/no attempt yet is "Waiting", passed is "Done", cancelled is "Cancelled". A failed
  latest attempt is "Failed", and "Needs you" once the last 3 attempts all failed.
- *Facts:* tracker state is the snapshot's status; the link is the task's `url` metadata ("open
  in tracker"), else no link. Workflow is the latest top-level run's.
  Totals sum top-level runs and the tokens of every step in their trees.
- *Description:* the tracker description, split on blank lines; an empty-state line if none.
- *Attempts:* one row per top-level run, with the failed step as "workflow > step".
- *Related tasks:* from the task's `parent` and `blocks` (comma-separated) metadata in the
  snapshot; siblings share the `parent`. Pills: Done (closed), Running (claimed or in progress),
  Waiting (open); the parent shows "N of M done". Empty-state line if none.
- *History:* attempt start/pass/fail/cancel events from the run store, the needs-you flag, the
  loop's current claim, and the persisted claim/release/close log (`.cloche/task-events.jsonl`,
  written by the loop on claim and by the run-once/release/close API handlers; read through
  `taskHistorySource`, `logHistorySource` in `task_page_history.go`). Shows "Claimed by the cloche
  loop", "Claim released" and "Closed in tracker" with timestamps, newest first, merged with the
  attempt events. Empty-state line if none.

**Actions** are buttons that `static/task-page.js` wires to the existing endpoints, then reloads
the page. Run once asks for the workflow (default: the latest run's) and posts `run-once`.
Release claim and Close in tracker ask `confirm()` first and post `release` / `close`. A failure
appears in a `role="alert"` banner that says what did not happen and what to do next, with the
daemon's error as detail. A button is `disabled` with a `title` and `data-note` when it cannot
work: no task provider; Release claim without a claim; Close in tracker for a task the tracker no
longer lists. Compare attempts links to the console view `/{project}/{task}` (which opens needs-you
tasks in compare mode) and is disabled with a note while there is only one attempt.

## Run page

`/{project}/tasks/{task}/runs/{run}` (CLOCHE-Q320), served from `handler_run_page.go` and `templates/run.html`, built
from the Task page's classes (`task-page`, `task-banner`, `task-facts`, `panel`, `row`).
- Breadcrumb Status / project / task id / "Attempt N"; title (the task title); actions (Open task link, Run again,
  disabled for now); outcome banner (pill plus a plain sentence); facts (Workflow, Run id, Started, Duration, Tokens plus
  agent, Container `id · kept` or `id · removed`, Base revision).
- **Attempts** table in a panel that scrolls on its own (`.run-att`, 1040px minimum row): Attempt with its run id link,
  Status (pill plus `workflow > step`), First error (mono, red), Duration, Tokens, Prompt used (`file @ rev`).
  The attempt being shown has the selected-row style (`.row-sel`, `aria-current="true"`). When every attempt has the same
  first error, a note says so above the table.
- **Data** (`buildRunPage`): the run comes from the run store and must belong to the project and task in the URL, else
  404 (a child run shows its top-level run's attempt). Attempts are the task's top-level runs, oldest first. State
  and the banner come from the attempt's aggregate state; a failed attempt names the first failed step as
  `workflow > step`. First error is the first line mentioning fail/error/panic in that step's output (else its first
  line, else the run's error message), read through `readStepOutput`, the same lookup as the step output API. Tokens
  and agent come from the captures; prompt `file @ rev` from the `<workflow>:<step>:prompt_file` / `prompt_rev` context
  keys (the failed step's, else the first recorded).
- Anything the stores lack shows as `unknown` (prompt file/revision, base revision, first error of a
  failed attempt with no output); no container shows `none recorded`. The page never errors for missing data.
- **Steps** and **step detail** (lower half, `handler_run_steps.go`, `static/run-page.js`): two columns in `.run-cols`
  (`.run-steps` `flex: 1 1 600px`, `.run-detail` `flex: 1 1 400px`, both `min-width: 0`), stacked when the page is narrow.
  The steps table (`.run-step` rows in a panel that scrolls itself) has Step (child steps indented 20px; retries named
  `fix · try 1 of 2`), Type (`script`, `agent · claude`, `workflow`), Started, Duration with a bar proportional to the
  longest step, Result pill (words: success / fail / give-up / not run) and Tokens. The selected row has `.row-sel` and
  `aria-current="step"`. Each row is a link to `?step=<id>`; the script intercepts it. The page loads with the `step`
  query's step selected, else the first failed step, else the first.
- The detail panel (one `.run-detail-pane` per step, the others `hidden`) shows name and pill, Copy link (copies the
  page URL with `?step=`), a one-line summary, the mono step path, the "Ran with file @ rev. The current version is
  rev. See what changed" note (links to the project's Trends page), and Input / Output / System log buttons using
  `aria-pressed`. Output: line count, Jump to first failure (scrolls the first `.run-line-fail`), failed lines
  highlighted, long lines wrap, 96px timestamp column. Input: command, working directory, container, environment
  variable count (names in a `<details>`), wires, and the full prompt for agent steps. System log: daemon lines between
  the step's start and end.
- **Real data** (`run_steps_data.go`; view building stays pure in `handler_run_steps.go`):
  - *Steps*: the attempt's top-level run becomes a depth-0 workflow row (result from the run state, tokens summed) and its
    captures the steps beneath it; a step that spawned a child run is a `workflow` row with the child's steps
    indented under it. A step captured more than once is a retry (`fix · try 1 of 2`, ids `fix-1`, `fix-2`). Steps
    the workflow file defines but the run never reached of a finished run show as `not run`. Ids are the step
    name (`name-N` for retries); a repeat across child workflows is prefixed with its parent's id. Type comes from
    the recorded step input (prompt = agent, script, poll), else the usage record, else the workflow definition.
  - *Input*: script steps' command and environment names are read back from the recorded step input
    (`stepinput.Script`); agent steps show the recorded prompt as sent (the try's own input for retries). Working
    directory (`/workspace`, or the project for host workflows) and wires come from the current workflow file;
    container is the run's. Anything not recorded shows `not recorded`.
  - *Output*: the step's log file (`readStepOutput`; agent streams rendered to text), last 2000 lines. The log has no
    timestamps, so lines are numbered. On a step that did not succeed, the first line matching fail/error/panic/
    `--- FAIL`/non-zero exit, and every line after it, is flagged (else the last line). Exit code is the last
    `exit status N` / `exit code N` line, omitted from the summary when the log has none. Retries share one log file,
    so each try shows the same output.
  - *System log*: the attempt's `full.log` (`[time] [type] text`), the lines inside the step's start-to-end window; a
    symlink or non-regular file is ignored. Child-run lines are in it because the daemon forwards them.
  - *Ran with*: `<workflow>:<step>:prompt_file` / `prompt_rev` from the context KV, against the file's current git
    revision (`WithFileRevision` overrides the lookup). Same revision: "still the current version", no changes link.
  - *Selection*: `?step=<id>` selects a step and Copy link copies that URL. An id the run has no step for selects
    nothing and shows a "Step not found" panel (`#step-missing`, `role="alert"`) naming the id, with "Select a step
    from the table" and a link to the default step; picking a row hides the panel. No `?step` selects the first
    failed step, else the first.
  - Empty Output / System log panes say nothing was recorded and what to check next.
- Tests: `handler_run_page_test.go`, `handler_run_steps_test.go`, `run-page.test.js`, `features/run_page_header.feature`,
  `features/run_page_steps.feature`.
