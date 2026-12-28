# Cloche Detailed Changelog

## v4.2.24 — 2026-12-28

### Fixes

- `9d6ca15` Q&A questions with options on the dashboard now offer an **Other** choice, so a picked option can be taken back and the written text stored as the whole answer. Submitting Other with an empty box is refused, and it does not count as answered in the progress bar.

## v4.2.23 — 2026-12-28

### Breaking

- `a9b4d1f` `network_allow` is now enforced for ordinary containers through the egress sidecar, not only for locked ones; `cloche doctor` gains a Container egress check. Migration: list every needed host (including `api.anthropic.com` for prompt steps) or remove `network_allow`.
- `eb7d24a` Locked containers are removed entirely; the `locked` container key is no longer read and the `api.anthropic.com` default list is gone. Migration: remove `locked` from workflows and list hosts in `network_allow`. (uncertain — please review whether `cloche validate` rejects a leftover `locked`.)

### Features

- `7048e4d` Network sidecars are disclosed, started only on opt-in (`network_allow` or recorded domains), and inspectable and verifiable via new `cloche network show` and `cloche network build`, with a run-page Network panel and `[sidecar] ca_path`.
- `8bd97bf` Project containers' requested domains can be recorded (`[network] record_domains = true`) and turned into a `network_allow` with `cloche network domains` and `cloche network allow`.
- `170fdd3` Every task gets a daemon-minted mail address in a reserved `agents` mailbox.
- `fb415ea` A human's reply or Q&A answers are delivered to the sending task's address.
- `49e6083` The mail module waits for answers at its own task address instead of using `mail show`.
- `cf38d57` `cloche mail check --peek` reads without marking read, and `--task` narrows check/list of the agents mailbox to one task.
- `a960e0c` Steps can read their own mail by id (`clo mail show ID [--json]`, `clo mail check --json`), and dashboard mail pages update by server-sent events.
- `450e4b9` A Q&A question's `attach` in the mail module can name several files.
- `d87c5be` On an answered Q&A batch, Mark unread moves out of the header line. (uncertain — please review; could be UI/UX)

### Fixes

- `bf7a99e` The daemon CA is mounted in the main container only for starts with an allow-list, and configuration errors no longer block every start.
- `5edfc64` The daemon-configured CA is mounted in the agent container, not only in the sidecar.
- `3c6a90b` DNS-recorder runs no longer record a CA as mounted in the agent container when it is not.
- `d5d487d` Orphaned `cloche-dns-*` forwarder sidecars are swept after a daemon restart.
- `7740ca2` `sidecar.Ensure` is serialised so concurrent first runs do not refuse the sidecar.
- `12f5421` Sidecar tests compile for Windows.
- `7c91852` The sidecar flock lives in a unix-only file so the Windows vet passes.
- `76731ab` Fixes a flaky DNS forwarder test.
- `d97ff82` An implicit `check` by a step returns mail already read when the task-address read fails, instead of marking mail read and failing.
- `44eff71` A step's reply to a human's message at its own task address is refused.
- `3668f7a` The mail module's `store_answers` keeps every valid answer of a consumed batch on partial failure.
- `9daed07` Delivered copies in the agents mailbox no longer duplicate search hits and expects-reply listings.
- `b3bfacf` Unanswered Q&A batches stay unread and sort first.
- `9c8a52d` The mail frame scale is recomputed when the column width changes without a window resize.
- `b2e27ae` An HTML attachment wider than its frame is no longer cut off at narrow widths.
- `6ca4a19` Mark unread on an answered Q&A batch stays top-right when the title wraps.
- `feca271` The Mark unread button centres against a one-line title.

### UI/UX

- `7ec49d1` `cloche doctor` drops the Claude-specific agent auth check.
- `07cf2a5` Top-level help no longer says doctor checks agent auth.

### Internal

- `fa8887f` Docs: changelog and workflows reference corrected to match the implemented commands and the 30-minute retained-container delete limit.
- `40b2c14` Docs: corrects the `NODE_EXTRA_CA_CERTS` statement for a directory `ca_path`.
- `df0f306` Docs: `SSL_CERT_DIR` and `SSL_CERT_FILE` replace the default trust store for the agent container CA.
- `3809d7a` Docs: USAGE.md no longer shows step-level `network_allow` as enforced.
- `889a6fd` Docs: `record_domains` names the qualified user override directory, not the shared fallback.
- `2151616` Docs: agent mail design for task addresses and notes on monitoring.
- `56b4807` Merge commit (mail-show-json-live).
- `eb030c1` Merge commit (task/wrapped_cloche-9ywc).
- `a2ca0ac` Merge commit ('task/wrapped_cloche-ojor' into release-candidate).
- `0b30703` Merge commit (task/wrapped_cloche-ccg3).
- `d88986e` Merge commit (task/wrapped_cloche-z7x5).
- `de303b3` Merge commit (task/wrapped_cloche-0555).
- `a99447d` Merge commit (task/wrapped_cloche-sdbv).
- `f2736ef` Merge commit (task/wrapped_cloche-ggx8).
- `691b4bf` Merge commit ('task/wrapped_cloche-lik6' into release-candidate).
- `f00e388` Merge commit (task/wrapped_cloche-lvqv).
- `61e01d6` Merge commit (task/wrapped_cloche-nr79).
- `8d07be6` Merge commit ('task/wrapped_cloche-odyc' into release-candidate).
- `13d5406` Merge commit (task/wrapped_cloche-zcc7).
- `0161fb9` Merge commit (task/wrapped_cloche-is8b).
- `4dfac5e` Merge commit (task/wrapped_cloche-0d7f).
- `f4120bd` Merge commit (task/wrapped_cloche-p3b9).
- `0ffeae1` Merge commit (task/wrapped_cloche-0tgk).
- `a6362f9` Merge commit ('task/wrapped_cloche-gnvz' into release-candidate).
- `a43f2ba` Merge commit ('task/wrapped_cloche-tv2e' into release-candidate).
- `fd75731` Merge commit ('task/wrapped_cloche-8bf9' into release-candidate).
- `495483a` Merge commit (task/wrapped_cloche-tb75).
- `752477d` Merge commit (task/wrapped_cloche-1gpw).
- `7248526` Merge commit (task/wrapped_cloche-nl7y).
- `f439a23` Merge commit (task/wrapped_cloche-p5dd).
- `c2cc862` Merge commit (task/wrapped_cloche-bv4j).
- `da140a1` Merge commit (task/wrapped_cloche-42b6).
- `ebba642` Merge commit (task/wrapped_cloche-lxss).
- `07524f9` Merge commit (task/wrapped_cloche-6mr0).
- `d149d0f` Merge commit (task/wrapped_cloche-vt6y).

## v4.1.55 — 2026-12-21

### Features

- `5bcc016` Agent mail 1: the daemon gains a store and model for mailboxes, addresses and messages.
- `5e8fba8` Agent mail 2: `cloche mail` commands on the host.
- `bd93160` Agent mail 3: each project gets a mailbox at `cloche init` (configurable under `[mail]`), and `cloche validate` warns when one is shared.
- `84bc8f8` Agent mail 4: a workflow `mail` block limits what a step may send and read, and `clo mail send` / `clo mail check` apply that access check.
- `71871d3` Agent mail 5: messages can carry attachments, copied into the daemon's store at send time.
- `97c0c78` Agent mail 6: `cloche mail search` and `clo mail search` over subject, body, question and answer text.
- `4873831` Agent mail 7: Q&A mailboxes carry question batches and answers.
- `ab1e9b9` Agent mail 8: the `mail` module implements the `qa` interface.
- `16d52b6` Agent mail 9: unread counts in `cloche status`, and `--expects-reply` mail under Needs you.
- `3b3a39a` `cloche mail show --json` prints the answers as JSON so the mail qa module need not parse text.
- `ffa3248` Answering a Q&A message counts as its reply.
- `60ac9a1` Delete a mailbox from the CLI (`cloche mail delete-mailbox`) and the web UI.
- `7820f81` Agent mail UI 1: a Mail nav item and a Mail page of mailbox cards.
- `6a788f0` Agent mail UI 2: mailbox page for general mailboxes.
- `14df129` Agent mail UI 3: mailbox page for Q&A mailboxes.
- `ebf41d8` Agent mail UI 4: New mail page.
- `283e15c` Agent mail UI 5: New mailbox page.
- `35f890f` Agent mail UI 6: search all mail from the Mail page.
- `e7607e6` Agent mail UI 7: mail rows under Needs attention on the Status page.
- `10def63` Mail pages refresh by themselves when mail arrives.
- `a46c1bc` Q&A page gets a new layout, multiline notes and media attachments.
- `a401e00` Q&A batch page rebuilt to layout C, with media beside the answer.

### Fixes

- `0961e82` Mail callers are identified positively, so steps cannot pass as humans or as other runs. Every mail request now needs a credential.
- `ae34407` `cloche init`, `validate` and `status` mail calls lacked the human proof and failed `Unauthenticated`; they now send it.
- `08d9727` `cloche status` mail calls bypassed the credential path and now carry it.
- `83649a9` `GetMailAttachment` now identifies the caller.
- `9d009d8` Mail attachment downloads sent no credential because the streaming RPC had no identity interceptor.
- `77c5b74` Container steps could attach arbitrary host files with `SendMail`; this is now refused.
- `a3104c5` Container mail attachments resolved against the wrong run directory and unmapped paths.
- `0609b09` The mail access check was bypassed by callers without run metadata.
- `3f10ab3` Mail errors now show an unreadable workflow `mail` block, and a spoofable step hint no longer affects access.
- `037aefc` `cloche mail send` and `reply` no longer silently send an empty body when stdin is empty.
- `1a78671` `cloche mail send` and `reply` no longer hang on a terminal or accept an empty subject or body.
- `2fec445` The mail qa module mis-parsed multi-line answers from `cloche mail show` text.
- `7b08cbc` Mail reply no longer bypasses the strict qa/general mailbox types.
- `8e9e0d5` The mailbox reply endpoint now refuses Q&A mailboxes.
- `be4b455` Mailbox names `new` and `new-mailbox` are refused.
- `79408e8` Mailbox names that collide with `/mail/new` and `/mail/new-mailbox` are reserved.
- `6b07e71` Mail attachments with `..` in the file name can be fetched and removed.
- `db55780` Hardened the content security policy of served HTML mail attachments.
- `2880f64` Markdown link or image text containing a code span no longer leaks a NUL placeholder.
- `1c4df01` The mailbox's newest subject now orders `sent_at` as a time, not as text.
- `82a292e` The Mail header's unread count no longer loads all messages on every page.
- `dc0efaa` `cloche status` and `GetAttention` no longer scan all mail on every call.
- `78f2024` Web pages no longer clone the template set on every render.
- `fa42134` `cloche init` no longer reports `AlreadyExists` when the mailbox is not a shareable general mailbox.
- `5096984` The `validate` shared-mailbox warning no longer fires for stale registered project directories, and reports config load errors.
- `9648038` The notes box on the Q&A page was only about 25 characters wide.
- `53c353c` Q&A batch page content was hidden behind the two-row bottom bar at narrow width.

### UI/UX

- `7a2590d` Q&A batch page fixes after layout C: breadcrumb, frame height, age text and skipped tick.
- `2a48802` Partial answers from the mailbox page are checked against `ask`/`read-answer` (uncertain — please review).

### Internal

- `f600ff2` Status mail-rows docs placement and missing tests.
- `fa48b7d` Docs note that the `mail` block is advisory in `workflows.md` and `USAGE.md`; later superseded by `0961e82`.
- `429f81f` Feature tests that run `cloche init` against the live daemon no longer leave stray mailbox and project registrations.
- `aff6931` Test guard for daemon-address isolation extended to `cmd/` and `test/integration`.
- `b522416` Scoped the `TestNoExplicitEnvWithoutDaemonAddr` derivation lookup and extended it to `cmd/` and `test/integration`.
- `0ca4353` Import order fixed after merging `wrapped_cloche-bbac`.
- `ba33501` Added the chosen Q&A batch page layout mockup (option C).
- `fff67ef` Agent mail v1 web UI mockups and bead ids.
- `93e5505` Agent mail design: v1 web UI rulings.
- `8e5d535` Agent mail design: mailbox creation form rulings.
- `7601793` Agent mail design: v0.5 bead ids.
- `01e5c39` Agent mail design: where mailbox names are configured; proposed v0.5 tickets.
- `b983b68` Agent mail design: mail commands on `cloche`/`clo`; shared mailboxes warn in `validate`.
- `abf6de3` Agent mail design: sending, mailbox naming, search and retention decisions.
- `01b0f5c` Design draft: agent mail.
- Merge commits (`f79b2db`, `c88e5d8`, `abfb84f`, `274c34c`, `df95f18`, `f2f6ddb`, `0a794f2`, `279bac9`, `bc75b0d`, `a3e1d65`, `9ae46b5`, `7960dcf`, `48d733e`, `11bae7d`, `46c9ef4`, `9a69940`, `fc048de`, `7a80b13`, `2a98737`, `c173155`, `d18577f`, `70a0778`, `330449f`, `a2892e1`, `51935e8`, `a618422`, `70ae37c`, `b9106de`, `5bd8500`, `72a7bf7`, `159d8cb`, `d5d9d6d`, `d44f968`, `a9128e8`, `3de54fb`, `bca7d83`, `7250b8f`, `25894f8`, `2b62ca8`, `95e238c`, `2847421`, `0f9b16f`, `194a37c`, `58aea5e`, `b2305ac`, `f79b7df`, `0fdad8c`, `acae1eb`, `f2477f2`, `cca2045`, `84f377c`, `06507c9`, `ebd85f7`, `6a6d3b7`, `93758fe`, `ea027a5`, `0abf5ab`, `93e37a8`, `0142463`) integrate the task branches above and add no changes of their own.

## v4.0.48 — 2026-12-20

### Features

- `facb2cc` Add user-specific override files under `~/.config/cloche/<project>/` (config merge, workflows, prompts, scripts) with `cloche validate` support.
- `e758124` Add a `description` documentation string to workflow, step and module blocks in the DSL, shown by `cloche workflow`, `cloche workflow <name>` and the web UI.
- `5822fda` Discover agent resume commands from OSC 7577 sequences written to stdout and use them when resuming a prompt step.

### Fixes

- `cc5d6b7` A host run parked by budget or stop is no longer overwritten as failed when its workflow ends failed.
- `dc14b03` A host run whose dev step fails and whose unclaim succeeds now records its final state instead of staying active.
- `d33baae` `cloche status` "Runs (past hour)" counts finished runs only and lists in-progress runs separately.
- `b52daac` `images.Load` no longer double-loads user-replaced files; a user `.cloche` file replaces the project file of the same name.
- `98eef5d` User override workflows are honoured for git history, image blocks and the run-steps page.
- `4903de1` Paths into the user directory rewritten by `ResolveRunRefs` are shell-quoted, and quoted and tab-separated words are scanned.
- `0ae36c9` User override workflows, prompts and scripts are loaded at run time, including host prompt `file()` references.
- `1b5afb6` The user override directory is keyed by project basename plus a path hash, with a warning on shared-basename fallback.
- `e221d45` The startup closed-task sweep has a 2-minute overall deadline and runs in the background.
- `ff20d92` The startup closed-task sweep is bounded so a slow tracker cannot stall daemon startup.
- `e76c427` Pending runs of closed tasks can be cleared: resume is refused, abort closes the task, and the daemon sweeps for them at startup.
- `3904451` An OSC 7577 resume command is scoped to the agent that reported it.

### Internal

- `69dc509` Stop the plain-directory warning in `UserDirFor` from being logged on every call.
- `58fc3f8` Merge of task wrapped_cloche-t84q.
- `e1b638f` Merge of task wrapped_cloche-5fk0.
- `ae37574` Merge of task wrapped_cloche-zrmn.
- `4b3132f` Merge of task wrapped_cloche-ejm6.
- `762ddcd` Merge of task wrapped_cloche-q0gx.
- `9364313` Merge of task wrapped_cloche-y0w1.
- `7b6b54e` Merge of task wrapped_cloche-4189.
- `10630b0` Merge of task wrapped_cloche-6muv.
- `66571d8` Merge of task wrapped_cloche-37wh.
- `a01dada` Merge of task wrapped_cloche-c31j.
- `f867dcc` Merge of task wrapped_cloche-fhc4.
- `6711353` Merge of task wrapped_cloche-8zai.
- `2f951ae` Merge of task wrapped_cloche-9pag.
- `3475eeb` Merge of task wrapped_cloche-9gez into release-candidate.
- `75173d2` Merge of task wrapped_cloche-4hvq into release-candidate.
- `4d90264` Merge of task wrapped_cloche-e9ub into release-candidate.

## v4.0.32 — 2026-12-18

### Breaking

- `7fa4f03` Only `cloche init` registers a project; other commands (`cloche status`, `cloche project`, the loop) no longer re-register a purged project, via a new `Register` flag on `GetProjectInfo`. Migration: run `cloche init` to register a purged project again.

### Features

- `be48805` Containers get the variables from every `.cloche/credentials/*.env` file at each start, so `claude.env` no longer needs to be baked into the image.
- `c3b3882` `cloche init` registers the project with the daemon so it is listed before its first run; a missing daemon does not fail init.
- `1c0ba83` The dashboard gains a Projects tab in the top nav listing every registered project and its status.
- `1260f27` Retained containers are scanned hourly, the System page has a Refresh button, and containers Docker no longer has stop being tracked.

### Fixes

- `38db2a8` The System page Host panel reports real host readings instead of fixed sample figures.
- `1ba410f` System page "Delete all for <project>" no longer fails with "Could not reach the daemon to delete".
- `728fe75` A container removed at the delete deadline keeps its kept flag.
- `4470be0` Retained-container deletion no longer ends with the browser's request; it stops at daemon shutdown or after 30 minutes.
- `3aef56f` A shared host probe gives the history sampler and pages consistent CPU figures.
- `32b2d05` The System Host panel CPU uses the shared sampler baseline and agrees with Status.
- `8217726` The Host panel no longer walks all project run logs on every `/system` request.
- `83185c6` The Projects page "Runs succeeded" no longer counts cancelled runs.
- `2a9bd08` `cloche doctor` claude.env messages no longer say the token is baked into the image.

### UI/UX

- `4ffb864` The host run-log cache no longer holds its mutex during the walk (concurrency fix with no separate user-visible symptom described). (uncertain — please review)

### Internal

