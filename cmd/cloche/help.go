package main

import (
	"fmt"
	"os"
)

// subcommandHelp maps each subcommand to its detailed help text.
// Help text is formatted for LLM consumption: structured, explicit, with examples.
var subcommandHelp = map[string]string{
	"init": `cloche init — Initialize or re-register a Cloche project

The bare command is safe to run on any existing project: it ensures
the .cloche/ directory exists, creates or updates .cloche/config.toml
(setting active = true), adds .gitignore entries for runtime state, and
writes the global daemon config if absent.

Use --new for first-time setup to generate workflow files, Dockerfile,
and prompt/script templates.  Use --install-shell-helpers once per
machine to install shell tab-completion.

Usage:
  cloche init [-n | --new] [--install-shell-helpers]
              [--workflow <name>] [--base-image <image>]
              [--agent-command <cmd>] [--no-llm] [--no-commit]
              [--ssh-key <path>] [--non-interactive]

Flags:
  -n, --new                 Generate workflow files, Dockerfile, prompts, and
                            scripts (first-time project setup). Existing files
                            are skipped.
  --install-shell-helpers   Install bash/zsh completion scripts and add a
                            source line to the shell rc file. One-time per
                            machine, not per project.
  --workflow <name>         Workflow file name for --new (default: "develop")
  --base-image <image>      Base Docker image for --new Dockerfile
                            (default: "cloche-agent:latest")
  --agent-command <cmd>     LLM command for the --new analysis phase
                            (overrides config and env)
  --no-llm                  Skip the LLM-assisted placeholder filling phase
  --no-commit               Skip the automatic scaffold commit (--new only)
  --ssh-key <path>          Configure a project-specific git push key from an
                            existing private key file, non-interactively.
  --non-interactive         Skip the interactive SSH key setup prompt entirely
                            (no key is configured unless --ssh-key is also
                            given). Useful for scripted/CI init runs.

SSH key setup: without --ssh-key or --non-interactive, and when stdin is a
terminal, init interactively offers to configure a project-specific git push
key (use an existing key, generate a new one, or skip).

Core behavior (always, no flags needed):
  .cloche/                   Directory created if missing
  .cloche/config.toml        Created with active = true, or updated in-place
  .gitignore                 Runtime-state entries added if missing
  ~/.config/cloche/config    Global daemon config created if absent

Additional files created by --new (skipped if already exist):
  .cloche/<name>.cloche              Workflow definition
  .cloche/host.cloche                Host orchestration workflow
  .cloche/Dockerfile                 Container image definition
  .cloche/prompts/implement.md       Prompt for the implement step
  .cloche/prompts/fix-tests.md       Prompt for the fix-tests step
  .cloche/scripts/get-tasks.py       Print ready beads tasks as JSONL
  .cloche/scripts/claim-task.py      Mark task in_progress in beads
  .cloche/scripts/prepare-prompt.py  Write task prompt file, publish path in KV
  .cloche/scripts/close-task.py      Close completed task in beads
  .cloche/scripts/unclaim.py         Reset task to open and stop loop
  .cloche/modules/merge/             merge module: merge-result, discard-result
  .cloche/docs/init/                 Bundled getting-started tutorials
  .cloche/version                    Schema version marker

Beads bootstrap (--new only): if the bd CLI is installed and .beads/ does not
exist yet, init runs 'bd init' and creates two starter validation tasks (the
second depends on the first). If bd is missing, a warning with install
instructions is printed and the scaffold is still generated. The task tracker
is swappable — see .cloche/docs/init/6-swapping-the-task-tracker.md.

Scaffold commit (--new only): the generated files are committed automatically
(message "Add cloche scaffold"), because containers are seeded from a clean
git snapshot of the last commit — uncommitted files are invisible in the
container. Skipped with --no-commit, when not in a git repository, or when
you already have staged changes; in those cases commit the scaffold yourself
before running the loop.

Getting started tutorials: --new bundles the docs/init/ tutorial series into
the project at .cloche/docs/init/, walking through the generated setup one
step at a time.

LLM command resolution order (--new only):
  1. --agent-command flag
  2. CLOCHE_AGENT_COMMAND environment variable
  3. Global config [daemon] llm_command
  4. claude if available on PATH
  Falls back gracefully with a warning if no LLM is available.

Examples:
  cloche init                                      # register existing project
  cloche init --new                                # first-time project setup
  cloche init --new --workflow build --base-image python:3.12
  cloche init --install-shell-helpers              # one-time shell completion setup
`,

	"doctor": `cloche doctor — Diagnose Cloche infrastructure

Checks every layer of the setup stack in order and prints a status line for
each check. Exits with code 1 if any check fails.

Checks always performed:
  1. Docker daemon reachable
  2. Base image exists (cloche-base:latest or cloche-agent:latest)
  3. Daemon reachable via gRPC (GetVersion)
  4. Agent authentication credentials present (soft check — warning only)
  5. Git SSH key configured and readable (soft check — warning only)
  6. Beads CLI (bd) available for task tracking (soft check — warning only)

Additional checks, only when run inside a project with a .cloche/ directory:
  7. Project config (.cloche/config.toml) parses and has no common issues
  8. Workflow syntax (same validation as "cloche validate")
  9. Project Docker image was built from the current project directory
  10. Project Docker image builds successfully
  11. Agent binary inside the built image runs and matches the host version

Usage:
  cloche doctor [--verbose] [--project <dir>] [--timeout <duration>]

Flags:
  --verbose, -v          Show the detail string for passing checks too (e.g.
                        which image or SSH key path was found), not just for
                        warnings/failures.
  --project <dir>       Project directory to check (default: current directory).
                        Determines whether the project-only checks (7-11) run.
  --timeout <duration>  Timeout for the agent-binary check's container run
                        (default: 60s). Accepts a Go duration (e.g. "2m").

Examples:
  cloche doctor
  cloche doctor --verbose
  cloche doctor --project /path/to/project
  cloche doctor --timeout 2m
`,

	"health": `cloche health — Show project health summary

Queries the daemon's HTTP API for a summary of registered projects and
their pass/fail test counts.

Usage:
  cloche health [--project <dir>]

Flags:
  --project <dir>    Scope the summary to one project directory, instead of
                     listing all registered projects. The daemon maps the
                     directory to its registered project, so this works
                     from any checkout.

Environment:
  CLOCHE_HTTP    Daemon HTTP address (e.g. "localhost:8080"). Required.

Examples:
  export CLOCHE_HTTP=localhost:8080
  cloche health
  cloche health --project /home/user/workspace/my-app
`,

	"run": `cloche run — Launch a workflow run

Starts a new workflow run. Without --issue, a User-Initiated task is created
automatically and a task ID is printed alongside the run ID.

Usage:
  cloche run <workflow>[:<step>] [--prompt "..."] [--title "..."] [--issue ID] [--repos a,b] [--base branch] [--keep-container]

Arguments:
  <workflow>           Name of the workflow to run: either a
                       .cloche/<workflow>.cloche file in the project, or a
                       built-in workflow name (e.g. "intent-scan") not
                       overridden by a project file of the same name.
  <workflow>:<step>    Run starting at a specific step within the workflow.
                       Execution begins at <step> instead of the entry step.

Flags:
  --prompt "..."       Prompt text passed to agent steps. Also available as
  -p "..."             the short form.
  --title "..."        Human-readable title for the run (shown in status/list).
  --issue ID, -i ID    Associate an existing task/issue ID with the run.
                       Without this flag, a User-Initiated task is created.
  --repos a,b          Comma-separated repository names (from [[repositories]])
                       the run touches.
  --base <branch>      The branch the run starts from and lands on. Stored as
                       the task's base branch, replacing a stored one. It must
                       exist locally or as origin/<branch> in every repo in
                       --repos (all configured repos when omitted; the project
                       directory when none are configured). A local branch wins
                       over origin/<branch> and nothing is fetched.
  --keep-container     Do not remove the container after the run completes.
                       Useful for debugging.

Base branch:
  A run starts from its base branch, and the merge module lands the result
  there. It is the first of:
    1. --base <branch>
    2. with --issue, the base branch stored on that task (set by an earlier
       --base, or by the task loop from the task's base_branch field or
       base:<branch> label)
    3. local main, even if another branch is checked out. A repository with no
       local main uses its checked-out branch; origin/main alone does not count.
  A base from 1 or 2 that cannot be resolved is an error, with no fallback.
  The default is never stored on the task. A resumed run keeps its base.

  To stack work, cut a branch per layer from the one below and run each with
  --base on its own branch; main is untouched until you land the stack.

The command prints the workflow ID, task ID, and attempt ID on success.
Use the task ID with "cloche status", "cloche logs", and "cloche list".

Examples:
  cloche run develop --prompt "Add a /health endpoint"
  cloche run develop -p "Fix the broken CSV parser" --title "CSV fix"
  cloche run develop:review -p "Check the implementation"
  cloche run build --keep-container
  cloche run develop -p "Fix auth bug" -i TASK-123
  cloche run develop -p "Backport the fix" --base release/1.x
  git branch feature/a main && cloche run develop -p "Layer 1" --base feature/a
`,

	"resume": `cloche resume — Resume a failed workflow run

Re-attempts a failed workflow run from a specific step. By default the
container is rebuilt fresh from the project config image (picking up any
Dockerfile fixes) and the latest workspace snapshot from the failed run is
re-applied before the failed step is retried.

Usage:
  cloche resume [--no-rebuild|--clean] <task-id>
  cloche resume [--no-rebuild|--clean] <run-id>
  cloche resume [--no-rebuild|--clean] <workflow-id>
  cloche resume [--no-rebuild|--clean] <step-id>

Flags:
  --no-rebuild   Reuse the committed container from the failed run instead
                 of rebuilding; the workspace snapshot is still re-applied.
  --clean        Rebuild the container fresh but start from a clean
                 workspace (do not re-apply the snapshot).
                 --no-rebuild and --clean are mutually exclusive.

Arguments:
  <task-id>      Task identifier (e.g. TASK-123 or cloche-k4gh).
                 Finds and resumes the latest failed run for that task.
  <run-id>       Run identifier (e.g. pqpm-main), resolved server-side to its
                 task and latest failed attempt.
  <workflow-id>  Colon-separated workflow identifier. Accepted formats:
                   attempt:workflow         (e.g. a133:develop)
                   task:attempt:workflow    (e.g. TASK-123:a41k:develop)
                 Resumes from the first failed step.
  <step-id>      Colon-separated step identifier. Accepted formats:
                   attempt:workflow:step    (e.g. a133:develop:review)
                 Resumes from that specific step.

Step-specific resume behavior:
  script step    Reruns the script fresh. Updated scripts are picked up.
  prompt step    Resumes the conversation (Claude: -c flag with "retry"
                 prompt) instead of starting a new one.
  workflow step  Same as script — starts the step again, passing values
                 from previous steps' output.

Prerequisites:
  - The workflow run must be in a failed state.
  - For container workflows, the container must still exist.

Examples:
  cloche resume TASK-123
  cloche resume a133:develop
  cloche resume TASK-123:a41k:develop
  cloche resume a133:develop:implement
`,

	"status": `cloche status — Check task or daemon status

Without an ID, shows a daemon status overview for the current project.
With a task ID, shows the latest attempt status for that task.
With a step ID and --input, prints the input that step ran with.

Usage:
  cloche status [<task-id>] [--all]
  cloche status <step-id> --input

Arguments:
  <task-id>   A task ID. When omitted, shows a daemon status overview.

Flags:
  --all        Show global stats instead of project-specific stats (overview mode).
  --input      Print the recorded input of the step named by the ID: the fully
               rendered prompt an agent step was given (template filled in,
               requirements injected), or a script/poll step's command and
               environment summary. One block per execution attempt, oldest
               first, so a retried step shows its original and retry prompts.
               The ID must name a step: <attempt>:<workflow>:<step>,
               <task>:<attempt>:<step> or <task>:<attempt>:<workflow>:<step>.
               Kept separate from "cloche logs" on purpose — logs are what a
               step produced, this is what it was given.
  --no-color   Disable ANSI color output (also respects NO_COLOR env var).

Output (task ID):
  Task        Task identifier
  Title       Human-readable title (if set)
  Status      Current task status
  Project     Project directory
  Attempt     Latest attempt ID
  Result      running, succeeded, failed, or cancelled
  Ended       End timestamp (if complete)
  Parked      Shown when a help-channel ask went unanswered past park_after:
              "parked — awaiting reply: <title> (<channel>/<name>)". Reply
              with "cloche threads reply <channel>/<name> ..." to resume.

Output (no ID — daemon overview):
  Daemon version
  Project name and concurrency (if in project directory)
  Orchestration loop status
  Successful / total runs in the past hour
  Active run count with per-run duration

Examples:
  cloche status TASK-123
  cloche status
  cloche status --all
  cloche status a3f7:develop:implement --input
`,

	"logs": `cloche logs — Show logs for a task, attempt, workflow run, or step

Streams or displays log output. The first argument accepts any level of
the ID hierarchy.

Usage:
  cloche logs <id> [--step <name>] [--type <full|script|llm>] [-f] [-l <n>]

Arguments:
  <id>    Any of the following:
            Task ID        (shandalar-1234)        — logs for the latest attempt
            Attempt ID     (a3f7)                  — logs for that attempt
            Workflow ID    (a3f7:develop)           — logs for that workflow run
            Step ID        (a3f7:develop:implement) — logs for that step
          Legacy composite task:attempt[:step] is also accepted.

Flags:
  --step, -s <name>               Filter to a single step's logs, when <id>
                                 doesn't already name one (e.g. a task or
                                 workflow ID).
  --type <full|script|llm>       Filter by log type:
                                   full    — complete unfiltered output
                                   script  — script/command output only
                                   llm     — LLM interaction logs only
  --follow, -f                   Stream logs in real time (blocks until the
                                 run completes or is stopped).
  --limit, -l <n>                Display only the last n lines of output.

Flags are combinable: cloche logs a3f7:develop -s implement -l 20 -f

Examples:
  cloche logs TASK-123
  cloche logs a3f7
  cloche logs a3f7:develop
  cloche logs a3f7:develop:implement
  cloche logs TASK-123:a3f7
  cloche logs TASK-123:a3f7:implement
  cloche logs a3f7 --type script
  cloche logs a3f7:develop -f -l 50
`,

	"poll": `cloche poll — Wait for runs or steps to finish

Polls the daemon every 2 seconds until all targets reach a terminal state
(succeeded, failed, or cancelled).

Accepts any level of the ID hierarchy:
  task ID        shandalar-1234          — most recent run for the task
  attempt ID     a133                    — run for that attempt
  workflow ID    a133:develop            — specific workflow run
  step ID        a133:develop:review     — specific step within a run

Polling a step ID waits until that step completes, then exits 0 — useful
for waiting on a long-running step without waiting for the whole run.

With a single ID, prints step-level progress.
With multiple IDs, displays a compact status summary.

Usage:
  cloche poll <id> [id...] [--no-color]

Arguments:
  <id>    One or more IDs at any level of the hierarchy.

Flags:
  --no-color   Disable ANSI color output (also respects NO_COLOR env var).

Exit codes:
  0    All runs (or steps) succeeded.
  1    Any run failed, was cancelled, or the container died.

Examples:
  cloche poll a133
  cloche poll a133:develop
  cloche poll a133:develop:review
  cloche poll shandalar-1234
  cloche poll abc123 def456 ghi789
`,

	"list": `cloche list — List tasks

Shows all tasks for the current project, most recently created first, with
status, attempt count, and latest attempt ID. Use --all to show tasks from
all projects, or --runs to show a flat run listing instead.

Usage:
  cloche list [flags]

Flags:
  --all              Show tasks from all projects (default: current project only).
  --project, -p DIR  Filter by project directory.
  --state, -s STATE  Filter by task status (pending, running, waiting, parked,
                     succeeded, failed, cancelled).
  --issue, -i ID     Filter to a single task/issue ID (exact match). Useful in
                     scripts, e.g. checking whether a tracker issue has a
                     succeeded run.
  --limit, -n NUM    Limit the number of results returned.
  --runs             Show flat run listing instead of task-oriented view.

Output columns (default): task ID, status, attempt count, latest attempt ID, title.
Output columns (--runs):   workflow ID, workflow, state, type, task ID, title, error.

Examples:
  cloche list
  cloche list --all
  cloche list --state running
  cloche list --limit 10
  cloche list --all --state failed --limit 5
  cloche list --all --issue cloche-ab12 --state succeeded
  cloche list -p /home/user/project -s succeeded -n 20
  cloche list --runs
`,

	"stop": `cloche stop — Stop all active runs for a task

Sends a stop signal to all active runs belonging to the given task.
Each container is terminated and its run state transitions to "cancelled".

Usage:
  cloche stop <task-id>

Arguments:
  <task-id>    The task identifier.

Examples:
  cloche stop TASK-42
`,

	"delete": `cloche delete — Delete a retained container

Removes a container that was kept after a run (via --keep-container).
Accepts either a container ID or a run ID.

Usage:
  cloche delete <container-or-run-id>

Arguments:
  <container-or-run-id>    Container ID or run ID to delete.

Examples:
  cloche delete abc123
`,

	"extract": `cloche extract — Extract container results to a git branch or a local directory

In git mode (default), creates a branch at the run's base SHA and commits the
container's result on top of it; no worktree or directory is created. In
--no-git mode, copies the container's /workspace into a directory with no git
operations.

The container must still exist (run with --keep-container to retain it).

Usage:
  cloche extract <id> [--at <dir>] [--branch <name>] [--no-git]

Arguments:
  <id>    Run ID, task ID, attempt ID, or composite (task:attempt). Resolves
          the same way as cloche status and cloche logs.

Flags:
  --at <dir>        Target directory (must be empty or nonexistent).
                    Only with --no-git, where it is required.
  --branch <name>   Branch name to create (git mode only).
                    Default: cloche/<runID>. Ignored with --no-git.
  --no-git          Skip branch and commit. Only copy the
                    container's /workspace into <dir>. Requires --at.

Output:
  Extracted to: <absolute-target-dir>   (--no-git only)
  Branch: <branch-name>                  (omitted when --no-git)

Exit codes:
  0    Extraction succeeded.
  1    Error (run not found, container removed, target collision, etc.).

Examples:
  cloche extract abc123
  cloche extract abc123 --at /tmp/review --branch fix/foo
  cloche extract abc123 --no-git --at /tmp/inspect
  cloche extract TASK-42
`,

	"dra": `cloche dra — List and wake the project's Domain Responsible Agents

A DRA is defined by a directory .cloche/dras/<name>/ holding charter.md
(required) and notes.md. The name is the domain and uses lowercase letters,
digits and '-'. Cloche never commits notes.md. See docs/dras.md.

Usage:
  cloche dra list [--project <dir>]
  cloche dra wake <name> --message <text> [--project <dir>]

  list             Print each DRA's name, session id ('-' until its first
                   wake-up), its last wake-up (run id, result, how the
                   session was obtained, time) and the first heading of its
                   charter.
  wake             Start a wake-up by hand: a container run in the DRA image
                   that resumes the DRA's named Claude Code session (or starts
                   a new one) with --message saying what happened. Refused
                   while the DRA already has a wake-up running; never blocked
                   by the daily budget cap, only warned.
  --project <dir>  Project directory (default: current directory).

Examples:
  cloche dra list
  cloche dra wake performance --message "bench regression on main"
  cloche dra list --project ~/src/my-project
`,
	"signals": `cloche signals — Show or rotate a project's signal-intake token

Feedback signals enter cloche only through an HTTP endpoint on the dashboard
listener, guarded by a per-project bearer token. There is no command for
sending a signal; use curl.

Usage:
  cloche signals token [--rotate] [--project <dir>]

  token            Print the project's token, generating one on first use.
  --rotate         Replace the token with a fresh one and print it. The old
                   token stops working immediately; no daemon restart needed.
  --project <dir>  Project directory (default: current directory).

Examples:
  curl -X POST "http://localhost:8080/api/projects/my-project/signals" \
    -H "Authorization: Bearer $(cloche signals token)" \
    -H "Content-Type: application/json" \
    -d '{"source":"ci-main","key":"main-red","severity":"urgent",
         "title":"main is red: 3 tests fail in internal/host"}'

The token grants the ability to create tracker tasks (and so spend budget).
Treat it like a password; see docs/SAFETY.md.
`,
	"tasks": `cloche tasks — Show task pipeline and assignment state

Queries the daemon's HTTP API for the current task list, showing which
tasks are open, assigned, or completed.

Usage:
  cloche tasks [--project <dir>]
  cloche tasks create --title <t> [--body <b> | --body-file <f>] [--priority <0-4>]
                      [--label <l>]... [--source <s> --key <k>] [--project <dir>]
  cloche tasks update <task-id> [--comment <c>] [--priority <0-4>]
                      [--add-label <l>]... [--remove-label <l>]... [--project <dir>]
  cloche tasks find --source <s> --key <k> [--project <dir>]

create, update and find run the project's bound create-task / update-task tracker
phase (see docs/modules.md). create prints the new task id. find prints the id of
the open task recorded for that signal source and key, or exits 1 if there is none,
so a repeat signal can attach to it with update instead of creating a duplicate.

Flags:
  --project <dir>    Project directory to query (default: current working
                     directory). The daemon maps the directory to its
                     registered project, so this works from any checkout.

Environment:
  CLOCHE_HTTP    Daemon HTTP address (default: "localhost:8080").

Output columns: ID, STATUS, ASSIGNED, RUN, TITLE

Examples:
  cloche tasks
  cloche tasks --project /home/user/workspace/my-app
`,

	"loop": `cloche loop — Manage the orchestration loop

Starts or stops the daemon's orchestration loop, which automatically
picks up and runs tasks from the task pipeline.

Usage:
  cloche loop [--max <n>]     Start the orchestration loop
  cloche loop once            Launch the next ready task, leave the loop stopped
  cloche loop stop [--hard]   Stop the orchestration loop
  cloche loop status          Show the loop's project status (alias for "cloche status" in the project dir)

Flags:
  --max <n>    Maximum number of concurrent runs (default: value from
               .cloche/config.toml).
  --hard       On "stop": also shut down in-flight/resumable runs so they
               do not auto-resume when the daemon next restarts.

The "once" subcommand launches the next ready task and then stops the
loop, leaving the launched run to continue in the background. Exits 0
once a task is launched, or 1 if nothing was assignable. Track the run
with "cloche poll" or "cloche list".

Plain "cloche loop stop" only halts new dispatch — runs already in flight
remain resumable and will fire again when the daemon restarts (e.g. for a
rebuild). "cloche loop stop --hard" additionally shuts those runs down
(parks them) so a restart starts clean. Prints "Shut down N running task(s)".
Use --hard before rebuilding or restarting the daemon.

When the loop is stopped, "cloche loop status" shows how many runs
are resumable and would fire if the daemon restarted without --hard.

When stop_on_error or max_consecutive_failures is configured in
.cloche/config.toml, an unrecovered error will stop the loop. Run
"cloche loop" again to restart it.

Examples:
  cloche loop
  cloche loop --max 3
  cloche loop once
  cloche loop stop
  cloche loop stop --hard
  cloche loop status
`,

	"get": `cloche get — Get a value from the run context store

Reads a key from the task's context store (a per-attempt KV namespace kept by
the daemon, queried over gRPC). Intended for use inside workflow scripts and
steps.

Usage:
  cloche get <key>

Arguments:
  <key>    The context key to read.

Environment:
  CLOCHE_TASK_ID       Task identifier (required).
  CLOCHE_ATTEMPT_ID    Attempt identifier (set automatically in steps).
  CLOCHE_RUN_ID        Run identifier (set automatically in steps).

Exit codes:
  0    Key exists; value printed to stdout.
  1    Key not found or error.

Examples:
  cloche get branch
  cloche get child_run_id
`,

	"set": `cloche set — Set a value in the run context store

Writes a key-value pair to the task's context store. Use "-" as the value to
read from stdin, or "-f <file>" to read from a file (both useful for
multi-line content).

Usage:
  cloche set <key> <value>
  cloche set <key> -               (read value from stdin)
  cloche set <key> -f <file>       (read value from a file)

Arguments:
  <key>      The context key to write.
  <value>    The value to store, "-" to read from stdin, or "-f <file>" to
             read from a file.

Environment:
  CLOCHE_TASK_ID       Task identifier (required).
  CLOCHE_ATTEMPT_ID    Attempt identifier (set automatically in steps).
  CLOCHE_RUN_ID        Run identifier (set automatically in steps).

Examples:
  cloche set branch feature-auth
  echo "multi-line content" | cloche set notes -
  cloche set notes -f ./notes.txt
`,

	"workflow": `cloche workflow — View workflow definitions

Lists all workflows in the project or renders a specific workflow as an
ASCII-art graph showing steps, wiring, and result paths.

Usage:
  cloche workflow [--project <dir>]          List all workflows
  cloche workflow <name> [--project <dir>]   Show workflow graph

Arguments:
  <name>    Name of the workflow to render as a graph.

Flags:
  --project <dir>, -p <dir>    Project directory (default: current directory).

When listing, workflows are grouped by type (container or host). When
showing a specific workflow, the output is a graph with step boxes and
colored wires: green for success, red for fail/failed, and
blue/yellow/orange/magenta for other result paths. Wires to the same
destination are merged for readability.

Examples:
  cloche workflow
  cloche workflow develop
  cloche workflow main -p /path/to/project
  cloche workflow --project ../other-project
`,

	"project": `cloche project — Show project info and config

Displays project-level information including config settings, orchestrator
loop state, concurrency, active runs, and known workflows.

By default, looks up the project by the current working directory. Use
--name to look up a project by its label instead.

Usage:
  cloche project [--name <label>]
  cloche project repos list [--name <label>]
  cloche project purge [<dir>] [--name <label>] [--yes]

Subcommands:
  repos list   Machine-readable table of configured [[repositories]] entries
               (name, path, url). Same lookup rules as the bare command.
  purge        Remove a project from Cloche: permanently deletes all of its
               runs, tasks, attempts and logs metadata from the daemon so it
               drops out of 'cloche list' and the console. Refused while the
               loop or any run is active. Files under the project's .cloche/
               are not touched. Prompts unless --yes.

Flags:
  --name <label>    Look up project by label (e.g. "cloche") instead of
                    the current directory.

Output includes:
  Config            active, concurrency, stagger, dedup, stop_on_error
  Loop              Orchestration loop state (running or stopped)
  Active runs       Currently pending or running workflow runs
  Workflows         Known container and host workflow names
  Repositories      Configured [[repositories]] entries, if any (otherwise a
                    note that the project root is used as the implicit
                    single repository)

Environment:
  CLOCHE_ADDR    Daemon gRPC address (default: 0.0.0.0:50051)

Examples:
  cloche project
  cloche project --name cloche
  cloche project --name my-app
  cloche project repos list
`,

	"module": `cloche module — Install and manage workflow modules

Usage:
  cloche module add <git-url>[@ref] [--project <dir>]
  cloche module add <path> [--project <dir>]
  cloche module list [--project <dir>]
  cloche module update <name> [<ref>] [--yes] [--project <dir>]
  cloche module remove <name> [--project <dir>]

A git source is resolved to a commit, vendored into .cloche/modules/<name>/
and recorded in .cloche/modules.lock (name, source, ref, commit, content
hash). A local path is recorded as "path:<dir>" and used in place.

Nothing in a module runs at install or update time. "update" fetches the
latest commit for the recorded ref (or <ref>), shows the full diff of the
module's files, and asks before applying (--yes skips the prompt). "add"
prints the Prerequisites section of the module README; cloche does not
install prerequisites. Vendored files are not committed automatically.

Examples:
  cloche module add https://github.com/acme/cloche-jira@v1.2.0
  cloche module add ../shared/my-review
  cloche module list
  cloche module update jira-tasks
  cloche module remove jira-tasks
`,
	"questions": `cloche questions — Ask questions through the bound qa backend

Usage:
  cloche questions ask --file <path> [--no-judge] [--project <dir>]
  cloche questions await [<id>...] [--project <dir>]
  cloche questions read <id> [--project <dir>]
  cloche questions guide [--judge] [--project <dir>]

Subcommands:
  ask     Post every question in the file; prints one new id per line.
          After a successful ask the daemon starts one judge run for the new
          ids; --no-judge (or [questions] judge = false in .cloche/config.toml)
          skips it. A judge that cannot start never fails the ask.
  await   One non-blocking check. Prints CLOCHE_RESULT:answered when no
          question is open, nothing otherwise, so it works as a poll command.
  read    Print the answer to a question; exit 1 when it has none.
  guide   Print the bound module's asking.md (--judge: judge.md).

The project must bind a backend: add "bind qa = <module>" to
.cloche/project.cloche. The question file is YAML or JSON:

  title: Schema choice
  context: Why we are asking
  questions:
    - prompt: Which database?
      detail: optional longer text
      options:
        - {label: postgres, description: ..., recommended: true}
  backend: {}   # optional, opaque, passed to the module

Examples:
  cloche questions ask --file questions.yaml
  cloche questions await Q1 Q2
  cloche questions read Q1
`,
	"intent": `cloche intent — View and curate standing project requirements

Requirements are durable statements of intent (constraints and decisions)
extracted from project sources and injected into agent-step prompts. See
docs/plans/2026-09-13-intent-continuity-design.md for the full design.

All mutations are plain file edits under .cloche/intent/ — visible in
"git diff", committed like any other change. Only "scan" talks to the
daemon (it dispatches the intent-scan workflow, like "cloche run").

Usage:
  cloche intent list [--domain <name>] [--status <status>] [--project <dir>]
  cloche intent show <id> [--project <dir>]
  cloche intent edit <id> [--project <dir>]
  cloche intent disable <id> [--project <dir>]
  cloche intent enable <id> [--project <dir>]
  cloche intent add "<statement>" [--domain <name>]... [--project <dir>]
  cloche intent preview [--workflow <name>] [--step <name>] [--prompt "..."] [--repos a,b] [--project <dir>]
  cloche intent scan [--full]

Subcommands:
  list       Table of id, status, scope, source, and statement (truncated).
             --domain filters to requirements scoped to that domain;
             --status filters by status (active, disabled, superseded).
  show       Full statement, rationale, scope, provenance, and history for
             one requirement.
  edit       Opens $EDITOR (or $VISUAL, or vi) on the requirement's raw
             markdown+frontmatter file. After the editor exits, sets
             user_edited=true and re-saves through the store.
  disable    Sets status=disabled — the requirement is never injected.
  enable     Sets status=active.
  add        Creates a new requirement with provenance kind=user and
             user_edited=true. Project-scoped unless --domain is given
             (repeatable for multiple domains).
  preview    Renders the exact block an agent step would receive: runs the
             same selection (status filter, deterministic scope match,
             semantic retrieval, token budget) and formatting the daemon
             uses for prompt injection. --workflow/--step supply scope
             context (repos, domains, prompt template name) from the
             project's .cloche/*.cloche files; --prompt supplies the task
             description used for semantic retrieval.
  scan       Alias for "cloche run intent-scan"; dispatches the built-in
             extraction workflow. --full resets collect-sources' cursors
             (doc hashes, last commit, scanned runs) for this run only, so
             everything is re-mined from scratch instead of just material
             changed since the last scan; existing requirements are kept,
             not discarded — reconcile still merges/supersedes them as
             usual. Prints what it's about to re-mine (docs/commits/runs
             counts) before dispatching.

Environment:
  EDITOR, VISUAL    Editor used by "edit" (default: vi).
  CLOCHE_ADDR       Daemon gRPC address, used only by "scan".

Examples:
  cloche intent list
  cloche intent list --domain versioning --status active
  cloche intent show req-a3f8
  cloche intent edit req-a3f8
  cloche intent disable req-a3f8
  cloche intent add "Never bump the major version unless explicitly told to." --domain versioning
  cloche intent preview --workflow develop --step implement --prompt "Add a /health endpoint"
  cloche intent scan
  cloche intent scan --full
`,

	"validate": `cloche validate — Validate project configuration and workflows

Parses and validates all config and workflow files in the project's .cloche/
directory. Checks syntax, result wiring, terminal coverage, orphan steps,
file references, and cross-file consistency.

Usage:
  cloche validate [--project <path>] [--workflow <name>]

Flags:
  --project <path>    Project directory to validate (default: current directory).
  --workflow <name>   Validate only the named workflow instead of all workflows.

Checks performed:
  config.toml         Parses correctly, fields are valid.
  Workflow files      Syntax, result wiring completeness, terminal coverage
                      (all paths reach done/abort), no orphan steps, and
                      config key validation.
  File references     prompt file() paths resolve to .cloche/prompts/,
                      script run paths resolve to .cloche/scripts/.
  Cross-file          workflow_name references resolve to defined workflows.

Exit codes:
  0    All configuration valid.
  1    One or more errors found.

Examples:
  cloche validate
  cloche validate --project /path/to/project
  cloche validate --workflow develop
`,

	"console": `cloche console — Start an interactive agent session in a container

Launches a fresh container from the project's Docker image (same setup as a
workflow run: project files copied in, auth credentials injected, overrides
applied), starts the agent command with a TTY, and connects your terminal
bidirectionally. The container is always kept after the session ends.

Usage:
  cloche console [--agent <command>]

Flags:
  --agent <command>    Override the agent command to run inside the container.
                       Defaults to the agent resolution chain:
                         1. workflow-level container.agent_command
                         2. CLOCHE_AGENT_COMMAND environment variable
                         3. Default: "claude"

Must be run from inside a git repository with a .cloche/ directory.

On exit, the container ID is printed so you can inspect or clean up:
  docker exec -it <id> bash
  docker cp <id>:/workspace/file.txt .
  cloche delete <id>

Exit codes:
  Reflects the agent's exit code from inside the container.

Examples:
  cloche console
  cloche console --agent bash
  cloche console --agent "claude --model claude-opus-4-6"
`,

	"activity": `cloche activity — Show project activity log

Reads attempt and step lifecycle events for the project from the daemon's
SQLite database (opened directly, not via gRPC): when tasks were attempted,
which steps fired, their timestamps, and the outcome of each step.

Usage:
  cloche activity [--project <dir>] [--since <duration|time>] [--until <time>] [--json]

Flags:
  --project <dir>, -p <dir>    Project directory (default: current directory).
  --since <value>              Show only entries on or after this time.
                               Accepts a Go duration (e.g. "24h", "7d", "30m")
                               or an RFC3339 timestamp.
  --until <time>               Show only entries on or before this RFC3339 time.
  --json                       Output raw JSONL instead of the table view.

Output columns:
  TIME        Local timestamp of the event.
  KIND        attempt_started, attempt_ended, step_started, or step_completed.
  TASK        Task ID (if known).
  ATTEMPT     Attempt ID.
  WORKFLOW    Workflow name (for step events).
  STEP        Step name (for step events).
  OUTCOME     Result (for step_completed) or state (for attempt_ended).

Entries are recorded automatically by the daemon as the orchestration loop or
a host workflow run executes, and are intended to help diagnose which paths
through the workflow graph were taken.

Environment:
  CLOCHE_DB    Path to the daemon's SQLite database (default:
              ~/.config/cloche/cloche.db). Must point at the same database
              the daemon is using.

Examples:
  cloche activity
  cloche activity --since 24h
  cloche activity --since 7d
  cloche activity --since 2026-03-01T00:00:00Z
  cloche activity --project /path/to/project
  cloche activity --json
`,

	"shutdown": `cloche shutdown — Shut down the daemon

Sends a shutdown signal to the Cloche daemon. Refuses to shut down if
any host or container run is active, and names the active runs, unless
--force is specified.

Usage:
  cloche shutdown [--force|-f] [--restart|-r]

Flags:
  -f, --force     Shut down even if runs are still active: cancels active
                  host and container runs and prints the IDs of the runs
                  it cancelled.
  -r, --restart   Relaunch the daemon after stopping it (or start it if
                  it is not already running). The new daemon process is
                  detached so the CLI can exit immediately. Its stdout/stderr
                  are redirected to ~/.config/cloche/cloched.log (override
                  with CLOCHE_LOG).

Examples:
  cloche shutdown
  cloche shutdown --force
  cloche shutdown --restart
  cloche shutdown --force --restart
`,

	"version": `cloche version — Print version information

Prints the CLI, daemon, and agent versions. Also warns if the versions
do not match. This is an alias for cloche --version / cloche -v.

Usage:
  cloche version

Examples:
  cloche version
`,

	"debug": `cloche debug — Query the daemon's debug HTTP endpoint

Fetches diagnostics directly from cloched's debug server (goroutine dumps,
in-memory state). The debug server is opt-in and must be enabled on the
daemon before this command can reach it.

Usage:
  cloche debug <subcommand> [--debug-addr <addr>]

Subcommands:
  goroutines   Print a full goroutine stack dump from the running daemon
               (alias: dump)
  state        Print a JSON summary of active runs, loops, and container
               sessions

Flags:
  --debug-addr <addr>    Daemon debug HTTP address (e.g. "localhost:7778").
                        Overrides CLOCHE_DEBUG and the [daemon] debug config.

Environment:
  CLOCHE_DEBUG    Daemon debug HTTP address, used when --debug-addr is absent.

Enabling the debug server on cloched:
  cloched --debug-addr localhost:7778
  CLOCHE_DEBUG=localhost:7778 cloched
  # or in ~/.config/cloche/config: [daemon] debug = "localhost:7778"

Examples:
  cloche debug goroutines
  cloche debug state
  cloche debug state --debug-addr localhost:7778
`,

	"complete": `cloche complete — Print shell completion candidates

Internal command invoked by the bash/zsh completion scripts (installed via
"cloche init --install-shell-helpers"); not typically run by hand. Prints one
completion candidate per line for the given cursor position, combining static
flag/value candidates with dynamic ones (task IDs, workflow names) fetched
from the daemon when reachable.

Usage:
  cloche complete --index <n> -- <word0> <word1> ...

Flags:
  --index, -i <n>    Index of the word being completed within the word list
                     that follows "--".

Examples:
  cloche complete --index 1 -- cloche st
  cloche complete --index 2 -- cloche run ""
`,

	"threads": `cloche threads — List, show, and reply to agent help-request threads

An agent step (via the ask_user MCP tool or "clo ask") can open a help
thread mid-run and block for a reply. Threads are addressed by
<channel>/<name>, where channel defaults to the project name.

If no reply arrives within park_after (default 5m), the run is parked: its
container is committed and stopped so it doesn't burn resources indefinitely.
Replying to a parked thread automatically resumes the run — a prompt-adapter
agent continues its session with the answer; a generic step replays from the
start and gets the answer instantly at the same ask site (see "cloche status"
for a run's parked state).

Usage:
  cloche threads [list] [--all] [--channel <c>]
  cloche threads show <channel>/<name>
  cloche threads reply <channel>/<name> "message"

Flags (list):
  --all              Include archived/closed threads (default: open only)
  --channel <c>       Restrict to one channel (project)

Examples:
  cloche threads
  cloche threads list --all
  cloche threads show cloche/schema-choice-1
  cloche threads reply cloche/schema-choice-1 "Use schema B"
`,
}

