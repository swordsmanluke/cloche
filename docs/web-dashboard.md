# Web Dashboard

The web dashboard is a browser UI for monitoring and managing Cloche runs, without needing
the CLI.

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

### Trends overview

`/trends` is a grid of nine cards in three groups (see `docs/design/web-redesign.md`, mockup
`mockups/trends-grid.html`):

| Group | Cards |
|---|---|
| Work | Pass rate, Median task duration, Attempts per passed task, Tokens per passed task |
| Engine | Engine capacity (slots busy, and how often the engine was at its limit) |
| Host | Disk used, CPU, Memory used, Load average |

Each card has its label, a 28px value, a comparison line (the Work cards against the period
before; Disk, CPU and Memory against their alert threshold or their daily peak) and a chart of
the period's daily series, with a dotted line at the alert threshold on Engine and Host. The
Work cards' series are the daily pass rate, median duration, attempts per passed task and tokens
per passed task. The pass-rate card reads "no earlier value to compare" when the period before
had no runs. A card is one link, named "See breakdown of <label>", to `/trends/{measure}`
(`pass-rate`, `duration`, `attempts`, `tokens`, `capacity`, `disk`, `cpu`, `memory`, `load`).
The link carries the Project, Workflow and period choices; Host cards carry only the period.
The Work links open the Work detail pages and the Engine and Host links open the Engine capacity and
Host pages, all described below. Each chart is an
image with a text alternative that states the value and change, such as "Disk 91% used, above
the alert threshold".

The Workflow picker narrows the Work cards only. Engine capacity follows the Project picker, and
Host follows neither; a hint under the pickers says so.

States: with no finished runs in the period the Work cards read "No finished runs in this period"
and offer **Show 90 days**; the Attempts and Tokens cards read "No passed tasks in this period"
(with the same action) when runs finished but none passed; Engine and Host cards with no samples say since when history has been
collected. If the history cannot be read, only the Engine and Host cards read "Could not load"
with **Try again**; the Work cards still show their values. Loading is a skeleton card (grey chart,
three lines, `aria-busy`). The cards wrap to as many columns of at least 300px as fit, so the page
does not scroll sideways from 375px to 1440px.

The Changes table, Step performance and Tokens by agent are no longer on the overview; the
pass-rate-by-day graph below the cards stays.

### Trends detail pages (Work measures)

`/trends/pass-rate`, `/trends/duration`, `/trends/attempts` and `/trends/tokens` break one
measure down (mockup `mockups/trends-detail-runtime.html`). The page has a breadcrumb
(`Trends / <measure>`), the title with the "Sample data" pill when it applies, the Project,
Workflow and period pickers (they submit to the same page and keep the other choices in the
query string), and then panels:

- **Now**: the value, its comparison with the period before and a full-width chart. It is built
  by the same code as the overview card, so the two cannot differ.
- **By workflow**: one row per workflow and project with the measure's value (pass rate, median
  duration, attempts per passed task or tokens per passed task), its change against the period
  before and the number of tasks. A change worse by 10% (or a pass-rate drop of 5 points) is a
  warning pill, such as "+38% slower". A pass-rate change reads "new" when the workflow had no
  runs in the period before.
- **By step** (the Step performance table, moved here from the overview): pass rate shows the
  failure rate; duration shows the median, a trend sparkline and the change; attempts shows where
  retries started, "N of M" (executions of the step that were not the first of their run, out of
  all its executions); tokens shows the step's tokens.
- **By agent**, on the tokens page only: tokens per passed task of each agent, with a sparkline.

A workflow name opens that project's Workflows tab on the workflow (`/{project}/workflows?workflow=X`)
and a step name selects the step there (`&step=Y`); the tab selects a workflow of any kind and
a step in it from those two parameters, and shows its default view for a name it does not know.

States: with no finished runs in the period the page says "No finished runs in this period"
with **Show 90 days** (keeping the other choices), and every panel says "No data for this
filter" while the breadcrumb and pickers stay. If the runs cannot be read the page says "Could
not load this measure" with **Try again**. Loading is a skeleton chart and three rows
(`aria-busy`). An unknown `{measure}` answers 404 with "No such measure" and **Back to
Trends**. Each chart is `role="img"` with a text alternative stating the value and change; tables
are labelled, scroll inside their panel and have no effect on the page width (375 to 1440px).