- `ddad36b` Corrected the stale ui-pages.md Status strip CPU description and a related engine-status comment. (uncertain — please review)
- `db921f1` SAFETY.md locked-container section now states that `credentials/*.env` reach locked containers.
- `d8d7305` Merge of task/wrapped_cloche-ao4y.
- `581d70d` Merge of task/wrapped_cloche-fq10.
- `42aba12` Merge of task/wrapped_cloche-ce1k.
- `e29cb15` Merge of task/wrapped_cloche-eyfv.
- `aaf4f81` Merge of task/wrapped_cloche-wilx into release-candidate.
- `fb5d5cf` Merge of task/wrapped_cloche-htfg.
- `2c9dcdb` Merge of task/wrapped_cloche-ckdw into release-candidate.
- `ed16c27` Merge of task/wrapped_cloche-ihdj into release-candidate.
- `fe2dc03` Merge of task/wrapped_cloche-eth4.
- `0d485c1` Merge of task/wrapped_cloche-fbe6.
- `e08e889` Merge of task/wrapped_cloche-zqmd.
- `009f729` Merge of task/wrapped_cloche-53ez.
- `e3a79ba` Merge of task/wrapped_cloche-4g0q.
- `0787804` Merge of task/wrapped_cloche-33fj.
- `d2b8ec6` Merge of task/wrapped_cloche-s7vh.
- `68dc1a4` Merge of task/wrapped_cloche-djxo.
- `dcbac0b` Merge of task/wrapped_cloche-9607.

## v4.0.15 — 2026-12-16

### Features

- `e754c08` Add `resume_args` and `continue_args` step keys to set how an agent resumes or continues a conversation.

### Fixes

- `1aa67cb` Match `claude` and `opencode` on the command's base name, so an absolute path gets the same default and required arguments and session-id capture.
- `bc4a116` Recognize `resume_args` and `continue_args` as known step config keys, and apply the built-in `claude` resume syntax to absolute paths. Follow-up to `e754c08`, within this release.
- `78a2a4c` Write the error to the step log, and to the run's log stream where there is one, when a prompt step fails before the agent produces output.
- `0974683` Log host step errors to the `cloched` log, and write script start errors to the step log.
- `94b71ee` Write poll step start errors and invalid intervals to the step log, and stop logging "failed to run" for cancelled runs.
- `f868bdb` Write poll script start errors to the step log when the shared poll coordinator is in use.
- `96be6c3` Cancel a task's budget-parked run when a new attempt of the task is started by a client.
- `c169293` Cancel a task's budget-parked run when the orchestration loop starts a new attempt of the task.
- `23a1768` Rework the same loop-attempt handling as `c169293`, merged with conflicts, around a shared helper and `Run.IsBudgetParked` (uncertain — please review: both commits fix the same problem).
- `cd0dc2d` Stop measuring retained container sizes on every scan and Run page view; measure once and cache. Superseded by `bd8e0e0`.
- `d439497` Give each Docker call in the retained container scan its own 20-second timeout; the per-call limit on existence checks remains after `bd8e0e0`.

### UI/UX

- `bd8e0e0` Remove container sizes from the dashboard's System, Run and disk-use views; retained containers are listed oldest first instead of largest first.

### Internal

- `db53efe` Remove the unused `[agent] mode` config struct; a leftover `[agent]` table still loads.
- `4cb2788` Remove the `[agent]` mode section from `docs/USAGE.md`, which described an unreleased experiment.
- `b927fb0` Update `docs/design/ui-pages.md` to drop container sizes.
- `c285a8a` Merge the `docs/design/ui-pages.md` update (`b927fb0`).
- `3e45ff8` Merge the container size removal (`bd8e0e0`).
- `f6a5f83` Merge the poll coordinator log fix (`f868bdb`).
- `291d3a2` Merge the per-call scan timeout (`d439497`).
- `41d8337` Merge the poll step log fix (`94b71ee`).
- `ba47787` Merge the absolute-path agent command fix (`1aa67cb`).
- `dc4ba69` Merge the container size caching change (`cd0dc2d`).
- `2436a46` Merge the host step error logging fix (`0974683`).
- `737bdcd` Merge the `resume_args` / `continue_args` follow-up (`bc4a116`).
- `1a0044e` Merge per-step resume syntax (`e754c08`).
- `59a60b4` Merge the failed-start logging fix (`78a2a4c`).
- `775e5c3` Merge the `[agent]` config removal (`db53efe`).
- `056e925` Merge the shared budget-park supersede helper (`23a1768`), resolving conflicts.
- `0b67301` Merge loop-attempt superseding of budget-parked runs (`c169293`).
- `450f1a8` Merge client-attempt superseding of budget-parked runs (`96be6c3`).

## v4.0.0 — 2026-12-14

### Breaking

- `97d7a56` The init script and `make install` log to `~/.config/cloche/cloched.log`, the CLI's default, instead of `/tmp/cloched.log`. Migration: update anything that reads the old path; reinstall older init scripts.
- `7e5c8d5` `make install` registers `cloched` to start on boot only with `INSTALL_LAUNCHER=1`, and `NO_INIT_SCRIPT` is removed. Migration: add `INSTALL_LAUNCHER=1` to keep the service behaviour.
- `7762673` Removes Intent Continuity: `cloche intent`, `intent-scan`, prompt requirement injection and `{{ $intent }}`. Migration: remove `{{ $intent }}` and `cloche intent` calls; `[intent]` and `intent_tracking` are ignored.
- `9697bcc` Removes the run `branch`, `diff` and `console` APIs and `/api/activity`. Migration: stop calling them.
- `08418e0` Removes the `tasks/stack` and task `attempts` JSON APIs. Migration: stop calling them; `GET /api/projects/{name}/tasks` and `/api/recent-runs` remain.
- `bc25cbb` Removes unused console JSON APIs. Migration: stop calling them.
- `8b89628` Removes the old web console and adds Tasks tab states and repository sub-tabs. Migration: use the new project, Task and Run pages.
- `be02e0f` Removes DRAs, the Ledger, the engine's `qa` contract and judge/question shims, and the `profile`, `notes` and `dra` container keys; `container { locked = true }` replaces the DRA lock-down. Migration: see the existing v3.49.0 entry.
- `f86cea7` Removes the old console's container, intent and ledger HTTP routes and their page code. Migration: stop calling them.
- `7dafc6e` Restores the 3.48.0 tree in one commit: host `~/.claude` credentials are no longer copied into containers, `cloche questions` and the help channel are removed, modules declare interfaces, and monorepo components are added (see the existing v3.48.0 entry). Migration: follow the Breaking changes under v3.48.0.

### Features

- `25b2f39` A `workflow` step inside a container workflow can set `repos`, checkpointing and copying changes back.
- `d57dbc2` Adds a "Show changes" toggle that marks commits on Trends charts.
- `1419fd7` Adds Trends detail pages for engine capacity (including poll wait) and host measures.
- `6f43699` Adds Trends detail pages for work measures, broken down by workflow and step.
- `2ecfc34` Lays out the Trends overview as cards with daily series.
- `53a77da` Adds a Trends graph and detail page for each measure.
- `27fed21` Adds container cleanup settings to the System page and a sweeper for old stopped containers.
- `d607bcc` Shows the selected workflow's graph inline on the Modules tab.
- `9dfb844` Adds `cloche failure-summary` and includes a failed step's output in the repeat-failure signal and unclaim comment.
- `82be5a9` Adds controls to raise or lower a project's concurrency from its page.
- `cb2aaeb` The Status page and project Tasks tab update live.
- `0072b36` Adds a "Logs" link to every task view.
- `1e98f97` Adds follow-tail, live streaming and Stop to the Logs tab.
- `4c338b8` Adds pagination and jump-to-step to the Logs tab.
- `67383f0` Adds a Stop control to the Run page.
- `83e1b2e` `cloche init` can have an agent build the first workflow from existing agent prompts and skills, and adds `cloche init-workflow`; `--agent-command` is renamed to `--agent`. Migration: update scripts that pass `--agent-command`.
- `a27fefa` Adds Steps and Logs tabs to the Run page.
- `f2781de` Adds step start indexes and live step output to the logs API.
- `2834f85` The `saga` module accepts `docs` and `attach` in the question file.
- `c537627` Adds the project Workflows and Modules tabs.
- `b5f2cf7` Adds per-project pages under `/{project}`.
- `5e7151b` Adds retained containers (with deletion) and a host panel to the System page.
- `0dd3f0e` Adds the Trends page and the daemon's history sampling of slots and host resources.
- `04ab90d` Adds the System page with its Projects table and loop start/stop.
- `f425a35` Adds the steps table and step detail to the Run page.
- `0d2bb25` Adds the Run page with its outcome banner and attempts table.
- `bbac34e` Adds the Task page.
- `226b8c4` Adds a "Recent" section to the Status page.
- `e386077` Adds a "Needs attention" section to the Status page.
- `9bfaccf` Adds the redesigned Status page with an engine strip, running table and queued rows.

### Fixes

- `1cf7a37` Stops a partial copy-back into the parent container before failing on a repository the parent does not hold.
- `4da6ea2` Stops the daemon's saved stderr from leaving the shared file description non-blocking.
- `1b98e74` The daemon's saved stderr is not inherited by child processes and does not block on write.
- `baf09bd` A container `repos` step now fails, instead of silently dropping changes, when they are in a repository the parent does not extract.
- `abd5bc6` Keeps already-recorded widening of a container's paths when a later repository or record read fails.
- `717ecbf` A nested host run's success cleanup no longer deletes the parent's `request.txt`.
- `67106b2` Reports daemon log rotation write errors without deadlocking.
- `097ecba` Stops retrying a shutdown-cancelled task release forever and skips tasks that were re-claimed.
- `b3e0e0b` Container `{{ $prev_output }}` uses the predecessor that actually ran.
- `554eec3` The init install script warns about a bad `CLOCHE_LOG` and rejects values with newlines.
- `ab4dcf9` Log rotation rotates the file the daemon's stdout actually points to.
- `4b56bbe` A nested host run without `--prompt` no longer deletes the parent's `request.txt`.
- `8168a04` The install's port lookup honours `daemon.listen`.
- `1b254c5` The loop's duplicate-run check no longer fails open or rescans all run history.
- `af52f3f` `make install` no longer kills a non-`cloched` process holding the gRPC port.
- `052d0f0` The unselected-root edit check also catches committed edits and listing failures.
- `5d4d091` The unselected-root edit check ignores files the daemon itself creates.
- `63e266a` A rerun of a task without `--prompt` no longer sees the earlier prompt.
- `71929d0` Container prompt steps now receive `{{ $prev_output }}`.
- `d100f93` Validates `CLOCHE_LOG` when rendering the systemd unit.
- `41f5e58` The daemon appends to its log so truncation leaves no NUL gap, and supports size rotation with `CLOCHE_LOG_MAX_BYTES`.
- `3779852` Keeps the shutdown-cancel marker until the task release succeeds.
- `2bae3fb` `make install` waits for an old daemon that has no pid file.
- `4165931` The systemd unit honours `CLOCHE_LOG`, and the init script quotes the log path.
- `c9597a4` `cloche run --prompt` now reaches host workflow steps.
- `5bb7e8e` A host-dispatched run that edits an unselected wrapper root now fails instead of dropping the edits.
- `156bcbc` The loop no longer starts a second attempt for a task with a running one.
- `dcd512d` Tasks claimed by the loop are released after a graceful daemon shutdown.
- `4a9353c` `make install` no longer aborts because dev containers hold `cloched` test processes.
- `6701327` `cloche stop` kills the whole process group of a host script step.
- `4d1a952` Fixes a bash syntax error in `vertical-finalize.sh`.
- `4911766` Fixes a doubled edge inset on poll steps in the workflow graph.
- `3cc2f0a` Restores hover and selection styling on workflow-step stacked cards.
- `e1c5536` Fixes edges floating off poll step outlines in left-to-right graphs.
- `2e21d96` The Trends pass-rate card no longer says "up from 0%" when there was no previous data.
- `f1f17a3` Stops workflow-step stacked cards hiding edge arrowheads.
- `39959cb` "Show changes" lists a multi-file commit once.
- `b171e20` History sampling no longer records zero busy slots when reading slot counts fails.
- `e3b929b` The Trends pass-rate detail no longer shows a point change when there was no previous data.
- `4ea5932` Trends attempts and tokens cards show a message when no task passed.
- `8330902` Releasing a kept container no longer overwrites the whole run record.
- `6291b56` The sweeper replaces out-of-range stored settings with defaults.
- `f2c9500` The sweeper measures Docker's disk and checks fullness every 15 minutes.
- `7b6c905` Fixes sweeper handling of stale run writes, zero timestamps and bad settings.
- `6e74f54` The Logs tab no longer drops new lines when the live stream is shorter than the API log.
- `d9511db` Corrects the loop completion leak tests so they exercise the bug.
- `f06605a` Adds a test for the Task page Tracker fact when a task has no tracker URL.
- `77ec429` Fixes Logs tab de-duplication when the stream replay is tail-limited.
- `d2a7680` Fixes Logs tab de-duplication of lines sharing the first timestamp.
- `0900ed6` `cloche failure-summary` finds the failing step in child runs.
- `ada0886` Stops a goroutine leak after concurrency is raised at runtime.
- `6a2aa8e` The Logs tab's final attempt row shows the correct outcome.
- `fcbe225` Live updates no longer re-enable in-flight action buttons or mix up duplicate rows.
- `aa56821` The Logs tab no longer swallows new lines identical to earlier ones.
- `6c2faf9` The Workflows tab refreshes when module files change.
- `0c19e0a` A stale container scan can no longer overwrite the result of a rescan after deletion.
- `7f4f152` The Logs tab step jump works while older lines are loading.
- `e9301ea` Queued task rows link to the Task page.
- `2a4258f` `cloche init-workflow` detects changes outside `.cloche/` when the project is a git subdirectory.
- `0fb2252` Run containers start with Docker's init so orphaned step processes are reaped.
- `8077039` Repeat-failure signals name the step when the run error does.
- `d35b814` `cloche stop` no longer leaves a run marked cancelled with a live container when a write fails, and continues with other runs.
- `ee36e78` The logs API no longer duplicates live child-run lines.
- `a8f4d22` `cloche init` no longer overwrites an agent-built workflow that has no placeholders.
- `1180cbe` `cloche init-workflow` no longer overwrites existing `.cloche` files and checks for changes outside `.cloche/`.
- `e13931e` `cloche init` still fills placeholders after the agent builds the workflow.
- `73b3235` The logs API no longer duplicates child-run lines already in the full log.
- `feba0de` Live step output stays split by try after history is evicted.
- `e0f0073` The Logs tab shows a divider between back-to-back retries.
- `04fee2c` Repeat-failure signals load step data so the failed step is not "unknown".
- `cf153ff` A malformed `#step=` link no longer shows the Logs error state.
- `73b5bd5` A failed write while marking a run cancelled is now reported.
- `6bd4836` Fixes the order and per-try split of live step output on the Run page.
- `88f1baa` Fixes merging of live log lines for child runs and trimmed history.
- `4fdc375` `saga ask` reuse takes doc and attachment contents into account.
- `3ec86f4` Closes a symlink race when copying included files on Windows.
- `f524e46` Unknown disk readings are left out of history and trends.
- `a835ed4` The `saga` ask script works with a relative `SAGA_BIN`.
- `311fa60` Fixes the error when stopping from the Task page.
- `7f3f3c9` The Run page shows step output while an attempt is running.
- `64913b2` Closes another include-copy symlink race on Windows and shows disk usage there as unknown.
- `c45e390` Elapsed time in the Running table counts from the attempt start.
- `8c39a3e` Fixes a daemon crash when one host run starts several container steps at once.
- `7b1f8b3` Repeat-failure signals name a failing step that is not a direct child.
- `d72136f` Fixes the non-Unix build broken by process-group kill.
- `29a7850` Recent rows for runs without a task link to a working Run page.
- `f451423` Scoped Recent rows for task-less runs link to the run.

### UI/UX

- `c94f326` Orders workflow graph edge attachment points to avoid crossings.
- `8f240fc` Gives each workflow step type its own tint and shape.
- `f48f9ee` Colours start and done nodes green and abort red in workflow graphs.
- `1ca8fe5` Removes the "open in console" link from the Task page.
- `bf6b8bb` Stops event names overlapping on the Trends pass-rate graph.
- `b2d0f58` The Status page shows every running run on the server.
- `01aabf0` Lays out large workflow graphs top to bottom.
- `71190e7` Keeps run history bars on the Status page within the screen.
- `f7bce16` Clicking a graph node keeps it and its edges highlighted.
- `7a6894d` The Workflows tab caches its view and shows a "Building..." state.
- `3c63958` The System page shows progress while deleting containers.
- `06ddbc2` Status page task titles link to the Task page.
- `533f80b` The System page loads retained containers in the background.
- `72ce3e3` Names the attempts table column "Status" on Task and Run pages.
- `a05bc48` Shows titles for queued tasks on the project Tasks tab.
- `d893982` Tasks tables drop the progress bar and show total elapsed time.
- `288c1ba` Adds project-scoped Needs attention, Running and Recent sections to the Tasks tab.
- `002dfc5` Simplifies the project Tasks tab.

### Internal