// printHelp prints the top-level help or subcommand-specific help.
// Returns true if help was printed (caller should exit).
func printHelp(args []string) bool {
	if len(args) == 0 {
		printTopLevelHelp()
		return true
	}

	// "cloche help <subcommand>"
	cmd := args[0]
	if text, ok := subcommandHelp[cmd]; ok {
		fmt.Fprint(os.Stderr, text)
		return true
	}

	fmt.Fprintf(os.Stderr, "unknown command: %s\n\n", cmd)
	printTopLevelHelp()
	return true
}

// hasHelpFlag returns true if the args contain --help or -h.
func hasHelpFlag(args []string) bool {
	for _, arg := range args {
		if arg == "--help" || arg == "-h" {
			return true
		}
	}
	return false
}

// printSubcommandHelp prints help for a subcommand and exits.
func printSubcommandHelp(cmd string) {
	if text, ok := subcommandHelp[cmd]; ok {
		fmt.Fprint(os.Stderr, text)
	} else {
		fmt.Fprintf(os.Stderr, "no help available for %q\n", cmd)
	}
}

func printTopLevelHelp() {
	fmt.Fprint(os.Stderr, `cloche — Grow-code high quality applications

Cloche provides containerized environments for coding agents, a workflow DSL
for linking agentic and script-driven tasks, and validated code pipelines.

Usage:
  cloche <command> [args]
  cloche help <command>       Show detailed help for a command
  cloche <command> --help     Same as above

Project Setup:
  init       Initialize a Cloche project (.cloche/ directory and templates)
  doctor     Diagnose infrastructure (Docker, base image, daemon, agent auth)
  health     Show project health summary (pass/fail counts)
  project    Show project info, config, loop state, and workflows
  intent     View and curate standing project requirements
  signals    Show or rotate the token for the signal-intake endpoint
  dra        List and wake the project's Domain Responsible Agents
  module     Install and manage workflow modules
  questions  Ask questions through the bound qa backend

Workflow Info:
  workflow   List workflows or show a workflow as an ASCII-art graph
  validate   Validate project configuration and workflow definitions

Workflow Runs:
  run        Launch a workflow run in a container
  resume     Resume a failed workflow run from a specific step
  status     Show daemon overview or check a specific task's status
  logs       Show or stream logs for a run
  poll       Wait for one or more runs to finish (blocks until terminal)
  list       List tasks for current project (or all projects; --runs for a run listing)
  stop       Stop a running workflow
  delete     Delete a retained container
  extract    Extract container results to a local directory or git worktree
  console    Start an interactive agent session in a container

Orchestration:
  tasks      Show task pipeline and assignment state
  loop       Start or stop the orchestration loop
  activity   Show project activity log (attempt/step timestamps and outcomes)

Help Channel:
  threads    List, show, and reply to agent help-request threads

Context Store (for use inside workflow steps):
  get        Get a value from the run context store
  set        Set a value in the run context store

Daemon:
  shutdown   Shut down the Cloche daemon
  debug      Query the daemon's debug HTTP endpoint (goroutines, state)
  version    Print CLI, daemon, and agent version information

Global Flags:
  --no-color   Disable ANSI color output on any command that colors its
              output (status, list, poll, threads, health). Also respects
              the NO_COLOR env var; forced on with CLOCHE_FORCE_COLOR.

Environment Variables:
  CLOCHE_ADDR          Daemon gRPC address (default: 0.0.0.0:50051)
  CLOCHE_HTTP          Daemon HTTP address (for health/tasks commands)
  CLOCHE_TASK_ID       Task identifier for get/set commands (set automatically in steps)
  CLOCHE_ATTEMPT_ID    Attempt identifier for get/set commands (set automatically in steps)
  CLOCHE_RUN_ID        Run identifier for get/set commands (set automatically in steps)

Examples:
  cloche init
  cloche run develop --prompt "Add user authentication"
  cloche status abc123
  cloche logs abc123 --follow
  cloche list
  cloche loop --max 2
`)
}