**Show changes.** Under the pickers a **Show changes** button (`aria-pressed`, off by default, a
plain GET form, `?changes=1`) turns on the commit view; it keeps the Project, Workflow and Period
choices, and the pickers keep `changes=1`. On, the Now chart draws a dashed vertical marker (with a
`<title>`) at each commit of the period, and a list under it reads `<sha> <title> (<date>)`, newest
first, each with a **See what changed** link (the project's Trends page, the same target as the Run
page's link). The title is the commit's subject; a commit without one shows the changed file's name.
A commit that edits several files is listed and marked once (commits are told apart by project and
sha). A period with no commit says "No changes in this period." The Engine capacity page has the same
toggle, with the markers on its main chart (Slots busy and polls); the Host pages and the overview
have none.

### Trends detail pages: Engine capacity and Host

`/trends/capacity`, `/trends/disk`, `/trends/cpu`, `/trends/memory` and `/trends/load` read the
history samples (see below) for the period (`?days=7|30|90`). Engine capacity also takes
`?project=`; the Host pages have only the period. With no samples a page
says since when history has been collected; if the history cannot be read it says "Could not
load this measure" with **Try again**.

**Engine capacity** has four panels:

- **Slots busy and polls**: slots busy (solid), runs waiting at a poll step (a separate dashed
  line) and the slot limit (dotted). The note gives the poll line's average, peak and change
  against the period before. A run at a poll step is in state `waiting` and holds no slot, so the
  poll line is on top of slots busy and is not counted in it. A rising poll line shows tasks
  backing up on pollers.
- **Queue depth** (daily peak) and **Wait for a slot** (daily median, with the `wait_alert`
  threshold dotted).
- **By project**: slots busy, how often the project was at its limit, **Waiting at poll
  (avg / peak)** and median wait. The Project picker narrows the table to one project.

**Disk, CPU, Memory and Load** each show a chart with the alert threshold dotted (Load's default is
the CPU core count), a "Now" value with how it compares with the threshold and with the first day
of the period, and the daily average and peak. Disk samples the host could not read are left out.
Disk adds **Now, by use** (run logs and `cloche.db`, as on System)
with a link to Retained containers on System.

Each chart is an image with a text alternative stating its value and change; the poll line is
described in the capacity chart's. Lines differ in dash as well as colour, and the legend names
each one.

### Trends pass-rate graph

The pass-rate graph marks each edit of a prompt, script or workflow in the period (an event) with a
dashed vertical line and a numbered badge at its top, numbered oldest first. The names are not
drawn on the graph, where they would run into each other; they are a legend under the graph, one
entry per event with its number, its name ("implement.md edited") and its date. Long names wrap
inside the legend rather than being cut. Badges whose days are too close to fit side by side, and
events on the same day, are staggered onto further rows above the plot, so no two badges
overlap, and the graph grows taller to make room. At a narrow viewport the graph keeps a readable
width and scrolls inside its panel, while the legend wraps to the panel's width.

### Trends history and alert thresholds

While it runs, the daemon samples its slots and the machine every minute into `cloche.db` and
keeps 180 days. The Trends overview draws its Engine capacity and Host cards from these samples;
a card with none says since when they have been collected. The dotted threshold lines are
set under `[daemon]` in `~/.config/cloche/config` and read when the daemon starts:

| Key | Card | Default |
|---|---|---|
| `slots_alert` | Engine capacity (slots busy) | the slot limit |
| `queue_alert` | Queue depth (detail page) | the slot limit |
| `wait_alert` | Wait for a slot (detail page; duration, e.g. `"10m"`) | `"5m"` |
| `disk_alert_percent` | Disk used (also the Status page warning) | `90` |
| `cpu_alert_percent` | CPU | `90` |
| `memory_alert_percent` | Memory used | `90` |
| `load_alert` | Load average | the CPU core count |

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

## Project pages

Each project has its own pages under `/{project}`, reached from the System page's Projects
table, a project name on Status, or a breadcrumb. They share the site header and a project
header: breadcrumb **System / project**, the name, a **Loop** pill with **Stop loop** /
**Start loop**, the **Concurrency** controls, the project directory, and **Remove project** (which asks for confirmation,
then deletes the daemon's records of the project; files are untouched, and the daemon
refuses while the loop or a run is active).

The **Concurrency** controls show the number of slots the orchestration loop may use, with
a **−** (decrease) and a **+** (increase) button that change it by one
(`POST /system/projects/{slug}/concurrency`, field `action=increase|decrease`). The change
applies in the running daemon at once, and `cloche status` reports it afterwards. It is
runtime-only, like `cloche loop --max`: the new value is **not written to
`.cloche/config.toml`**, so the next loop start uses the configured value again. Lowering
it never stops active runs: the loop starts no new ones until fewer runs are active than
the new limit. The minimum is 1; pressing **−** at 1 changes nothing and the page says the
minimum has been reached. With the loop stopped there is nothing to change and the
controls answer that the loop must be started first (the number shown is then the
configured one).

Three tabs follow, each with a count and its own URL:

- **Tasks** (`/{project}`) — the Status page's Needs attention, Running and Recent
  sections for this project only, built from the same templates (`task_sections.html`).
  System rows never appear. Task titles link to the Task page, `/{project}/tasks/{task}` (`/{project}/{task}` redirects there). On the Status page too, task titles link to the Task page, in Needs attention, Running and Recent rows alike, with the same URL as this tab; a Recent row for a run with no task is plain text there. Every task row has a **Logs** link, on the Status page and the Tasks tab alike (Needs attention, Running and Recent), and the Task page header has one too. It opens the Run page of the task's latest attempt on its Logs tab, `/{project}/tasks/{task}/runs/{run}?tab=logs`. A task with no attempt has no Logs link, and neither has a Recent row for a run with no task. Queued rows on the Tasks tab show the task title linking to the Task page, in the same style as the Running rows, with the task id and wait beside it (a queued task with no known title shows the id alone); the title and id both link to `/{project}/tasks/{task}`. A Running row for a run with no task id shows its title as plain text, not a link. A Recent row for a run with no task
  links to the run's own page, `/{project}/runs/{id}` (the Run page without a task: no task crumb, the run is its only attempt; `/runs/{id}` redirects there). The tab count is Needs attention + Running + queued, not finished
  tasks. The Running table (shared with the Status page) has the columns Task, Workflow,
  Current step, In step, **Elapsed**, Attempt, Tokens and Cancel. **In step** is the time since the
  current step started; **Elapsed** is the total time the task's current attempt has been
  running (counted from the attempt's start, even when the attempt spans several runs; the run's own start is used only if the attempt is unknown), so it restarts on a retry. Recent loads `GET /api/recent-runs?project={slug}`. The old console's detail pane,
  activity ticker, shortcut footer and density toggle are gone: the Task and Run pages own
  the step strip and log. States: while the data is slow to arrive (more than three
  seconds) the tab shows a skeleton of three rows per section and reloads itself when the
  data is there; with nothing to show it says **No tasks yet** with **Open Workflows**;
  Running with nothing in it says **Nothing running** with the loop state (**The loop is
  stopped** with **Start loop**, or **Waiting for tasks**); a load failure says **Could not
  load tasks** with **Try again**.
- **Workflows** (`/{project}/workflows`) — see [Workflows](#workflows).
- **Modules** (`/{project}/modules`) — one row per installed module, with the workflows it
  provides as chips. Selecting a chip draws that workflow's graph inline, directly below its
  module, so a long list needs no scrolling to see the graph or change the selection. A module
  shows at most one graph (selecting another of its workflows replaces it), each module keeps
  its own, and selecting the selected chip again hides the graph. The page stays on the Modules
  tab; the graph is the one the Workflows tab draws (same cached build: while it is still
  building the slot says so and the page reloads when it is done), without the step inspector.

A project appears in every project list (the Project picker, the System page's Projects table, its own
`/{project}` pages, `cloche project`) as soon as `cloche init` has run in it, before any run: init registers the
directory with the daemon, which stores the registration (it survives a restart). Projects with runs but no
registration are listed too. Purging a project removes its registration. If the daemon is down during `cloche init`,
the project is registered on the next `cloche init`. No other command registers a project, so a purged project
stays purged.

The System pseudo-project (`/_system`) groups tasks and runs with no owning project, e.g. a
`cloche run` invoked outside a registered project. It has no loop, removal or tabs;
`/_system` redirects to the System page.

### Live updates

The Status page and a project's Tasks tab update live, with no manual reload. Needs
attention, Running (with its queued rows) and Recent change by themselves as tasks start,
change step, finish or are cancelled. One mechanism serves both pages, `static/project-tasks.js`
(the script that already polled the Tasks tab while its data was loading): every three seconds
it fetches the page's own HTML (for the Status page, the data `handler_status_live.go`
builds) and updates the Needs attention and Running sections in place. Rows are matched by
what names them (task link, Cancel target), so nothing is redrawn that did not change and scroll position and keyboard focus
stay where they were. Recent asks `GET /api/recent-runs` again, so a finished or cancelled
task appears there. **In step** and **Elapsed** keep counting every second between updates (from the seconds in the hidden `#live-ticks` element)
(shown as `2m 05s`; the server's own rendering stays `2m`). There is no stream or second
endpoint.

Updates pause while the browser tab is hidden: no requests are made and no timers run.
When the tab is shown again the page fetches the current state at once and resumes. A
fetch that fails leaves the page as it was and is retried on the next cycle. If the Tasks
tab moves between states (for example from **No tasks yet** to having a running task) it
reloads once, since the sections it needs are not on the page.

### Repo sub-tabs

A project declaring more than one `[[repositories]]` entry in `.cloche/config.toml` gets a
row of sub-tabs above the Tasks sections: **All** (`/{project}`, the default) and one per
repository (`/{project}/{repo}`). Selecting one filters Needs attention, Running (and
queued rows) and Recent to that repository's tasks (`GET /api/recent-runs?project={slug}&repo={repo}`).
The tab count in the header stays the whole project's. Projects with one or no repository
show no sub-tabs. A segment after the project is read as a repository only when it matches
one of the project's configured repository names; any other segment is taken as a task id
and redirects to `/{project}/tasks/{id}`.

### Attempts tables

The Task page attempts table (Attempt, Run, Started, Status, Duration, Tokens) and the Run page
attempts table (Attempt, Status, First error, Duration, Tokens, Prompt used) both name their
status column **Status**. The Task page cell holds the result pill and a note; the Run page cell
holds the pill and the `workflow > step` the attempt stopped at.

### Task page: Stop

The Task page (`/{project}/tasks/{task}`) header has a **Stop** button while the task has an
active attempt (pending, running or parked). It asks for confirmation, then sends
`POST /api/runs/{id}/stop` for that attempt's run: the same endpoint as **Cancel** in the Tasks
table, so both have the same effect. The daemon's `StopRun` first marks the task's runs and the
attempt **cancelled**, then stops the containers and cancels the run contexts. Order matters:
stopping a container fails the workflow step, and the failure path (such as releasing the
claim) must already see the attempt as cancelled. A failed request is shown in the banner
under the header and the attempt is left as it was. A cancelled task stays stopped; it is not
put back in the queue.

### Run page: Stop

The Run page (`/{project}/tasks/{task}/runs/{run}`) header has a **Stop** button while the
attempt is active: running, waiting (a poll step), parked or pending. A finished, failed or
cancelled attempt has no Stop. It does the same as the Task page **Stop**: it asks the same
confirmation ("Stop the running attempt for this task?") and sends `POST /api/runs/{id}/stop`
for the attempt's run, the same endpoint the Task page and the Tasks table **Cancel** use, so
the daemon's `StopRun` marks the attempt **cancelled** first and then stops it. Declining the
confirmation sends nothing. When the request succeeds the page updates without a reload: the
header actions, outcome banner, facts and Attempts table are replaced from a fresh copy of the
page, so the attempt shows as cancelled and Stop is gone, while the selected step and tab stay
as they were. A failed request is shown in the banner under the header and the attempt and its
Stop button are left as they were.

Which repository a task appears under is decided by `internal/domain.ResolveRunRepositories`
(see the `[[repositories]]` reference in [USAGE.md](USAGE.md#repositories-1)): a task can
appear under more than one repository, and **All** shows the union. A task attributed to no
repository appears under **All** only.

The pre-console URLs (`/projects/{name}[/runs]`, `/runs[/{id}]`, `/tasks/{id}`,
`/failed-tasks`) redirect into the new scheme for one release before being removed.
`GET /` is the redesign's Status page; a project's Tasks tab lives at `/{project-slug}`. `/trends` and `/system` are the Trends and System pages. Status
shows the Running table (every running run on the server, loop slot or not) and queued rows from live daemon state (see
[`docs/design/ui-pages.md`](design/ui-pages.md)); its other sections and the Trends and System
pages render a placeholder under the new header (see [Redesign pages](#redesign-pages)). `/runs` and `/failed-tasks` redirect to `/`.

### Redesign pages

`/` (Status), `/trends` (Trends), `/projects` (Projects), `/mail` (Mail) and `/system` (System) are the pages of the redesign in
`docs/design/web-redesign.md`. They share one header — the `cloche` wordmark and a nav of
Status, Trends, Projects, Mail and System (Mail shows the total unread count beside it when above zero), the current item bold with a 2px accent underline and
`aria-current="page"` — and the shared classes in `static/style.css` (`.btn`, `.lnk`,
`.pill`, `.panel`, `.row`, `.mono`, `.num`), all scoped to the `.rd` root.
A project in a directory named
`trends`, `projects`, `system` or `_system` gets the suffixed slug `parent--base` (for example
`/acme--trends`), the form used for duplicate names, so those four paths always belong to
the pages. Old links to `/system` for either of them change.

### Mail page

`GET /mail` lists every mailbox as a card: its addresses, its type (General or Q&A), its unread
count and the subject of its newest message, linking to the mailbox page `/mail/{mailbox}`. A
dashed **New mailbox** card and a **New mail** button link to `/mail/new-mailbox` and
`/mail/new`. With no mailbox the page shows an empty state. It reads the mail store through a
read-only source (`WithMailSource`), so loading it never marks mail read. The cards and the
header's unread count come from one per-mailbox summary query (unread count and newest subject), run
with the request's context; no message bodies or attachments are loaded. Like the other pages
it has no auth of its own.


Search (CLOCHE-A475, D19): the search box on the Mail page is a GET form to `/mail` with the
input `q`. With a query the page lists matches instead of the cards. The handler lists each
mailbox with `ListMailboxes` and `ListMessages` and passes its messages to `domain.SearchMail`
(subject, body, question text and answer text; a hit is a whole thread or question batch).
Each result row shows the subject, the mailbox's addresses, the sender and the age, and links
to `/mail/{mailbox}/{id}`. Only the read-only methods are called, so searching never marks mail
read. A query with no match shows "No mail matches “query”" (escaped) and a Clear search link.

### Live updates (Mail pages and the header count)

The Mail pages, and the header's Mail count on every page, update as soon as mail changes
(`static/mail-live.js`, plain script, no build step, loaded by the layout on every page). The daemon
pushes: the page holds one server-sent event stream and, on each event, fetches its fragments and
replaces the matching containers.

- `GET /mail-live/events`: the event stream. It sends `ready` when it connects and `mail` after every
  change of mail state: a message sent, replied to, answered, read (opened in the dashboard or taken
  by `cloche mail check` / `clo mail check`), marked unread or deleted, and a mailbox created or
  deleted, whether the change came from the dashboard, the CLI or a step. A check that finds nothing
  unread sends nothing. Events carry no data, and the stream reads nothing. An idle stream sends a
  comment every 25 seconds.

The page fetches on `ready` as well as on `mail`, so nothing sent while the stream was down (the
browser reconnects it by itself) is missed. Changes that arrive during a fetch cause one more fetch
afterwards, not one each. The stream is closed while the tab is hidden and reopened, with a fetch,
when it is shown again, so a background tab holds no connection. A browser without `EventSource`, or
a daemon that refuses the stream (501), falls back to fetching every 5 seconds on the pages that have
a list; a page with only the header count then does not refresh it. A failed fetch keeps what is on
screen.

The fragments are served under `/mail-live/`,
apart from `/mail/{name}`, so no mailbox name can shadow them, and they use the same template blocks
as the full pages:

- `GET /mail-live/cards`: the `#mail-cards` container of `/mail` (unread and awaiting counts, new
  and deleted mailboxes). Not refreshed while a search is shown.
- `GET /mail-live/{name}/list?open={id}`: the `#mailbox-list` message list of a general mailbox, or
  the `#qa-list` batch list of a Q&A mailbox, with read state and replies. `open` is the message or
  batch on screen, so the list keeps marking it current; an unknown mailbox is 404.
- `GET /mail-live/nav`: the header's `#mail-nav-count` (the unread total, empty at zero). It is
  refreshed on every page.
- `GET /mail-live/{name}/thread/{id}`: the `#mail-thread` container of an open message of a general
  mailbox: the thread's messages, without the actions or the reply box. `{id}` is any message of the
  thread; an unknown mailbox or message is 404. The container carries `data-rev` (the thread's message
  ids and whether it awaits a reply), and the page replaces it only when the fetched `data-rev`
  differs, so an unchanged thread keeps its scroll position and playing media. When a reply arrives,
  the reply box's target moves to the thread's new last message and its "expects a reply" pill follows;
  the box and the text in it are not touched. A message that arrives this way stays unread until it is
  opened.
- `GET /mail-live/{name}/state/{id}`: the `#qa-live-state` line of an open, unanswered batch of a Q&A
  mailbox. It is empty while the batch is unanswered and becomes a notice with a link to the answers
  once the batch has been answered somewhere else. The answer form is not replaced, so what is typed
  in it stays.

Only these containers are replaced: a reply box, an answer form and the New mail and New mailbox forms
keep their content and focus. The list's scroll position and a focused row are restored. A fragment is
a read: it never marks mail read (D14).

### Agent mail in the dashboard

Mail in the reserved `agents` mailbox (everything delivered to a task address) is for steps, not for
the person at the dashboard, and its read state says whether the step has taken it with `check`. The
dashboard therefore never shows it as unread: the `agents` card carries no unread count, the header
count leaves it out, and its rows have no unread dot. Opening a message there does not mark it read,
there is no Mark unread button, and a reply written in the dashboard is left unread, so looking at an
agent's mail never takes it from the step it is for. `cloche mail unread ID` still puts a message back
for a step.

### New mailbox page

`GET /mail/new-mailbox` is a page of its own with a **← Mail** link back (CLOCHE-A480). The form has a
name; a type chosen from two cards, General and Q&A, each with a one-line description and a small
sketch of its view, with a note that the type cannot be changed after creation (CLOCHE-A481); and the
addresses as chips in one field (CLOCHE-A482). The type cards are real radio inputs in one group
(arrow keys and Space work), and the address field takes Enter or comma to add a chip and Backspace to
remove the last; each chip has a remove button. Without JavaScript an address left in the field is
submitted as typed.

Name and addresses follow the store and `cloche mail create`: no address is locked (the mockup's
undeletable own-name address was an assumption, not a ruling), and with no address the mailbox gets
`@name`. `POST /mail/new-mailbox` creates the mailbox through a `MailboxCreator` (`WithMailboxCreator`;
the daemon passes its store) and redirects to `/mail/{name}`. A bad type, an empty name, or a reserved name (`new`, `new-mailbox`: they are the New mail and New mailbox pages) is a 400; a name
or address that is taken is a 409 whose message names it. Either way the form comes back with the name,
type and chips as submitted.

### New mail page

`GET /mail/new` is the form for writing mail: a ← Mail link back, a mailbox picker, subject,
message, attachments, Cancel and Send. Only general mailboxes are offered; a Q&A mailbox takes
question batches only and a POST naming one is refused. `?mailbox=name` pre-selects a mailbox.
The picker adds "agents in cloche read it" beside a mailbox when projects' workflows read it
(`WithMailReaders`). `POST /mail/new` (multipart) sends through `WithMailSender`: the files are
copied into the daemon's attachment store as `cloche mail send --attach` does, the sender is the
local user as a human, and the response is a 303 to `/mail/{mailbox}`. A problem (no mailbox,
subject or message, a failed send, files over 64 MB in all) re-shows the form with what was typed
and a message saying how to fix it.
### Mailbox page

`GET /mail/{name}` opens one mailbox: the message list on the left (a dot marks unread mail; each
row shows subject, sender and age, and a pill when the thread still waits for a reply), the open
message on the right. Rows are reply threads, newest first.

- Opening a message (`GET /mail/{name}/{id}`) marks it, and any replies in its thread, read
  (D14). It is the only GET that changes state. The plain list and `GET /mail/{name}?show={id}`
  mark nothing; `?show=` is where Mark unread and a reply redirect to, so the page that follows
  does not read the message again.
- **Mark unread** (`POST /mail/{name}/{id}/unread`) puts it back. **Delete**
  (`POST .../delete`) asks first with a confirmation naming the message, then removes it and its
  stored attachments. Both redirect (POST/redirect/GET).
- The sender of a run is a link to its task, run and step; a human is plain text. Attachments are
  shown inline by kind (as on the Q&A page; see below), and the files that are not shown inline are
  downloads at `GET /mail/{name}/{id}/attachments/{n}`, found through the message's own record in
  the store set with `WithMailAttachmentDir` (never from a client path), sent as
  `Content-Disposition: attachment`.
- In a general mailbox the reply box is always open under the thread. Sending
  (`POST .../{id}/reply`) stores the reply in the thread as a message from the human and shows it
  there. An empty reply or a message that already has a reply is refused with a message on the
  page. A Q&A mailbox shows its messages without a reply box, and a direct `POST` to it is refused with 409 and stores nothing; its answering view is a later ticket.
- **Delete mailbox** (a control on the mailbox's own page, not on the Mail grid) opens
  `GET /mail/{name}/delete`, a confirmation that names the mailbox and states its message count.
  A mailbox with messages also shows a checkbox, "Delete the mailbox together with its N messages,
  replies, answers and attachments"; `POST /mail/{name}/delete` without it is refused with the
  count and deletes nothing (design D10, D20). On success the stored attachment files are removed
  and the page redirects to `/mail`, where the card is gone.
- An unknown mailbox or message is a 404; a mailbox with no mail shows an empty state.

The page is tested by `handler_mailbox_test.go` and, in a browser, `mailbox-page.test.js`.
### Q&A mailbox page

`GET /mail/{mailbox}` for a Q&A mailbox (CLOCHE-A476; mockup `docs/design/mockups/agent-mail/qa-batch-layout-c.html`)
is the **list of batches only** (unanswered batches first, newest first within each group: unread dot, title,
sender and "N questions", an unread or answered pill, age), refreshed by `mail-live.js` as before. Listing opens
nothing. `GET /mail/{mailbox}/{id}` opens a batch on its own full-width page; it has no list beside it and no
live refresh, so a partly filled form is never disturbed. **An unanswered batch stays unread**: opening it does
not mark it read, it shows the unread dot and pill and counts in the mailbox card and the header whatever its
stored read state (so one read with `cloche mail check` still stands out), and storing its answers is what marks
it read. Opening an answered batch marks it read. A breadcrumb (Mail / mailbox name together at the left, then type pill and addresses) leads back.
The header has the title as the page heading, sender link (to the sending run's page), age ("just now" inside a minute, else "<age> ago"), question count and
an "N of M answered" pill, then the context as prose (about 70 characters wide), docs and the batch's other
attachments. Each question is a card: a round number badge (a green tick once it has a selected option or a
non-blank note), the prompt as the heading, the detail as prose. A question with attachments is two columns,
its attachments (each with caption, and **Open full size** for html) stacked on the left at about three fifths,
in the order the question names them, and the
options and notes on the right; below 720px they stack, attachments first; without an attachment the card is
one column. Options are stacked full-width rows (radio, label, **recommended** pill, description; the selected
row has the accent border), then, on a question with options, an **Other** row in the same radio group (it selects no option, so the
stored answer is the text alone; it is how a picked option is taken back, and submitting it with an empty box
is refused), followed by a labelled "Other answer or notes" textarea on every question (line
breaks are kept in the stored answer and shown in the answered view). While unanswered, a bar is fixed to the
bottom: "N of M answered · questions 2 and 4 are open", a progress track and **Submit
answers** (no Mark unread: the batch is unread until answered). `static/mail-qa-progress.js` keeps the badges, pill, bar and selected row current as the person
selects and types (same rule as the server's `qaQuestionDone`); without scripts the form submits as a plain
post. Below the stacking breakpoint the progress text and track sit on their own row above the buttons. An answered batch shows the same cards read-only, with the chosen option highlighted, and only Mark unread, a secondary button at the top right of the title row, which stays there when the title wraps at narrow widths and lines up with the title when it is one line (the meta line under the title holds no button, so it is the same height as on an unanswered batch); the ticks and the count come from each question's stored answer, so a skipped question shows no tick and is not counted.
Prose uses `--font-sans`; ids, file names and addresses stay monospace. Details, descriptions and
context are markdown, escaped (raw HTML never passes through); `![alt](name)` shows an image attachment and a
question's `attach` (one file or several) is shown by file kind (from the extension): images inline at panel width, mp4/webm in a
video player and mp3/wav in an audio player (both with controls), html in a sandboxed frame 360px high (at most 50vh) with an **Open full size** link (`static/mail-frame-scale.js` lays the frame out at least 900px wide, or the column's width when larger, and scales it down to fit the column, so it is shown whole and never scrolls sideways (it rescales on window resize and, where `ResizeObserver` exists, whenever the column width changes, e.g. a scrollbar appearing or web fonts loading); without the script the frame is plain full width), anything else as a download link with name and size. The
same rendering is used for attachments of a message in a general mailbox. `/mail-files/{id}/{name}` is served
with `http.ServeContent`, so players can seek (range requests), plus `nosniff` and a no-script CSP.

Submitting (`POST /mail/{mailbox}/{id}/answer`) stores the answers in the answers-file shape the `qa`
interface defines (`{id, prompt, selected, other, text, author}` in id order, author `human`), checked by
`domain.ValidateAnswers`, so a waiting `ask` step continues and `read-answer` returns them. Every question must be
answered (an option or other text), as `ask` waits for all of them; an unknown option or a batch already answered is refused and the page is redrawn
with the error and what was typed. An answered batch shows each question with its answer, read-only.
**Mark unread** (`POST .../unread`, offered on an answered batch) puts a batch back and returns to the mailbox.

Attachments are served from `/mail-files/{id}/{name}` out of the daemon's own copy. Html is served with
`Content-Security-Policy: default-src 'none'; style-src 'unsafe-inline'; img-src data:; sandbox; form-action 'none'; frame-ancestors 'self'` and
`X-Content-Type-Options: nosniff` and framed with `sandbox=""`, so it runs no script and makes no network
request; video and audio are served with their own type (`video/mp4`, `video/webm`, `audio/mpeg`, `audio/wav`) in a CSP sandbox, and any other non-image type as `text/plain` in a CSP sandbox. The page writes through
`WithMailAnswerer` (mark read, mark unread, answer), separate from the read-only `WithMailSource`, and opens
files through `WithMailFiles`. General mailboxes are not served by this page (404) until their own page lands.

### Run page: Network panel

A run whose containers ran behind a network sidecar (its workflow sets `network_allow`,
or its project records domains) has a **Network** panel above the Attempts table; the
project page shows a summary of the same, under the project's path. A run with no
sidecar shows one line saying so.

The panel shows the plain marker (for example `network sidecar: allow-list of 2 host(s)`),
the domains requested, allowed and blocked with counts and first and last times, the
disclosures in force (what is set up, what is and is not recorded, and the
`SAFETY.md#network-sidecars` anchor), the sidecar's image id, arguments, the SHA-256
checksum of each of its files and the result of the check, every customisation attached
to it (such as a mounted CA directory) with the config file it came from, and the
sidecar's log. The data is read from `.cloche/logs/network/<run>/`; `cloche network show`
prints the same. See [SAFETY.md](SAFETY.md#network-sidecars).

### Project page: Domains requested

With `[network] record_domains = true` in the project's config, or once anything has been
recorded (turning the switch off leaves the list until cleared), the project page shows
**Domains requested**: each host the project's containers asked to reach, with its workflow,
count, first and last seen, and `refused` marked for a restricted container's refused host.
Under it, each workflow has its `network_allow = [...]` line with a **Copy** button that puts
the line on the clipboard; the page never writes into a workflow file. **Clear recorded
domains** empties the list. Counts are lookups, a lookup is not proof a connection was made, and
bare IP addresses are not seen; see [SAFETY.md](SAFETY.md#recording-domains).

### Run page step output

The Run page (`/{project}/tasks/{task}/runs/{run}`) shows each step's output in the step detail's
Output tab. A running attempt shows completed steps' output in full and the step in progress as
far as it has got, including steps inside called workflows. Output is read when the page is
requested, so reload the page to see what a running step has printed since. A container step's log
file is copied out of the container only when the run ends; until then its output comes from the
daemon's live log history. A running step that has printed nothing says "No output yet".
Lines published under both a called run and its host run are shown host run first. A step that ran
several times (try N of M) shows only the selected try's output while it is running: the live
history is split at the step's `step_started:` status lines.
The history is capped (see `logstream.DefaultHistoryCap`), so the oldest lines are evicted; a try
whose `step_started:` line was evicted shows no live output rather than another try's.

### Run page Steps and Logs tabs

Below the Attempts table the Run page has a tab row with two tabs: **Steps** (the steps table
and step detail) and **Logs**. The Logs tab has its own address, `?tab=logs`; the Steps tab has
none, so Back from the Logs tab returns to Steps. Open `?tab=logs#step=<step id>` to land on the
Logs tab scrolled to that step; a hash that cannot be percent-decoded (such as `#step=%`) is ignored and the log still shows.
The tabs follow the WAI-ARIA tab pattern (`tablist`, `tab`,
`tabpanel`); the Left and Right arrow keys, Home and End move between them.

The Logs tab shows the last 100 lines of the attempt, read from `GET /api/attempts/{id}/logs`.
System lines and step output are interleaved in timestamp order. Each line carries a left bar,
a time and a source tag: system lines have a grey bar, the grey raised background and the tag
`system`; a step's output lines have the step's own hue bar, the normal background and a tag
with the step's name (cut to 12 characters with `…`; the full name is in the tag's `title` and
in a visually hidden label). The header shows the attempt's line count and the toggles
**Follow tail** and **Errors only** (both `aria-pressed`) and **Copy link**. A divider row
`<step> · started <time>` marks each try of a step in the loaded lines, including tries that
run back to back.

The 220px sidebar on the left lists the attempt's steps, each with its result pill, duration and
the same hue bar as its lines; pressing one scrolls the log to that step's divider and sets
`aria-current`. The jump uses the `step_starts` field of the logs response (the index of each
step's first line in the whole log) to tell which run of a step name a divider belongs to. If that try has no start index and no divider
in the loaded lines, the jump does not move the log and a message under the header says
"Try N of <step> is not in the loaded lines."
The log well is `role="log"`, `aria-live="off"` and keyboard focusable. It opens scrolled to the
newest line. With no lines it says "No log lines yet"; if the API fails it says "Could not load
the log" with a **Try again** button; while loading it shows 12 skeleton rows.

**Older lines.** When the viewer scrolls to within 300px of the top of the well, the page asks for
the 100 lines before the loaded ones (`end=<index of the first loaded line>&limit=100`) and puts
them above, adjusting the scroll position by the height it added so the lines on screen do not
move. While the page loads, a "Loading earlier lines" row sits at the top of the well. At line 0
the top row reads "Start of log" and no more requests are sent. If a page request fails, the
loading row becomes an inline row "Could not load earlier lines" with a **Retry** button; the
loaded lines stay, and no new request is sent until Retry is pressed.

**Jumping to older steps.** Pressing a step whose first line (its `step_starts` index) is older
than the loaded lines loads the pages back to that index, 100 lines at a time (the last page is
cut at the index), while the step's sidebar item shows a spinner. The log then scrolls to the
step's divider and the item gets `aria-current`. A step already in the loaded lines loads
nothing. If a page request is already in flight (a scroll prefetch), a jump to an older step
waits for the page in flight and then runs again, so it lands on the step's own divider; if that
request fails, the inline row with Retry is shown and no "not in the loaded lines" message. The
same applies to `#step=<step id>` on opening.

**Errors only** hides every line that is not a failed line (containing "fail", "error" or
"panic", other than system lines). It filters the loaded lines. If none match, the well says "No failed lines";
turning the toggle off shows the lines again.

**Following a running attempt.** The Logs tab of a running attempt opens in follow mode (**Follow
tail** pressed) and opens `GET /api/attempts/{id}/stream`. New lines are appended after the last
one, the well stays pinned to the end, and the stream's replay of lines already shown is skipped. On every connection the stream replays
the tail of the log (the last 1000 lines) after an `event: meta` that says how many leading lines
it skipped; replayed lines are told from new ones by position (counting from `skipped`, the
numbering the logs API uses), not by timestamp or content. The stream ends its replay with an `event: live`; if the replay covered fewer lines than the tab
already shows (the stream covers only the host run, while the logs API also merges child runs and archived lines), its numbering is not comparable either, and the tab handles it like a `reset`. A `reset` event means the stream no
longer lines up with the API, so the tab fetches the lines after the last one shown from
`GET /api/attempts/{id}/logs?from=<index>` instead: a new line identical to a shown line still appears, including when the
window starts mid-log and an earlier line shares the window's first timestamp and content.
Scrolling up by hand turns Follow off; lines that arrive meanwhile do not move the viewport and are
counted in a pill at the bottom of the well ("4 new lines ↓", a polite live region). Clicking the
pill, or pressing **Follow tail**, jumps to the last line and turns Follow on. A `step_started` line
adds the step to the sidebar with a "running" pill and the previous step's pill leaves "running"
(a `step_completed` line sets its result). If the stream drops, a banner "Live updates paused" with a
**Reconnect** button appears; Reconnect fetches the lines after the last one shown
(`GET /api/attempts/{id}/logs?from=<index>`), appends them, and opens the stream again. When the
attempt ends the stream closes, Follow turns off, the page header and outcome banner refresh (the
Stop button goes) and a last row "Attempt failed at develop > test · 09:20:03" (or "succeeded" /
"cancelled", without the step when none failed) closes the well.

**Stop.** While an attempt can be stopped the page header offers **Stop**, outside the tabs. It asks
the Task page's question followed by the attempt it applies to ("Stop the running attempt for this
task? This stops Attempt 3.") and sends `POST /api/runs/{id}/stop`; cancelling the dialog sends
nothing.

### Workflows

The Workflows tab has a **Container / Host / Modules** toggle, a tab per workflow, the
`.cloche` file's path and revision, and **View source**. The graph is drawn left to right when it
fits the panel; a large workflow, whose left-to-right drawing would need sideways scrolling, is drawn
top to bottom instead (happy path down the left, fix loops and abort in lanes beside it), and the
choice is made again when the panel is resized. Each step type has its own tint and outline, so none is black and they can be told apart without colour: prompt (agent) steps are purple rounded rectangles, script steps blue rectangles with cut corners, workflow steps teal stacks of cards, and poll steps grey hexagon-ended rectangles (pointed left and right); the legend shows the same shapes. Where several wires meet the same side of a step, their attachment points are spread along that side (within its straight part, on the outline) in the order of the direction they head, so a wire turning one way does not cross its neighbours next to the step; a side with one wire keeps its centre point. The start and `done` pills are green and the `abort` pill is red, and wires are labelled with
their result names. Select a step (click, or Tab to it and press Enter or Space) to see its
results, timeout, prompt or script with line numbers, and a link to Trends. The selected step and
its incoming and outgoing wires stay highlighted until you deselect it: clicking a step selects it,
clicking it again clears the selection (the panel then shows an empty state), and clicking another
step moves the selection, so at most one step is selected. No step is selected when a workflow
opens. Hovering another step previews its
outgoing wires; the selection's highlight returns when the pointer leaves.

It shows the workflows in the project's `.cloche/*.cloche` files and the ones its installed
modules export; built-in workflows are not listed. Contents are read from the working tree.
Revisions are the last commit that changed each file, marked **+ uncommitted changes** when the
file differs from it, or **not committed**. Tabs are in the order the files were added to git.

The built view is cached by workflow file content: a hash of the `.cloche/*.cloche` files,
the prompt and script files under `.cloche/prompts/` and `.cloche/scripts/`, and the module
files: `.cloche/modules.lock`, everything under `.cloche/modules/`, and the files of local-path
module directories (which may live outside `.cloche/`). Only the first load
of a given set of files builds it. While that build runs the page appears at once with a
spinner and **Building workflows...**, and reloads itself when the build is over. Opening the
tab again, or rewriting a file with the same text, reuses the cached view; changing a file's
content rebuilds. Revisions, module workflows and **+ uncommitted changes** marks are as of the
build, so a commit alone does not rebuild. If the build fails the tab names the problem instead of
the workflows, and the next load tries again.

A file that is missing, cannot be parsed, or links outside the project (or module) directory is
named, with what to do about it, instead of being shown.

**Results by revision** opens Trends for the project and workflow. Trends lists only workflows
that have runs, and shows all workflows for one that has none.

Retained containers are managed on the System page.

## Projects page

`/projects` (the **Projects** tab in the top nav) lists every project the daemon knows,
including ones registered by `cloche init` that have no runs yet, one row each, by name:

| Column | Meaning |
|---|---|
| Project | The name, linking to the project's page (`/{project}`). |
| Loop | `running` or `stopped`, the same source as the System page. |
| Tasks completed (last 24h) | Distinct tasks with a succeeded top-level run in the period. |
| Runs succeeded (last 24h) | Top-level runs in the period that ended in state `succeeded`. Cancelled runs are not counted as succeeded. |
| Runs failed (last 24h) | Failed runs in the period. |
| Now | `N running, M queued`, or `idle`. |

A project with no runs shows zeros. With no projects the page says to run `cloche init` in a
repository. The counts come from aggregate queries (`CountFinishedSince`, the grouped `CountSucceededSince`,
`CountActiveRunsByProject`, `CountWaitingRunsByProject` and the grouped
`CountTasksCompletedSince`), never from loading runs. The page updates itself: `static/projects.js`
fetches `GET /projects/rows` (the table body, from the same template as the page) every 5 seconds
and swaps it in; a failed fetch keeps the old rows. `projects` is a reserved slug, so a project
in a directory named `projects` is served at `parent--projects`. The System page's own Projects
table (loop toggle, concurrency) is unchanged.

## System page

`/system` lists Projects, Retained containers, Host and Container cleanup. Scanning Docker for retained
containers is slow, so retained containers load in the background and the page does not scan while rendering. A runner scans
when the daemon starts and once an hour after, and keeps the latest result; the page
renders from that result at once. A container kept since the last scan appears at the next
hourly scan, or when you press the **Refresh** button in the section: it runs a scan now
(`POST /system/retained/refresh`), disables the section's buttons and shows "Refreshing…"
while it runs, then swaps in the new list. It is a plain button, so it works from the keyboard.

Until the first scan has finished, the Retained containers section shows a "Loading..."
spinner. The page then fetches the section from `GET /system/retained` every second and swaps
it in, so no reload is needed. Later loads show the latest finished scan, even while a new
scan is running. Deleting a container, or all of a project's, rescans before it redraws the
section.

Container sizes are not measured. Scans only check, one container at a time with a 20-second limit per Docker call, that each container still exists, so one removed outside Cloche leaves the list on the next scan. When Docker reports that a container does not exist, the scan also clears the kept flag of every run that refers to it: later scans make no Docker call for it, and its run page shows the container as removed. Any other Docker error (Docker down, a timeout) leaves the flag alone, and the container stays listed. The section heading shows the count only. Rows are listed oldest first (longest kept), ties by container id, and "Delete all for <project>" says how many containers it removes. The run page's Container fact reads `id · kept` or `id · removed`.

Scans can overlap, for example a background scan that started before a delete. A scan never
replaces the result of one that started later, so a deleted container does not come back. The
delete's rescan runs independently of the request, so it is stored even if the browser
disconnects. A scan that runs longer than 60 seconds is given up on. When a scan fails or times
out, the section shows the error above the last good list instead of blanking it (with no good
list yet, only the error). The daemon stops the scanner on shutdown.

While a delete is in flight, the button that was clicked shows a spinner and reads
"Deleting…", is marked `aria-busy`, and every delete button in the section is disabled, so no
second delete starts while the section is waiting to be redrawn. When the delete succeeds the
section is redrawn without the container. When it fails, the error is shown in the section,
the spinner is gone and the buttons are enabled again so the delete can be retried.

A delete runs to the end on the daemon even if the browser's request ends (the tab is closed, the
connection drops), for one container and for "Delete all" alike. While it runs the section shows
a status line, "Deleting… still in progress"; when it ends the line reads "Removed N containers."
A delete is bounded, though: it stops when the daemon shuts down or after 30 minutes in all, and
the containers it had not reached count as failed ("delete stopped: ..."). A container already removed when that happens still has its kept flag cleared, so it counts as removed, not failed.
When some containers could not be removed, the error says how many ("N of M could not be
removed") and each distinct reason once with its count, not one entry per container, followed by
how many were removed; the section is redrawn with what is left. The reply to a delete carries
the removed count (`X-Removed-Count` header on success, `removed` and `failed` in the JSON error).

The page says "Could not reach the daemon" only when the request got no answer. If the server
answers with something that is not a delete reply, it says the server answered with that status;
if the reply cannot be drawn, it says the delete may have succeeded and to reload.

## Container cleanup

The System page's **Container cleanup** panel sets how the daemon deletes Cloche's old
stopped containers. It has three settings, saved with **Save cleanup settings**
(`POST /system/cleanup`, then back to the System page):

| Setting | Default | Meaning |
| --- | --- | --- |
| Keep failed containers for (days) | 7 days | A failed run's stopped container older than this is deleted. |
| Disk fullness threshold (percent) | 90% | The disk counts as full when it is fuller than this. |
| Full-disk container age (hours) | 4 hours | While the disk is full, any stopped container older than this is deleted. |

The sweeper runs when the daemon starts and then once a day (the daily sweep). Each sweep
applies two rules: failed containers older than the keep days go, and, if the disk is fuller
than the threshold, so does every stopped container older than the full-disk age.

The disk measured is the one holding Docker's data (Docker's root directory, from
`docker info`); when Docker cannot report it, the disk holding the daemon database is used.
Between daily sweeps the sweeper checks the disk fullness every 15 minutes (a cheap check,
so a disk that fills mid-day is cleaned up within a quarter hour) and, while the disk is
fuller than the threshold, applies the full-disk rule. The failed-container rule still runs
daily, with the daily sweep.

Age is counted from the end of the container's last run. Values must be whole numbers (days 1 or
more, percent 1 to 100, hours 1 or more); invalid input saves nothing and the panel shows
what is wrong with what was typed.

The sweeper never touches running containers, containers of runs that have not finished
(including parked runs), or containers Cloche did not create (those not recorded in a run).
Settings are read at the start of every sweep, so a change applies to the next sweep with no
daemon restart. A stored value that is not a whole number, or is outside the range the page saves (keep days
1 to 3650, disk threshold 1 to 100 percent, full-disk age 1 to 87600 hours), is replaced by the
default for that sweep, and the log names the setting. A container whose runs have no start
or completion time has no known age, so the sweeper skips it and logs that. When it clears a
kept container's flag, it sets only that flag, one write per run, so a change made to the run
since the sweep started is not overwritten. The daemon log gets one line per deleted container, naming it and the reason
(the keep setting, or the disk being full), and one summary line per sweep.

---

## JSON API

The dashboard's JSON endpoints remain stable, except that some have no caller in this
repository and are candidates for future deprecation (see
[Endpoints with no in-repo caller](#endpoints-with-no-in-repo-caller)). They are also used by
the CLI (`cloche health`, `cloche tasks`, etc.):

- `GET /api/projects` — per-project health, active-run count, attention count
  (`attention_count`/`attention_computed_at`, read from the background attention cache —
  see `internal/attention.Cache` — rather than computed per request), and `loop_running`/
  `latest_run_at`.
  Also includes the synthetic `_system` project (see Project pages above) once any project-less
  task or run exists; omitted otherwise, and always omitted when the request passes
  `?project=`. `repositories: [{name, path}]` lists every `[[repositories]]` entry declared
  for the project (omitted for a legacy project); the Tasks tab only renders the repo
  sub-tab row when there is more than one.
- `GET /api/projects/{name}/attention` — the full "Needs you" item list for one project
  plus `computed_at`, from the same cache; `computed_at` is empty for a project that
  hasn't been refreshed yet.
- `GET /api/projects/{name}/tasks` — the orchestration loop's live task snapshot.
- `POST /api/projects/{name}/tasks/{taskId}/release` — releases a stale claim back to open.
- `POST /api/projects/{name}/tasks/{taskId}/close` — runs the project's `close-task`/
  `cancel-task` host workflow contract for the task; `501` with a `hint` when neither is
  defined.
- `POST /api/projects/{name}/tasks/{taskId}/run-once` — dispatches a single attempt of a
  named workflow (and optional prompt) for the task, outside the orchestration loop.
- `POST /api/projects/{name}/attention/mute` — mutes a "Needs you" item by its `key`
  (the item's `key`); currently only meaningful for
  `builtin-failures` items.
- `POST /api/projects/{name}/trigger` — starts the project's orchestration loop.
- `GET /api/runs/{id}`, `GET /api/runs/{id}/stream` — run detail (steps, child runs,
  container state, per-agent token totals, `container_starts` start-up timings, prompt file/git revision) and live SSE log
  streaming.
- `GET /api/runs/{id}/steps/{step}/output` — a single step's raw output, for the step strip (`{step}` may be a [call path](workflows.md#call-paths)).
- `GET /api/attempts/{id}/stream`, `GET /api/attempts/{id}/logs` — SSE streaming and
  paginated log lines across an attempt's host run and any spawned child runs.
  The logs response is `{lines, total, start, end, step_starts}`; `step_starts` is a list of
  `{name, index}` giving the index of each started step's first line in the whole log, so it
  stays valid when `limit`/`end` page the lines. Output of still-running steps is included
  (merged from the live broadcaster). Live lines are matched to archived lines in order by type
  and content, not by step name, so archived lines are never listed twice, a trimmed live window
  doesn't drop newer lines, and a re-run of a step shows both executions. All runs of an
  attempt share one `full.log`, so every run's live lines (host and child) are deduplicated against
  the archive; only unarchived ones are appended, host first, then child runs in run-ID order.
  The archive records no run, so matching is run-aware instead: the host run is matched first and
  claims the archived lines it matches, and each child run is matched only against the lines still
  unclaimed. A new child line whose text equals an archived host line is therefore kept, not
  dropped. The line total is the archived lines plus the live lines not yet archived, so it does
  not change when lines move from live to archive, and `from=<index>` taken from a previous
  `end` neither repeats nor skips a line. Lines of different runs may change position relative to
  each other when one run's lines are archived before another's. The host's lines are only told
  apart from a child's while the host's live window still holds them (it is capped).
  `from=<index>` returns only lines at or after that index (overriding `limit`; `end` still caps),
  and an index past the total returns no lines.
- `GET /api/projects/{name}/workflows`, `GET .../workflows/{workflow}/steps/{step}/content` —
  workflow structure and step content.
- `DELETE /api/runs/{id}/container` — deletes the retained container of one run.

These are unchanged by the console-shell rework; only the HTML pages that used to render
around them were replaced.

### Endpoints with no in-repo caller

These endpoints are not called by the dashboard, the CLI or any other code in this repository:

- `GET /api/runs/{id}/steps/{step}/output` and `GET /api/runs/{id}/steps/{step}/input` — step output and input.
- `GET /api/projects/{name}/workflows` and `GET /api/projects/{name}/workflows/{workflow}/steps/{step}/content` — project workflows and workflow step content.
- `GET /api/runs/{id}/logs` — run logs.
- `GET /api/attempts/{id}/stream` and `GET /api/attempts/{id}/logs` — attempt stream and attempt logs.
- `GET /api/projects/{name}/attention` — project attention list.
- `GET /api/runs/{id}/stream` — run stream; used only by `test/regression/testenv.go` (the regression harness).

They remain supported for now, but they are candidates for deprecation and removal in a
future release, so external clients should not rely on them long-term.

## Mail rows in Needs attention

The Status page's Needs attention panel also lists each open question batch ("answer") and each
message that expects a reply and has none ("open"), with the mailbox, subject, wait and a link
to it in its mailbox page. They count in the panel total and disappear once answered or replied
to. Answering a question message that expects a reply counts as its reply, so it leaves the
awaiting-reply counts (Mail cards, mailbox pages, navigation) as well. They show only when no project is picked.