- `f813e15` Merges `wrapped_cloche-8dvn` (changes listed under their own commits).
- `49e7338` Merges `wrapped_cloche-ezc1` (changes listed under their own commits).
- `b8d694d` Merges `wrapped_cloche-vvzu` (changes listed under their own commits).
- `6faed54` Merges `wrapped_cloche-fmsk` (changes listed under their own commits).
- `58e3196` Merges `wrapped_cloche-3ozd` (changes listed under their own commits).
- `a1ef677` Merges `wrapped_cloche-mr9l` (changes listed under their own commits).
- `5ea7481` Test waits for an overdue poll before cleaning up its temp directory.
- `0ffc624` Merges `wrapped_cloche-weud` (changes listed under their own commits).
- `1c37a3f` Merges `wrapped_cloche-ifyn` (changes listed under their own commits).
- `d4f43e6` Merges `wrapped_cloche-p5k8` (changes listed under their own commits).
- `ebc2b36` Adds a test that unselected-root edits are recorded as refused.
- `1510364` Merges `wrapped_cloche-0hi` (changes listed under their own commits).
- `c657adf` Merges `wrapped_cloche-3gu6` (changes listed under their own commits).
- `e235056` Merges `wrapped_cloche-z74v` (changes listed under their own commits).
- `8f7db7f` Merges `wrapped_cloche-jqro` (changes listed under their own commits).
- `f6213f3` Merges `wrapped_cloche-4k72` (changes listed under their own commits).
- `920bd66` The repository's own main check fails if all browser tests are skipped.
- `594b38a` Merges `wrapped_cloche-2swl` (changes listed under their own commits).
- `d9c3408` Merges `wrapped_cloche-7q39` (changes listed under their own commits).
- `2811e92` Merges `wrapped_cloche-kmvo` (changes listed under their own commits).
- `30c5937` Merges `wrapped_cloche-3gf5` (changes listed under their own commits).
- `e603596` Merges `wrapped_cloche-61yh` (changes listed under their own commits).
- `ac788b0` Merges `wrapped_cloche-ob5y` (changes listed under their own commits).
- `46a4b5b` Merges `wrapped_cloche-ueur` (changes listed under their own commits).
- `7dfd14f` Merges `wrapped_cloche-65z` (changes listed under their own commits).
- `0aa3004` Merges `wrapped_cloche-1ls8` (changes listed under their own commits).
- `0c0cd46` Merges `wrapped_cloche-bpj` (changes listed under their own commits).
- `7b72ee3` Merges `wrapped_cloche-mi5s` (changes listed under their own commits).
- `5fe6e60` Merges `wrapped_cloche-tve7` (changes listed under their own commits).
- `091f651` Merges `wrapped_cloche-s25g` (changes listed under their own commits).
- `adfd599` Merges `wrapped_cloche-2g1` (changes listed under their own commits).
- `20f68b7` Merges `wrapped_cloche-9kxa` (changes listed under their own commits).
- `4b58150` The repository's own main check runs the browser layout tests.
- `8e13e79` Merges `wrapped_cloche-bhd` (changes listed under their own commits).
- `00545cb` Merges `wrapped_cloche-cv1` (changes listed under their own commits).
- `8d90321` Merges `wrapped_cloche-yk3` (changes listed under their own commits).
- `90d9af4` Test sandbox gets the pid script and a live daemon pid.
- `f790fb9` Merges `wrapped_cloche-8207` (changes listed under their own commits).
- `807c3ee` Merges `wrapped_cloche-3wo` (changes listed under their own commits).
- `0f819a7` Documents where to find run and daemon logs.
- `88dea77` Merges `wrapped_cloche-outv` (changes listed under their own commits).
- `94ae5cf` Merges `wrapped_cloche-0rhg` (changes listed under their own commits).
- `efd1ade` Merges `wrapped_cloche-50jn` (changes listed under their own commits).
- `7f4dd20` Merges `wrapped_cloche-p4q0` (changes listed under their own commits).
- `f22a7f6` Merges `wrapped_cloche-gnvc` (changes listed under their own commits).
- `3184dc2` Merges `wrapped_cloche-7sxd` (changes listed under their own commits).
- `a9654a6` Merges `wrapped_cloche-xve0` (changes listed under their own commits).
- `f047f1d` Merges `wrapped_cloche-k98u` (changes listed under their own commits).
- `13bb78f` Merges `wrapped_cloche-hvre` (changes listed under their own commits).
- `0fa0ced` Merges `wrapped_cloche-8zlr` (changes listed under their own commits).
- `60e8f23` Merges `wrapped_cloche-puee` (changes listed under their own commits).
- `baadf60` Merges `wrapped_cloche-jlmn` (changes listed under their own commits).
- `136d415` Merges `wrapped_cloche-36kp` (changes listed under their own commits).
- `6b482a3` Merges `wrapped_cloche-0plj` (changes listed under their own commits).
- `076f10d` Merges `wrapped_cloche-5gkl` (changes listed under their own commits).
- `61fe25c` Merges `wrapped_cloche-k69i` (changes listed under their own commits).
- `4a92d84` Merges `wrapped_cloche-id8k` (changes listed under their own commits).
- `b5d199c` Merges `wrapped_cloche-pq8w` (changes listed under their own commits).
- `081546c` Removes layout tests for deleted Trends sections.
- `1b079ae` Removes duplicate feature scenarios and unused step code.
- `0c83531` Removes tests of the deleted Trends overview sections.
- `fd3b1d5` Merges `wrapped_cloche-z46d` (changes listed under their own commits).
- `dd14850` Runs gofmt.
- `1da8f41` Merges `suite-md-04` (changes listed under their own commits).
- `39269e0` `npm test` scripts list every test file.
- `71025c6` Merges `suite-md-05` (changes listed under their own commits).
- `34f26dd` Merges `suite-md-09` (changes listed under their own commits).
- `eab2746` Merges `suite-md-08` (changes listed under their own commits).
- `c28304a` Merges `suite-md-07` (changes listed under their own commits).
- `0c62cbd` Merges `suite-md-06` (changes listed under their own commits).
- `a24d122` Merges `suite-md-03` (changes listed under their own commits).
- `a274a77` Merges `suite-md-00` (changes listed under their own commits).
- `e8a2875` Merges `suite-md-02` (changes listed under their own commits).
- `f218863` Merges `suite-md-01` (changes listed under their own commits).
- `bf2ec99` Moves extraction, KV image, land, loop, poll and monorepo scenarios to unit and integration tests.
- `5609f73` Moves stop, base-branch and step-image scenarios to unit and integration tests.
- `dbc3a55` Moves web dashboard and logs scenarios to unit and integration tests.
- `8367701` Moves install, init, sweeper, failure-summary and lock-down scenarios to unit and integration tests.
- `8084ea4` Moves another batch of feature scenarios to unit and integration tests.
- `26c6e2d` Moves web and loop scenarios to unit and integration tests.
- `f8e635c` Moves web dashboard scenarios to unit and integration tests.
- `9586dbd` Moves merge and module scenarios to unit and integration tests.
- `aa7f934` Moves run page and status scenarios to unit and integration tests.
- `6cb7ebb` Moves module reference and saga ask scenarios to unit and integration tests.
- `b6d3230` Removes unused feature step definitions.
- `58c480a` Deletes duplicate and text-check feature scenarios.
- `3ac4582` Investigates whether task ids could use the repository name.
- `9ccf648` Gives the repository's vertical self-review agent a context file with repo path, base branch and diff stat. (uncertain — please review)
- `bf77aa0` Renames a feature test step that collided with other steps.
- `5067496` Deletes a redundant feature test.
- `470c230` Investigates a task repeatedly failing at step "unknown".
- `5ef768a` Deletes a meta-test feature and its steps.
- `ff0cd6f` Removes shared step wording between features.
- `31917b4` Fixes a test that failed just after UTC midnight.
- `2db35b5` Investigates a task repeatedly failing at step "unknown".
- `4706952` Removes a meta-test and moves cancel test steps.
- `461bfce` Removes a repository-structure test.
- `e69899a` Drops nested `go test` and vacuous scenarios.
- `466ad9b` Removes brittle meta-tests.
- `42aa86f` Investigates a failing dev step.
- `d37e529` Investigates a task repeatedly failing at step "unknown".
- `41b3cc0` Removes a test wrapper that shelled out to `go test`.
- `20604dd` Fixes a test that depended on a missing git ref.
- `e7d6727` Layout test asserts Recent rows stay within a 375px viewport; includes a style fix.
- `623f92b` Deflakes a cancel test.
- `f01db0d` Documents unused JSON APIs as deprecation candidates.
- `d80894c` Adds design mockups and notes for a Logs-tab Run page.
- `aa8df79` Makes the feature tests vet on Windows.
- `c5555bb` Restores unit tests for remaining web helpers.
- `61a0f3c` Loosens the 44px layout check to ignore selector wrapping.
- `a0773d4` Deletes the repository's intent data and the intent A/B experiment.
- `7104c2e` `CLOCHE_FEATURES` runs only the named feature files.
- `459f313` Makes the feature package vet for Windows.
- `4dcfb17` Removes unsupported advice from the Claude setup guide.
- `75a552a` Fixes a layout test selector.
- `0b71b39` Documents that `claude.env` is baked by the Dockerfile and how to create it.
- `8107f1b` Decides the scope for removing unused log APIs.
- `3c5f77f` Makes the Tasks layout test use real templates.
- `7af18b6` Adds a cancel test to the generic adapter.
- `8bbed01` Fixes a fragile DRA intent feature step.
- `cd63036` Investigates a task repeatedly failing at step "unknown".
- `6980c7d` Removes dead console CSS.
- `3350d59` Investigates a task repeatedly failing at step "unknown".
- `6ff1813` Adds a Playwright layout test for the Tasks tab.
- `97e6eb8` Makes a comparison test independent of git history.
- `8a27388` Retires stale DRA intent requirements.
- `82b1fc7` Removes the `dras` intent domain.
- `eedcfb3` Rewords intent requirements to drop DRA references.
- `b98c174` Retires DRA-era intent requirements.
- `24d97c0` Adds the v3.49.0 changelog entry.
- `9ec56c5` Retires a duplicate intent requirement.
- `2ad7d37` Renames a clashing test type.
- `71c9bde` Retires intent requirements about removed DRAs.
- `69bb459` Shortens waits in the feature suite.
- `8fe6048` Corrects docs that said `network_allow` is never enforced.
- `bd13317` Retires DRA intent requirements.
- `ee0405d` Audits intent requirements for DRA references.
- `2c892a2` Checks intent requirements that mention the removed DRA image.
- `11ef5a6` Updates a DRA image task note.
- `9d08294` Feature tests stop expecting the host `~/.claude` copy.
- `36ea486` Corrects the v3.48.0 changelog.
- `199e1fe` Merges the web UI redesign branch (changes listed under their own commits).
- `154480a` Adds the v3.48.0 changelog.
- `01e25d7` Merges main (3.48.0) into the web redesign branch.
- `9b35968` Rebuilds the web redesign design spec.

## v3.48.0 — 2026-12-11

### Breaking

- `7dafc6e` Claude auth is no longer copied from the host's `~/.claude` (`authfiles.go` and `stageAuthFiles` are removed): containers and interactive consoles get no `.credentials.json`, `settings.json`, `settings.local.json` or `~/.claude.json`, and the `settings.json` keys `env`, `apiKeyHelper`, `awsAuthRefresh`, `awsCredentialExport` and `otelHeadersHelper` are no longer forwarded. The image carries `CLAUDE_CODE_OAUTH_TOKEN`; `ANTHROPIC_API_KEY` is still passed through from the daemon's environment; `cloche doctor` checks `.cloche/credentials/claude.env`. Migration: run `claude setup-token`, add `claude.env`, add the Dockerfile steps from `docs/agent-setup-claude.md` (including the minimal `~/.claude.json`) and rebuild.
- `7dafc6e` `cloche questions`, `.cloche/questions.ids`, the questions HTTP routes, `cloche dra wait questions`, the built-in `judge` workflow and `[questions] judge` are removed. `cloche validate` warns on a leftover `[questions] judge = false` and on a project workflow named `judge`. Migration: use `ask` / `ask-async` steps and `env.SAGA_JUDGE = "off"`.
- `7dafc6e` The help channel (`clo ask`, `ask_user` and `/mcp`, `cloche threads`, the dashboard thread panel and its routes, Slack delivery, `[help]` config, the gRPC calls `AskHelp`, `ListThreads`, `GetThread` and `ReplyThread` and their fields, the `parked` attention item, the `help_*` activity kinds, and `CLOCHE_MCP_URL` / `CLOCHE_MCP_TOKEN` in containers) is removed; runs parked on a help thread are failed at daemon startup, and a leftover `[help]` section is ignored with a warning. Migration: use `ask` steps.
- `7dafc6e` A module is loaded only if a bind targets it or `project.cloche` has a `module` block for it; other installed modules are no longer validated by `cloche validate` or `cloche doctor`. Nothing to migrate for existing binds; a `module <name> { }` block is needed only to call `module::workflow` without a bind.
- `7dafc6e` Group binds are replaced by module-declared interfaces: `bind qa = <module>` / `bind tasks = <module>` against a module with no `interface` in `module.toml` is an error, and the task loop reports it instead of running `main`. Migration: update vendored `saga`, `beads-tasks` and `github-tasks`, and give custom modules an `interface` line. Per-slot binds such as `merge-result = merge` work without it.
- `7dafc6e` The `qa` contract is now `ask`, `ask-async`, `await-answer` and `read-answer`. `read-answer` takes `kv: question_ids` (was `question_id`) and writes `out: answers_path` (was `answer_path`), a JSON list of `{id, prompt, selected, other, text, author}` that replaces the `Selected:` / `Other:` text file; `ask` blocks and writes `answers_path` too. The question file must be JSON, directly inside the run's `temp_file_dir`; YAML is refused. Migration: give custom `qa` modules `interface = "qa"` and the four workflows.
- `7dafc6e` New `cloche validate` and run-time errors: two interface binds in one scope whose modules both export the called workflow; a call its bound provider does not export; a bare name that only a loaded, unbound module exports; a `module` block that is not at the top level of `project.cloche`, is repeated, or names an uninstalled module (also a `cloche doctor` failure).
- `7dafc6e` `workflow_name = "a:b"` with a single colon is a parse error. Bind targets accept `module::workflow`; the older `module:workflow` bind target still works.
- `7dafc6e` Workflows may not be named after an interface that a loaded module declares, and module exports may not take built-in workflow names. `qa` and `tasks` are no longer reserved unconditionally, only while a loaded module declares them. Migration: rename them.
- `7dafc6e` `cloche validate` and `cloche doctor` report a `[[repositories]]` path that is a plain subdirectory of another git repository as an error. Migration: declare it under `[[components]]`.
- `7dafc6e` A run that hides paths is seeded with a filtered pack and a cone-mode sparse checkout instead of a synthetic commit. It receives every tracked file directly in the repository root and in ancestors of a kept directory, and all tree entries, so `git ls-files` lists hidden names. `HEAD` is the real base commit, and git commands that need a hidden blob fail. Needs git 2.27 or newer in the image. Migration: hide directories rather than root-level files, upgrade git in the image and run `cloche doctor`.
- `7dafc6e` Host logs for steps of called workflows moved from the attempt directory to `.cloche/logs/<task>/<attempt>/<calling-step>/`; containers keep a per-call copy under `.cloche/output/calls/`, which needs an image built with the current `cloche-agent`. `cloche status --input` rejects a bare step name that ran in several calls.
- `7dafc6e` `depends_on` repositories are seeded from the run's base branch (or local `main`) instead of their HEAD; a base branch that cannot be resolved in a dependency fails the run.

### Features

- `7dafc6e` `workflow_name = "module::workflow"` calls a module's workflow without a bind.
- `7dafc6e` `module <name> { env.X = "..." }` blocks load modules and set their environment, and `cloche validate` warns when modules that provide the same interface differ. Env precedence is daemon env < enclosing call < `module` block < bind settings < a step's `with`.
- `7dafc6e` `ask` and `ask-async` workflows in the `saga` module, with the judge run as a `claude` host step of the calling run (it needs `claude` on the host, and its tokens count against the run) and posted question ids reused by a later attempt after a restart or timeout. `env.SAGA_FEATURE` supplies the feature when the question file names none.
- `7dafc6e` Container workflows can call host workflows that wait at a poll step, and the wait does not count against enclosing `workflow_name` timeouts. Waiting containers do not count against `concurrency`.
- `7dafc6e` Container workflows started with `cloche run` are run step by step by the daemon over the container pool, so they can call host workflows; a failed direct run keeps its container.
- `7dafc6e` `[[components]]` and repository `shared` paths give a run part of a monorepo, with `CLOCHE_SUBSET_PATHS`, `{{ $subset_paths }}` and a check on which paths may land. `cloche extract` refuses a change outside the component's paths.
- `7dafc6e` `workflow_name` steps in host workflows accept `repos` (a non-empty list; rejected in container workflows). `child_branch` is repointed only when such a step succeeds.
- `7dafc6e` Steps of called workflows are identified by call path (for example `develop:implement`) in status, logs, the console and `GET /api/runs/{id}/steps/{step}/output`.
- `7dafc6e` `cloche doctor` checks that the project and DRA images have a git that can receive the workspace seed.

### Fixes

- `7dafc6e` Successful `list-tasks` polls are no longer recorded, and a one-off background cleanup at startup deletes past successful `list-tasks` runs and all `list-tasks` activity-log rows, then vacuums the database. Failed runs are kept.
- `7dafc6e` The DRA image now includes git so DRA containers can be seeded.
- `7dafc6e` Deepening to full git history no longer sends the contents of hidden paths.
- `7dafc6e` Poll steps in host workflows now finish even if the orchestration loop is stopped, and the first poll fires when the step starts.
- `7dafc6e` Host `poll` and `skip` commands of a module workflow now receive `CLOCHE_MODULE_DIR` and the bind's env settings.
- `7dafc6e` The derived timeout of a `workflow_name` step with no `timeout` now resolves bound and `module::workflow` targets and sums nested calls.
- `7dafc6e` `cloche resume` of a failure inside a called workflow restarts at the run's own `workflow_name` step and carries over the call's declared outputs, temp files and called-step logs.
- `7dafc6e` Non-regular files, such as symlinks, in artifacts collected from a container are removed before the daemon writes or indexes them.
- `7dafc6e` Extraction through the throwaway-git fallback no longer records paths outside the sparse cone as deleted.
- `7dafc6e` A step may be named `collect`.

### UI/UX

- `7dafc6e` The `merge` module's squash commit message now keeps each commit's body as well as its subject (after replacing a vendored `.cloche/modules/merge`).
- `7dafc6e` Unrouted `/api/...` paths answer `404 {"error":"not found"}` instead of 405.

### Internal

- `7dafc6e` Rebuilds `main` at 3.48.0 as a single commit on top of 3.41.0 after the intermediate history was lost; includes new tests, design-doc updates, regenerated protos and removal of the Slack dependency. Schema additions: `attempts.path_set` and the `step_seeds` table.

## v3.41.0 — 2026-12-08

### Breaking

- `f8069e9` Runs with no explicit or task base branch now start from and land on local `main` (HEAD where there is none), `cloche run --issue` uses the task's stored base branch, and stacked branches are documented and tested. Migration: use `--base` or a `base:` label for other branches, and update a vendored `.cloche/modules/merge`.
- `160ab96` `.clocheignore` is no longer read or created, and `cloche validate` and `cloche doctor` warn about a leftover one. Migration: delete it; tracked files can no longer be excluded from containers.

### Features

- `3a2953a` `cloche run --base <branch>` sets the task's base branch and seeds the selected repositories from it.
- `4c603e6` The `merge` module lands results on the run's base branch instead of the checked-out branch, leaving the checkout alone when they differ.
- `09e9fd1` Task-loop runs start from and merge into the task's base branch, including the vertical workflow's stack.
- `1eed88e` Tasks have a base branch, set by a `base:<branch>` label, shown by `cloche status`; a missing or invalid branch fails the dispatch.
- `26b2686` `list-tasks` output accepts a `base_branch` field, which `beads-tasks` and the generated `get-tasks.py` emit from the `base:` label.
- `e3856bc` The generated systemd unit loads an optional `~/.config/cloche/env`; the commit also fixes a race in help-channel asks that hung the test suite.

