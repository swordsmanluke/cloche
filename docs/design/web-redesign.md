# Web UI redesign: design spec

Source: the "Cloche web UI redesign" mockup (five pages: Status, Run, Trends, System, Task), exported to this file so cloche runs can read it. The tickets labelled `base:ui-refactor` implement it. Where this file and the existing UI disagree, this file wins; where it is silent, ask rather than guess. The mockup put Workflows and Modules on the System page; they are on the project's own pages instead (see Ownership).

## Tokens

Fonts: IBM Plex Sans (UI), IBM Plex Mono (ids, numbers, paths, logs). Self-host in `static/fonts`; no CDN. Base size 14px, tables and controls 13px, labels 12px.

| Token | Value | Use |
|---|---|---|
| bg | `#0f1412` | page, log/code wells |
| panel | `#151b18` | panels, cards |
| raised | `#1b2320` | buttons, selected row, mute pill |
| border | `#26302b` | panel and row borders |
| border-strong | `#3a4640` | button border |
| text | `#d8ded9` | primary |
| text-2 | `#aab5ae` | secondary |
| text-3 | `#8a968f` | labels, timestamps, column headers |
| accent | `#e0a458` | wordmark, active nav underline, selected-row bar, pressed toggle border |
| accent-text | `#e9b877` | pressed toggle text, "See what changed" style links |
| ok | `#6fcf97` (pill bg `#12301f`, fg `#86d9a8`) | passed |
| bad | `#ef7c72` (pill bg `#3a1a17`, fg `#f5a39b`) | failed |
| warn | pill bg `#3a2c16`, fg `#e9b877` | warnings, retries, thresholds |
| info/running | `#5aa9ff` (pill bg `#16293f`, fg `#8cc2ff`) | current step, running, waiting for you |
| chart A / B | `#338ced` / `#e76624` | agent lines (claude / codex) |

Graph nodes: prompt step bg `#2d2757` border `#8e7cf0`; script step bg `#123b30` border `#2fd0a0`; start/done/abort bg `#263040` border `#8b95a5`; the selected step gets a 2.5px accent border; wires `#9aa3b0`.

## Shared patterns

- Page: max-width 1440px, 32px side padding, 32px (24px on detail pages) gap between sections. Fluid; works 375px to 1440px with no page-level horizontal overflow. Tables scroll inside their panel (`overflow-x: auto`, a `min-width` on the row grid).
- Header: wordmark `cloche` (mono 600 16px, accent) then nav `Status | Trends | System`, current item bold with a 2px accent underline. Run and Task are not in the nav. Status also has Project and Group-by pickers at the right.
- Buttons `.btn` (bordered) and `.lnk` (text) are at least 44px tall. Toggles use `aria-pressed`. Verb-first labels.
- Pills: 12px, 4px radius, one of ok / warn / bad / info / mute. Meaning is in the words, never colour alone.
- Section titles are 16px 600 with a muted count after them. Page titles are 22px 600.
- Row grids: 12 to 16px column gap, 10 to 12px vertical padding, `border-top: 1px solid border`. Numeric columns right-aligned mono. Column headers 12px 500 text-3.
- Breadcrumbs on detail pages: `Status / project / Task id / Attempt N`, 13px text-3 with text-2 links. The project crumb opens the project's page.
- Ownership: a project owns its workflows, its modules, its tasks and their runs. They are shown on the project's own pages, under `/{project}`. No page above a project shows one project's workflows or modules behind a project picker: "I don't want to load `/workflows` and select a Project. I want to select a Project, then view its workflows - or modules - etc." (Lucas, 2026-12-10; CLOCHE-A359). Status, Trends and System cover every project; Status and Trends keep their Project filter.
- Every graphic carries a text alternative (`role="img"` plus `aria-label`) that states the fact, for example "Disk 91% used, above the alert threshold".
- Errors and empty states offer a next action. Destructive actions (Delete container, Cancel run) confirm and name the target.

## Status page (`/`)

