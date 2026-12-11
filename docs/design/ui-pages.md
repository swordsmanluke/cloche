# Cloche: Web UI pages

The Cloche daemon serves a web interface for following the tasks Cloche is working on. The
design is in `docs/design/web-redesign.md`; this page lists the URLs and which are built.

| URL | Page | State |
|-----|------|-------|
| `/` | Status: engine strip, Needs attention, Running, Recent | Engine strip built on live daemon data; Running table and queued rows built (from real run data); Needs attention and Recent not built yet |
| `/trends` | Trends: KPIs, pass rate by day, step performance, capacity | Pickers, KPI cards, pass rate by day and change table built, from run history (sample data when there is none; see below); step performance, tokens by agent, capacity and host not built |
| `/system` | System: daemon, projects, workflows, modules, containers, host | Placeholder |
| `/{project}[/{task}]` | The project console (task stack, task detail and logs) | Built; unchanged apart from colours |

The URLs were settled in CLOCHE-Q308.

## Shared header

Status, Trends and System share a header: the `cloche` wordmark, then the nav Status, Trends,
System. The current item is bold with a 2px accent underline and `aria-current="page"`; each
item is at least 44px tall and shows a focus ring on Tab. The console does not show the
header and has no link to these pages (CLOCHE-Q309).

## Status page engine strip

One bordered line of link widgets under the title (`templates/engine_strip.html`, styles
`.strip*` in `static/style.css`): engine warnings, Loops (dot per loop, `N/M`), Slots (bar per
slot, `busy/total`, `+N queued`), Burn (sparkline, `k/h`, links to Trends), Today (bar per
finished run, `passed/finished`, links to Trends), Disk, CPU and Mem (40px meter and %), and
the daemon version at the far right. Every widget is an `<a>` with an `aria-label` stating the
whole fact ("4 of 5 loops running", "Disk 91% used, above the alert threshold"); the graphics
inside carry `role="img"` and the same label. Disk takes the warn colour when its percent is
above its alert threshold. The strip wraps below the desktop width, so the page never scrolls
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
| Disk | Percent used of the filesystem holding the data directory (the directory of the daemon's database), as `df` reports it. Warn when above `[daemon] disk_alert_percent` in the global config (default 90) |
| CPU | Busy share of the aggregate `/proc/stat` line since the previous page load (the first load samples 200ms apart) |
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
now minus `Since`). Each slot's run supplies the rest: title and attempt number from the task store
(attempt ordinal), workflow name, step segments from the workflow's steps (ordered breadth-first from
the entry step) against the run's step captures (current step = active step; a step that ever failed shows
failed; time in step from the open capture, else the run start), and tokens summed over the run and its
child container runs. Tests can override the source with `WithStatusRuns`.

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

- **Pickers** Project, Workflow and Period (7 / 30 / 90 days) are GET forms of `.btn` buttons with
  `aria-pressed` (44px tall). Query: `project`, `workflow`, `days` (default 30). An unknown value falls back to
  "all" (or 30). A line under them names the period: "Nov 10 to Dec 9, compared with the 30 days before".
- **KPI cards**: Pass rate, Attempts per passed task, Median task duration, Tokens per passed task, each with
  "up from" / "down from" / "same as" the previous period. The pass rate line adds "in the N days before". The
  arrow is decorative and its colour (good or bad) is secondary to the words. A KPI with no passes shows a dash.
- **Pass rate by day**: an SVG line chart, 0 to 100%, `role="img"` with an `aria-label` such as "Pass rate by day,
  Nov 10 to Dec 9: rose from 71% to 79%. Dashed markers show edits: ...". Each edit inside the period is a dashed
  vertical line labelled "<file> edited". At 375px the chart (35rem minimum) scrolls inside its panel.
- **Changes table**: Change (file, mono `old -> new`), Date, Pass rate 7 days before and after with a verdict pill
  (better / no clear change yet), Attempts per passed task, Tasks compared. It scrolls inside its panel. With no
  edits in the period it says so and links to a longer period.
- **Not built yet**: step performance, tokens by agent, engine capacity and host charts. The sample source ignores
  the Project and Workflow pickers.

## Old URLs

`/projects/{name}[/runs]`, `/runs/{id}` and `/tasks/{id}` redirect into the console.
`/runs` and `/failed-tasks` redirect to `/`.

## Known gaps

- The System pseudo-project's console is at `/_system`. A project in a directory named
  `trends`, `system` or `_system` opens at `/{parent}--{name}`, so it cannot shadow a page
  (CLOCHE-Q308).
- No page links to the console from `/`. Reach a project by its `/{project}` URL.