### Fixes

- `7c9dcc7` Restores behaviour reverted by earlier squash commits: result branches cut at the seeded commit, DRA symlink handling, removal of orphaned service containers at startup, cached image freshness checks and faster container start-up.
- `9ad1cf5` The `saga` module reads free-text "Other" answers instead of failing with "no answer for question".

### Internal

- `b102a47` Design doc for calling module workflows as steps and moving asking into a module (not implemented by this commit).

## v3.40.1 — 2026-12-07

### Breaking

- `db302ec` Containers are seeded by a git push of the base commit; the snapshot and live-tree fallback are removed, so uncommitted and untracked files no longer arrive. Migration: commit them or list them in `.clocheinclude`; images need git 1.9+.
- `ea06eaa` Results are extracted with git fetch and the daemon creates no worktree; `cloche extract --at` now requires `--no-git`. Migration: use the `merge` module or create a worktree from `child_branch`.
- `6840fda` Containers get only the base commit unless the workflow asks for full history. Migration: set `git_history = "full"` on steps that need history.

### Features

- `d6108d5` `git_history = "full"` workflows now deepen a shallow workspace in place before their first step.
- `76532a6` Files named by `.clocheinclude` are copied into the container and recorded in the overrides manifest.
- `43804f7` Add `.clocheinclude` pattern handling, with `cloche validate` and `cloche doctor` warnings.
- `62a0146` The `merge` module resolves conflicts in an on-demand worktree with a `fix-merge` agent step; `cloche doctor` requires host git 2.38+.
- `5b2a33a` Add the bundled `merge` module (`merge-result`, `discard-result`) and use it in the `cloche init` scaffold in place of the merge and cleanup scripts.
- `d04a6a9` Add the `git_history` step key (`"shallow"` or `"full"`).
- `8569e92` Record per-phase container start-up timings and persist them with the run.
- `247779c` Support `service` blocks: per-attempt network, readiness polling and teardown.
- `bcb5571` `container { image }` accepts `{{ $key }}` read from the run's KV store.
- `c2ffa5a` Steps can set their own `container { image }`, with `/workspace` synced between containers.
- `ca7b6fd` Add named `image` blocks with per-image builds and image selection.
- `7081f2d` `make install` registers `cloched` as a systemd or init.d service (`NO_INIT_SCRIPT=1` skips).

### Fixes

- `09898a4` Daemon shutdown cancels host runs and stops within a bounded time instead of waiting on them.
- `92cbd19` Release tasks claimed by orphaned loop runs at daemon startup via `release-task`.
- `b6bec7d` Detect a DRA agent container exiting and clean up its egress sidecar and network.
- `3968494` `cloche stop` on a DRA wake-up now frees the DRA without a daemon restart.
- `9113db6` DRA containers reach the daemon HTTP API through the egress sidecar; `cloche doctor` warns if the listener is unreachable.

### UI/UX

- `981b382` `cloche shutdown --force` prints the IDs of cancelled runs; the help text also says container runs are cancelled, which `docs/USAGE.md` contradicts (uncertain — please review).

### Internal

- `0d4c246` Drop a feature scenario that diffed the tree against a hard-coded commit.
- `31e56be` Document the vertical workflow as four re-runnable host workflows.
- `346494b` Fix a flaky Docker-command timing test.
- `f121df0` Document that the vertical workflow lands on local main without a remote.
- `3223e9e` Document DRA egress network teardown order and leak check.
- `2cd6cd8` Comment intentionally ignored errors in the Docker adapter.
- `2c1759b` Handle a swallowed Setenv error in network cleanup test steps.
- `3eec9fa` Add test plan for the DRA wake network leak.
- `b7def19` Document the `.clocheinclude` copy into containers.
- `b62b3b2` Add test plan for `.clocheinclude`.
- `62142ef` Document the `cloche doctor` host git check.
- `b678003` Add test plan for the merge module.
- `1328e4b` Align the git transport design's build order with the filed issues.
- `a763f85` Update AGENTS.md: commit locally, push only when asked.
- `aeb6809` Git transport design: keep the tar writer for `.clocheinclude`.
- `f2804a8` Git transport design: apply `.clocheinclude` rulings.
- `b339299` Git transport design: add `.clocheinclude`.
- `868574f` Git transport design: history on demand.
- `9d6b205` Git transport design: merge module and no daemon worktree.
- `b582620` Add the git transport design doc.
- `9d0e45a` Multitenant design part 4: tenant administration (design only).
- `ad72992` Remove a stale status note from the `git_history` docs.
- `869ba2c` Add test plan for shallow clone; this commit also deletes the start-up speed-ups from `6535942` and `7ac283b` (uncertain — please review).
- `eba2b97` Document container start-up speed-ups that are no longer in the code (uncertain — please review).
- `6535942` Cache image freshness, poll normal runs faster and overlap DRA egress setup; later removed by `869ba2c`, so not in this release (uncertain — please review).
- `7ac283b` Collapse a duplicate start-archive wrapper; the start-archive code was later removed by `869ba2c`.
- `7dd4be7` Add test plan for container start-up speed-ups.
- `4f10c55` Document per-phase start-up timings.
- `a83cb28` Clean up the start-timings code and log a swallowed error.
- `146b172` Add test plan for start-up timings; this commit also deletes the orphaned-service startup sweep (uncertain — please review).
- `4918fcf` Document the `install-init-script` PREFIX default under sudo.
- `e62dff1` Default the new `install-init-script` PREFIX to the installing user's home under sudo.
- `07b782c` Surface a sandbox cleanup error in an install-script test.
- `9559e7b` Add test plan for the install-script sudo PREFIX bug.
- `93d387f` Document a startup sweep of orphaned services that is no longer in the code (uncertain — please review).
- `139d25d` Sweep orphaned services and networks at daemon startup; later removed by `146b172`, so not in this release (uncertain — please review).
- `1c9d07e` Remove a stub-only test for the service sweep.
- `926b7ee` Add test plan for the service sweep.
- `8103d53` Document support service cleanup.
- `b1d65cb` Add test plan for support services.
- `fe6b664` Document bounded daemon shutdown.
- `b2c3ba2` Add test plan for bounded shutdown.
- `af66b5f` Document releasing orphaned task claims at startup.
- `16b6f22` Drop an unused return value from orphaned-task release.
- `ebef0d9` Add test plan for orphaned-task release.
- `3aa70a6` Add test plan for DRA container exit.
- `b524e7b` Multitenant design part 3: remote workflow runners (design only).
- `f74726a` Document KV-templated image names.
- `fc16ce2` Handle run-status write errors on resume.
- `62c1c50` Add test plan for KV-templated image names.
- `7299649` Document step-level images.
- `b3f3492` Add a real-Docker test harness for workspace sync.
- `128881b` Add a pending workspace sync scenario.
- `0534749` Add test plan for step-level images.
- `c4c3a85` Document named image blocks.
- `d7e78fc` Add test plan for named image blocks.
- `0e071ef` Multitenant design part 2: roles, authentication and API keys (design only).
- `936363e` Multitenant design part 1: tenancy model (design only).
- `57af336` Add the multiple images and support services design doc.
- `b428a15` Add the monorepo subset design doc.
- `0fcf82b` Document that stopping a DRA wake-up frees the DRA.
- `5b7bd2c` Add test plan for stopping a DRA wake-up.
- `eadc785` Add the container start-up speed design doc.
- `22ee570` Document boot-time registration of `cloched`.
- `5b3f959` Intermediate dry-run version of the service install.
- `946954f` Add test plan for boot registration; this commit also reverts the DRA symlink lock-down fix from `b218f6c` (uncertain — please review).
- `0524941` Document DRA access to the HTTP API.
- `c9f5f1c` Clean up the DRA wake test harness.
- `7017bab` Add test plan for DRA HTTP API access.
- `7e4f72f` Document DRA symlink lock-down, which is no longer in the code (uncertain — please review).
- `3c3d74d` Drop a duplicated lock-down test.
- `b218f6c` Lock project symlinks as links so dangling links don't block DRA start; reverted by `946954f`, so not in this release (uncertain — please review).
- `f72dd0e` Add test plan for DRA lock-down with dangling symlinks.
- `a685d67` Skip changelogs in a feature-test source scan.

## v3.35.8 — 2026-11-20

### Features

- `2fe8c79` Docs: DRAs may mark tasks ready in their own domain.
- `f865249` A DRA can mark tasks `ready` in its own domain on create and update; other domains, missing tasks and tasks without the DRA's label are refused with 403.
- `e336e68` saga `read.sh` prints selected option labels plus text for an answer.
- `b2cb122` saga `read-answer` prefers human answers over agent answers.
- `bf799a8` Adds the saga `qa` backend module (ask / await-answer / read-answer) behind a stub saga.
- `2904c36` Adds the questions contract and the `cloche questions` CLI (`ask`, poll, read) that routes through the project's bound `qa` module; `ask` fails naming the missing `bind qa = <module>` line.
- `ce69f99` Docs for group binds (`bind qa/tasks = module`) and bind env settings.
- `fab725e` Docs for group binds and bind settings (second revision).
- `1dcc7f8` Group binds (`bind qa = <module>`) and bind `env.*` settings: parse, resolve and validate.
- `ff415e6` DRA triggers: a DRA is told how its own tasks end; task results always wake the owner, while signals from `dra:<name>` don't wake the sender.
- `15ac5e5` Locked DRA containers: the egress sidecar is stopped and removed when the run ends, even if the main container is kept.
- `31b859d` Adds the `cloche-dra` image (with `saga` copied from the host; `make docker-dra`) and a `cloche doctor` check for it.
- `c17f53a` Adds the `saga-judge` module's `ask`, `await-answer` and `judge` workflows parsing saga's `--json` output.
- `ac20244` Adds `cloche dra ruling` and `cloche dra heartbeat`; the daemon queues events for a DRA and delivers them in one wake-up (heartbeat default interval 4h).
- `c2c78b9` Adds `cloche dra wake <name> --message` and a richer `cloche dra list` (session id, last wake-up); wake-ups run in the DRA image and resume the DRA's Claude session.
- `d3e1dd6` DRAs get a per-wake-up credential and a DRA API (`/api/dra/...`) to list tasks/runs, read run output, and create/update/close tasks; created tasks always carry the DRA's domain label.
- `042dd8d` Locked-down DRA profile (`container { profile = "dra" }`): read-only project, own image, and an enforced network allowlist via an egress sidecar on a Docker `--internal` network.
- `9938ea3` Adds `cloche dra list` and `.cloche/dras/<name>/charter.md`; `cloche validate` checks DRA names and charters.
- `40085c2` Adds the `saga-judge` module with a judge agent that settles questions an existing ruling already decides.
- `e6dfed8` Signals are stored for 30 days and `signal_source` is validated (1–128 chars of letters, digits, `.`, `_`, `-`; otherwise 400).
- `4aa87c8` `beads-tasks` `list-tasks` hands out only tasks labelled `ready`; `create-task` accepts `signal_source`/`signal_key`.
- `42d8d6a` Adds built-in signal sources: the daemon signals repeated task failure, and a `check-main` timer workflow runs the suite against `main` and posts an urgent `ci-main` signal on red.
- `b5f4b88` Adds `[orchestration] emergency` and `emergency_overflow`: urgent tasks (priority 0 or `urgent` label) can launch above `concurrency`; list-tasks entries gain `priority` and `labels`.
- `20bb9f3` Signal intake requires a per-project bearer token; `cloche signals token [--rotate]` shows or rotates it.
- `5aca8d1` Adds `create-task` and `update-task` to the `beads-tasks`/`github-tasks` modules and the `cloche tasks create|update|find` CLI.
- `6807d37` The `develop` workflow gains a `review` step (up to 90m) before update-docs; findings route back to `fix` through `review_findings_path`.
- `a57e496` Adds a daily usage budget cap: launches pause and in-flight runs are parked when it is hit; `cloche status` shows a `Budget:` line and "Needs you" a `budget` item.

### Fixes

- `25d6eb0` When a `qa` slot's workflow fails, `cloche questions` now reports the failing step, its last 20 lines of output and the log path instead of hiding the error; the API 404 body carries `failed_step`, `output_tail` and `log_path`.
- `fbb71cb` Phase-failure logging no longer swallows errors.
- `9bfa447` Poll steps now fire at their configured `interval` on their own timer instead of the orchestration loop's tick rate; `cloche validate` warns on intervals under 1s.
- `f6254b6` Adds the 1s poll-interval floor warning to the validator, with a fake-clock cadence test.
- `23bab9b` The `saga_qa_backend` stale-reference scan now checks tracked files only (`git grep`).
- `35e918c` Missing-marker recovery turn lists the step's declared results; an undeclared answer takes `fail` instead of aborting the run.
- `b964b08` Docs for the recovery-turn behaviour (duplicate of 35e918c).
- `616772a` `ask_user` over `/mcp` no longer times out at the client after ~60s: blocking calls reply as an SSE stream with 15s keepalives.
- `70c68a1` Docs for the `ask_user` SSE keepalive fix; also refreshes USAGE/workflows examples.
- `4675b17` Locked containers tell a lock-down failure from an agent exit by a dedicated exit code (97), so an agent's own non-zero exit is no longer reported as a lock-down failure.
- `ad2ed4a` The DRA image build context now includes `docs/init`.
- `55c82e9` Locked containers fail closed: if any root-side lock-down step fails, the agent is not started and the run fails with the lock-down error.
- `19dbb27` Agent image now includes `jq`, which module scripts need.
- `6cffa02` Agent output parsing no longer lets streamed text (e.g. opencode deltas) glue onto a `CLOCHE_RESULT` marker's result name.
- `ae4503b` Review fixes for the autonomous-loop tickets: signal handler runs are capped (8 concurrent, 30/hour per project and source, else 429); adds `cloche tasks find`.
- `048e4d4` Budget cap review fixes: usage read via `claude -p "/usage"`, fullest window used, unreadable usage never blocks launches and raises a `budget` item.
- `aee2c8c` `claim-task` keeps the attempt KV until outputs are read.

### UI/UX

- `6e39973` Console DAG highlights a step's outgoing edges on hover and click.
- `920da62` Console lays workflows out along the happy path, with retry loops drawn to the side.

### Internal

- `5d72a44` Self-review fix: handle swallowed unmarshal error, drop redundant check.
- `dc09d53` Adds BDD test plan for DRAs may set ready in their own domain.
- `266b15f` Self-review fix: make discarded Encode error explicit in test fake.
- `e36510b` Adds BDD test plan for qa phase failures hiding the underlying error.
- `83bb67a` Self-review fix: drop duplicate real-timer wrapper, fix stale comment.
- `4426e8a` Adds BDD test plan for poll interval cadence.
- `5429f20` Docs: saga read-answer includes selected option labels.
- `55e57a7` Self-review fix: handle swallowed json.Marshal error in selection test helper.
- `6384a14` Adds BDD test plan for saga read.sh selection answers.
- `d509812` Self-review fix: handle swallowed writeQuestions error.
- `2c24170` Self-review fix: drop dead field, handle swallowed read error.
- `0addb6e` Adds BDD test plan for saga read.sh real answer shape.
- `d33e54e` Self-review fix: extract duplicated git init/stage helper.
- `b8210d1` Self-review fix: extract duplicated git init/stage helper.
- `39a5f2b` Self-review fix: clean up scan scenario temp checkout.
- `e9e9884` Adds BDD test plan for dra_no_saga CLOCHE_SAGA_ADDR scan.
- `d00a6c8` Merge of main into a vertical branch.
- `d3b37ba` Adds BDD test plan for removing Saga from the DRA image and locked-container allowlist.
- `11828b2` Docs list the built-in generic `judge` workflow among built-in workflows.
- `220c8a6` Adds BDD test plan for built-in generic judge.
- `a3cf325` Corrects a stale stand-in note about DRA waits in USAGE docs.
- `80198d4` Self-review fix: document intentionally ignored wait-store read error.
- `83a46af` Adds BDD test plan for DRA waits.
- `2b13325` Self-review fix: handle temp dir cleanup error in stale-scan hook.
- `aaec46a` Self-review fix: handle temp dir cleanup error in stale-scan hook.
- `5a3be6e` Adds BDD test plan for saga_qa_backend stale-reference scan.
- `c9433f3` Self-review fix: surface grep errors in stale-reference step.
- `f159096` Self-review fix: surface grep errors in stale-reference step.
- `51ced6c` Adds BDD test plan for saga module qa backend.
- `08109a4` Self-review fix: remove unused recoveryWorld fields.
- `6f899e1` Self-review fix: remove unused recoveryWorld fields.
- `5d0e5b4` Self-review fix: handle swallowed errors, simplify cancel tracking, dedupe secret.
- `0a41b32` Adds the `vertical-bdd-test-plan` workflow run output (squash commit; test-plan scaffolding).
- `e7500a5` Self-review fix: use slices.Contains instead of hand-rolled helper.
- `aa247fb` Moves the recoveryPrompt test into the internal package so it compiles.
- `e0ba0e4` Adds BDD test plan for missing-marker recovery turn declared results.
- `d841189` Self-review fix: dedupe SSE writes, handle write/marshal errors.
- `97975b2` Self-review fix: remove no-op fakeClock scaffolding from mcp test.
- `fc02902` Adds BDD test plan for ask_user park-before-client-timeout bug.
- `90b4377` Self-review fix: handle swallowed ReadFile error in bindEnvCall test helper.
- `50db20b` Adds BDD test plan for group binds and bind settings.
- `eb6a065` Adds the Q&A backends design doc (pluggable question stores, group binds, DRA waits).
- `9470921` Intent scan state updated.
- `bf36e65` Intent scan state updated.
- `5f24920` Intent scan state updated.
- `b0d227a` Intent scan state updated.
- `68a9976` Intent scan state updated.
- `80d176c` Removes the dashboard token auth added earlier in this range, so there is no net change since v3.27.0; docs now say the dashboard listener is unauthenticated and should be bound to loopback.
- `a9993a6` Intent scan state updated.
- `6e580ed` Intent scan state updated.
- `b0fe66c` Intent scan state updated.
- `bc87c57` Intent scan state updated.
- `8e32919` Intent scan state updated.
- `b4854a5` Intent scan state updated.
- `cae6ee6` Adds dashboard token auth (removed again by 80d176c; no net effect).
- `9064769` Intent scan state updated.
- `026005f` Intent scan state updated.
- `5f9f343` Intent scan state updated.
- `7a0f8eb` Intent scan state updated.
- `7cd2189` Intent scan state updated.
- `45ebadf` Intent scan state updated.
- `a8af60e` Intent scan state updated.
- `3380b92` Intent scan state updated.
- `729fdd8` Intent scan state updated.
- `bcfb8b4` Adds a spike doc on reading the Claude usage allowance programmatically.
- `927d779` Docs: autonomous loop design rulings.
- `6a924cb` Docs: autonomous loop design review fixes and open questions.
- `12cfc5b` Docs: autonomous loop design.

