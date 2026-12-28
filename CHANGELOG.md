# Cloche Changelog

## v4.2.24 — 2026-12-28

### Notable fixes

- A picked option on a Q&A question could not be taken back, so giving a different answer meant typing it while the option stayed selected. On the dashboard, questions with options now end with an **Other** choice that selects no option and stores only the text you write; submitting it with an empty box is refused.

## v4.2.23 — 2026-12-28

### Breaking changes

- A workflow that set `network_allow` without `locked = true` ran with unrestricted network access, so the list only documented intent. `network_allow` is now enforced for every container through the egress sidecar (HTTPS only; a workflow with a restricted network may not declare services). Migration: add every host the workflow needs to its `network_allow` list (`api.anthropic.com` included for prompt steps) or remove the key; `cloche doctor` has a new Container egress check that lists the restricted workflows.
- Locked containers (`container { locked = true }`, a read-only project plus an implied `api.anthropic.com` allow-list) are removed entirely. The `locked` key is no longer read, and an empty `network_allow` no longer defaults to `api.anthropic.com`. Migration: delete `locked` from your `.cloche/*.cloche` files and list the hosts you need explicitly in `network_allow`. (uncertain — please review whether `cloche validate` still rejects a leftover `locked` key.)

### Features

- Network sidecars were set up without telling the user and could not be inspected. A sidecar is now started only when a workflow sets `container.network_allow` or the project records domains, and `cloche network show <run-or-attempt-id>` prints the domains requested, allowed and blocked, the sidecar log, its image id and its file checksums. `cloche network build` checks the sidecar files against the checksums compiled into cloche and builds the image; `cloche validate` and the first run after a change print a notice, and the run page gets a Network panel. A CA directory is set only through `[sidecar] ca_path` in `~/.config/cloche/config`. ([safety](docs/SAFETY.md#network-sidecars), [usage](docs/USAGE.md))
- Writing a `network_allow` list meant guessing which hosts a workflow needs. With `[network] record_domains = true` in `.cloche/config.toml`, cloche records the host names a project's containers request. `cloche network domains` lists them (`domains clear` empties the list), and `cloche network allow [<workflow>]` prints a `network_allow = [...]` line to paste into the workflow. It misses bare IP addresses and DNS over HTTPS. ([safety](docs/SAFETY.md#recording-domains), [usage](docs/USAGE.md))
- A step could only learn about mail by checking its mailbox, and replies were not tied to the task that asked. Every task now gets a daemon-minted address in a reserved `agents` mailbox. A human's reply or answers go to the sending task's address, the `mail` module waits for answers at its own task address, and a step's reply to a human's message is refused at its own task address. `cloche mail check --task` narrows to one task. ([design](docs/plans/2026-12-20-agent-mail-design.md), [usage](docs/USAGE.md))
- Reading mail from the CLI always marked it read. `cloche mail check --peek` now reads without marking read. ([usage](docs/USAGE.md))
- Steps could not fetch a single message they were allowed to read. `clo mail show ID [--json]` and `clo mail check --json` are new, and both CLIs print one shared JSON shape. ([usage](docs/USAGE.md))
- A Q&A question could attach only one file. In the mail module a question's `attach` may now be one path or a list; the module sends each file once, refuses two different files with the same name, and the dashboard stacks the files in order. A single string still works, so existing question files are unchanged. ([modules](docs/modules.md))
- Mail pages polled for changes. They now follow the store by server-sent events, with polling as a fallback. An open thread picks up new replies without disturbing a draft, and the header Mail count updates on every page. ([dashboard guide](docs/web-dashboard.md))

### Notable fixes

- `cloche doctor` reported on a Claude-specific "agent auth" check that does not apply to every agent. The check is removed and the top-level help no longer mentions it.
- The daemon-configured CA was mounted only in the sidecar, where nothing used it, so restricted containers could not trust it. It is now mounted in the agent container too, and only when a sidecar with an allow-list is set up. Runs that only record domains no longer record a CA that is not mounted, and configuration errors no longer block every start.
- Two first runs started at once could make the second refuse the network sidecar. Building the sidecar is now serialised, and DNS-forwarder sidecars left behind by a daemon restart are swept up at startup.
- An implicit `check` by a step could mark project mail read and then fail, losing the mail. It now returns the mail already read when the later read fails.
- The mail module's `store_answers` lost answers already consumed when one entry in a batch failed. It now keeps every valid answer.
- Mail delivered to a task address showed up twice in search results and `--expects-reply` listings. Each message now appears once.
- Unanswered Q&A batches were marked read just by opening them and sorted among answered ones. They now stay unread until answered, sort first, and no longer offer Mark unread.
- The `agents` mailbox was shown as unread, and opening or replying to its mail from the dashboard marked it read, taking it away from the step it was sent to. Neither happens now.
- On the dashboard, an HTML attachment wider than its frame was cut off at narrow widths and the frame scale went stale when the column width changed without a window resize. Both are fixed, and Mark unread on an answered Q&A batch stays at the top right when the title wraps.
- The documentation misstated how `SSL_CERT_DIR`, `SSL_CERT_FILE` and `NODE_EXTRA_CA_CERTS` apply to a CA directory; it now says the first two replace the default trust store and corrects the third for a directory `ca_path`.

## v4.1.55 — 2026-12-21

### Features

- Agents had no durable way to send a message to a human, or to receive one, that outlives a run. Cloche now has agent mail: the daemon stores mailboxes (type `general` or `qa`), addresses (`@name`) and messages, and `cloche mail` creates mailboxes and sends, lists, shows, answers, checks, searches, replies to, marks unread and deletes mail (`delete-mailbox` removes a mailbox; one that holds messages is refused unless `--with-messages` is given). Messages can carry attachments (`--attach`, fetched with `show --attachment NAME --out PATH`) and an `--expects-reply` flag, and mail is never deleted automatically. ([design](docs/plans/2026-12-20-agent-mail-design.md), [usage](docs/USAGE.md))
- Steps needed a way to use mail without being able to read or write every mailbox. Steps in containers use `clo mail send`, `clo mail check` and `clo mail search`, limited by a new `mail { send = [...] read = [...] }` block in the workflow; a step can always read its project's own mailbox and nothing else unless listed. Every mail request is authenticated: steps by a per-run secret (`CLOCHE_RUN_SECRET`), humans by a key that `cloche` reads from `~/.config/cloche/mail-key`. ([workflows reference](docs/workflows.md), [safety](docs/SAFETY.md#agent-mail))
- Each project needs a default place to receive mail. `cloche init` now creates a mailbox named after the repository, or after `name` under the new `[mail]` section of `.cloche/config.toml`. Two projects may share a mailbox; `cloche validate` warns when they do. ([usage](docs/USAGE.md))
- Asking a human a structured question and waiting for the answer depended on the Saga module. A `qa` mailbox holds question batches, `cloche mail send --questions FILE` posts one, `cloche mail answer` records the answers, and a new `mail` module implements the `qa` interface, so `bind qa = mail` can replace `bind qa = saga`. `cloche mail show --json` prints the answers for scripts. ([design](docs/plans/2026-12-20-agent-mail-design.md), [modules](docs/modules.md))
- Mail could only be handled from the command line. The web dashboard has a Mail page of mailbox cards with the unread count in the nav, a page per mailbox (a reading view for general mailboxes, an answering view with media beside each question for `qa` mailboxes), New mail and New mailbox pages, search across all mail, and mailbox deletion. The pages refresh on their own when mail arrives. ([dashboard guide](docs/web-dashboard.md))
- Unread mail was easy to miss. `cloche status` now prints an `Unread mail:` section with a count per mailbox, and the Status page's "Needs attention"/"Needs you" lists include mail rows, including messages sent with `--expects-reply`. ([usage](docs/USAGE.md))

### Notable fixes

- A step in a container could attach any file on the host to a message it sent. Attachments from container steps are now resolved against the run's own directory, so paths outside it are refused; paths that were mapped wrongly inside containers now resolve correctly.
- Mail access checks could be bypassed by callers that carried no run metadata, and a step's identity could be spoofed. Every mail request now requires a credential and an unauthenticated one is refused, so a step can no longer pass as a human or as another run. An unreadable workflow `mail` block is now reported as that read error rather than a generic refusal.
- Several mail commands failed after credentials were introduced: `cloche init`, `validate` and `status` mail calls were rejected as `Unauthenticated`, and attachment downloads sent no credential. All of them now send it.
- `cloche mail send` and `reply` hung on a terminal, or silently sent an empty body or subject when stdin was empty. They now report an error unless `--body` is given.
- Mail attachments whose file name contained `..` could not be fetched or removed, and served HTML attachments had a weak content security policy. Both are fixed.
- Mailbox names `new` and `new-mailbox` collided with web routes, and the mailbox reply endpoint accepted replies to `qa` mailboxes. These names are now refused when creating a mailbox, and replies to `qa` mailboxes are refused.
- `cloche status` and the dashboard header scanned all mail on every request, slowing both as mail grew. Unread counts now come from a single query.
- `cloche init` reported that a mailbox already existed even when it was not a shareable general mailbox. It now warns instead.
- On the Q&A page, content was hidden behind the bottom bar at narrow widths and the notes box was about 25 characters wide. Both are fixed.

## v4.0.48 — 2026-12-20

### Features

- Per-user settings had to be committed to the shared `.cloche/` directory, affecting every teammate. A project can now be overridden per user from `~/.config/cloche/<project>/`, which mirrors `.cloche/`: its `config.toml` is merged over the project's (repositories and components merge by `name`), and its workflows, prompts and scripts replace or extend the project's at validate time and at run time. `cloche validate` checks the user `config.toml` and warns when a project workflow calls a workflow that exists only in the user directory. ([usage](docs/USAGE.md#user-specific-overrides))
- Workflows and steps had no place for human-readable documentation. Workflow and step blocks (and `module` blocks in `project.cloche`) now accept a `description = "..."` string that is not passed to the step runner; `cloche workflow` shows its first line, `cloche workflow <name>` prints it in full, and the web Workflows tab shows it in the step panel. ([workflows reference](docs/workflows.md#descriptions))
- Resuming an agent conversation required configuring `resume_args` per agent. If a prompt step's agent writes an OSC 7577 sequence (`ESC ] 7577 ; <command line> BEL`) to stdout, Cloche now remembers that command line and reuses its arguments when the step resumes; an explicit `resume_args` or `continue_args` still takes precedence. ([usage](docs/USAGE.md))

### Notable fixes

- A budget- or stop-parked host run was recorded as failed when its workflow then ended failed, and a host run whose dev step failed and whose unclaim succeeded stayed shown as active. Both cases now record the run's correct final state, keeping parked runs parked.
- `cloche status` counted still-running runs, and old runs cancelled late, as not succeeded in "Runs (past hour)". It now reports finished runs only and shows in-progress runs separately.
- Runs of tasks that were already closed could not be cleared. Resuming such a run is now refused, stopping it closes the task, and the daemon sweeps for them at startup; the sweep is bounded by a 2-minute overall deadline and runs in the background so a slow tracker cannot stall daemon startup.
- User override workflows were not honoured at run time, for git history, in image blocks, or on the run-steps page, and `images.Load` loaded a user file alongside the project file it replaced (duplicates, stale or ignored overrides). User files are now loaded at run time, replace the same-named project file, and are used in those places.
- The user override directory was keyed only by the project's basename, so projects sharing a basename shared overrides. It is now keyed by basename plus a path hash, with a warning when falling back to the shared basename directory.
- User-dir paths substituted into commands were not shell-quoted and quoted or tab-separated words were skipped, which could break commands with unusual paths. They are now scanned and quoted correctly.
- An OSC 7577 resume command reported by one agent could be applied when resuming a different agent. The command is now stored per agent command name and used only for the agent that reported it.

## v4.0.32 — 2026-12-18

### Breaking changes

- A purged project was silently re-registered by the next read-only `cloche` command run from its directory, so purging did not stick. Only `cloche init` now registers a project; `cloche status`, `cloche project` and the loop never do. Migration: run `cloche init` in a project directory to register it again, and stop relying on other commands to re-register a purged project.

### Features

- Containers needed the Claude token baked into the image, so changing it meant a rebuild, and other credentials had no equivalent route. The daemon now reads every `.cloche/credentials/*.env` file at each container start and sets its variables, `claude.env` included, in the container's environment. The Dockerfile no longer needs the `claude` shim or a copy of `claude.env`, and rotating the token takes effect on the next run. ([usage](docs/USAGE.md#credentials-env-files))
- A project did not appear on the dashboard until its first run. `cloche init` now registers the project with the daemon, so it is listed straight away; if the daemon is not running, init still succeeds and says the project will be registered on the next `cloche init`.
- There was no overview of registered projects in the dashboard. A Projects tab in the top nav now lists every registered project and its status. ([dashboard guide](docs/web-dashboard.md))
- The daemon scanned retained containers every 30 seconds, and kept inspecting containers Docker had already removed on every scan. The daemon now scans retained containers hourly, the System page has a Refresh button, and containers Docker no longer has stop being tracked.

### Notable fixes

- The System page Host panel showed fixed sample figures instead of real host readings. It now reports the host's actual readings, and its CPU figure is computed from the same shared sampler as the Status page and history, so the pages no longer disagree or jump around.
- On the System page, "Delete all for <project>" failed with "Could not reach the daemon to delete" and removed nothing. The deletion now works.
- A retained container removed at its delete deadline lost its kept flag, and a delete started from the dashboard was cut short when the browser's request ended. The kept flag is preserved, and a delete now runs on after the request ends; it stops when the daemon shuts down or after 30 minutes.
- The Projects page "Runs succeeded" count included cancelled runs. Cancelled runs are no longer counted as succeeded.
- Every `/system` request walked all projects' run logs to fill the Host panel, making the page slow with many projects. The result is now cached, and the cache no longer holds its lock during the walk.
- `cloche doctor` still said the Claude token is baked into the image and told you to rebuild it after changes. The messages now say the token is read from `.cloche/credentials/claude.env` at each container start.

## v4.0.15 — 2026-12-16

### Features

- Continuing a conversation used Claude's command-line syntax or a bare `-c`, which other agents may not accept. Prompt steps now accept `resume_args` (resume a specific session, with `{session}` replaced by the captured session id) and `continue_args` (continue the latest conversation) to set the arguments per step. ([usage](docs/USAGE.md))

### Notable fixes

- An `agent_command` given as an absolute path, such as `/usr/bin/claude`, was not recognized as `claude` (or `opencode`), so it missed that agent's default and required arguments and, for `claude`, session-id capture. Agents are now matched on the command's base name.
- A step that failed to start, for example on a missing prompt template or working directory, could leave no log to debug from. The error is now written to the step log, and container prompt steps also send it to the run's log stream while host runs record it in the `cloched` log.
- A run parked by the daily budget cap still counted as resumable after its task had been started again as a new attempt. Starting a new attempt, by a client or by the orchestration loop, now cancels the older budget-parked run.
- The dashboard ran `docker inspect --size` for retained containers on System page scans and Run page views, which makes Docker walk each container's filesystem. Container sizes are no longer measured or shown: the retained list shows a count and is ordered oldest first instead of largest first.

## v4.0.0 — 2026-12-14

### Breaking changes

- Containers and interactive consoles no longer receive anything from the host's `~/.claude`, neither session credentials nor `settings.json` keys. Claude Code now uses a `CLAUDE_CODE_OAUTH_TOKEN` baked into the project image, or `ANTHROPIC_API_KEY` from the daemon's environment. Migration: run `claude setup-token`, save the token in `.cloche/credentials/claude.env` (mode 600, gitignored), add the [Dockerfile steps](docs/agent-setup-claude.md) and rebuild the image.
- Questions are now asked from workflow steps: `cloche questions`, the built-in `judge` workflow, `[questions] judge`, and the help channel (`clo ask`, `cloche threads`, `ask_user`, `[help]`) are removed, and runs parked on a help thread are failed when the new daemon starts. Migration: use `workflow_name = "ask"` or `"ask-async"` steps, replace `--no-judge` with `env.SAGA_JUDGE = "off"`, and remove `cloche questions` calls from prompts and scripts.
- Modules now declare their own interfaces and the engine has no built-in `qa` contract. `bind qa` and `bind tasks` require `interface` in the module's `module.toml`, `cloche validate` rejects more name collisions and unresolved calls, and `workflow_name = "a:b"` is a parse error. Migration: update vendored `saga`, `beads-tasks` and `github-tasks` modules, add `interface` to custom modules (see the [migration table](docs/modules.md#migrating-from-cloche-questions)), write `module::workflow`, and run `cloche validate`.
- Domain Responsible Agents are removed, including `cloche dra`, its API routes, the `cloche-dra` image and the signal `domain` field. The `profile`, `notes` and `dra` keys of `container { }` are now rejected by `cloche validate`. Migration: delete `.cloche/dras/` and those keys, move scheduled DRA work into ordinary workflows, and use `container { locked = true, network_allow = [...] }` to restrict a container.
- Intent Continuity (standing project requirements) is removed: `cloche intent`, the `intent-scan` built-in workflow, requirement injection into prompts, and the dashboard's Requirements view. A leftover `[intent]` table or `intent_tracking` key is ignored, but a prompt that still uses `{{ $intent }}` now fails with an undefined-variable error. Migration: remove `{{ $intent }}` from prompts and `cloche intent` calls from scripts, and delete `.cloche/intent/`.
- The dashboard has been rebuilt and the single-page console, the Ledger view and the APIs that only served them are gone, including `/api/activity`, the ledger, intent, usage, containers, task-stack and task-attempts routes, loop status, occupancy and stop routes, and run branch, diff and console routes. Old page URLs redirect for one release, and a project directory named `trends`, `system` or `_system` gets a new URL slug. Migration: stop calling the removed routes; use the dashboard pages, `cloche status` and `cloche logs`.
- `make install` no longer registers `cloched` to start on boot or asks for `sudo`, and `NO_INIT_SCRIPT` is gone. Daemons started by `make install` or a new service unit now log to `~/.config/cloche/cloched.log` instead of `/tmp/cloched.log`. Migration: run `make install INSTALL_LAUNCHER=1` to install or restart through the service, and remove and reinstall an older init script to move its log.
- `cloche init --agent-command` is renamed to `--agent`, and the old flag is rejected. Migration: update scripts that pass `--agent-command`.
- Runs that select only part of a repository are now seeded with a sparse checkout that includes every tracked file in the repository root, and `git ls-files` lists the names of hidden paths. `depends_on` repositories start from the run's base branch, and logs of called workflows moved under `.cloche/logs/<task>/<attempt>/<calling-step>/`. Migration: move sensitive files out of the repository root, use git 2.27 or newer in images, create the base branch in dependencies, and update log-reading scripts.

### Features

- Monitoring runs took one dense console screen. The dashboard now has Status, Trends and System pages, per-project Tasks, Workflows and Modules tabs, and Task and Run pages with per-step output, a live Logs tab and Stop buttons; concurrency can be raised or lowered from a project page. ([design](docs/design/web-redesign.md))
- It was hard to see whether work or the host was getting slower or running out of room. `/trends` graphs pass rate, duration, attempts, tokens, engine capacity, disk, CPU, memory and load, with detail pages per measure and an optional commit overlay; alert thresholds are set under `[daemon]` in the global config. ([dashboard guide](docs/web-dashboard.md#trends-overview))
- Old stopped containers accumulated until removed by hand. The System page now lists and deletes retained containers, and a sweeper removes old failed containers daily, checking more often when the disk is nearly full. ([dashboard guide](docs/web-dashboard.md#container-cleanup))
- A new project's scaffold ignored the prompts and skills it already had. `cloche init --new` can have an agent build the first workflow from them, and `cloche init-workflow` does the same for an already initialised project. ([usage](docs/USAGE.md#cloche-init-workflow))
- A failed task gave little to go on. `cloche failure-summary <task-id>` prints the failing step and the end of its output, and the repeat-failure attention item now carries the same evidence.
- Calling a module's workflow required a bind. A step can now call `workflow_name = "module::workflow"` directly, and `module <name> { env.X = "..." }` blocks load a module and set its environment. ([design](docs/plans/2026-12-06-module-workflows-design.md))
- Asking a question needed a CLI call and a separate poll step. `ask` steps post questions through the bound `qa` module and wait, including from container workflows, and the `saga` module accepts documents and attachments in the question file. ([design](docs/plans/2026-12-06-module-workflows-design.md))
- Tasks in a monorepo had to copy the whole repository, and a check could need more of it than the task selected. `[[components]]` name path subsets for a task or `cloche run --repos`, and a `workflow_name` step in a host or container workflow can set its own `repos`. ([design](docs/plans/2026-11-30-monorepo-subset-design.md))
- A container workflow started with `cloche run` could not call host workflows. The daemon now runs it step by step so that it can, and a failed run keeps its container.
- A long-running daemon's log could grow without limit. Set `CLOCHE_LOG_MAX_BYTES` to rotate it by size. ([usage](docs/USAGE.md#where-to-find-logs))

### Notable fixes

- The task loop could start a second attempt for a task that already had a running one. Tasks with an active run are now skipped.
- `cloche stop` could leave a host script's child processes running, and could report a run cancelled while its container was still live. Stopping now kills the script's process group (not on Windows) and fails with an error if the cancellation cannot be recorded.
- Shutting down the daemon could leave the loop's tasks claimed in the tracker. They are now released at the next start.
- `cloche run --prompt` was ignored by host workflows, so their agent steps never saw the request. Host steps, sub-workflows and later loop rounds now receive it, and a rerun without `--prompt` no longer picks up the old text.
- `{{ $prev_output }}` was empty in container prompt steps, or could come from a step that had not run. It now holds the preceding step's output, up to the last 64 KiB.
- The daemon could crash when one host run started several container steps at once. Parallel calls of the same container workflow now each get their own container and branch.
- Processes orphaned inside run containers piled up as zombies. Containers now start with Docker's init process.
- `make install` could abort because of `cloched` test processes in dev containers, or kill an unrelated program holding the daemon's port. It now signals only the daemon's own process.
- Truncating the daemon log while `cloched` ran left a NUL-filled gap that broke `grep`. The daemon now appends to its log.
- Edits a run made in an unselected wrapper repository were silently dropped. The step now fails and names the changed paths.
- Successful `list-tasks` polls grew the daemon database. They are no longer recorded, and on first start past successful `list-tasks` runs and all `list-tasks` activity entries are **permanently deleted** and the database is vacuumed.
- With `git_history = "full"`, contents of paths hidden from a run could reach the container through older commits. History is now filtered like the initial seed.
- Calling a workflow could hit a single step's default timeout, and `cloche resume` could not restart cleanly after a failure inside a called workflow. Timeouts now sum the called steps, and resume restarts at the calling step with its outputs and logs.

## v3.49.0 — 2026-12-12

### Breaking changes

- Domain Responsible Agents (DRAs) are removed: `cloche dra` and its subcommands, the `/api/dra` HTTP routes, the `CLOCHE_DRA_*` container credentials, the `cloche-dra` image and `make docker-dra`, and the `.cloche/dras/<name>/` charters. Migration: delete `.cloche/dras/`, drop `cloche dra` calls from scripts and prompts, and remove any `cloche-dra` image you built. Work a DRA did on a schedule belongs in an ordinary workflow, run by a step or a task loop.
- The Ledger is removed: the Ledger endpoint and its dashboard view, and the Ledger backfill that filled in history for attempts recorded before a field existed. Migration: stop reading the endpoint; the data it joined stays available through `cloche status` and `cloche logs`. The backfill no longer runs on daemon start.
- The signal `domain` field is removed (it only routed signals to a DRA). Signals that still set `domain` are accepted but the field is dropped. Migration: delete `domain` from signal producers.
- The `profile`, `notes` and `dra` keys of `container { }` are removed, and `cloche validate` now rejects them as `unknown container key ... (removed)`; they were previously stored and silently ignored. Migration: delete the keys. To restrict a step's container, use the replacement `container { locked = true, network_allow = [...] }`; see [docs/SAFETY.md](docs/SAFETY.md).
- The migration shims from 3.48.0 are removed: the `judge` migration shim (the `[questions] judge` warning and the reserved `judge` workflow name check) and the question migration shim (leftover `cloche questions` handling). Migration: finish the 3.48.0 steps (`ask` / `ask-async` steps, `env.SAGA_JUDGE = "off"`, JSON question files) before upgrading.
- The engine's built-in `qa` contract is removed. Modules now declare their own `interface` in `module.toml`, and `bind qa = <module>` uses what the module declares. Migration: a custom `qa` module must declare `interface` with the workflows it exports (`ask`, `ask-async`, `await-answer`, `read-answer`, as in the [migration table](docs/modules.md#migrating-from-cloche-questions)); run `cloche validate` to find binds that no longer resolve.

## v3.48.0 — 2026-12-11

### Breaking changes

- Containers and interactive consoles no longer receive anything from the host's `~/.claude`: no session credentials and no `settings.json` keys (`env`, `apiKeyHelper`, the AWS helpers). Claude steps that relied on session reuse, `apiKeyHelper` or Bedrock settings from the host will fail to authenticate. Claude Code now uses a `CLAUDE_CODE_OAUTH_TOKEN` baked into the project image, or `ANTHROPIC_API_KEY` from the daemon's environment. Migration: before upgrading, run `claude setup-token`, save the token in `.cloche/credentials/claude.env` (mode 600, gitignored), add the [Dockerfile steps](docs/agent-setup-claude.md) (they also write the minimal `~/.claude.json` that consoles need) and rebuild the image. The image now carries the token, so keep it local.
- Questions are now asked from workflow steps, and `cloche questions`, its HTTP routes, `cloche dra wait questions`, the built-in `judge` workflow and `[questions] judge` are removed. Migration: use a `workflow_name = "ask"` (or `"ask-async"`) step, replace `--no-judge` with `env.SAGA_JUDGE = "off"`, delete `cloche questions` instructions from prompts, and write question files as JSON (YAML is refused). `cloche validate` warns about a leftover `[questions] judge = false` and a project workflow named `judge`.
- The `qa` contract changed for custom `qa` modules and for scripts that read answers: it is now `ask`, `ask-async`, `await-answer` and `read-answer`; `read-answer` takes `question_ids` (was `question_id`) and writes `answers_path` (was `answer_path`), a JSON list that replaces the `Selected:` / `Other:` text file. Migration: follow the [migration table](docs/modules.md#migrating-from-cloche-questions).
- The help channel is removed: `clo ask`, the `ask_user` MCP tool and the `/mcp` endpoint, `cloche threads`, the dashboard reply panel, Slack delivery, the `[help]` config, the `parked` attention item and the `CLOCHE_MCP_URL` / `CLOCHE_MCP_TOKEN` container variables. Migration: use `ask` steps instead. A run parked on a help thread is failed when the new daemon starts and cannot be resumed; a leftover `[help]` section is ignored with a warning.
- `bind qa = <module>` and `bind tasks = <module>` now require the module to declare `interface` in its `module.toml`; without it the bind is an error and the task loop stops instead of running `main`. Migration: update vendored `saga`, `beads-tasks` and `github-tasks` modules. Installed modules that no bind or `module <name> { }` block names are now ignored: they are not validated and cannot be called.
- `cloche validate` rejects more: two interface binds in one scope whose modules both export the called workflow, a call that its bound module does not export, a `module` block for a module that is not installed, a workflow named after an interface that a loaded module declares (in practice `merge`, once the merge module is updated), and a module export named after a built-in workflow. `workflow_name = "a:b"` with a single colon is now a parse error. `cloche validate` and `cloche doctor` also report a `[[repositories]]` path that is only a subdirectory of another git repository. Migration: rename the workflow or export, write `module::workflow`, and declare subdirectories as [`[[components]]`](docs/USAGE.md#components).
- Runs that hide part of a repository are now seeded with a filtered pack and a sparse checkout. Such a run receives every tracked file that sits directly in the repository root, where a run that did not select the project root used to get only `.cloche/`, `.claude/`, `AGENTS.md` and `CLAUDE.md`, and `git ls-files` shows the names (not the contents) of hidden paths. `HEAD` in the container is the real base commit, and git commands that need hidden content fail. Migration: move anything sensitive out of the repository root into a directory, use git 2.27 or newer in project images (`cloche doctor` checks it) and rebuild the DRA image with `make docker-dra`.
- Steps run through `workflow_name` are now named by call path (for example `develop:implement`) in `cloche status`, `cloche logs`, the console and the API, and their host logs moved to `.cloche/logs/<task>/<attempt>/<calling-step>/`. Migration: update scripts that read those log files, and rebuild project images so containers keep per-call logs.
- `depends_on` repositories are now seeded from the run's base branch (or local `main`) instead of whatever they have checked out. A `--base` branch that does not exist in a dependency fails the run. Migration: create the branch in each dependency, or run without `--base`.

### Features

- Calling a module's workflow required a bind. A step can now call `workflow_name = "module::workflow"` directly, `module <name> { env.X = "..." }` blocks load a module and set its environment, and any module can declare an `interface` that `bind <interface> = <module>` fills. ([design](docs/plans/2026-12-06-module-workflows-design.md))
- Asking a question needed a CLI call plus a separate poll step, or the help channel. `ask` steps post questions through the bound `qa` module and wait, including from container workflows, and time spent at a poll step no longer counts against the calling step's timeout. ([design](docs/plans/2026-12-06-module-workflows-design.md))
- Tasks in a monorepo had to copy the whole repository. `[[components]]` in the project config names path subsets that a task's `repos` or `cloche run --repos` can select, and a result that changes anything outside the selected paths is not published. ([design](docs/plans/2026-11-30-monorepo-subset-design.md))
- A check after a component change may need more of the repository than the task selected. A `workflow_name` step in a host workflow can now set its own `repos`, and it starts from the run's earlier results. ([design](docs/plans/2026-11-30-monorepo-subset-design.md))
- A container workflow started with `cloche run` could not call host workflows. The daemon now runs it step by step, so it can, and a failed run keeps its container.

### Notable fixes

- Every successful `list-tasks` poll was written to the run history, growing the daemon database. Successful polls are no longer recorded; on first start the daemon also **permanently deletes** past successful `list-tasks` runs and every `list-tasks` activity-log entry, then vacuums the database in the background, which can take a while on a large database. Failed `list-tasks` runs are kept.
- DRA containers could not be seeded because the DRA image had no git. The image now includes it, and `cloche doctor` fails on a stale image; rebuild with `make docker-dra`.
- With `git_history = "full"`, the contents of paths hidden from a run could still reach the container through older commits. History is now filtered the same way as the initial seed.
- A `workflow_name` step without a `timeout` was limited by a single step's default when it called a module workflow. It now gets the summed step timeouts of the workflow it calls, including nested calls.
- `cloche resume` after a failure inside a called workflow now restarts at the run's own `workflow_name` step and carries over the call's outputs, temp files and logs.
- Poll steps in host workflows stopped polling when the orchestration loop was stopped. They now finish regardless.

## v3.41.0 — 2026-12-08

### Breaking changes

- Runs were seeded from, and merged into, whatever branch happened to be checked out. A run with no base branch of its own now starts from local `main` and its result lands on local `main`, even when another branch is checked out; a repository with no local `main` still uses HEAD. Migration: pass `cloche run --base <branch>` (or label the task `base:<branch>`) to work on another branch, and replace an existing `.cloche/modules/merge` with the current copy, which `cloche init` will not overwrite.
- `.clocheignore` had little left to do once containers were seeded through git, and it is no longer read. Tracked files it used to hide now reach containers, and `cloche init` no longer creates it. Migration: delete the file (`cloche validate` and `cloche doctor` warn about it), make sure no committed file holds secrets, and list any untracked files that runs need in `.clocheinclude`.

### Features

- Work often has to target a release branch or build on a change that is not on `main` yet. `cloche run --base <branch>` seeds the run from that branch and the bundled `merge` module lands the result back on it, which also allows stacked branches; the branch must already exist locally or as `origin/<branch>`. ([usage](docs/USAGE.md#stacking-branches))
- The task loop needs to know which branch each task belongs to. Set it with a `base:<branch>` tracker label or a `base_branch` field in `list-tasks` output; loop runs start from it and merge into it, and `cloche status <task-id>` shows it. A custom `list-tasks` or an older `get-tasks.py` must be updated to pass one of the two through. ([usage](docs/USAGE.md#task-base-branch))
- The `cloched` systemd service had no place for extra environment variables. New unit files load the optional `~/.config/cloche/env`; existing installs need the `EnvironmentFile=` line added by hand. ([install guide](docs/INSTALL.md))

### Notable fixes

- Merging a run's result could revert work that landed while the run was going. The result branch is now always cut at the commit the container was seeded with; if a host workflow cannot establish that commit, including for a parked container resumed from its committed image, the step now fails and publishes nothing.
- A dangling symlink in a project could stop a DRA from starting. Symlinks are now locked as links without following their targets, and `notes.md` is copied back only if it is a regular file.
- Support-service containers were left behind after a daemon restart. `cloched` now removes those of attempts that are no longer running when it starts, except ones kept with `--keep-container`.
- With the `saga` backend, an answer typed under "Other" was reported as answered but could not be read, so the vertical workflow failed on every re-dispatch. It is now returned as an `Other: <text>` line; update a vendored `.cloche/modules/saga` to get the fix.

## v3.40.1 — 2026-12-07

### Breaking changes

- Containers could be seeded from the live working tree, carrying in files that were not part of the base commit. The host now pushes the base commit into the container with git, so uncommitted changes and untracked files never arrive, a failed push fails the run, and images need git 1.9 or newer. Migration: commit what runs need, or list untracked files (never credentials) in `.clocheinclude`, moving any `.clocheignore` negations for untracked paths there.
- The daemon no longer creates `.gitworktrees/cloche/<suffix>` for run results; the result is only the branch named by `child_branch`, and `cloche extract --at <dir>` is rejected without `--no-git`. Host scripts that read that worktree will fail. Migration: run `cloche module add merge` and call `merge-result` / `discard-result`, or create your own worktree from `child_branch` ([migration table](docs/modules.md#migrating-from-the-daemons-worktree)).
- Copying full history into every container is unneeded for most workflows. Containers now hold only the base commit by default. Migration: set `git_history = "full"` on a step that runs `git log`, `git blame` or `git bisect` (it applies to that workflow's whole container).

### Features

- Files git does not hold, such as local seed data or caches, can still be needed by a run. List them in `.clocheinclude` at the project root to copy them into containers (never back out); `cloche validate` and `cloche doctor` warn about patterns that match nothing. ([design](docs/plans/2026-12-06-git-transport-design.md))
- Landing a run's branch relied on per-project rebase scripts. The bundled `merge` module provides `merge-result` (one squashed commit, with an agent step for conflicts) and `discard-result`, and `cloche init` now uses it. It needs host git 2.38 or newer, which `cloche doctor` checks. ([design](docs/plans/2026-12-06-git-transport-design.md))
- A project was limited to one image per workflow. Declare named `image <name> { dockerfile = ... }` blocks, select them with `container { image = ... }` on a workflow or step (`/workspace` is synced when steps switch images), or pick one at run time with `{{ $key }}` from the KV store. ([design](docs/plans/2026-12-03-multi-image-and-services-design.md))
- Tests often need a database or another backing process. `service <name> { image = ... ready = ... }` blocks in a container workflow start support containers on a per-attempt network, wait until they are ready, and remove them afterwards. ([design](docs/plans/2026-12-03-multi-image-and-services-design.md))
- Slow container starts were hard to diagnose. The run detail view now shows per-phase start-up timings for each container.
- `cloched` had to be started by hand after a reboot. `make install` now registers it as a systemd or init.d service, which asks for `sudo`; set `NO_INIT_SCRIPT=1` to skip.

### Notable fixes

- `cloched` could hang on shutdown while host runs were active. It now cancels host runs and exits within about 20s (`CLOCHE_SHUTDOWN_GRACE` sets the wait), and `cloche shutdown --force` prints the cancelled run IDs.
- Tasks claimed by loop runs stayed claimed after a daemon restart. The daemon now runs `release-task` for them at startup.
- A DRA wake-up could hang after its agent container exited. The daemon now notices the exit, fails the in-flight steps and removes the egress sidecar and network.
- DRA containers could not reach the daemon's HTTP API. It is now forwarded through the egress sidecar; a loopback-only listener (the default) is still unreachable, and `cloche doctor` warns about it.
- `cloche stop` on a DRA wake-up left the DRA refused as "already running" until a daemon restart. A stopped wake-up now frees the DRA once its teardown finishes, or after 2 minutes.

## v3.35.8 — 2026-11-20

### Features

- Autonomous work needs a way to ask a human or a decision record a question and wait. `cloche questions ask|read` routes through a `qa` backend module, and a new `saga` module (ask, await-answer, read-answer, plus a `saga-judge` agent that settles questions an existing ruling already decides) provides one. A failed `qa` workflow now reports its failing step and output tail instead of "no answer yet". ([design](docs/plans/2026-11-13-qa-backends-design.md))
- Binding every slot of a group one by one is tedious. `bind qa = <module>` and `bind tasks = <module>` route a whole slot group to a module, and `bind qa = saga { env.SAGA_PROJECT = "cloche" }` passes env settings; `cloche validate` checks them. `qa` and `tasks` are now reserved workflow names. ([design](docs/plans/2026-11-13-qa-backends-design.md))
- Long-lived domain owners need a safe way to act on a project. Domain Responsible Agents (DRAs) are defined in `.cloche/dras/<name>/charter.md`, listed with `cloche dra list`, woken with `cloche dra wake|ruling|heartbeat`, and run in a locked-down `cloche-dra` container (read-only project, enforced network allowlist through an egress sidecar, per-wake-up API credential). A DRA can create, update, close and mark `ready` tasks in its own domain; build the image with `make docker-dra` (`cloche doctor` checks it). ([design](docs/plans/2026-11-10-autonomous-loop-design.md))
- Tasks could only come from a tracker the user fed by hand. Signals can now create tasks: `cloche tasks create|update|find` and the `create-task`/`update-task` workflows in `beads-tasks` and `github-tasks`, signal intake guarded by a per-project token (`cloche signals token [--rotate]`), and built-in sources for repeated task failure and a red `main` (`cloche run check-main`). ([design](docs/plans/2026-11-10-autonomous-loop-design.md))
- Urgent work had to wait for a free slot. `[orchestration] emergency` lets urgent tasks (priority 0 or an `urgent` label) launch above `concurrency`, and `emergency_overflow` controls whether they may pass the cap. ([design](docs/plans/2026-11-10-autonomous-loop-design.md))
- Unattended runs could burn through the account's usage allowance. A daily `[budget]` cap now pauses launches and parks in-flight runs once reached; `cloche status` shows a `Budget:` line and "Needs you" a `budget` item. ([design](docs/plans/2026-11-10-autonomous-loop-design.md))
- The `develop` workflow now has a `review` step before update-docs; failed reviews route back to `fix` with the findings.
- The console DAG lays workflows out along the happy path with retry loops to the side, and highlights a step's outgoing edges on hover and click.
- `beads-tasks` `list-tasks` now hands out only tasks labelled `ready`.

### Notable fixes

- Poll steps ran on the orchestration loop's tick rather than their `interval`. They now fire on their own timer at the configured interval; `cloche validate` warns on intervals under 1s.
- `ask_user` returned a timeout to Claude agents after about 60s, before `park_after` could park the run. Blocking `/mcp` calls now reply as an SSE stream with 15s keepalives.
- When an agent's marker was missing, the recovery turn could abort the run with `undeclared result`. It now lists the declared results, and an undeclared answer takes `fail`.
- Locked containers now fail closed if any lock-down step fails, and a lock-down failure is told apart from the agent's own non-zero exit.
- Streamed agent text (e.g. opencode deltas) could attach to a `CLOCHE_RESULT` marker and corrupt the result name; a line break is now inserted.
- The agent image lacked `jq`, which module scripts need; it is now installed.
- `claim-task` dropped the attempt KV before its outputs were read; it is now kept.

## v3.27.0 — 2026-11-09

### Features

- Files in `.cloche/overrides/` named `*.merge.<ext>` (`.json`, `.yaml`, `.toml`) are merged into the matching project file (JSON Merge Patch, RFC 7386) instead of replacing it; parse errors and conflicts fail the run at container start, and `cloche validate` runs the same checks. A failed overrides copy is now also fatal. ([design](docs/plans/2026-11-07-override-merge-design.md))

### Notable fixes

- Override files no longer leak into result branches; they are recorded in a manifest and excluded at extraction.

## v3.26.1 — 2026-11-04

### Breaking changes

- The workflow-level `repos` field is now ignored (`cloche validate` and the daemon warn); repos are chosen per task instead. Migration: remove `repos = [...]` from `.cloche/*.cloche` workflows and supply the list via a `repos` field on list-tasks JSONL, or `cloche run --repos a,b` for runs with no task. Until then these workflows copy every configured repo, and repo-scoped intent requirements apply only to runs that have a list.

### Features

- Tasks choose the repos in their containers: only the selected repos plus their transitive `depends_on` are copied in and extracted, an unknown repo name fails before any container starts, and agents see the list as `CLOCHE_REPOS` / `{{ $repos }}`.
- A root repo (`path = "."`) is copied whole only when selected, or when a run has no list; otherwise containers get `.cloche/`, `.clocheignore`, `.claude/`, `CLAUDE.md` and `AGENTS.md`.
- Modules: shareable workflow packages in `.cloche/modules/<name>/` (`module.toml`, `exports`, `requires`, `credentials`), with `bind` statements (file-level and scoped) that choose which workflow fills a slot. `.cloche/project.cloche` binds the task-tracker phases (`list-tasks`, `claim-task`, `close-task`, `release-task`); `beads-tasks` and `github-tasks` ship as vendored modules. ([design](docs/plans/2026-10-13-modules-design.md))
- Added `cloche module` for managing modules; `cloche validate` and `cloche doctor` check a module's required host binaries and credentials.
- Each step's input is recorded (rendered prompt for agent steps; command, `CLOCHE_*` variables and key names for script steps; interval and condition for poll steps) and shown via `cloche status <id> --input` and an "in" affordance in the console.
- Added the Cloche guide, a seven-page walkthrough under `docs/guide/`.

### Notable fixes

- Attempt IDs are allocated from a counter and are 4 characters again, ending collisions that left tasks orphaned as pending.
- A run stopped on request no longer halts a `stop_on_error` loop.
- A step's execution error now follows its `timeout` or `fail` wire instead of aborting the run.
- Oversized agent output lines are spilled to a file and the path is passed on.
- Docker: base image is parsed from `FROM` lines only, project images with no base digest label are rebuilt, files that vanish while copying into a container are skipped, and each repo's git objects are copied after its refs. A new `.dockerignore` allowlist shrinks the image build context from about 4.7 GB.
- Intent scans of a project that lists its own root as a repo (`path = "."`) no longer abort on the root pass, and repair steps in host sub-workflows now see the validator report.
- The host step-log viewer resets its offset when a log is rewritten shorter.

## v3.25.3 — 2026-10-07

### Breaking changes

- Autonomous (workflow) containers now receive a `settings.json` reduced to its auth/env keys (`env`, `apiKeyHelper`, `forceLoginMethod`, `forceLoginOrgUUID`, `awsAuthRefresh`, `awsCredentialExport`, `otelHeadersHelper`); host hooks, model, effort/thinking, permissions and plugins are no longer copied in. Migration: if an agent step relied on host Claude Code preferences, move them into the step prompt or into the project's own configuration. Interactive consoles still get the full settings files.

### Features

- Intent requirements can be scoped to repositories: in multi-repo projects the scan runs one pass per repo, requirements carry a `scope.repos`, and a step only sees global requirements plus those for its own repo. `cloche intent list --repo/--global` and `cloche intent add --repo` expose the scope. ([design](docs/plans/2026-09-13-intent-continuity-design.md))
- Added `cloche project purge` and a console "Remove project…" action to remove a project and its stored state.
- Every agent step now records the exact prompt it was given (including injected requirements) next to its transcript.
- `cloche validate` and `cloche doctor` flag known config keys placed in the wrong table (e.g. a top-level `scan_after_tasks`, which was silently ignored).

### Notable fixes

- `CLOCHE_RESULT:` markers are now detected anywhere in agent output (wrapped in backticks or bold, followed by prose, or followed by more text), with the last marker winning, instead of requiring the marker to start its own line.
- `cloche stop` now actually cancels loop-dispatched runs; previously it only changed the run's recorded state while the agent kept running.
- Extraction now lands deliberate file deletions and restores tracked files matched by `.clocheignore`, reads agent commits as root with `safe.directory=*`, and reuses the base SHA the extract worktree was branched from.
- `merge-to-base` resolves stash-pop conflicts instead of orphaning the stash.
- `scan_after_tasks` is re-read on every scan trigger, so changing it in `config.toml` takes effect without restarting the daemon.
- Intent scans no longer leave `.cloche/intent` or the intent index dirty (which blocked later merges); the index now ignores itself and no longer rewrites a fresh index.
- Intent scans hand off domains and candidates as CSV with validate/repair steps, previous-step transcripts are condensed, and a failed injection degrades instead of failing the step.
- The console shows a host run's live container instead of "(removed)", and the log viewer scrolls horizontally when wrap is off.

## v3.24.18 — 2026-09-20

### Notable fixes

- Fixed the web console's global keyboard shortcuts to leave Cmd/Ctrl/Alt-modified keystrokes (e.g. Cmd+C, Ctrl+R) to the browser instead of firing a matching single-letter shortcut.
- Fixed the web console's Running row and task-detail facts row showing elapsed time that grew across a task's entire retry history; they now show time scoped to the current retry, with the cumulative total available as a tooltip.
- Fixed a failed Docker image build silently falling through to container start (surfacing only a confusing "image not found" error); a build failure now aborts the run immediately with the actual `docker build` output, and a build's output is streamed live into the run's log as a new `image-build` step.
- Fixed the web console's live log stream to resume gap-free after a dropped connection instead of risking a silently incomplete replay, and bounded both the daemon's per-run log history and the client's log buffer so a long-running task can't grow memory or the browser tab without limit.

## v3.24.14 — 2026-09-18

### Notable fixes

- Fixed the web console's per-repository sub-tabs: host workflow runs that touch more than one repository, or don't declare a single repo up front, are now attributed to every relevant repo sub-tab (and to a distinct "unattributed" count) instead of appearing only under "all repos".

## v3.24.11 — 2026-09-17

### Features

- The web console's task stack keeps a "Running" group visible even when empty (reading "0"), and its "Done" group can now be collapsed/expanded, with the choice persisted across sessions.
- The console gains a density toggle (bound to the `d` key) that switches between "Comfortable" and "Compact" spacing, persisted in `localStorage`.

### Console readability

- Readability pass on the web console: a four-step type scale with an 11px floor and brighter secondary text; two-line task-stack rows with the current step on its own line and ids never truncated; a dimmed log prefix with time-of-day stamps and step section breaks; project tabs separated from a quieter instruments cluster with the secondary views folded behind a "Views" menu; and a two-row facts block with a single focal cell in the step strip.

### Notable fixes

- Fixed long-running poll tasks showing an absurd duration like `2065h12m` in `cloche status`/`cloche list` and the web dashboard; durations now roll into days past 24h and drop to days-only past 7 days.
- Fixed the console log pane's step-scoped view showing stale or wrong output when a step name was shared between a host run and the container run it dispatched, and briefly flashing "no output" for a running step that just hadn't produced any yet.

## v3.24.0 — 2026-09-16

### Breaking changes

- Removed the web dashboard's older `GET /api/runs`, `GET /api/projects/{name}/runs`, and `GET /api/failed-tasks` endpoints, now that the task-stack API supersedes them. Migration: any script or integration polling those routes must switch to `GET /api/projects/{slug}/tasks/stack` (and the related task-stack/activity endpoints) — the old routes now 404.

### Features

- The web console now groups multi-repo projects by repository, with a sub-tab row to scope the task stack to one repo and per-repo running/needs-you badges.
- `cloche intent scan`'s `collect-sources` step now descends into every configured `[[repositories]]` entry, not just the project root, with independent per-repo cursors and a per-repo stats summary printed on the CLI.
- The web dashboard gains a "System" tab that surfaces tasks and runs with no owning project (e.g. `cloche run` invoked outside a registered project), which were previously invisible in the console.
- The task stack's "Done" group is now a fully paginated history of every completed task instead of just today's, with a stable cursor for loading further back.
- Task detail log navigation gains step-scoped stepping — `[`/`]` jump to the previous/next step, including child-run steps — with attempt switching moved to `Shift+[`/`Shift+]`.

### Notable fixes

- Fixed the console/CLI burn-rate display reading `0` while a step was still running; token usage now streams incrementally as a step executes, and in-flight totals are marked with a `~` prefix distinct from settled totals.
- Fixed `cloche intent apply-reconcile` failing when a reconcile agent legitimately had nothing to reconcile, and made host workflow failures always record which step failed instead of a bare "failed" with no explanation.
- Fixed multi-repo intent scanning so sources collected from a `[[repositories]]` sub-repo are correctly attributed to that repo end-to-end, including the dashboard's commit-diff links; `cloche intent scan` no longer aborts when `.cloche/config.toml` is missing.
- Fixed `cloche intent scan --full` being a silent no-op; it now actually forces a full re-scan.
- Fixed runs waiting at a `poll` step being miscounted and disappearing from the dashboard's active-run counts and "Running" group.
- Fixed the ledger dashboard's prompt-revision backfill running inline on every page request; it now runs once as a background sweep at daemon startup.

## v3.23.0 — 2026-09-15

### Breaking changes

- Renames the Go module path from `github.com/cloche-dev/cloche` to `github.com/swordsmanluke/cloche`, correcting it to match the actual repository owner. Migration: update any `go install github.com/cloche-dev/cloche/...` command or code importing the module to use `github.com/swordsmanluke/cloche` instead.

### Features

- Rebuilds the web console to match the "Console, restructured" reference design. The shell moves to a warm dark palette with an amber accent and a mono-first type ramp, with IBM Plex Mono/Sans now self-hosted as vendored `.woff2` files so the dashboard no longer fetches fonts from Google at runtime.
- Task stack rows gain a coloured status dot, a two-line task id and title, and a right-aligned elapsed/reason column, so a task's state is legible at a glance instead of inferred from which group it sits under.
- The task detail header becomes a single identity line — task id, state pill, title, actions — over a horizontal facts band, with attempt history inline as chips rather than a separate row of tabs.
- Step strips render as one continuous progression, with a spawned child run's steps shaded and indented inline after their parent step.
- The log pane replaces its form-control toolbar with a flat status band (scope, type-filter chips, a click-to-toggle live/follow indicator, line count) and colours log content semantically — tool calls, and pass/fail/warning output — instead of tinting whole lines by source type.
- The tab bar and daemon instruments become one flush bar carrying loop state, slot occupancy as pips, burn rate and daemon version.
- The foot bar now shows a packed activity ticker and a short set of key hints contextual to the selected task's state, with new shortcuts for following the live log (`f`) and releasing or closing an open needs-you task (`r`/`x`).
- The built-in `intent-scan` workflow now commits any changes it writes under `.cloche/intent/` (requirements, `domains.yaml`) itself, scoped strictly to that path, instead of leaving the working tree dirty for a human to commit.

### Notable fixes

- Fixed a race where a step timing out could have its agent-session stream teardown misclassified as a transport error instead of a clean cancellation, which could surface as a spurious step failure right at the timeout boundary.

## v3.22.0 — 2026-09-15

### Breaking changes

- The `CLOCHE_RESULT` marker emitted by agent steps is now framed with a per-step random nonce (`CLOCHE_RESULT:{{ $result_nonce }}:<name>`), so a stray mention of the literal marker string inside an agent's own transcript can no longer be mistaken for the real terminal marker. Migration: any custom `.cloche/prompts/*.md` template or `agent_command` script that hardcodes `CLOCHE_RESULT:<name>` must switch to `CLOCHE_RESULT:{{ $result_nonce }}:<name>` (or read the `CLOCHE_RESULT_NONCE` env var); script/poll/skip steps are unaffected.
- An agent step that exits 0 without ever emitting a `CLOCHE_RESULT` marker is now classified `fail` instead of `success`. Migration: custom `agent_command` scripts or agents that relied on a bare `exit 0` for success must explicitly emit the marker.
- `cloche list` gains a TYPE column, and `cloche list --runs` an ORIGIN column, distinguishing built-in/automatic runs (e.g. the new automatic intent-scan) from user-initiated ones. Migration: scripts that parse `cloche list` output by column position must account for the inserted columns.

### Features

- **Intent Continuity.** A new standing-requirements system: `.cloche/intent/` holds durable project requirements extracted by a scan pipeline (`cloche intent scan`, now also runnable with no project setup as a built-in workflow) and auto-injected into agent-step prompts as a "## Standing project requirements" block (opt out per step/workflow with `intent_tracking = false`). The scan now runs automatically after the first completed `main` task by default (`intent.scan_after_tasks = true`) and uses a real embedding backend (ONNX Runtime, `intent.model` config key) for retrieval. Manage requirements with the new `cloche intent list/show/edit/disable/enable/add/preview/scan` commands or the new Intent panel on the web dashboard. ([design](docs/plans/2026-09-13-intent-continuity-design.md))
- **Web console redesign.** The multi-page web dashboard (Projects, Project Detail, Runs, Run Detail, Task Detail) is replaced by a single-page console: a project tab bar, a task stack (Needs you / Running / Queued / Done today), and a full-width task detail pane with attempt tabs and live logs; old dashboard URLs redirect into the new routes for one release. New overlays add a per-project Ledger (pass-rate history, attempts/tokens to success), an activity stream, a Containers view (retained containers and disk usage), and a "parked" pane for replying to help-channel threads without leaving the console.
- **"Needs you" attention dashboard.** `cloche status` and the console now surface a "Needs you" set — parked runs, stale tracker claims, repeated failures, long-running polls — with one-click actions (release claim, close/cancel in the issue tracker via a new optional host-workflow contract, run-once, mute).
- Orchestration loop concurrency occupancy is now visible: `cloche status`/`cloche loop status` show a `Slots: <busy>/<max> busy · <queued> queued` line, and the web dashboard exposes the same data via a new endpoint.
- `cloche doctor` gained project-scoped checks (config, workflow syntax, image build, agent-binary version) and `--project`/`--timeout` flags; `cloche init` gained `--ssh-key`/`--non-interactive`. Also new: `cloche logs --step`, `cloche set -f <file>`, `cloche project repos list`, `cloche loop status`.

### Notable fixes

- Fixed the orchestration loop treating a run parked at a `poll` step as still occupying a concurrency slot, which could block other tasks from launching under `MaxConcurrent: 1`.
- Fixed the web dashboard silently failing to rebind its port after a daemon restart when a stale process still held it; the daemon now retries with backoff and reports listener health via `cloche health`.
- Fixed several `CLOCHE_RESULT` marker false negatives: markers dropped after long agent sessions, markers embedded in a stream-JSON `result` event on the host execution path, and prompts with no declared results missing marker instructions entirely.
- Fixed web dashboard project links 404ing when two projects shared a directory basename, by giving each project a URL-safe slug distinct from its display label.
- Fixed `workflow_name` dispatch steps being killed by a flat 30-minute default timeout instead of one derived from the target sub-workflow's own step timeouts.
- Fixed `agent_name` token-usage attribution reading the wrong config key, which had left most workflows' usage unattributed (existing rows are backfilled).
- Fixed agent step transcripts being lost entirely when a step was killed mid-flight (timeout, abort, container stop, park); output is now persisted as it streams.

## v3.20.2 — 2026-08-30

### Notable fixes

- Host-side agent steps in the same project no longer contaminate each other's logs when runs execute concurrently: same-named steps from different runs used to append to one shared `.cloche/output/<step>.log` file, interleaving output and re-injecting stale results into later `{previous_output}` prompts.

## v3.20.1 — 2026-08-29

### Breaking changes

- The self-evolution system has been removed. Migration: delete any `[evolution]` block from your `.cloche/config.toml` — it is no longer read; `cloche project` no longer prints an `evolution:` line.

### Features

- `cloche init --new` now bundles the `docs/init/` tutorial series into `.cloche/docs/init/` in the generated scaffold, so getting-started docs are available offline next to the files they describe.

### Notable fixes

- `cloche doctor`'s agent check no longer always fails with "CLOCHE_ADDR not set"; it now checks the baked-in `cloche-agent` binary in the project's container image and warns on a version mismatch instead.

## v3.19.8 — 2026-08-14

### Notable fixes

- `cloche init --new` now commits the generated scaffold automatically (skip with `--no-commit`), since containers are seeded from a clean git snapshot and an uncommitted scaffold silently broke the first `cloche loop` run; `cloche loop` also now builds the project's Docker image automatically on first use instead of failing with a missing-image error.

## v3.19.7 — 2026-08-14

### Features

- `cloche init --new` now bootstraps [beads](https://github.com/steveyegge/beads) (`bd`) task tracking by default, replacing the hand-rolled `task_list.json` flow: `bd`-backed scripts handle listing, claiming, and closing tasks with a real dependency gate, the daemon now pre-creates the result branch/worktree instead of a hand-rolled `prepare-merge.py`, task data is passed explicitly through the KV store via a new `prepare-prompt` step, and six new `docs/init/` tutorials walk through the generated setup. `cloche doctor` gains a beads check.

### Notable fixes

- Docker runtime: the root chown+gosu ownership wrapper now applies to session-mode `cloche-agent` invocations, not just the default workflow-file command. Previously the agent could fail immediately with a permissions error creating `.cloche/output` on a fresh project's first loop run.
- `cloche list` gains a working `--issue`/`-i` exact-match filter. The flag was already used by generated dependency-gate scripts but silently ignored, so the gate could match any succeeded run anywhere rather than the intended task.
- `cloche list` now truncates titles and error messages by rune instead of by byte, so multibyte characters are no longer split into invalid UTF-8.

## v3.19.6 — 2026-08-11

### Breaking changes

- Workflow `repos = [...]` declarations are now enforced at runtime for container seeding, not just documented intent — only the declared repositories (or, for workflows sharing a `container.id`, the union of their declarations) are copied into the container and extracted as result branches. Migration: audit each workflow's `repos` declaration and add any repository it actually needs; repositories not listed are no longer copied in automatically.

### Notable fixes

- Containerized agent steps no longer abort with a missing prompt. The `.cloche/runs/<run-id>` bind mount now sources from the live project directory instead of the temporary snapshot used to seed the container, a regression introduced by the v3.19.0 clean-snapshot container seeding.

## v3.19.0 — 2026-07-18

### Breaking changes

- Workflow steps can no longer declare or wire a result named `parked` — it is now reserved, like `done`/`abort`, produced by the new help-channel park mechanism. Migration: rename any step result named `parked` in your `.cloche` workflow files.

### Features

- **Help channel: agents can now ask a human and wait for a reply.** The `ask_user` MCP tool and `clo ask` open a help thread and block until answered; `cloche threads` lists, shows, and replies to threads from the CLI. ([design](docs/plans/2026-07-17-help-channel-design.md))
- **Help channel: parking.** If an `ask_user` / `clo ask` question goes unanswered past `park_after` (default 5m), the run's container is committed and stopped instead of blocking indefinitely; replying via `cloche threads reply` resumes it. Use `--no-park` on `clo ask` to keep the old block-in-place behavior for steps that can't safely replay. `cloche status` and `cloche list` show parked/pending-question state. ([design](docs/plans/2026-07-17-help-channel-design.md))
- **Help channel: Slack integration.** Configure one or more `[[help.channel]]` tables in the daemon config to also deliver questions to Slack (Socket Mode), with optional per-project channel routing via `channel_map`. ([design](docs/plans/2026-07-17-help-channel-design.md))
- `cloche shutdown --restart` and daemon relaunches now persist stdout/stderr to `~/.config/cloche/cloched.log` (override with `CLOCHE_LOG`) instead of discarding them.

### Notable fixes

- Container snapshots seeded from a host workflow's mid-run git state are now real git clones (with `.git` and nested `[[repositories]]` checkouts intact) instead of bare archived trees, so in-container `git` commands and nested-repo workflows no longer fail with "not a git repository" or missing-directory errors.

## v3.18.3 — 2026-07-14

### Breaking changes

- `cloche loop once` now launches the next ready task and stops the loop immediately, rather than blocking until that run finishes. Migration: scripts that relied on `cloche loop once` blocking until completion and exiting with the run's success/failure status must instead track the launched run separately with `cloche poll` or `cloche list`; exit 0 now means "a task was launched," exit 1 means "nothing was assignable."

## v3.18.2 — 2026-07-01

### Breaking changes

- Workflow blocks in `.cloche` files now require bare identifiers instead of quoted strings (`workflow name {` replaces `workflow "name" {`), aligning workflow names with the existing step and agent name syntax. Migration: in every `.cloche` file, change `workflow "name" {` to `workflow name {`. `workflow_name = "..."` inside step config and any prose references that use quoted names are unaffected.

### Features

- **`token-limit` config key.** Agent steps and workflows can now be bounded by an output-token ceiling to prevent runaway runs from consuming excessive budget. Declare `token-limit = N` on a step or workflow block; a step that exceeds its ceiling produces a `token-limit` result (implicit wire to `abort`); cumulative output across all steps is checked against the workflow-level ceiling. Per-step default is 500 000 output tokens; workflow default is 2 000 000; use `-1` to disable enforcement or `0` to abort immediately without running the step.

- **`cloche loop stop --hard`.** A new `--hard` flag on `cloche loop stop` parks all in-flight and resumable runs so they do not auto-resume on the next daemon restart. Plain `cloche loop stop` continues to halt new dispatch but leaves runs resumable; `cloche loop stop --hard` is the correct command before rebuilding or restarting the daemon. `cloche loop status` reports the count of parked runs.

- **`cloche resume` now rebuilds the container fresh and re-applies workspace state.** Resuming a failed run previously reused the exact container image from the original attempt, so Dockerfile fixes had no effect without starting a brand-new run. By default, `cloche resume` now rebuilds the container from the project image (picking up any Dockerfile changes) and re-applies the latest workspace snapshot from the failed attempt before the failed step is retried. Use `--no-rebuild` to keep the previous behavior (reuse committed container plus snapshot), or `--clean` to rebuild fresh without re-applying the snapshot. ([design](docs/plans/2026-05-28-resume-rebuild-preserve-workspace.md))

- **Vertical workflow: design-preparation phase (Phase 0.5).** When a feature requires architectural decision-making before implementation, the vertical workflow now runs a design stage that writes a design document, opens a pull request for human review, incorporates reviewer feedback, and records the approved design before proceeding to the BDD test-plan phase. ([design](docs/design/vertical-workflow.md))

- **Vertical workflow: no PR gates for implementation layers.** Layer, test-plan, and docs phases now push branches directly to origin and advance automatically without waiting for a GitHub pull request review; the `open-*-pr`, `poll-*-pr`, and `address-*-feedback` steps are removed from those phases. A layer that gets stuck fails immediately with a `document-stuck` report visible in `cloche logs`, rather than blocking on a stalled PR; `finalize` fast-forward-merges the rebased stack into the base branch and deletes the stack branches from origin. ([design](docs/design/vertical-workflow.md))

### Notable fixes

- Containers are now seeded from a clean `git archive` snapshot at baseSHA rather than from the live working tree. Host workflow steps check out branches in the project's shared working tree; seeding from that mutable directory caused stale or mid-checkout state to be committed into the container, which was then finalized back over `main` and repeatedly corrupted it. The daemon now materializes a clean snapshot via `git archive` before each container start and falls back to the live tree if the archive step fails (non-git directory, empty baseSHA, or archive error).

## v3.15.14 — 2026-05-21

### Notable fixes

- `{{ $task_id }}` now resolves correctly in agent prompts running inside host workflows; previously the host executor left it empty, breaking any prompt or shell command that embedded it (e.g. `bd show "{{ $task_id }}"`).

## v3.15.13 — 2026-05-21

### Breaking changes

- Inside `{{! }}` and `{{@ }}` directive bodies, `{{ $name }}` nested syntax no longer resolves; use bare `$name` instead. Migration: replace `{{! echo {{ $var }} }}` with `{{! echo $var }}` and `{{@ {{ $var }}.txt }}` with `{{@ $var.txt }}` in your prompt files.

## v3.15.12 — 2026-05-19

### Features

- Prompt templates: prompt files now support `{{ }}` directives — `{{ $name }}` for built-in variables and KV-store lookups, `{{! cmd }}` to inline shell output, and `{{@ path }}` to inline file contents. Expansion happens before the agent is invoked; any unresolvable directive fails the step early. Legacy `{task_description}` and `{previous_output}` placeholders continue to work with a deprecation warning. ([design](docs/plans/2026-05-18-prompt-templating-design.md))

## v3.15.10 — 2026-05-18

### Features

- Multi-repo extraction: container sub-workflows that declare `repos = [...]` now extract changes into per-repository worktrees and branches, with branch and path metadata stored per repo in the KV store. ([design](docs/plans/2026-04-14-cloche-extract-design.md))
- The streaming prompt adapter now supports opencode as a first-class agent command, parsing structured JSON events (text deltas, tool calls, and token usage) so agent steps using opencode produce complete `implement.log` output.

### Notable fixes

- Container workflows now correctly propagate `container { agent_command = ... }` and `container { agent_args = ... }` into step config instead of silently falling back to Claude.

## v3.15.9 — 2026-05-16

### Notable fixes

- Live log streaming and aggregation for nested host sub-workflow steps: inner step events now appear in `cloche logs -f` in real time, and their output is written to the parent run's `full.log` without a spurious `[script]` wrapper; container sub-workflow output is no longer duplicated in the live stream.

## v3.15.7 — 2026-05-15

### Breaking changes

- The `default` field in `[[repositories]]` config entries is removed; `cloche project repos list` now shows a `URL` column header instead of `FLAGS`. Migration: remove `default = true` from any `[[repositories]]` blocks in `.cloche/config.toml`; the default repository is now implicitly the single declared entry.

### Features

- New `skip` step config key: any step type (`agent`, `script`, `workflow`, `poll`, `human`) may declare a shell command that runs before the step executes; exit 0 bypasses the step and routes via the chosen wire (default `success`), non-zero runs the step normally; skipped steps appear as `skipped` in `cloche status` and do not count against `max_attempts`. ([design](docs/design/skip-scripts.md))
- `CLOCHE_TASK_ID`, `CLOCHE_RUN_ID`, `CLOCHE_ATTEMPT_ID`, and `CLOCHE_PROJECT_DIR` are now injected into agent process environments when an agent step runs inside a host workflow, enabling `cloche get`/`cloche set` calls from within those steps.
- `cloche project` now shows a deprecation warning with `[[repositories]]` migration instructions when no repository configuration is present in `.cloche/config.toml`; `ListRepositories` auto-seeds a root-path repository on first access for backward compatibility.

### Notable fixes

- `cloche project` (and `GetProjectInfo`) now correctly discovers host workflows from any `.cloche` file by inspecting the `host {}` block rather than treating only `host.cloche` as a source of host workflows.

## v3.15.1 — 2026-05-13

### Breaking changes

- Bot credential configuration for the agent image changed from bare SSH key files to an optional `gituser.toml` file. Migration: if you previously had `.cloche/credentials/id_ed25519` set up, create `.cloche/credentials/gituser.toml` with `name`, `email`, and `ssh_key` fields pointing to your existing key file (see `.cloche/setup-credentials.sh` for the schema).

### Notable fixes

- `make install` now succeeds on a fresh clone without requiring pre-existing credential files in `.cloche/credentials/`.

## v3.15.0 — 2026-05-13

### Features

- **Repository primitive** (cloche-em50). Declare `[[repositories]]` in `.cloche/config.toml`; workflows reference them via `repos = [...]`; steps pin a specific repo via `repository = "x"`. `cloche project` displays them; new `cloche project repos list` produces a machine-readable view. The container-building runtime will use the workflow's `repos` field to know which repositories to copy into `/workspace/<repo>/`.
- **Vertical development workflow** for layered feature delivery: `cloche run vertical` walks a feature through BDD test-plan → layered implementation (PR per layer) → docs → finalize. See `docs/design/vertical-workflow.md`.
- `verify-changes.sh` now runs `go build ./...` so workflow runs fail fast on non-compiling commits.
- New `[git]` config section (`name`, `email`, `ssh_key`) for per-project bot git identity; exports `CLOCHE_GIT_AUTHOR_NAME`, `CLOCHE_GIT_AUTHOR_EMAIL`, and `CLOCHE_GIT_SSH_COMMAND` to host scripts and uses them for extraction commits. ([design](docs/plans/2026-04-21-git-identity-design.md))
- `cloche init` now offers an interactive SSH key setup flow and accepts `--non-interactive` / `--ssh-key <path>` flags; when the project has a GitHub remote, shows the direct URL for adding a deploy key. ([design](docs/plans/2026-04-21-git-identity-design.md))
- `cloche doctor` now checks that the configured `[git] ssh_key` file exists and is readable (warning, not fatal).
- New `cloche debug goroutines` and `cloche debug state` subcommands for runtime introspection of the daemon; requires `cloched --debug-addr <addr>` or `CLOCHE_DEBUG` env var.

### Notable fixes

- `cloche stop` now synthesizes a `fail` result for the active step and walks fail-branch wires (e.g. `unclaim`) before the run transitions to `cancelled`.
- Step logs from in-flight steps are now flushed to disk on run teardown, so `cloche logs` returns output even when a run fails mid-execution.
- Workflow-level `container { image = "..." }` is now correctly used when dispatching sub-workflows via `workflow_name`; previously the daemon default was always used instead.
- `cloche shutdown --restart` now waits for the old daemon to exit before spawning a replacement, preventing two daemons from running simultaneously.
- Container startup failures now surface within ~2 minutes with diagnostic container logs, instead of blocking silently until the 30-minute step timeout.
- External directory and file symlinks in a project are now inlined in the container tar archive, preventing Docker tarslip protection from silently truncating the workspace.
- Step log files now accumulate across loop iterations instead of being overwritten on each pass, preserving the full history in `cloche logs`.
- Nested `.cloche/` project directories no longer cause the daemon to spawn duplicate orchestration loops that race over the same task queue.

## v3.14.21 — 2026-05-12

### Features

- Repository support: declare named source-code repositories in `[[repositories]]` config.toml entries; annotate them with remote URLs via top-level `repository "name" { ... }` blocks in `.cloche` files; reference them from workflows with `repos = ["name"]`. `cloche project` now shows a `Repositories:` section; `cloche project repos list` prints the repository table.

## v3.14.18 — 2026-05-05

### Features

- New `[git]` config section (`name`, `email`, `ssh_key`) for per-project bot git identity; exports `CLOCHE_GIT_AUTHOR_NAME`, `CLOCHE_GIT_AUTHOR_EMAIL`, and `CLOCHE_GIT_SSH_COMMAND` to host scripts and uses them for extraction commits. ([design](docs/plans/2026-04-21-git-identity-design.md))
- `cloche init` now offers an interactive SSH key setup flow and accepts `--non-interactive` / `--ssh-key <path>` flags; when the project has a GitHub remote, shows the direct URL for adding a deploy key. ([design](docs/plans/2026-04-21-git-identity-design.md))
- `cloche doctor` now checks that the configured `[git] ssh_key` file exists and is readable (warning, not fatal).
- New `cloche debug goroutines` and `cloche debug state` subcommands for runtime introspection of the daemon; requires `cloched --debug-addr <addr>` or `CLOCHE_DEBUG` env var.

### Notable fixes

- `cloche stop` now synthesizes a `fail` result for the active step and walks fail-branch wires (e.g., `unclaim`) before the run transitions to `cancelled`.
- Step logs from in-flight steps are now flushed to disk on run teardown, so `cloche logs` returns output even when a run fails mid-execution.
- Workflow-level `container { image = "..." }` is now correctly used when dispatching sub-workflows via `workflow_name`; previously the daemon default was always used instead.
- `cloche shutdown --restart` now waits for the old daemon to exit before spawning a replacement, preventing two daemons from running simultaneously.
- Container startup failures now surface within ~2 minutes with diagnostic container logs, instead of blocking silently until the 30-minute step timeout.
- External directory and file symlinks in a project are now inlined in the container tar archive, preventing Docker tarslip protection from silently truncating the workspace.
- Step log files now accumulate across loop iterations instead of being overwritten on each pass, preserving the full history in `cloche logs`.
- Nested `.cloche/` project directories no longer cause the daemon to spawn duplicate orchestration loops that race over the same task queue.

## v3.14.0 — 2026-04-15

### Breaking changes

- DEPRECATION: Wire output mapping syntax (`step:result -> next [ VAR = output.field ]`) has been removed. 
  **Migration**: use `cloche get/set` commands in place of `[ KEY = output.field ]` clauses on wire definitions.
- DEPRECATION: `step x { feedback = "true" }` the `feedback` Step config key has been removed. 
  **Migration**: to pass a preceding step's output into a prompt, use `{previous_output}` in prompt templates or read `$CLOCHE_PREV_OUTPUT` in script Steps.
- DEPRECATION: `CLOCHE_STEP_OUTPUT` is no longer set. 
  **Migration**: update scripts to print output directly to stdout rather than writing directly to the output capture file path.

### Features

- Added `cloche extract <id>` command to copy a container's `/workspace` to a git branch/worktree or a plain directory on the host. ([design](docs/plans/2026-04-14-cloche-extract-design.md))
- Added `changelog` and `release` host workflows for automated changelog generation and release tagging/publishing. ([design](docs/plans/2026-04-15-release-process-design.md))
- All binaries now accept `version` as a subcommand (`cloche version`, `cloched version`, `cloche-agent version`, `clo version`) in addition to `-v`/`--version`.
- `cloche logs` now supports compound step names of the form `subWorkflow:step` (e.g., `develop:implement`) to address individual steps within a sub-workflow's logs.
- `cloche init` now creates `prompts/`, `overrides/`, and `scripts/` subdirectories automatically.

### Notable fixes

- Container logs are now extracted from sub-workflow steps even when the parent context times out, preserving logs for post-mortem investigation.