1. **Engine strip**: one bordered bar of link widgets: engine warnings ("1 warning", warn colour, triangle icon) / Loops (dot per project loop, filled = running, hollow = stopped, "4/5") / Slots (bar per slot, "5/5", "+1 queued") / Burn (48x14 sparkline, "118.8k/h", links to Trends) / Today (bar per finished run, green or red, newest 60 at most and clipped to the room available, oldest dropped first; the "6/8" text counts every run; links to Trends) / Disk, CPU, Mem (40px meter and %; Disk turns warn above its alert threshold) / daemon version at the far right.
2. **Needs attention N**: panel of rows; each row is kind pill (132px), title and one-line reason, age, actions. Samples:
   - System: "Disk 91% full on /var/lib/docker", "14 retained containers use 38 GB. New runs fail to start at 95%.", since 08:52, [Review containers].
   - Failed 3 times: "Intent A/B: bonsai executor wrapper (agent_command CLI)", "cloche-usjb · cloche · Failed at develop > test on every attempt, with the same error.", 22m ago, [Compare attempts] [Run once] [Release claim].
   - Waiting for you: "Agent is waiting for your reply", "weaver-pd2 · weave · Parked at develop > implement. The weave loop is stopped.", 18 days, [Reply] [Cancel run]. (Reply went with the help channel when main was merged in; a waiting row is now a long poll step and offers Cancel run.)
   - Repeat failure: "intent-scan failed 8 times today", "Same error each time, at the collect step.", last 41m ago, [Open latest] [Mute].