## v3.27.0 — 2026-11-09

### Features

- `a24476b` Added `*.merge.<ext>` config overrides (JSON, YAML, TOML) merged into the project file via JSON Merge Patch, with staging on the host, fatal errors on parse/conflict/unsupported extension, `cloche validate` support, and fatal handling of failed overrides copies.

### Fixes

- `39e5524` Override files copied into the container are tracked in a manifest and no longer appear in result branches.

### Internal

- `c3bf0fe` Added the override merge and override leak fix design doc under `docs/plans/`.
- `bbe95dc` Added a "Passing data" page to the guide and renumbered the following guide pages.
- `5a55e16` Rewrote the guide's introduction ("What Cloche is") and expanded the steps, workflows, DSL and tasks pages.

## v3.26.1 — 2026-11-04

### Breaking

- `9fd1580` Tasks choose the repos in their containers via a `repos` field on list-tasks JSONL or `cloche run --repos`; the list is stored on the attempt and inherited by resumed attempts. The workflow `repos` field is now ignored with a warning. Migration: remove `repos` from workflows and supply it per task or run.

### Features

- `fb8dc19` Record each step's input (new `step_inputs` table, `StepInput` message on the agent stream, `GetStepInputs` RPC) and show it in the console and `cloche status --input`.
- `e1f619d` Leave a container's undeclared repos out of its workspace copy (union of repos declared by workflows sharing the container id). Superseded by `9fd1580` in this release.
- `5052456` Add the Cloche guide under `docs/guide/`.
- `d3fdb5c` Allocate attempt IDs from a counter, back at 4 characters.
- `263be82` Parse module manifests and extend the DSL with module support (`internal/module`, parser and token changes).
- `97b1b76` Parse file-level `bind` statements and record each workflow's source file; `validate`, `workflow` and `intent` commands updated.
- `6473646` Move this project's task scripts into vendored `beads-tasks` and `github-tasks` modules, bound via `project.cloche`.
- `0ea7577` Bind the task-tracker phases (`list-tasks`, `claim-task`, `close-task`, `release-task`) to modules in the host runner and loop.
- `fd03f09` Resolve module bindings at runtime for container workflows.
- `30307a5` Make module runtime paths available to generic and prompt agent steps.
- `8350886` `cloche validate` and `cloche doctor` check a module's required binaries and credentials.
- `dae21f8` Add `cloche module` subcommand (add and manage modules) with completion and help.

### Fixes

- `1af630d` Leaving the root out of a run no longer switches its files' source.
- `757aa90` Stop attempt ID collisions orphaning tasks as pending.
- `cffe755` Docker: copy each repo's git objects after its refs.
- `1e6b33f` A run stopped on request no longer halts a `stop_on_error` loop.
- `5a34978` Docker: parse the base image from `FROM` instructions only.
- `f7775e9` Docker: rebuild a project image that has no base digest label.
- `556c37b` Spill an oversized agent output line to a file and pass its path.
- `9915f80` Route a step's execution error through its timeout or fail wire.
- `5698a6c` Host: reset a step log offset when the log is rewritten shorter.
- `ec5e527` Docker: skip files that vanish while copying the project into a container.
- `22bec49` Add a `.dockerignore` allowlist, shrinking the image build context from about 4.7 GB.
- `81957e9` Intent: scan a root-path repo once; repair steps in host sub-workflows see the validator report.
- `d6b6171` Worktree removal fix in the gRPC executor/server, with a test (uncertain — please review).
- `3b167a5` Poll coordinator slot accounting change in the host loop and executor (uncertain — please review).

### UI/UX

- `23336a1` Web UI: use the cloche logo as the favicon.

### Internal

- `861e5cd` Modules design doc: structural contracts, scoped binds, vendored git modules.
- `b4d49cc` Add an intent test in the gRPC adapter.
- `a38d180` Add notes to the intent A/B pilot spike README.
- `e7f674f` Auto-generated develop squash commit with no file changes (uncertain — please review).
- `8e63296` Auto-generated develop squash commit with no file changes (uncertain — please review).
- `5c26c41` Intent scan state update.
- `850ee77` Intent scan state update.
- `9ca0a46` Intent scan state update.
- `bf23044` Intent scan state and `domains.yaml` update.
- `ac63457` Intent scan state update.
- `1cdf6b1` Intent scan state update.
- `ef38488` Intent scan state update.
- `b9bfa4d` Intent scan state update.
- `b3e6cc0` Intent scan state and `domains.yaml` update.

## v3.25.3 — 2026-10-07

### Breaking

- `ed9aa32` Autonomous containers get a `settings.json` reduced to auth/env keys and every agent step records its exact prompt. Migration: agent steps that depended on host Claude Code hooks, model, permissions or plugins must carry those through the step prompt instead.

### Features

- `8f6e6d7` Intent requirements are scoped to repositories; scans run one pass per repo via a new `intent-scan-repo` sub-workflow and `next-pass` step; `cloche intent list --repo/--global` and `intent add --repo` added.
- `1af0fed` Added `cloche project purge` (new gRPC endpoint and SQLite purge) and a console "Remove project…" action.
- `bd9f944` `cloche validate`/`doctor` report misplaced config keys; `scan_after_tasks` is re-read per scan trigger.

### Fixes

- `0ac2813` Result markers are detected anywhere in the output, not only at the start of a line; last marker wins.
- `8647a01` `cloche stop` cancels loop-dispatched runs via a per-attempt cancel func.
- `c91ec59` Extraction lands deliberate deletions and restores `.clocheignore`'d tracked files.
- `3f8664b` Extraction reads agent commits as root with `safe.directory=*`.
- `b7f6360` Extraction reuses the base SHA the extract worktree was branched from.
- `41d294a` `merge-to-base.sh` resolves stash-pop conflicts instead of orphaning the stash.
- `a237133` Console shows a host run's live container instead of "(removed)".
- `16b6522` Console log viewer scrolls horizontally when wrap is off.
- `b460a2d` Intent index stops rewriting a fresh index and writes a self-ignoring `.gitignore`.
- `7ee6d6a` Intent scan never leaves `.cloche/intent` or the intent index dirty (shared commit step, abort-cleanup step, lock retry).
- `6402b19` Intent scan condenses previous-step transcripts and verifies reconcile output.
- `681b0b8` Intent scan hands off domains as CSV; injection degrades instead of failing.
- `f701eb1` Intent-scan extract and reconcile hand off CSV; validation scripts and repair steps fix the format.

### Internal

- `fa0f223` Docs: intent-scan step list for the CSV hand-off / check / repair pattern.
- `3394b98` Pilot writeup: haiku-test ticket follow-up findings.
- `35cc26f` intent-ab: x6 replications complete — final evaluation.
- `50a369e` intent-ab: per-merge SC3 trace across all ten verified runs.
- `098a7d4` intent-ab: x6 rep 2 results and per-commit SC3 trace.
- `bf36acb` intent-ab: x6 rep 1 results.
- `579c9db` intent-ab: x6 smoke test record.
- `7a6367a` intent-ab protocol: record x6 overlay commit and isolation fixes.
- `3de53d8` intent-ab harness: pin Claude Code 2.1.281; pre-register x6 hypothesis.
- `63a2bdd` intent-ab: x5 complete — results and next steps.
- `255558c` intent-ab: x5 extractor audits for arm B.
- `da7fc42` intent-ab: x5 rep 2 results.
- `d3fbadd` intent-ab: x5 rep 1 results.
- `2ed3036` intent-ab protocol: record seed-v2.1.
- `d34b866` intent-ab seed-v2.1: make ordering comparisons, fresh block scope and D2 depth explicit.
- `adf7780` intent-ab harness: inline task text into implement.md; judge hands off CSV.
- `cca754f` intent-ab: mechanism validation — two of four arm-B runs had no injection.
- `6a5c61d` intent-ab arm_driver: abort an arm whose intent store cannot be resolved.
- `0485f15` intent-ab: seed-v3 design proposal.
- `834dd14` intent-ab overlays: comment-free files, overlay folded into seed commit.
- `599d866` intent-ab: final replications results doc.
- `e5a400a` intent-ab: replications results doc draft.
- `2cbe6c1` intent-ab audit: fix SC5 false negative and SC7 false positive.
- `944ea1b` intent-ab: extractor audit eval.
- `fee2ca2` intent-ab protocol: record overlay/driver 0ce2f0d3.
- `0ce2f0d` intent-ab overlay: write per-task `prompt.txt`.
- `7d9206e` intent-ab arm_driver/monitors: only conventional failure results count as step failures.
- `0057e94` intent-ab protocol: record arm overlay/driver commit.
- `dca839e` intent-ab overlay: test step gates develop.
- `7a886a4` intent-ab arm_driver: drain in-flight runs before stopping the loop.
- `0191442` intent-ab protocol: record seed-v2 as frozen seed.
- `1578d3d` intent-ab: seed-v2, Haiku overlays, replication driver.

## v3.24.18 — 2026-09-20

### Fixes

- `c26df00` Fixed the web console's global keyboard shortcuts firing on Cmd/Ctrl/Alt-modified keystrokes (e.g. Cmd+C, Ctrl+R), hijacking the browser's own copy/reload/etc.; shortcuts now only fire on bare keys or Shift chords.
- `5c5b88f` Fixed the task stack's Running row and the task-detail facts row showing elapsed time accumulated across a task's whole retry history; both now show time scoped to the current retry (the run's own start, its most recently re-dispatched child run, or the currently executing step, whichever is latest), with the cumulative total moved to a tooltip.
- `b85bf97` Fixed a failed Docker image build silently letting the container-start step proceed (surfacing only a generic "image not found" error); a build failure now aborts the attempt immediately with the last lines of `docker build` output in the error, and a build's output — success or failure — is streamed live into the run's log as a new `image-build` step, persisted to `.cloche/logs/<task>/<attempt>/image-build.log` and viewable via `cloche logs --step image-build` or the dashboard's step output view.
- `a9338a6` Fixed the web console's live log stream to resume from a reconnect by sequence number instead of risking a silently incomplete replay (falling back to a `reset` event and a full replay only when the gap exceeds retained history), capped the daemon's per-run retained log history and the client's in-memory buffer to bound memory on long-running tasks, truncated any single log line over 4000 characters behind a "show more" toggle, and paused the console's polling/streaming while its browser tab is hidden.

### Internal

- `5133fd3` Routine intent scan bookkeeping commit extracting two new requirements (req-16b9 on the keyboard-shortcut modifier guard, req-710e on multi-repo task attribution) and superseding req-8f31 with req-a21c on task-stack group visibility; no application code changes.
- `9503da4` Routine intent scan bookkeeping commit extracting one new requirement (req-ca41, on the running-task elapsed-time convention) and updating scan-state cursors; no application code changes.
- `25d4733` Routine intent scan bookkeeping commit updating `.cloche/intent/scan-state.yaml` cursors; no application code changes.

## v3.24.14 — 2026-09-18

### Fixes

- `537715c` Fixed the web console's repo sub-tab attribution: a host workflow run that touches multiple repositories, or declares none of its own, previously always fell back to "all repos" only; run attribution now unions the workflow's declared repo(s), a step's `repository` pin, repos a container sub-workflow actually extracted results into, and — for `cloche run` invoked from inside a `[[repositories]]` sub-repo path — the matched repo, with existing rows backfilled on daemon startup and unattributed runs counted separately rather than silently disappearing from a named sub-tab.

### UI/UX

- `f99ec48` The web console's Workflows/Requirements/Containers overlay panel no longer caps out at a fixed 1100px width; it now scales with the viewport (minus a constant gutter) so it uses the available space on wide screens.
- `b31bb24` Renamed the web console's "Views ▾" menu to "Tools ▾" and fixed it (and the idle-projects "More" menu) to open flush under their own trigger button instead of being anchored to the edge of the whole tab bar.

### Internal

- `383ea54` Routine `intent scan` bookkeeping commit updating `.cloche/intent/scan-state.yaml` cursors; no application code changes.
- `0e3a497` Added a research spike doc (`docs/plans/spikes/2026-09-17-intent-ab-pilot/`) recording an A/B pilot comparing intent-continuity arms; docs/data only, no application code changes.

## v3.24.11 — 2026-09-17

### Features

- `74e57ce` The task stack's "Running" group now always stays visible (showing a "0" count when empty), and the "Done" group's header can be clicked (or toggled with Enter/Space) to collapse its rows; the collapsed state persists in `localStorage` and survives poll re-renders.
- `852e54c` Added a density toggle to the console foot bar (also bound to the `d` key) that switches between "Comfortable" (default) and "Compact" spacing/font size, persisted in `localStorage`.

### Fixes

- `9c27a5c` Fixed duration/elapsed formatting overflowing to values like `2065h12m` for long-running poll tasks; the CLI and web dashboard now share one `internal/durationfmt` package that rolls hours into days past 24h and drops to days-only past 7 days.
- `d11f751` Fixed the console log pane's step-scope filter to match on `(run_id, step_name)` instead of step name alone, so a step name shared between a host run and a container run it dispatched no longer shows the wrong lines; scoping is now a live filter over the streaming log with an archive fetch only as a fallback, and a running step with no output yet shows a "waiting" placeholder instead of briefly flashing "no output".

### UI/UX

- `6ce98c6` Task stack rows now show the current step on its own line instead of crowding it into the elapsed-time line, and the task id is no longer truncated with an ellipsis.
- `bbeec47` The task detail "Facts row" is capped at two rows (a "run"/"attempt" row and a "status" row) regardless of how many facts a run has, and the step strip now highlights a single "focal" segment (the running step, or the first failed one) instead of showing every segment's dot and duration at once.
- `f4a77f0` The console header's Workflows/Requirements/Containers/Ledger buttons are consolidated behind a single "Views ▾" menu (their `w`/`i`/`c`/`l` shortcuts still open each view directly); the daemon version moved from the header into the foot bar.
- `5dac136` The console log pane now inserts a date divider between lines from different days, renders `step_started` status lines as section breaks instead of ordinary lines, and shows local time-of-day in the line prefix with the full timestamp available via tooltip.
- `8bec8aa` Task stack rows omit the title line when it's identical to the task id, and drop the redundant "succeeded" status word for a succeeded "Done" row since the dot color and group heading already say it.

### Internal

- `d3e7ffc` Introduced a shared four-step CSS font-size scale (`--fs-xs/sm/md/lg`) used throughout the console stylesheet, and adjusted the `--tx2` secondary text color.
- `48eada6` Routine `intent scan` bookkeeping commit updating `.cloche/intent/scan-state.yaml` cursors; no application code changes.
- `3d8a4c0` Routine `intent scan` bookkeeping commit extracting one new requirement (`req-9205`, on the shared duration formatter) and updating scan-state cursors; no application code changes.

## v3.24.0 — 2026-09-16

### Breaking

- `3a6f033` Removed the dashboard's `GET /api/runs`, `GET /api/projects/{name}/runs`, and `GET /api/failed-tasks` endpoints and their server-side grouping/filtering logic, now superseded by the task-stack API. Migration: switch any integration to `GET /api/projects/{slug}/tasks/stack` and the related task-stack/activity endpoints.

### Features

- `a2f61d0` Web console task stack can now be scoped to a single repository within a multi-repo project via a new sub-tab row, with per-repo running/needs-you badges and `/{project}/{repo}/{task}` routes.
- `adcd377` Intent scan's `collect-sources` step now collects docs, commits, and run history from every configured `[[repositories]]` entry, not just the project root, with independent per-repo cursors; `cloche intent scan` now blocks until the run finishes and prints a per-repo summary.
- `bdfe9f8` Web dashboard gains a "System" tab grouping tasks/runs with no owning project, which were previously invisible in the console.
- `819ba39` Task stack's "Done" group is now a fully paginated history of completed tasks (newest first, `page_size` query param) instead of only showing today's; the JSON field is renamed `done_today` to `done`.
- `41634bb` Task detail log pane gains step-scoped navigation: `[`/`]` jump to the previous/next step, including child-run steps; attempt switching moves to `Shift+[`/`Shift+]`.

### Fixes

- `9df0db0` Fixed the burn-rate display reading `0` while a step was still running; token usage now streams incrementally from the agent's output as a step executes, and usage queries window by step start time rather than completion time. In-flight totals are now marked with a `~` prefix in `cloche status`/`cloche get usage` and the web console.
- `a800852` Fixed `cloche intent apply-reconcile` failing when a reconcile agent had nothing to write because `extract` found zero candidates (now a no-op success via a new `--candidates-file` flag), while still failing closed if candidates existed but `reconcile.json` was never written. Host workflow runs that fail via a declared wire now record which step failed instead of leaving the error message blank.
- `97ef9ea` Fixed multi-repo intent scan attribution: sources collected from a `[[repositories]]` sub-repo are now correctly repo-tagged end-to-end, the dashboard's commit-diff links resolve against the correct sub-repo working tree, and per-repo scan-state cursors auto-migrate from the old format. `cloche intent scan` no longer aborts when `.cloche/config.toml` is missing.
- `3b8e8c6` Fixed `cloche intent scan --full` being a documented no-op; it now actually forces a full re-scan, resetting `collect-sources` cursors and forcing `discover-domains` to do a full survey, without discarding existing requirements.
- `4a2f2b3` Fixed runs waiting at a `poll` step being excluded from project health, active-run counts, and the task stack's "Running" group; a waiting run now shows a "waiting · poll `<step>` · last poll `<n>` ago" annotation.
- `35d543d` Fixed the Workflows view's tab strip dragging the whole DAG panel sideways when there were many tabs; tab bars now scroll independently and the active tab auto-scrolls into view.
- `9c64734` Fixed the ledger dashboard's prompt-revision backfill running inline, and shelling out to `git log`, on every page request; it now runs once as a resumable background sweep at daemon startup, with a `backfill_pending` flag so the UI can show partial data instead of blocking.
- `f8ffffa` Fixed the task detail step strip being squashed by the log pane below it on tasks with several steps.
- `6ed188b` Fixed the task stack's "Done today" boundary comparing against UTC midnight instead of the daemon's local midnight (uncertain — please review: this grouping was replaced later in this release by `819ba39`'s fully paginated "Done" history, so the fix's specific mechanism no longer applies to the final shipped behavior).

### UI/UX

- `6618a1d` Renamed the web console's "Intent" view/button to "Requirements" for clarity.
- `ae65282` Reordered the web console's workflow tabs to pin `list-tasks` and `main` first, and fixed the Container/Host location tabs sometimes showing the wrong one as active.
- `7b0eb5f` Task stack rail now hides the Needs you / Running / Queued groups entirely when empty, reappearing on the next poll; the Done group always stays visible.

### Internal

- `e99980e` Documented that `cloche intent scan --full` had no effect and that `collect-sources` didn't descend into `[[repositories]]` sub-repos — both addressed later in this release by `3b8e8c6` and `adcd377`.
- `7f2b055` Split the SQLite store's single connection into a dedicated write connection plus an 8-connection WAL read pool, so concurrent reads no longer queue behind each other or behind writes.
- `c21dd83` Eliminated N+1 query patterns in task/run listing (batched attempt and builtin-status lookups) and bounded the dashboard's task-stack queries to the visible window.
- `2513324` Replaced full-history run scans used for project health and loop-occupancy summaries with bounded, index-backed queries.
- `c728815` Added a design mockup comparing three UI approaches for grouping the console by repository; no shipped code.
- `807b25b` Added CLI regression tests for subcommand dispatch parsing; no behavior change.
- `01502b2` Added a startup migration creating secondary indexes on the daemon's core tables (runs, step_executions, attempts, log_files) to avoid full table scans on common lookups.
- `6014c14` Intent scan state refresh (cursor update, no new requirements).
- `ebe8530` Intent scan: created 5, superseded 0, merged 0, dropped 0 requirements.
- `c78f7ad` Intent scan: created 3, superseded 1, merged 8, dropped 0 requirements.
- `5aa33c9` Intent scan: created 2, superseded 0, merged 5, dropped 0 requirements.
- `824d0d1` Intent scan: created 2, superseded 0, merged 4, dropped 0 requirements.
- `2b8a626` Intent scan: created 3, superseded 0, merged 1, dropped 0 requirements; `domains.yaml` updated.
- `d9a286c` Intent scan: created 0, superseded 1, merged 3, dropped 0 requirements.
- `548cb5e` Intent scan: created 1, superseded 0, merged 0, dropped 0 requirements.
- `d3a8a49` Intent scan: state refresh, no requirement changes.
- `d94f381` Intent scan: created 3, superseded 0, merged 0, dropped 0 requirements.
- `346fbf0` Intent scan: created 1, superseded 0, merged 6, dropped 0 requirements.
- `d1ebe33` Intent scan: created 5, superseded 0, merged 0, dropped 0 requirements.
- `54b414b` Fixed the intent-ab research harness's wrapper to inline `DESIGN.md`, since one arm's agent returned empty content without it. Internal experiment tooling, not shipped in the product.
- `e058f65` Fixed the intent-ab research harness's pilot-mode task unclaim so the loop survives step failures. Internal experiment tooling, not shipped in the product.
- `ab02a7b` Increased the intent-ab research harness's wrapper timeout to 600s and made it catch socket timeouts gracefully. Internal experiment tooling, not shipped in the product.
- `3cd9a87` Armed the intent-ab research harness's arm driver against the real `bd` CLI and made it commit the overlay before dispatch. Internal experiment tooling, not shipped in the product.

## v3.23.0 — 2026-09-15

### Breaking

- `d35c42f` Renames the Go module path from `github.com/cloche-dev/cloche` to `github.com/swordsmanluke/cloche`, correcting `go.mod` and all internal imports to match the actual repository owner (`cloche-dev` was never a real org). Migration: any `go install github.com/cloche-dev/cloche/...` command or code importing the module must switch to `github.com/swordsmanluke/cloche`.

### Features

- `470c815` Adds a "commit" step to the built-in `intent-scan` workflow that stages and commits any changes under `.cloche/intent/` (scoped strictly to that path, retrying a few times on git index-lock contention), so a scan no longer leaves the working tree dirty for a human or a later merge step to clean up.

### Fixes

- `eee1ae2` Fixes a race in the in-container agent session where the daemon tearing down the gRPC stream for a step that just timed out could be misclassified as a transport error rather than a clean cancellation; also reworks the task detail facts row into a single instrument strip with attempt chips in place of a separate attempt-tabs row.

### UI/UX

- `a8a7d5a` Self-hosts the console's IBM Plex Mono/Sans fonts as vendored `.woff2` files and reworks the color palette and typography to match the reference console mock, removing the runtime dependency on Google Fonts.
- `57d05c4` Reworks the task detail step strip so a spawned child run's steps render inline (shaded and indented) immediately after their parent step, replacing the previous separate sub-row cluster.
- `a39aa43` Redesigns the task stack rows with a status dot, a two-line title, and a right-aligned elapsed/reason column, replacing the previous single-line title-plus-meta layout.
- `9ea3461` Reworks the console tab bar and daemon instruments strip (loop toggle, slot pips, burn rate, daemon version) into a flush bordered bar with a "Cloche" brand mark, and changes the idle-project overflow control to read "+N idle".
- `41a855f` Replaces the log pane's form-control toolbar with a flat status band (scope chip, type-filter chips, a click-to-toggle live/follow indicator, and a line count) and adds inline colorization of log line content for tool calls and pass/fail/warning keywords.
- `5e3161c` Adds keyboard shortcuts for following the live log (`f`) and releasing/closing the open needs-you task (`r`/`x`), replaces the foot bar's full keybinding list with a short set of hints contextual to the selected task's state, and makes the activity ticker pack several recent entries instead of showing only the latest one.

### Internal

- `b51d650` Vendors the "Console, restructured" reference design mock (`docs/design/console-restructured-mock.html`) as ground truth for this release's console-fidelity work.
- `fd33fbd` Updates the project's self-hosted documentation-audit workflow prompts to record a per-finding outcome (resolved / needs-code-change / not-resolved) and adds an escape hatch for findings where the code, not the doc, is actually wrong.
- `0d98172` Commits auto-generated `.cloche/intent/` output (13 new requirements, domain-map updates) from post-task intent scans run during this batch of work.
- `57d7754` Commits auto-generated `.cloche/intent/` output (one requirement superseded, `domains.yaml` updated) from a post-task intent scan.
- `f12222c` Corrects `docs/workflows.md` to state that a host-workflow script/poll step's working directory defaulting to the main git worktree is a default, not a guaranteed invariant.
- `07037c2` Corrects a code comment in `internal/intent/scan/builtin.go` that incorrectly claimed `CLOCHE_PROJECT_DIR` is the main git worktree for intent-scan runs; no behavior change.

## v3.22.0 — 2026-09-15

### Breaking

- `1dd72ee` Frames the `CLOCHE_RESULT` marker for agent steps with a per-step random nonce (`CLOCHE_RESULT:{{ $result_nonce }}:<name>`) so a stray mention of the literal marker string in an agent's own transcript can no longer be misclassified as the real terminal marker. Migration: custom `.cloche/prompts/*.md` templates or `agent_command` scripts that hardcode `CLOCHE_RESULT:<name>` must switch to `CLOCHE_RESULT:{{ $result_nonce }}:<name>` (or read `CLOCHE_RESULT_NONCE`).
- `718b5e4` Renames the intent-injection opt-out config key from `intent = "off"` to a typed boolean `intent_tracking = false`, and excludes opted-out steps' logs from intent collect-sources mining. This supersedes `5da99fb` (below) within this same release — `intent = "off"` never appeared in a published version, so no existing user file needs migration; use `intent_tracking = false` going forward.
- `793887b` Changes agent-step result classification so exiting 0 without ever emitting a `CLOCHE_RESULT` marker is now `fail` instead of `success`. Migration: custom `agent_command` scripts/agents relying on a bare `exit 0` for success must explicitly emit the marker.
- `44a06f1` Adds `is_builtin`/`user_initiated` tracking to runs and tasks, surfaced as a new TYPE column in `cloche list` and ORIGIN column in `cloche list --runs`. Migration: scripts parsing `cloche list`/`cloche list --runs` output by column position must account for the inserted columns.

### Features

- `ca1ff25` Ships the intent-scan pipeline: a host workflow (discover-domains → collect-sources → extract → reconcile → apply-reconcile), the `internal/intent/scan` package, `cloche intent collect-sources`/`apply-reconcile` plumbing subcommands, and orchestration-loop wiring to auto-trigger a scan after a task succeeds.
- `2c698e2` Adds the `cloche intent` CLI command family (`list`, `show`, `edit`, `disable`, `enable`, `add`, `preview`, `scan`) with shell-completion and help-text wiring.
- `5da99fb` Adds automatic prompt injection of a "## Standing project requirements" block for agent steps, plus a DSL opt-out keyword (renamed to `intent_tracking = false` by `718b5e4` later in this release).
- `ddcc9c6` Introduces a "built-in workflow" engine mechanism (Go-constructed workflows resolved after project `.cloche` discovery, overridable by a same-named project workflow) and makes intent-scan the first built-in, so extraction works in any project with no setup.
- `6837f35` Flips `intent.scan_after_tasks` default from false to true so new and existing projects get an automatic incremental intent-scan after each completed main task, and adds a per-project concurrency guard against duplicate enqueues.
- `4e81c1a` Adds an Intent panel to the web dashboard's Project Detail page: a requirements table with edit/enable/disable, a domain-map editor, and a "Scan now" button, backed by new `/api/projects/{name}/intent/...` endpoints.
- `0a3a0a3` Adds an in-process ONNX Runtime embedding adapter (tokenizer, mean-pooling, model download+cache) behind a `-tags onnx` build flag, plus an `intent.model` config key to select the embedding model.
- `63ffb3a` Replaces the multi-page web dashboard (Projects, Project Detail, Runs, Run Detail, Task Detail, Failed Open Tasks) with a single-page console: a project tab bar, a task stack (Needs you / Running / Queued / Done today), and a centre pane; old dashboard URLs redirect into the new routes for one release.
- `998ada0` Adds the web console's task detail pane: header/state actions, attempt tabs, a per-step strip with child-run inlining, and a full-width live/paginated log view.
- `5d39639` Adds a `GET /api/projects/{name}/tasks/stack` endpoint (needs-you / running / queued / done-today, with ETag support and cursor pagination) backing the console task stack.
- `7d8aeb3` Adds a per-project "Ledger" dashboard overlay showing pass-rate history, mean attempts/tokens to success, per-prompt-file outcome stats by git revision, and requirement-injection cross-references.
- `8c7aae0` Adds an activity-stream view to the web dashboard, plus new activity-log event kinds (`help_asked`, `help_answered`, `help_parked`, `help_resumed`).
- `9afb46c` Adds a "Containers" view to the web dashboard showing retained containers and their disk usage.
- `1e5f8ae` Adds a "parked" pane to the web console: when a run is parked awaiting a help-thread reply, the log pane is replaced by the thread transcript and a reply box.
- `040802e` Wires up a daemon-side attention cache computing and background-refreshing each project's "needs you" item set (parked help threads, stuck tasks, etc.), adds an `attention_count` gRPC field and a `GET .../attention` web endpoint, adds `attention.refresh_interval`/`max_parallel_refresh` config, and triggers an out-of-band refresh when a help thread is created or replied to.
- `ecc357c` Adds a "Needs you" attention set (`GetAttention` RPC, `cloche status` section, `[attention]` config block) surfacing parked runs, stale tracker claims, repeated task/workflow failures, and long-running polls.
- `66fde91` Extends the "Needs you" dashboard with actionable buttons (release claim, close-in-tracker via a new optional `close-task`/`cancel-task` host workflow contract, run-once, mute) and a compare-log view.
- `fb901c2` Adds orchestration-loop concurrency occupancy reporting: `GetLoopOccupancy`/`ListLoopOccupancy` RPCs, a "Slots: `<busy>`/`<max>` busy · `<queued>` queued" line in `cloche status`/`cloche loop status`, and a matching web endpoint.
- `8191b4d` Broadens `cloche doctor` with project-scoped checks (config, workflow syntax, image build, agent-binary version) and `--project`/`--timeout` flags; adds `cloche init --ssh-key`/`--non-interactive`, `cloche logs --step`, `cloche set -f <file>`, `cloche project repos list`, and `cloche loop status`; also fixes `cloche list --state`/`--limit` being silently ignored, parked tasks/runs missing from `cloche status`, `--no-color` being rejected by `cloche threads`, and shell completion offering a nonexistent `--workflow` flag for `cloche run`.

### Fixes

- `dd930fe` Fixes the orchestration loop treating a run parked at a `poll` step as still occupying a concurrency slot, which could block other tasks from launching even under `MaxConcurrent: 1`; also adds a live "Polls" table to the web dashboard's Runs page.
- `009b7a5` Fixes agent steps being wrongly classified as failed when a long-running session did real work but dropped the trailing `CLOCHE_RESULT` marker after many turns; the adapter now issues one recovery turn asking for the marker before falling back to fail.
- `e0ad5d4` Fixes the non-streaming (host-path) agent execution branch classifying a step as failed when its `CLOCHE_RESULT` marker was embedded inside a stream-JSON `result` event's string field instead of on its own raw stdout line.
- `f643d20` Fixes web dashboard links 404ing for projects that share a directory basename by separating the display label from a new URL-safe slug used in all project links/API routes (with one release of backward compatibility for old bookmarked URLs); also adds a `cloche health --project <dir>` flag and makes `cloche tasks --project` accept a full directory path.
- `d5efda2` Fixes agent runs being marked failed with no explanation when a prompt step declares no `results` (e.g. `cloche init`'s scaffolded fix-tests/fix-merge/implement prompts), by appending a generic `CLOCHE_RESULT` marker-protocol reminder to the assembled prompt whenever nothing already mentions it.
- `7acbccc` Fixes container-startup detection treating a container that exited 0 between polls (a fast-finishing command) as a stuck/failed start.
- `54c32bd` Fixes web console overlays (help, activity, ledger, secondary view) rendering visible on load/close because their `display: flex` rules beat the browser's default `[hidden]` styling.
- `db42ba5` Fixes the web dashboard silently failing to stay bound after a daemon restart (stale process holding the port): the daemon now retries binding with exponential backoff and reports web-listener health via `GetVersion`, surfaced by `cloche status`/`cloche health`; `make install` now waits for the old daemon to fully exit instead of a fixed 1s sleep.
- `6200c30` Frames host script-step `CLOCHE_RESULT` markers with a per-invocation nonce (`CLOCHE_RESULT_NONCE`) so a script's own output can't be mistaken for the real result marker, and fixes a bashism (`set -o pipefail`) in the intent-scan builtin scripts that failed under Ubuntu's default dash shell.
- `a1e98a2` Appends the required `CLOCHE_RESULT` marker instructions to 13 prompt files that lacked them, fixing container runs that started failing once exit-0-without-marker became a hard failure.
- `ec3da6f` Fixes `cloche status <task>` printing the wrong (project-wide) token total for every task instead of that task's own usage, and fixes token usage from steps inside nested host sub-workflows being silently dropped from `GetStatus`/`GetUsage`.
- `22c591b` Fixes agent (prompt) steps killed mid-flight (timeout, abort, container stop, park) leaving no LLM transcript on disk — output is now persisted line-by-line as it streams instead of only after the step completes.
- `54f4348` Fixes shell completion so project-local `.cloche/` workflow names always merge with (rather than being shadowed by) the daemon's built-ins, and makes the workflow-name completion test hermetic against a live daemon.
- `d8d7f25` Fixes the console tab bar collapsing every idle project into "More" when the current project has no live activity, and changes `GET /` to render the console shell directly instead of redirecting.
- `622d981` Fixes `workflow_name` dispatch steps whose target sub-workflow has long-running steps getting killed by an unrelated flat 30-minute default timeout instead of one derived from the target's own step timeouts; also adds a `cloche validate` warning when an explicit dispatch timeout is shorter than that derived sum.
- `b43e5a4` Fixes agent-name attribution for token usage: `agent_name` was read from the wrong config key so most workflows recorded no usage attribution; adds an `agent_name` field to the `TokenUsage` proto and a one-time SQLite backfill for previously unattributed rows.

### Internal

- `bfa5255` Commits an auto-generated update to `.cloche/intent/domains.yaml` and `scan-state.yaml` recording a post-task intent scan's results.
- `6efc370` Removes dead legacy web-dashboard handler code and CSS (old task-summary page and superseded API routes) and corrects `status`/`list` help text to match current task-oriented behavior.
- `feda0cd` Extends the intent-ab A/B experiment's `arm_driver` harness (contamination checks, metrics, overlay, seeding) and fixes a `.gitignore` rule that was dropping the harness's wrapper binary from git; also touches up unrelated `USAGE.md` wording.
- `4bb8fad` Hardens the intent-ab experiment's weak-model edit-applying harness against a model echoing the example path verbatim or inventing an unrelated file.
- `41e254c` Adds a stdlib-only Python `agent_command` wrapper (temperature/token clamping, chain-of-thought stripping) for driving a local model in the intent-ab experiment, plus its test harness.
- `46f22b2` Adds audit/judging tooling to the intent-continuity research experiment: automated drift-constraint and standing-constraint checkers plus a blinded-judge bundle preparation script for the toy "Bract" language eval harness, with fixtures and tests.
- `200789d` Commits auto-generated `.cloche/intent/` requirement files and a domain map produced by running the built-in intent scan on the Cloche repo itself.
- `941e3d8` Adds a corpus of sample programs plus a manifest and generator script for the intent-ab eval harness's toy "Bract" language.
- `9bb995b` Clarifies intent-embedder config documentation and adds seed task fixtures for the intent-ab experiment.
- `6079886` Adds a "seed" project (Bract interpreter, Dockerfile, develop/host workflows, task-management scripts) used as the target repo for the intent-ab eval harness; also touches up unrelated `USAGE.md` wording.
- `03b9518` Records bead ticket IDs (E1–E6) in the intent-ab experiment protocol doc.
- `f67966a` Updates the intent-ab experiment protocol doc to reflect that E1–E6 tickets were filed and artifacts live under `experiments/intent-ab/`, with E7–E8 staying manual.
- `d84725e` Drafts E1–E8 ticket descriptions for the Bract A/B intent-continuity experiment directly in the protocol doc, not yet filed in bead.
- `8637a92` Renames the internal A/B research experiment's toy subject language from "Sprout" to "Bract" (name-collision fix) and adds an anti-prior spec design plus a trap metric.
- `d385929` Adds a design doc for an A/B experiment protocol (intent tracking on/off) using a toy language and a weak local executor.
- `7e5a5b1` Updates CLAUDE.md's Intent Continuity description to reflect that scans are dormant until an automatic post-task trigger or manual `cloche intent scan`.
- `e175e01` Doc-only edit linking bead ticket IDs into the intent-builtin-migration design doc.
- `71c61de` Adds a design doc for migrating intent-scan into a built-in workflow.
- `2c70c8f` Adds a docs/intent.md user guide for the Intent Continuity feature and cross-links it from CLAUDE.md, docs/USAGE.md, docs/init/README.md, and docs/web-dashboard.md; also commits a batch of auto-generated `.cloche/intent/` requirement files from running the scan on this repo.
- `b3de6fb` Adds per-model similarity-floor and scoring/formatting logic to the intent-continuity retrieval engine — backend plumbing not yet exposed through any CLI/UI in this commit.
- `f3cedb5` Adds the embedding infrastructure for intent retrieval: an `Embedder` port with ollama/keyword adapters and a self-healing on-disk vector index — internal plumbing not yet wired to any CLI/DSL surface.
- `f90ed09` Adds a design doc for a reusable-modules proposal and lists the already-shipped `extract`/`complete` CLI subcommands in CLAUDE.md's architecture overview.
- `d48a745` Adds the `internal/intent` package's file-backed data layer: `Requirement`/`Domain` models with YAML-frontmatter parse/marshal, a `Store` for reading/writing `.cloche/intent/`, and scan-state cursor persistence.
- `f76daaf` Doc-only terminology fix in USAGE.md: renames "human step" to "poll step" in the `cloche status` output description.
- `0d39d19` Adds design docs for the intent-continuity feature and its retrieval spike, plus the spike's throwaway Go program and corpus/results fixtures.

## v3.20.2 — 2026-08-30

### Fixes

- `315d3f2` Host executor step logs are now partitioned per attempt (`.cloche/logs/<task>/<attempt>/`) instead of staged in a shared `<project>/.cloche/output/<step>.log` keyed only by step name; concurrent runs with same-named steps no longer interleave output, inherit prior runs' transcripts, or leak stale `CLOCHE_RESULT` markers into later `{previous_output}` prompts (cloche-1or8).

### Internal

- `4c68660` When an agent adapter's `OutputDir` is left unset but task and attempt IDs are present, it now derives the per-attempt logs directory automatically instead of falling back to the shared legacy layout; the in-container session and host executor still pin their output dirs explicitly.

## v3.20.1 — 2026-08-29

### Breaking

- `ef725cf` Removed the self-evolution system: the `internal/evolution` package, its daemon and gRPC wiring, the `EvolutionStore` port and SQLite implementation, and the `[evolution]` config block / `evolution_enabled` project-info field. The reserved proto field is never reused. Migration: remove `[evolution]` from `.cloche/config.toml`; existing databases keep their harmless `evolution_log` table.

### Features

- `412e059` `cloche init --new` now embeds the `docs/init/` tutorial series and writes it to `.cloche/docs/init/` in new project scaffolds, updating generated templates, next-steps output, and doctor/help text to reference the bundled paths.

### Fixes

- `166c40d` `cloche doctor`'s agent roundtrip check has been replaced with an agent-binary check (`cloche-agent --version` inside a container from the project image), fixing a check that always failed under the v3 stream-executor agent because it required `CLOCHE_ADDR`. The doctor epilogue also now distinguishes warnings from failures.

### Internal

- `1a7d908` Finished renaming "human" steps to "poll" steps throughout the codebase (domain types, SQLite store/table, host executor, engine, proto comments, docs, and the dogfood demo workflow); the on-disk `poll` DSL keyword and step config were unchanged, this only cleans up leftover internal naming, with a migration that preserves in-flight poll state.

## v3.19.8 — 2026-08-14

### Fixes

- `93371be` `cloche init --new` now commits the generated scaffold (`"Add cloche scaffold"`, skippable with `--no-commit`) after the LLM-fill and SSH-key phases, and `ContainerPool.SessionFor` now auto-builds the project's Docker image before starting a session — fixing two gaps that previously made a fresh project's first `cloche loop` run fail (invisible uncommitted scaffold, missing image).

## v3.19.7 — 2026-08-14

### Features

- `0f24868` Overhauled `cloche init --new`'s first-run scaffold: task tracking now bootstraps beads (`bd`) instead of `task_list.json`, `prepare-merge.py`'s hand-rolled worktree management is replaced by daemon-created branches consumed by new `merge.py`/`cleanup.py` scripts, a new `prepare-prompt.py` step passes task data explicitly via the KV store, `cloche doctor` gains a beads check, and six `docs/init/` tutorials were added and cross-linked from README, USAGE, and init's next-steps output.

### Fixes

- `f3b52d4` Fixed three issues surfaced by a fresh project's first loop run: the docker root chown+gosu ownership wrapper now also applies to session-mode `cloche-agent` invocations, `cloche list` gained a working `--issue`/`-i` filter, and `cloche list` now truncates titles/errors by rune instead of by byte to avoid emitting invalid UTF-8.

## v3.19.6 — 2026-08-11

### Breaking

- `b136142` Container seeding and result extraction now honor a workflow's `repos = [...]` declaration instead of always including every configured repository; workflows sharing a `container.id` get the union of their declared repos, and a latent bug where narrowing repos could corrupt the shared config for later readers is also fixed. Migration: ensure every `repos` declaration lists all repositories the workflow needs, since unlisted ones are no longer copied into the container.

### Fixes

- `c85c89b` Fixes the `.cloche/runs/<run-id>` bind mount to source from the live project directory instead of the (temporary, already-deleted) container seed snapshot, which had caused every containerized agent step to abort with a missing prompt since v3.19.0.

### Internal

- `8447f52` Updates the run-isolation architecture docs and diagrams to describe the container snapshot mechanism as a `git clone` (not `git archive`) and bumps the documented version range to v3.19.0.
- `2077077` Documents the `cloneAt` and `childRepoSeeds` snapshot-materialization helpers, including their skip/error behavior for missing or non-git nested repos, in the run-isolation architecture doc.
- `81687b5` Adds a source line-number reference and a historical note (bare-archive bug fixed in v3.18.10, nested repos added in v3.18.9) to the run-isolation architecture doc.
- `d32263a` Rewrites the run-isolation architecture and index docs to describe the git-clone-based snapshot approach (replacing the earlier git-archive description) and updates referenced source line numbers and version ranges.

## v3.19.0 — 2026-07-18

### Breaking

- `76162c9` The workflow step result name `parked` is now reserved, like `done`/`abort`: `Workflow.Validate` rejects any step that declares or wires it. Produced by the new help-channel park mechanism when a `clo ask` / `ask_user` call goes unanswered past `park_after`. Migration: rename any step result literally named `parked` in your `.cloche` files. (Also introduces the park mechanism itself — see Features.)

### Features

- `7e0a364` Add the help-channel foundation: the `ask_user` MCP tool and `clo ask` CLI open (or continue) a help thread and block for a human reply; the new `cloche threads [list|show|reply]` command lists, inspects, and answers threads; `cloche status`/`cloche list` surface an open thread as `Pending question: ...`. Adds `internal/mcpauth` token handling for MCP tool auth. ([design](docs/plans/2026-07-17-help-channel-design.md))
- `76162c9` Implement help-channel parking: an unanswered `clo ask`/`ask_user` call now commits and stops the run's container after `park_after` (default 5m) instead of blocking forever; replying via `cloche threads reply` automatically resumes the run. Adds `--no-park` to `clo ask` to opt a step out of parking. `cloche status`/`cloche list` show parked runs as `parked — awaiting reply: ...`. ([design](docs/plans/2026-07-17-help-channel-design.md))
- `9bad3a1` Add Slack as a help-channel integration: `[[help.channel]]` daemon-config tables (`type = "slack"`, bot/app token env vars, optional `channel_map` to route per-project) deliver `ask_user`/`clo ask` questions to Slack in addition to `cloche threads`. A channel that fails to initialize logs a warning and is skipped rather than failing daemon startup. ([design](docs/plans/2026-07-17-help-channel-design.md))
- `2935529` `cloche shutdown --restart` and daemon relaunches now redirect the new daemon process's stdout/stderr to `~/.config/cloche/cloched.log` (override with `CLOCHE_LOG`) instead of discarding them; `cloched` logs the configured log path on startup and `cloche shutdown` (initial launch) prints it.

### Fixes

- `0eac0a2` Clean container snapshots (used to seed a container from a pinned git state mid-host-workflow) are now produced via a local `git clone` instead of `git archive`, so the snapshot retains `.git` — workflow steps that run git inside the container (e.g. committing a report) no longer fail with `fatal: not a git repository`. The snapshot also checks out the branch that was active at capture time instead of a detached HEAD.
- `b9ac04a` Clean container snapshots now include nested `[[repositories]]` checkouts (resolved from project config and materialized at their own pinned commit), fixing workflows that `cd` into a gitignored nested repo (e.g. `repos/anarkana`) failing with "can't cd to" after the container is seeded from a snapshot that omitted it.
- `a3ad217` Extend the clean-snapshot isolation protection to container sub-workflows dispatched mid-run by a host workflow (`DaemonExecutor.executeContainerStep`), which previously seeded from the live, possibly-mid-checkout project tree; the seed git state (and nested-repo state) is now captured before any host step runs, mirroring the protection already applied to top-level runs. ([docs](docs/run-isolation/architecture.md))

### Internal

- `64167e9` Filter epics out of `.cloche/scripts/ready-tasks.sh` dispatch so an open epic issue is no longer claimed and run as if it were a leaf task; adds the help-channel design doc the phase tickets reference.

## v3.18.3 — 2026-07-14

### Breaking

- `aa1ca01` `cloche loop once` no longer blocks until the launched run completes. The old implementation waited for a new run to reach a terminal state on the CLI's 30s command context, so any task longer than 30s killed the wait with a context-deadline error and could leave the loop running while the CLI wrongly reported it stopped. Once mode is now driven by the daemon (`EnableLoopRequest.once`): it launches at most one task then stops itself, and the CLI only watches briefly to report whether a task was launched (exit 0) or nothing was assignable (exit 1). Migration: use `cloche poll` or `cloche list` to track the launched run's outcome instead of relying on `cloche loop once`'s exit code for success/failure.

## v3.18.2 — 2026-07-01

### Breaking

- `e663576` DSL: workflow blocks require bare identifiers (`workflow name {` instead of `workflow "name" {`). Migration: remove quotes from the workflow name in all `.cloche` files; `workflow_name = "..."` step fields are unaffected.
- `0631f26` Re-applies the above DSL identifier change on main after it had been on a merged feature branch.
- `4f5ec20` Re-applies the DSL identifier change a second time after a vertical-layer squash commit (`5e3fccd`) accidentally reverted it; also re-patches `.cloche` scaffold files, all test fixtures, and examples.

### Features

- `389bfda` Add `token-limit` config key to DSL and domain layer (L1): parser support, domain validation, implicit `token-limit → abort` wires on every step, workflow-level shorthand wire, and `docs/workflows.md` reference section.
- `835e557` Token-limit L2: engine enforcement for per-step output-token ceilings and cumulative workflow ceiling; `token-limit = 0` short-circuit aborts without invoking the executor; defaults 500 000/step and 2 000 000/workflow; `-1` disables.
- `b7622b2` Loop resume gate L1: add `QuiesceRuns` gRPC RPC to the proto and a stub server handler; wire `cloche loop quiesce` subcommand and `--quiesce` flag on `cloche loop stop` to the new RPC.
- `5a24b73` Loop resume gate L2: implement `QuiesceRuns` RPC to mark resumable runs as parked in the SQLite store; `cloche loop status` reports the parked count; BDD step definitions implemented.
- `a20cbbb` Rename operator surface from `cloche loop quiesce` / `--quiesce` to `cloche loop stop --hard`; help text, shell completion, and BDD scenarios updated; the underlying `QuiesceRuns` gRPC wire is unchanged.
- `550201f` Resume rebuild infrastructure: tar-stream workspace snapshot capture/inject helpers (`internal/adapters/grpc/snapshot.go`), design doc, and Docker pool `CommitForResume` helper.
- `d74ceb9` Resume rebuild: `--no-rebuild` / `--clean` flags on `cloche resume`; server-side rebuild fork that defaults to rebuilding the container fresh and re-applying the latest workspace snapshot; `ensureResumeImage` hook for runtimes that support image rebuilding.
- `5e3fccd` Vertical workflow: add design-preparation phase (Phase 0.5) with scripts (`vertical-prepare-design-branch.sh`, `vertical-open-design-pr.sh`, `vertical-record-design.sh`) and stub prompts for design doc authoring, PR open/review, and feedback addressing; also extends `.cloche/vertical.cloche` and removes the legacy PR-gate steps from implementation layers. Note: this commit also accidentally reverted the DSL identifier change (fixed by `4f5ec20`).
- `546a93a` Vertical workflow: expand and refine the design-prep prompts (`vertical-write-design.md`, `vertical-address-design-feedback.md`, `vertical-check-design-needed.md`) and scripts (`vertical-finalize.sh`, `vertical-open-design-pr.sh`); implement `vertical_design_prep_test.go` BDD step definitions.
- `c61eef4` BDD scenarios self-register via `func init() { registerScenarios(...) }` into a package-level registry; `TestMain` iterates the registry instead of a hardcoded list, so concurrent feature branches no longer conflict on the same line.

### Fixes

- `34e44f5` Containers are now seeded from a `git archive` snapshot at baseSHA rather than the live working tree, preventing host-workflow branch checkouts from corrupting subsequent container seeds and causing `finalize` to write stale state back to `main`.
- `317a722` Fix `token_limit.feature` DSL inline snippets to use bare identifier workflow names after the parser change in `0631f26`.
- `e68ad53` Fix three test failures introduced by the token-limit L1 layer (`389bfda`).

### UI/UX

- `8a5358f` Update GitHub repository URLs in `docs/INSTALL.md` and `docs/USAGE.md` from `swordsmanluke/cloche` to `cloche-dev/cloche` after the GitHub org rename.

### Internal

- `b7f431d` Add `docs/run-isolation/` guide: overview index, architecture walkthrough with implementation anchors, and D2 source + SVG diagrams for the per-run lifecycle and finalize flow.
- `428b1f1` Squash: vertical update-docs pass (`6hcr-vertical-update-docs`); documentation updates for recently-landed vertical workflow changes.
- `1ffd322` No-op squash placeholder (`6hcr-implement-vertical-layer`, second attempt); empty diff, no file changes.
- `89111e3` Add design docs `docs/plans/2026-05-28-run-state-step-view.md` and `docs/plans/2026-05-28-step-token-metrics.md`; expand `run_state_step_view_test.go` with L2 BDD stub step definitions.
- `9ba4db2` Add BDD test plan for the run-state per-step view design doc.
- `a532c9c` Add BDD test plan for the per-step token metrics design doc.
- `5e99727` Tests for workspace snapshot helpers, rebuild-mode predicate helpers (`modeUsesCommit`, `modeUsesSnapshot`, `shouldCaptureSnapshot`), and `parseResumeFlags` flag parsing.
- `c72ce8f` Update `docs/design/vertical-workflow.md`: document the drop-PR-gates and fail-stop-stuck-layers changes (more complete pass).
- `c92b72b` Update `docs/design/vertical-workflow.md`: document drop-PR-gates and fail-stop-stuck-layers changes (earlier pass).
- `2d43cea` Add BDD test plan for vertical workflow design-prep stage (Phase 0.5).
- `e999c53` Refactor `theTokenLimitDSLFileIsParsed` to use early returns for readability.
- `bb2c806` Extract `validateTokenLimit` helper to eliminate DRY violation identified in self-review.
- `ac42e25` Add BDD test plan for extract-base-SHA re-resolution feature (`features/extract_base_sha_reresolution.feature`); subsequently removed by `5e3fccd`.
- `b461e14` Merge pull request #36 (token-limit test plan branch into vertical stack).
- `33a092b` Squash: BDD test plan for token-limit config feature (`cavf-vertical-bdd-test-plan`).
- `2fc4cc6` Merge pull request #19 (vertical test-plan branch into main).
- `57d3f60` Add BDD test plan for token-limit config feature (`features/token_limit.feature`, `features/token_limit_test.go` stubs).
- `3ebdba3` Add BDD test plan for loop resume gate.
- `982a18e` Add BDD test plan for run-state per-step view design doc (earlier attempt, superseded by `9ba4db2`).
- `50c0f2c` Docs: vertical test-plan/docs phases are now idempotent on re-dispatch (more complete pass).
- `44e7664` Docs: vertical test-plan/docs phases idempotent on re-dispatch (earlier pass).
- `240be52` Docs: DSL identifier workflow names reference, step-token-metrics design, and `{{@ }}` fix notes (more complete pass).
- `111becd` Docs: DSL identifier workflow names, step-token-metrics design, `{{@ }}` fix (earlier pass).
- `e42286b` Docs: `token-limit` config key in DSL reference (`docs/workflows.md`) and usage guide.
- `65a9ffe` Docs: loop resume gate with `cloche loop quiesce` terminology (later superseded by `--hard` rename).
- `7ff70f0` Docs: loop resume gate (earlier pass).
- `08d6a37` Recovery: restore main to commit a131835 content (second stale-finalize reversion).
- `ebe9b2a` Recovery: restore main to commit a131835 (first stale-finalize reversion after a whole-tree corruption).
- `c6041a7` Version bump to 3.18.2.
- `a61e535` Version bump to 3.18.1.
- `ef5795d` Version bump to 3.18.0.
- `01291cf` Version bump to 3.17.0.

## v3.15.14 — 2026-05-21

### Fixes

- `6186e9a` `{{ $task_id }}` now resolves correctly in agent prompts inside host workflows; the host executor was assigning `adapter.RunID` but omitting `adapter.TaskID`, leaving the variable empty for any agent step in a host workflow.

## v3.15.13 — 2026-05-21

### Breaking

- `7c7139a` Prompt template directive bodies now resolve bare `$name` references (built-in or KV) instead of full `{{ $name }}` nested directives; `{{` and `}}` characters inside a body are literal and pass through to the shell or file path verbatim; the parser still depth-balances `{{`/`}}` to locate the true outer closing pair. Migration: replace any `{{ $var }}` inside `{{! }}` or `{{@ }}` bodies with bare `$var`. ([design](docs/plans/2026-05-18-prompt-templating-design.md))

## v3.15.12 — 2026-05-19

### Features

- Prompt files now support `{{ }}` template directives evaluated before the agent is invoked. Three forms: `{{ $name }}` (built-in variable or KV-store lookup), `{{! cmd }}` (sh -c; stdout substituted, stderr to step log, 30 s timeout, non-zero exit fails step), `{{@ path }}` (file contents substituted verbatim). Inner `{{ $var }}` references inside shell and file directives resolve before the outer directive executes. `$$` → `$` inside shell directives only. Unresolvable directives fail the step before the agent runs; error messages name the directive and cause. ([design](docs/plans/2026-05-18-prompt-templating-design.md))

### Internal

- Legacy `{task_description}` and `{previous_output}` placeholders now emit a per-step deprecation warning through the status writer; the substitution itself is unchanged.

## v3.15.10 — 2026-05-18

### Features

- `8aa5783` The streaming prompt adapter now supports opencode as a first-class agent command, parsing `--format json` events (text deltas, tool_use, step_finish) and extracting token usage.
- `45f6dde` Multi-repo extraction: container sub-workflows that declare `repos = [...]` now extract changes into per-repository worktrees and branches, with per-repo branch and path metadata written to the KV store. ([design](docs/plans/2026-04-14-cloche-extract-design.md))

### Fixes

- `2e5fb43` Container workflows now correctly propagate `container { agent_command = ... }` and `container { agent_args = ... }` into step config instead of silently falling back to Claude.

### Internal

- `d8a1f14` Extend godoc on `rollbackWorktrees` to document error handling.
- `c11a229` Update documentation references from `cloche run --workflow <name>` to `cloche run <name>` across README, USAGE, and design docs.

## v3.15.9 — 2026-05-16

### Fixes

- `7fa9315` Live log streaming and aggregation for nested host sub-workflow steps: `innerHostStatusHandler` now broadcasts inner step start/complete events to the parent run's log broadcaster so `cloche logs -f` reflects them in real time; `aggregateHostSubWorkflowLogs` concatenates per-step log files into a single `<step>.log` so the outer `full.log` receives them; `logstream.Writer.Append` writes pre-formatted log content without adding a `[script]` type wrapper; `hostStatusHandler.OnStepComplete` no longer re-broadcasts batch output for workflow steps (which was already streamed live by the inner handler or container `StepLog` messages), preventing duplicate lines.

## v3.15.7 — 2026-05-15

### Breaking

- `cf17793` The `default` field is removed from `[[repositories]]` config entries and from the `Repository` proto message (field 4 is now reserved to prevent future reuse); `cloche project repos list` column header changed from `FLAGS` to `URL`. Migration: remove `default = true` from `[[repositories]]` blocks in `.cloche/config.toml` — the field is silently ignored at parse time but has no effect; the implicit default repository is now the single declared entry when exactly one is configured.

### Features

- `5c08f33` New `skip` step config key accepted on any step type: a shell command run before the step with a 90 s timeout; exit 0 bypasses the step (routing via `success` or a `CLOCHE_RESULT:<wire>` marker on stdout), non-zero exits run the step normally; skip output is captured to `step.<name>.skip.log`; skipped steps appear as `skipped` in `cloche status`/`cloche list` and do not increment the `max_attempts` counter. ([design](docs/design/skip-scripts.md))
- `5eb58f8` Host-workflow agent steps now receive `CLOCHE_TASK_ID`, `CLOCHE_RUN_ID`, `CLOCHE_ATTEMPT_ID`, and `CLOCHE_PROJECT_DIR` as environment variables via the prompt adapter's new `ExtraEnv` field, enabling `cloche get`/`cloche set` from within host-workflow agent steps.
- `1fe0cd8` `cloche project` emits a `DEPRECATED:` warning with `[[repositories]]` migration instructions when no repository configuration is found in `config.toml`; `ListRepositories` auto-seeds a single entry (name = project directory basename, path = project root) on first access for projects with no stored repository rows.

### Fixes

- `893a00e` `GetProjectInfo` now uses `dsl.ParseAll` on every `.cloche` file and routes workflows to host or container by inspecting each workflow's `host {}` block; previously only `host.cloche` was parsed for host workflows and other files were always treated as container-workflow sources, causing misclassification for projects that define host workflows outside `host.cloche`.

### Internal

- `893a00e` Added `docs/design/skip-scripts.md` design document describing the skip-scripts feature (semantics, DSL, lifecycle, protocol, implementation surface).

## v3.15.1 — 2026-05-13

### Breaking

- `27d300a` Bot credential setup for the agent image changed from hard-required bare SSH key files to an optional `gituser.toml`-driven scheme (`name`/`email`/`ssh_key` fields); `make install` now creates an empty `.cloche/credentials/` placeholder so the build works on fresh clones. Migration: if you previously had `.cloche/credentials/id_ed25519` configured, create `.cloche/credentials/gituser.toml` referencing it (see `.cloche/setup-credentials.sh` for the full schema).

## v3.15.0 — 2026-05-13

### Features

- `45a71ff` / `2402097` / `714cac1` Adds the **Repository** primitive (cloche-em50). A project's `.cloche/config.toml` may now declare `[[repositories]]` entries with `name`, `path`, and `url` fields. Workflows declare which repos they consume via a top-level `repos = ["a", "b"]` field, and individual steps may pin a specific repo via `repository = "x"`. The proto's `Repository` message and `GetProjectInfoResponse.repositories` field expose the loaded set; `cloche project` renders a Repositories section, and `cloche project repos list` produces a machine-readable listing. The previously-prototyped top-level `repository "name" { }` DSL block was deliberately not shipped — repositories are declared only in `config.toml`. (Followup tickets: `cloche-yn27` to remove the `default` field in favor of a single-entry implicit default; `cloche-i6xn` to land the deprecation-warning and DB auto-seed BDD scenarios; `cloche-8m3c` to restore the SetContextKey 1KB cap.)
- `45b1238` (+ many follow-ups) Adds the **vertical development workflow** for layered feature delivery: `cloche run vertical` walks a feature task through BDD test-plan, layered implementation (each layer becomes its own PR), docs, and finalize phases. Each phase opens a PR the user must approve before the next phase begins. See `docs/design/vertical-workflow.md`.
- `c055b94` `verify-changes.sh` (used by `develop` and `vertical` workflows) now runs `go build ./...` after the changes check, so workflows fail fast on commits that don't compile.
- `05df2ec` Adds `[git]` config section with `name`, `email`, and `ssh_key` fields; exports `CLOCHE_GIT_AUTHOR_NAME`, `CLOCHE_GIT_AUTHOR_EMAIL`, and `CLOCHE_GIT_SSH_COMMAND` to host scripts and uses the resolved identity for extraction commits. ([design](docs/plans/2026-04-21-git-identity-design.md))
- `7128952` `cloche init` now prompts for SSH key setup interactively; adds `--non-interactive` flag to skip all prompts and `--ssh-key <path>` to write `ssh_key` into `.cloche/config.toml` non-interactively.
- `eea6192` `cloche init` SSH key setup now detects the project's GitHub remote origin and shows the direct deploy-key settings URL (`github.com/<owner>/<repo>/settings/keys`) when prompting for key generation.
- `b583c29` `cloche doctor` now verifies that the configured `[git] ssh_key` file exists and is readable, loading the merged global + project config; reports a warning (not a failure) when the file is missing.
- `e54c52f` New `cloche debug goroutines` and `cloche debug state` subcommands expose the running daemon's goroutine stacks, active run IDs, orchestration loops, and container session state; requires `cloched --debug-addr <addr>` or `CLOCHE_DEBUG=<addr>` or `[daemon] debug` in global config.

### Fixes

- `a5c63e3` When the outer workflow context is cancelled (e.g. via `cloche stop`), the engine now synthesizes a `fail` result for the active step and walks fail-branch wires (e.g. an `unclaim` step) before marking the run `cancelled`.
- `091673c` Broadcaster history is flushed to disk (as `full.log` and per-step logs) when a run is torn down, ensuring `cloche logs` returns output for runs that failed mid-execution with no on-disk log yet.
- `8152eef` Workflow-level `container { image = "..." }` is now read when dispatching a container sub-workflow via `workflow_name`, overriding the daemon default; also adds `child_branch` to the auto-seeded KV store (set before the sub-workflow runs) so merge scripts can reference the extracted branch name before `child_run_id` is available.
- `ca58e67` `cloche shutdown --restart` now polls the daemon address until the old process stops accepting connections before launching the replacement, preventing two daemons from running simultaneously.
- `2185d67` `SessionFor` now has a dedicated 2-minute AgentReady timeout; when exceeded, the container is stopped and its logs are included in the returned error, replacing the previous behavior of blocking until the step's 30-minute timeout.
- `4d6f87f` After `docker start`, `runtime.Start` polls until the container reaches `Running` state and returns an error if it does not transition; a background goroutine also watches for early container exit so `SessionFor` fails fast with logs rather than waiting the full ready timeout; `runtime.Start` now logs each sub-phase with wall-clock timing.
- `46f0158` External directory and file symlinks in the project are now inlined as regular entries in the tar archive sent to the container, preventing Docker tarslip protection from silently dropping them and leaving the workspace incomplete.
- `7ff07bb` External symlinks nested inside an already-dereferenced external directory are now recursively inlined rather than emitted as symlink entries that Docker's tarslip guard would reject.
- `0d1d24b` `addDereferencedEntry` now returns an error when an external symlink's target is inaccessible (previously it printed a warning to stderr and silently continued, producing an incomplete workspace).
- `fdb3d32` `copyProjectToContainer` now closes the tar pipe with an error on walk failure (so `docker cp` receives a broken stream and exits non-zero) and treats any `docker cp` stderr output as an error even when the process exits 0.
- `f62b7bf` The daemon now rejects `EnableLoop` requests for project directories nested inside an already-active loop's scope, and stops superseded child loops when a parent loop is enabled; startup deduplication also filters nested paths.
- `02dee9e` Step log files are now opened in append mode in the generic and prompt adapters, and the session and host status handler track per-step byte offsets so only new output is written to `full.log` per loop iteration.

### Internal

- `ef9ad29` Added `cloched --project` flag to scope the daemon to a single project directory.
- `414760e` Reverts the `--project` flag added in `ef9ad29` (the approach was wrong; the correct fix is loop deduplication, implemented in `f62b7bf`).
- `2c3b541` Release publish script now unsets `GITHUB_TOKEN` before pushing to avoid using the environment token instead of the configured SSH key.

## v3.14.21 — 2026-05-12

### Features

- Adds `[[repositories]]` array-of-tables section to `config.toml` for declaring named source-code repositories (`name`, `path`, `default` fields). Loaded by a new `internal/project` package into `domain.Project`.
- Adds top-level `repository "name" { path, url, default }` block to the `.cloche` DSL. `ParseRepositoriesFrom` reads repository blocks from a file; `ParseAll` silently skips them so existing workflow parsing is unaffected.
- Adds `repos = ["name", ...]` workflow-level field to the DSL, stored in `domain.Workflow.Repos`. Documents which repositories a workflow depends on.
- `cloche project` now includes a `Repositories:` section listing each repository's name, path, URL, and default flag when repositories are declared. New `cloche project repos list` subcommand prints the repository table in isolation.
- Adds `Repository` proto message to `GetProjectInfoResponse` (field 16); repositories are returned by the `GetProjectInfo` gRPC RPC.

## v3.14.18 — 2026-05-05

### Features

- `05df2ec` Adds `[git]` config section with `name`, `email`, and `ssh_key` fields; exports `CLOCHE_GIT_AUTHOR_NAME`, `CLOCHE_GIT_AUTHOR_EMAIL`, and `CLOCHE_GIT_SSH_COMMAND` to host scripts and uses the resolved identity for extraction commits. ([design](docs/plans/2026-04-21-git-identity-design.md))
- `7128952` `cloche init` now prompts for SSH key setup interactively; adds `--non-interactive` flag to skip all prompts and `--ssh-key <path>` to write `ssh_key` into `.cloche/config.toml` non-interactively.
- `eea6192` `cloche init` SSH key setup now detects the project's GitHub remote origin and shows the direct deploy-key settings URL (`github.com/<owner>/<repo>/settings/keys`) when prompting for key generation.
- `b583c29` `cloche doctor` now verifies that the configured `[git] ssh_key` file exists and is readable, loading the merged global + project config; reports a warning (not a failure) when the file is missing.
- `e54c52f` New `cloche debug goroutines` and `cloche debug state` subcommands expose the running daemon's goroutine stacks, active run IDs, orchestration loops, and container session state; requires `cloched --debug-addr <addr>` or `CLOCHE_DEBUG=<addr>` or `[daemon] debug` in global config.

### Fixes

- `a5c63e3` When the outer workflow context is cancelled (e.g., via `cloche stop`), the engine now synthesizes a `fail` result for the active step and walks fail-branch wires (e.g., an `unclaim` step) before marking the run `cancelled`.
- `091673c` Broadcaster history is flushed to disk (as `full.log` and per-step logs) when a run is torn down, ensuring `cloche logs` returns output for runs that failed mid-execution with no on-disk log yet.
- `8152eef` Workflow-level `container { image = "..." }` is now read when dispatching a container sub-workflow via `workflow_name`, overriding the daemon default; previously the daemon default was always used regardless of the workflow's own container config.
- `ca58e67` `cloche shutdown --restart` now polls the daemon address until the old process stops accepting connections before launching the replacement, preventing two daemons from running simultaneously.
- `2185d67` `SessionFor` now has a dedicated 2-minute AgentReady timeout; when exceeded, the container is stopped and its logs are included in the returned error, replacing the previous behavior of blocking until the step's 30-minute timeout.
- `4d6f87f` After `docker start`, `runtime.Start` polls until the container reaches `Running` state and returns an error if it does not transition; a background goroutine also watches for early container exit so `SessionFor` fails fast with logs rather than waiting the full ready timeout.
- `46f0158` External directory and file symlinks in the project are now inlined as regular entries in the tar archive sent to the container, preventing Docker tarslip protection from silently dropping them and leaving the workspace incomplete.
- `7ff07bb` External symlinks nested inside an already-dereferenced external directory are now recursively inlined rather than emitted as symlink entries that Docker's tarslip guard would reject.
- `0d1d24b` `addDereferencedEntry` now returns an error when an external symlink's target is inaccessible (previously it printed a warning to stderr and silently continued, producing an incomplete workspace).
- `fdb3d32` `copyProjectToContainer` now closes the tar pipe with an error on walk failure (so `docker cp` receives a broken stream and exits non-zero) and treats any `docker cp` stderr output as an error even when the process exits 0.
- `f62b7bf` The daemon now rejects `EnableLoop` requests for project directories nested inside an already-active loop's scope, and stops superseded child loops when a parent loop is enabled; startup deduplication also filters nested paths.
- `02dee9e` Step log files are now opened in append mode in the generic and prompt adapters, and the session and host status handler track per-step byte offsets so only new output is written to `full.log` per loop iteration.

### UI/UX

- `8152eef` Adds `child_branch` to the auto-seeded KV store, set to the extracted git branch name before the container sub-workflow runs, so merge scripts can reference it without waiting for `child_run_id`.
- `e54c52f` `runtime.Start` now logs each sub-phase (create, copy project, copy auth, start, verify running) with wall-clock timing to aid diagnosis of slow or stuck container startup.

### Internal

- `ef9ad29` Added `cloched --project` flag to scope the daemon to a single project directory.
- `414760e` Reverts the `--project` flag added in `ef9ad29` (the approach was wrong; the correct fix is loop deduplication, implemented in `f62b7bf`).
- `2c3b541` Release publish script now unsets `GITHUB_TOKEN` before pushing to avoid using the environment token instead of the configured SSH key.

## v3.14.0 — 2026-04-15

### Breaking

- `3106e73` Removes wire output mapping syntax (`step:result -> next [ VAR = output.field ]`) from the DSL parser. Migration: remove `[ KEY = output.field ]` clauses from all wires in `.cloche/*.cloche` files.
- `0fe3c40` Removes `OutputMapping`, `OutputPath`, and `PathSegment` domain types and wire mapping evaluation from the host executor and docs. Migration: same as above.
- `58e52b7` Removes wire output mapping documentation from `docs/workflows.md` and `docs/USAGE.md` and cleans up residual executor code. Migration: same as above.
- `6398be0` Removes the `CLOCHE_STEP_OUTPUT` environment variable from host step scripts. Migration: print step output to stdout rather than writing to `$CLOCHE_STEP_OUTPUT`.
- `1444009` Removes the `feedback = "true"` step config key from the prompt adapter, domain types, and docs. Migration: remove `feedback = "true"` from step configs; use `{previous_output}` in prompt templates or read `$CLOCHE_PREV_OUTPUT` in script steps to access the preceding step's output.

### Features

- `416064d` Adds `changelog` and `release` host workflows to `.cloche/host.cloche` for automated changelog drafting, release tagging, and GitHub release publication. ([design](docs/plans/2026-04-15-release-process-design.md))
- `6bd5c8d` Adds `cloche extract <id>` CLI command to copy a container's `/workspace` to a git branch/worktree (`--at`, `--branch`) or plain directory (`--no-git --at`); the container must be retained with `--keep-container`. ([design](docs/plans/2026-04-14-cloche-extract-design.md))
- `d161d05` Adds `version` as an explicit subcommand to `cloche`, `cloched`, `cloche-agent`, and `clo`, alongside the existing `-v`/`--version` flags.
- `876b83c` Adds compound step name support to `cloche logs`: the form `subWorkflow:step` (e.g., `develop:implement`) addresses a specific step's log within a sub-workflow's extracted log directory; a 4-part composite ID (`task:attempt:subWorkflow:step`) is also accepted.
- `876b83c` `cloche init` now creates `prompts/`, `overrides/`, and `scripts/` subdirectories automatically during initialization.

### Fixes

- `876b83c` Container logs are now extracted from a sub-workflow's container using a background context when the parent context is cancelled (e.g., step timeout), so logs are preserved for post-mortem investigation.
- `29b1425` Removes the stray `protoc-25.1-linux-x86_64.zip` committed to the repository root and adds `protoc-*.zip` to `.gitignore` to prevent recurrence.

### UI/UX

- `a553e05` Improves `cloche extract` error messages: the error for a removed container now names the run ID and suggests `--keep-container`; the error for missing git data suggests `--no-git`.

### Internal

- `0601fea` Adds design document for `cloche extract`; initial refactor of `ExtractResults` to accept an `ExtractOptions` struct (preserving existing call-site behavior).
- `9c1bdf0` Extends `ExtractOptions` with `TargetDir`, `Branch`, `NoGit`, and `Persist` fields; introduces `dockerCp` package-level hook for test overriding; adds comprehensive unit tests.
- `07fd4a4` Adds `ExtractRun` gRPC RPC: defines `ExtractRunRequest`/`ExtractRunResponse` proto types, regenerates bindings, and implements the server handler.
- `465d10e` Adds table-driven `TestExtractResultsOptions` test suite covering all `ExtractOptions` field combinations.
- `5895efb` Removes duplicate `branchExists` helper introduced in `extract_test.go`.
- `bfa750c` Removes the `Env` map field from the `ExecuteStep` proto message (unused after wire mapping removal); updates generated code and documentation.
- `53989c0` Fixes the changelog collection script to retain develop-workflow squash commits in the commit corpus; updates the agent prompt to explain how to handle auto-generated commit subjects.