3. **Running "5 of 5 slots"**: columns Task (title, then mono `id · project`), Workflow, Current step, In step, Elapsed (total time of the task's current attempt), Attempt pill (grey "First attempt", warn "Retry · attempt N"), Tokens, Cancel. Then a queued row: pill "Queued 1", "user-hecd · main (user-initiated) · waiting 3m for a slot", Cancel.
4. **Recent**: header line "5 finished since your last visit at 08:14 · 2 failed", toggle All / Failed only. Columns Task, Workflow, Outcome (pill plus note such as "on the retry", "at develop > test", "attempt 1 · retrying now"), Attempts, Duration, Tokens, Finished. A divider row "Before your last visit" (muted text on bg) separates new from earlier runs. Earlier titles are text-2. Footer [Load earlier].

## Task page

Breadcrumb; title; actions [Run once] [Release claim] [Close in tracker]. Banner: pill "Needs you" and "Failed 3 times at develop > test with the same error. Cloche has stopped retrying and still holds the claim." Facts row: Task ID, Project, Tracker ("beads · in progress · open in tracker"), Workflow, First picked up, Total so far ("3 attempts · 38m 40s · 268.3k tokens").
Left (wide): Description (tracker text in a panel); Attempts table (Attempt, Run, Started, Status pill plus note, Duration, Tokens; rows link to Run; [Compare attempts]).
Right: Related tasks grouped Parent / Blocks / Same parent (id, title, state pill such as "4 of 9 done", Waiting, Running); History list of timestamped events, failures in the bad colour ("Flagged as needing you: failed 3 times", "Attempt 3 failed at develop > test", "Claimed from beads by the cloche loop").

## Run page

Breadcrumb ends "Attempt 3". Title, actions, banner (pill Failed plus "Stopped at develop > test. The same test failed on all three attempts, and both fix tries on this attempt were used up."). Facts: Workflow, Run id, Started, Duration, Tokens plus agent, Container (id, kept, size), Base revision.
**Attempts** table: Attempt (name plus run id), Status (pill plus step), First error (mono, so identical errors are obvious), Duration, Tokens, Prompt used (`implement.md @ e0ad5d4`). The shown attempt has the selected-row style.
**Steps** (left, `flex 1 1 600px`): columns Step (child steps indented 20px), Type (`script`, `agent · claude`, `workflow`), Started, Duration, proportional bar, Result pill (success ok / fail bad / give-up warn / not run mute), Tokens. Retry steps are named "fix · try 1 of 2".
**Step detail** (right): name and result pill, [Copy link]; line "Script step · 09:19:15 to 09:20:03 · 48s · exit code 1 · next: fix"; mono step path; a bordered note "Ran with develop.cloche @ e0ad5d4. The current version is 4b1c9aa. See what changed"; tabs Input / Output / System log (`aria-pressed`). Output: [Jump to first failure], line count, then mono 12px/1.6 lines with a 96px timestamp column, failed lines highlighted bad. Input: Command (`make test 2>&1`), Working directory, Runs in (container), Environment ("12 variables, show names"), Wires ("success -> review, fail -> fix"); for agent steps the full prompt as sent. System log: "Cloche's own log lines from 09:19:15 to 09:20:03, all sources." with lines like `engine  step develop.test result=fail  wire test:fail -> fix`.

## System page

- Header: title, pill "Daemon running", `v3.21.0 · up 6d 4h · dashboard on localhost:8080`.
- **Projects 16**: hint "Stopping a loop only stops new tasks being picked up. Work in progress continues." Columns Project (name, mono dir), Loop pill (Running ok / Stopped warn), Right now ("5 running · 1 queued", "idle", "1 parked", "not picking up tasks"), Concurrency ("5 of 5"), Task tracker (beads / GitHub Issues), Workflows (count), button Stop loop / Start loop. The project name opens its page. Link "Show 11 idle projects".
- **Retained containers 14 · 38 GB**: all projects, one [Delete all for &lt;project&gt;...] per project with containers; columns Task, Run, Kept because (failed / cancelled / --keep-container; parked runs are left out), Size (writable layer), Age, [Delete...]; largest first, then "Show 10 more". This is where containers are managed, so the user can reclaim disk (CLOCHE-Q362).
- **Host**: link "30-day history". Disk row with pill "above 90% alert", "466 of 512 GB · 91%", meter, breakdown "Docker images 61 GB · retained containers 38 GB · run logs 9.2 GB · cloche.db 2.0 GB"; CPU 34%; Memory "19.5 of 32 GB · 61%"; Load average "2.4 · 2.1 · 1.9".

## Project pages (`/{project}`)

What one project owns (see Ownership). Reached from the Projects table on System, from a project name on Status, or from a breadcrumb. There is no project picker here: the URL names the project.

- Header: breadcrumb `System / project`; the project name as title with its Loop pill and Stop loop / Start loop; the mono dir under it. [Remove project...] sits alone at the far right of the header, away from Stop loop and anything else that is clicked, and opens a confirm dialog that names the project (CLOCHE-Q362). The old console's slots, queue and burn readouts are not shown (CLOCHE-Q363).
- Layout (CLOCHE-A364): the header stays put and a tab row under it switches between Tasks, Workflows and Modules, each tab with its count. Each tab has its own URL: `/{project}` (Tasks), `/{project}/workflows`, `/{project}/modules`. The current tab is bold with the 2px accent underline, like the nav. Tasks is what `/{project}` showed before the tabs; its content is not redesigned here.
- Not carried over from the old console (CLOCHE-Q362): the Requirements view (intent scanning is being deprecated, wrapped_cloche-1re) and the Ledger view are dropped. Containers are managed under Retained containers on System.
- **Tasks** (wrapped_cloche-swt). Added by this task; no other section is changed except that the Layout bullet's "its content is not redesigned here" is superseded for Tasks. Mockup: `mockups/tasks-tab.html`.
  - **Findings, earlier designs.** Saga has no question about the task list itself (CLOCHE-Q314, Q322, Q361, Q362, Q363 are about the pages around it). The earlier designs are `docs/design/console-restructured-mock.html` (a left stack of tasks grouped by need, the whole centre for the selected task as a step strip and log, instruments in the tab bar, an activity ticker at the foot) and `docs/design/console-repo-grouping-mock.html` (option 1: a repo sub-tab row only for multi-repo projects, URL `/{project}/{repo}/{task}`). **The current view matches both**: `console.html` and `console.js` render the grouped stack (Needs you / Running / Queued / Done), the centre detail with step strip and log, the footer ticker, and the repo sub-tabs (`console-tabs.js`, hidden for projects with one or no repository). It is busy because the mock was implemented faithfully, not because it drifted from it. The instruments (slots, queue, burn) have since been removed from the project page (CLOCHE-Q363).
  - **Purpose (CLOCHE-Q382).** The tab is the Status page's task sections scoped to this one project: "just a project-focused version of the Tasks section on the Status board". It gives nothing Status and the Task page do not; it replaces the old cramped console with the same look. So it reuses the Status components rather than adding any.
  - **Layout.** Three sections under the tab row, in this order, each built exactly like its Status counterpart (same tokens, pills, row grids):
    1. **Needs attention N**: panel of rows (kind pill 132px, title with mono `id · reason`, age, actions) for this project's tasks only. Same kinds and actions as Status (Failed 3 times, Waiting for you, Repeat failure); System rows never appear here. The section is omitted when N is 0.
    2. **Running "N tasks"**: columns Task (title, mono `id`; no project, the page is the project), Workflow, Current step, In step, Elapsed, Attempt pill, Tokens, with the Cancel action as on Status. Queued tasks follow as rows with the "Queued N" pill, "id · waiting 3m for a slot" and Cancel. The heading shows the count of running tasks and queued tasks, not slots (CLOCHE-Q363).
    3. **Recent**: header line "N finished since your last visit at 08:14 · M failed", toggle All / Failed only, columns Task, Workflow, Outcome, Attempts, Duration, Tokens, Finished, the "Before your last visit" divider, and [Load earlier]. Replaces the old Done group.
  - **Dropped from the old tab:** the centre detail pane, step strip and log (the Task and Run pages own them), the activity ticker, shortcut footer, density toggle, and the Done group (Recent replaces it). No slots, queue or burn readouts (CLOCHE-Q363). Repo sub-tabs stay only for projects with more than one repository; they filter all three sections and keep the URL `/{project}/{repo}`.
  - **Behaviour.** A row's title is a link to the Task page `/{project}/{task}` (CLOCHE-Q322). The tab count is the number of tasks in Needs attention plus Running plus queued (what is live), not the Recent list. Status's Project filter has no equivalent here. Row actions behave as on Status; Cancel run and Release claim confirm and name the task.
  - **States.** Loading: skeleton of three rows per section. Empty (no section has rows): "No tasks yet" with [Open Workflows] to see what a loop would pick up. A section with no rows is omitted, except Running, which shows "Nothing running" with the loop state ("The loop is stopped" or "Waiting for tasks") and [Start loop] when stopped. Error: "Could not load tasks" with [Try again].
  - **Accessibility.** Rows are links named by the task title; pills carry words; the All / Failed only toggle uses `aria-pressed`; tables scroll inside their panel with a `min-width` row grid, no page-level horizontal overflow from 375px to 1440px; controls at least 44px tall.
  - **Implementation note.** Prefer sharing the Status templates/partials for the three sections with a project parameter over a second copy; delete `console.html` and `static/console*.js` once Tasks no longer uses them.
- **Workflows**: toggles Container / Host / Modules; tabs per workflow (develop, vertical, document, check-main-suite); right of tabs: mono `.cloche/develop.cloche @ 4b1c9aa` and [View source]. Graph on a 1256x300 canvas: start, implement (agent), verify-changes (script), test (script), review (agent), update-docs (agent), done, plus fix (agent) and abort; wires labelled success / fail / give-up / env-error; fail loops go to fix and back. Legend: prompt step, script step, "Select a step to see what it runs." Selected step panel (left 300px): name and type pill, Results ("success -> verify-changes, fail -> abort"), Timeout (90m), Prompt path and revision ("last edited Nov 19"), link "Results by revision" (to Trends); right: source viewer with line numbers and "10 more lines".
- **Modules 3**: columns Module (name, description), Provides these workflows (chips, each opens its graph in the project's Workflows), Bound (pill "All 6 bound" or "Not bound"), Requires (mono: `bd · jq`, `gh · jq · GH_TOKEN`, `saga · jq`). Samples: beads-tasks (list-tasks, claim-task, close-task, release-task, create-task, update-task), github-tasks (same six), saga (ask, await-answer, read-answer).

## Trends page

Title, pill "Sample data" (while data is not real), pickers Project, Workflow, and 7 / 30 / 90 days.
- **KPI cards** (label, 28px value, comparison line): Pass rate 78% "up from 71% in the 30 days before"; Attempts per passed task 1.6 "down from 1.9"; Median task duration 11m 20s "up from 10m 05s"; Tokens per passed task 84k "down from 97k".
- **Pass rate by day**: line chart 0 to 100%, dashed vertical markers labelled "implement.md edited" and "develop.cloche edited". Table: Change (file plus `9c2e1f0 -> e0ad5d4`), Date, "Pass rate, 7 days before and after" (`64% -> 81%` plus a verdict word: better / no clear change yet), Attempts per passed task (`2.1 -> 1.5`), Tasks compared ("23 and 26").
- **Step performance** ("develop workflow, last 30 days against the 30 before"): Step, Median time, 30-day sparkline, Change pill (warn when slower, e.g. "+38% slower"), Failure rate, Tokens. Steps: implement, test, fix, review, finalize.
- **Tokens per passed task, by agent**: two lines with legend "claude · 86k now", "codex · 73k now", y axis 0 to 120k. Pick a pair that also differs in lightness.
- **Engine capacity** ("Is the engine or the work the bottleneck?"): cards Slots busy daily average "4.2 of 5, at the limit 61% of the time"; Queue depth daily peak "3, average 0.8"; Wait for a slot median "2m 10s, longest 14m". Each has a 90px chart, a dotted threshold line, and a one-line note.
- **Host** ("The dotted line is the alert threshold."): cards Disk used 91% (alert at 90%), CPU daily average 34% (peak 96%), Memory used 61% (alert at 90%), Load daily average 2.4 (peak 7.8).

## Run page: Logs tab (wrapped_cloche-xd6h)

Scope note: this task adds a section here and changes the Run page's lower section only: the **Steps** block gains a tab switcher (Steps | Logs). The rest of the Run page, and every other page's section, are unchanged. Layout questions Q407 and Q408 are answered and applied below; nothing is open.

Findings: `GET /api/attempts/{id}/logs?end=&limit=` already returns paginated lines for an attempt (host run plus child runs) as `{lines, total, start, end}`, default tail `defaultLogTail`, each line `{timestamp, type: status|script|llm, content, step_name}`; `GET /api/attempts/{id}/stream` is the live SSE feed. Step names are inferred from `step_started` / `step_completed` status lines. So no new data source is needed. Mockups: `mockups/logs-sidebar-left-bg.html`, `logs-sidebar-right-bg.html`, `logs-colour-bar.html`, `logs-colour-tag.html`.

### Tabs
- The lower section has a tab row **Steps | Logs** (`role="tablist"`, current tab bold with the 2px accent underline, like the nav). Each tab has its own URL: `.../runs/{run}` (Steps) and `.../runs/{run}?tab=logs` (Logs); Back works between them. The "Logs" link on every task view (wrapped_cloche-3cg5) targets `?tab=logs`. A `#step=<path>` fragment opens Logs scrolled to that step.
- Step detail's existing Input / Output / System log toggles stay on the Steps tab; Logs is the whole-attempt view.

### Logs tab layout (CLOCHE-Q407, CLOCHE-Q408)
Mockup: `mockups/logs-combined.html` (the four earlier option mockups are superseded and can be dropped).
- Header line: line count ("1,284 lines"), toggles [Follow tail] (`aria-pressed`) and [Errors only] (jumps/filters to failed lines), [Copy link].
- **Log well** (bg token, mono 12px/1.6): rows are timestamp (64px, `<time>`), source tag (96px column), text. System lines (type `status`/engine) and step output (`script`, `llm`) are interleaved by timestamp. Failed lines use the bad colour as on Step output.
- **Source distinction: three cues combined (Q408).**
  1. *Left bar* (3px): coloured by source: grey `text-3` for system, one hue per step name for step output (for example implement, test, fix each get their own), so a run of dev / test / system lines reads at a glance. Step hues come from a fixed palette of 6 that avoids the ok and bad colours (violet `#8e7cf0`, teal `#2fd0a0`, accent `#e0a458`, info `#5aa9ff`, pink, sand) assigned in order of the step's first appearance and reused modulo 6. The sidebar item carries the same bar colour.
  2. *Background*: the same `bg` for every step's output; a subtle grey (`raised` `#1b2320`) for system lines only.
  3. *Source tag*: small bordered tag per line, `system` or the step's own short name (`test`, not `develop > test`). Names over 12 characters are truncated with an ellipsis (full name in `title` and a visually hidden label). Tag text is the source, so meaning is never colour alone.
  The selected-row accent bar in the sidebar is drawn inset so it does not hide the step hue. Hues sit on `bg` and `raised`; tag text meets 4.5:1.
- **Step sidebar, on the left, 220px (Q407).** Lists the attempt's step history in order (child steps indented 20px, "fix · try 1 of 2" names), each with its hue bar, result pill and duration. Items are buttons named by step; clicking scrolls the log to that step's first line and marks it selected. While scrolling, the step containing the top line is highlighted. Below 900px the sidebar stacks above the log as a collapsed disclosure "Jump to step".
- Step-start rows: a divider row "develop > test · started 09:19:15" at each step's first line, which is the jump target.

### Loading and pagination
- Initial load fetches the last 100 lines (`limit=100`) and starts at the bottom.
- Scrolling up near the top (within ~300px) fetches the previous 100 (`end=<start of loaded>`), prepended without moving the viewport; a "Loading earlier lines" row shows meanwhile; at line 0 the row reads "Start of log".
- Jumping to a step older than the loaded range loads the range from that step's first line to the loaded start (may take several pages); the sidebar item shows a spinner and the viewport lands on the step divider. Needs the step's start index: dev task adds `step_starts` (name, index) to the logs response.
- Skeleton: 12 grey rows while the first page loads.

### Running attempts (wrapped_cloche-nq31, -3cg5, -t6et)
- Opens in follow mode: the tail is pinned and new lines from the SSE stream append, interleaved by time. Scrolling up by hand turns Follow off and shows a pill "N new lines ↓" at the bottom of the well; clicking it, or [Follow tail], resumes. Sidebar gets new steps live, current step has the info pill "running".
- Output blank on running attempts (nq31) is the same bug class: the Logs tab must show live step output from the stream, not only archived `full.log`; the dev slice covers it.
- Stop control (t6et) belongs to the page actions in the header, not the tab; it reuses the Task page Stop (same confirm text, same `/api/runs/{id}/stop`). When the attempt ends, the stream closes, Follow turns off, and a final row "Attempt failed at develop > test · 09:20:03" appears. The outcome comes from refetching the run page; if the run is not yet terminal (still live, no outcome) or the refetch fails, it retries up to 6 times, 500ms apart, then falls back to a bare "Attempt ended" row.
- Stream drops: banner "Live updates paused" with [Reconnect]; lines are refetched from the last seen index with no duplicates.

### States
- Empty (attempt just queued/no lines yet): "No log lines yet" and "Lines appear here once the attempt starts." For a finished attempt with no log: "No log was kept for this attempt" with [Open Steps].
- Error: "Could not load the log" with [Try again]. Partial error on a page fetch: inline row with [Retry] in place of the loading row.
- Filter with no matches ([Errors only]): "No failed lines".

### Accessibility
- Tabs use `role="tablist"`/`tab`/`tabpanel` with arrow-key navigation; toggles use `aria-pressed`; controls at least 44px.
- Log well is `role="log"` with `aria-live="off"` (a screen-reader flood otherwise); the "N new lines" pill is a button and announces its count politely. Timestamps in `<time>`. Well is keyboard-focusable and scrolls with arrow/PageUp/PageDown; sidebar items are real buttons with `aria-current`.
- Source is in text (the `engine` prefix or a visually hidden "system" label), never only colour. Contrast: all text on `#1b2320` meets 4.5:1 with `text-2`/`text`.
- No page-level horizontal overflow 375 to 1440px; long lines wrap (`white-space: pre-wrap`, `overflow-wrap: anywhere`).

### Doc changes by the dev slices
`docs/web-dashboard.md`: Run page section (tabs, `?tab=logs`), the logs API (`step_starts`), live behaviour. Do not edit it in this ticket.

## Trends: a graph per measure, with a detail page (wrapped_cloche-pnet, saga feature trends-drilldown)

Scope note: this task adds this section and supersedes the "Trends page" section above for the page layout only. The tokens, KPI wording, pickers and chart rules there stay. Nothing in other sections changes. All three questions are answered (CLOCHE-Q438, Q439, Q440) and applied below; nothing is open.

### Findings: the measures the page has today
From `templates/trends.html`, `handler_trends.go`, `trends_live.go`, `trends_history.go`:

| Measure | Today | Graph on the overview | Detail page breakdowns |
|---|---|---|---|
| Pass rate | KPI card, "Pass rate by day" line, Changes table | line by day, 0 to 100% | by workflow; by step (failure rate) |
| Median task duration | KPI card only | line by day | by workflow; by step (median, sparkline, change pill) |
| Attempts per passed task | KPI card only | line by day | by workflow; by step where retries started |
| Tokens per passed task | KPI card, "by agent" chart | line by day | by workflow; by step; by agent (claude / codex lines) |
| Engine capacity | three small cards | slots busy line with limit | slots busy and polls waiting, queue depth, wait for a slot, each by day; by project |
| Disk used | part of Host | line with alert threshold | disk breakdown as on System (images, retained containers, logs, db) |
| CPU | part of Host | line, daily average | daily average and peak |
| Memory used | part of Host | line with alert threshold | daily average and peak |
| Load average | part of Host | line | daily average and peak |

"Host" is not one measure: it is split into Disk, CPU, Memory and Load, one chart each, so a leak in any one shows up (CLOCHE-Q439). Load was not named by the owner; it was a Host card today and stays as its own card (cheap to drop). "Step performance" is the by-step breakdown of duration and moves to the detail pages. Gaps: duration, attempts and tokens have no daily series today; `computeTrends` has the runs, so the dev slice adds them. By-project capacity needs the history samples to carry a project (they do: `ProjectSample`). Runs waiting at a poll step are not in `HistorySample` today (only slots, queue, waits and host); the dev slice adds a per-project count.

### Overview (CLOCHE-Q438: grid of cards)
Mockup: `mockups/trends-grid.html`. Title with the "Sample data" pill, then the Project, Workflow and 7 / 30 / 90 days pickers. Cards in an `auto-fill, minmax(300px, 1fr)` grid under three headings: **Work** (Pass rate, Median task duration, Attempts per passed task, Tokens per passed task), **Engine** (Engine capacity), **Host** (Disk used, CPU, Memory used, Load average). Each card: label, 28px value, comparison line, sparkline chart, and a link line such as "See breakdown by workflow and step". The Workflow picker does not apply to Engine and Host cards; they ignore it and say so in the picker's hint.
- The whole card is one link, named "See breakdown of Pass rate" (44px tall link line); hover shows the accent border.
- The Changes table is gone from the overview (see Changes below). Step performance and Agent tokens moved to the detail pages.

### Detail pages
- URL `/trends/{measure}`, `measure` one of `pass-rate`, `duration`, `attempts`, `tokens`, `capacity`, `disk`, `cpu`, `memory`, `load` (CLOCHE-Q439). The pickers carry over in the query string (Host measures have only the period). The reserved slug list already covers `trends`.
- Layout: breadcrumb `Trends / Median task duration`, title with the "Sample data" pill, pickers, a [Show changes] toggle (Work measures and capacity), a "Now" panel (value, comparison, full-width chart), then one panel per breakdown (tables use the Step performance row grid). A workflow name in a table opens that project's Workflows tab; a step name selects it there.
- Mockups: `mockups/trends-detail-runtime.html` (Work measures, the owner's example), `mockups/trends-detail-capacity.html`, `mockups/trends-detail-disk.html`. CPU, Memory and Load follow the Disk page without the breakdown panel (the grid mockup links them to the Disk mockup as a stand-in).
- **Engine capacity** (CLOCHE-Q439): a main chart with slots busy (solid chart A) and runs waiting at a poll step as a separate dashed line (chart B), plus the slot limit as a dotted line. The legend names both lines and the note states the poll average, peak and change, so a rising poll line shows tasks backing up on pollers. Below: Queue depth, Wait for a slot (with the wait alert threshold), and By project with a "Waiting at poll (avg / peak)" column. The two lines differ in dash as well as hue.
- **Disk, CPU, Memory, Load**: one chart each with the dotted alert threshold where one exists, a "Now" value, and the change over the period, so a steady climb is visible. Disk adds "Now, by use" with a link to Retained containers on System.

### Changes (CLOCHE-Q440)
The Changes table (before/after of prompt and workflow edits) is dropped as a primary widget, and with it the before/after verdicts. A change is just a commit sha and title with a date. As a nice-to-have, the Work detail pages and Engine capacity get a [Show changes] toggle (`aria-pressed`, off by default) that draws dashed vertical markers on the main chart and lists "sha title (date)" under it, each linking to the Run page's "See what changed". Drop the toggle from the first dev slice if it is not easy: the daily datetimes on the axis already let users find changes. No change data on the overview.

### States
Loading: skeleton card (grey chart, three lines) on the overview; skeleton chart and three rows on a detail page. Empty: "No finished runs in this period" with [Show 90 days]; capacity and host empty keep the "collecting since" wording. Error: "Could not load this measure" with [Try again]; on the overview a card that fails shows "Could not load" with [Try again] and the others stay. A filter with no data keeps the page and says so in each panel. Unknown `{measure}`: "No such measure" with [Back to Trends].

### Accessibility
Each graph is `role="img"` with an `aria-label` stating value and change (for example "Disk 91% used, above the alert threshold"); the poll line is described in the capacity label. No colour-only meaning (dash plus legend text, threshold named). Toggles use `aria-pressed`; controls at least 44px; tables scroll inside their panel; no page-level horizontal overflow from 375px to 1440px.

### Doc changes by the dev slices
`docs/web-dashboard.md`: Trends page, new routes. Not edited in this ticket.
