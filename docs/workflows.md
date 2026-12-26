# Workflows

Cloche workflows define a directed graph of steps connected by named results.

## Workflow Locations

Cloche distinguishes two workflow locations based on the `host { }` block:

**Container workflows** — The default. Run inside a Docker container via `cloche-agent`.
Steps may be `agent`, `script`, or `workflow` type. These are the standard workflows for
coding tasks.

**Host workflows** — Declared by including a `host { }` block in the workflow definition.
Run on the host machine as the daemon process. Steps may be `agent`, `script`, `workflow`,
or `poll` type. This is the extension point for custom orchestration strategies.

Any `.cloche` file can contain host workflows — they are not restricted to a specific
filename. A single file may contain **multiple named workflows**. The daemon uses up to
three workflow phases for orchestration:

| Phase | Workflow name | Purpose |
|-------|--------------|---------|
| 1 | `list-tasks` | Discover available work. Writes a JSONL file named by the `tasks_path` output (or prints JSONL, one task per line, as a fallback). |
| 2 | `claim-task` (optional) | Claim the picked task before `main`. Outputs `task_title` and `task_body_path` are passed to `main`. A lost claim ends in `fail` with `claim_status = unavailable`; the daemon skips the task for the dedup window. If absent, `main` claims the task itself. |
| 3 | `main` | Do the work. Receives a task ID via `CLOCHE_TASK_ID` env var. |

Each phase name (and `release-task` / `close-task`) resolves through the root binds in
`project.cloche`, so a tracker module can provide it. See [`docs/modules.md`](modules.md)
for modules, contracts and binds, and for the `beads-tasks` / `github-tasks` trackers.
An interface bind (`bind tasks = beads-tasks`, for a module declaring `interface = "tasks"`)
fills every tracker phase the module exports, and `{ env.X = "..." }` settings on a `module`
block or bind reach the phase's run (daemon env < module block < bind settings < a step's
`with`); see *Interfaces* and *Env settings* there. If the bound module does not declare the
interface, the loop reports the error and does not run `main`.

Additionally, a **`release-task`** host workflow may be defined. This is not part of the
automatic orchestration loop — it is invoked on demand (e.g. from the web dashboard) to
release a stale claimed task back to `open` status. The daemon also runs it at startup
for each task whose loop run the restart left orphaned, except a task another active
run has since re-claimed. A shutdown-cancelled run is given up on (no release, a logged
warning) once it is more than 7 days old, so a release that can never succeed is not
retried at every startup. Receives `CLOCHE_TASK_ID` for the task to release.

Similarly, a **`close-task`** (or **`cancel-task`**) host workflow may be defined for
the dashboard's "Close in tracker" needs-you action, marking a task done/cancelled from
outside `main` — e.g. giving up on a task with too many repeat failures. Also invoked
on demand, also receives `CLOCHE_TASK_ID`. The dashboard disables the action with a
hint when a project defines neither name.

Only `main` is required. If `list-tasks` is absent, the daemon runs `main`
continuously using a sentinel task (no task ID tracking).

The `list-tasks` workflow's final step output is parsed as JSONL. Each line is a JSON
object with the following fields:

| Field | Required | Description |
|-------|----------|-------------|
| `id` | yes | Unique task identifier |
| `status` | yes | One of `open`, `closed`, `in-progress` |
| `title` | no | Short summary |
| `description` | no | Full description |
| `metadata` | no | Arbitrary key-value pairs |
| `repos` | no | `[[repositories]]` names this task needs in its containers; omit for all (see [Repository Declarations](#repository-declarations)) |
| `labels` | no | Tracker labels; `base:<branch>` sets the task's [base branch](USAGE.md#task-base-branch) |
| `base_branch` | no | The task's [base branch](USAGE.md#task-base-branch); empty or omitted defers to the `base:` label, and naming a different branch than the label fails the dispatch |

The daemon picks the first task with status `open` (or empty, for backward
compatibility) and runs `main` with that task ID. Tasks are deduplicated within a
configurable timeout window to prevent rapid reassignment.
A task is also skipped while the daemon has an active run for it (pending, running or
waiting at a poll step), whatever attempt started it and whatever `list-tasks` reports.
Parked and finished runs do not block it.

Workflow names are **project-unique identifiers**. The daemon scans all `.cloche` files
via `FindAllWorkflows()` and returns an error if the same workflow name appears in more
than one file. `FindHostWorkflows()` is a filtered view of this result, returning only
workflows with a `host {}` block.

## Built-in Workflows

Some workflows are constructed in Go and compiled into the `cloched`/`cloche` binaries
rather than parsed from a project's `.cloche` files, so they work in any project with no
setup. The registry (`internal/builtin`) holds `handle-notification` (the default handler for
[feedback signals](USAGE.md#handle-notification--receiving-feedback-signals)).
The daemon can label automatically dispatched runs of a built-in with a fixed task title.

Built-in workflows are resolved *after* project workflow discovery: a project that
defines its own workflow with the same name overrides the built-in entirely. `cloche
workflow` (list view) marks unoverridden built-ins with a `(built-in)` label.

## Concepts

| Concept  | Description                                                        |
|----------|--------------------------------------------------------------------|
| workflow | A named graph of steps connected by result wiring                  |
| step     | A unit of work (`agent`, `script`, `workflow`, or `poll` type)     |
| result   | A named outcome reported by a step (e.g. "success", "fail")       |
| wiring   | Maps a step's result to the next step                              |
| agent    | A named agent declaration with command and arguments               |
| done     | Built-in terminal step — successful completion                     |
| abort    | Built-in terminal step — failure with error reporting              |

## Step Types

Step type is inferred from the fields present in the step body:

**agent** (has `prompt`) — Invokes a coding agent (Claude Code, or any tool conforming
to the agent adapter interface) with a prompt. The agent works autonomously inside the
container. Available in both host and container workflows. Default timeout: 30m.
Optional: `usage_command` — a shell command run after the step completes to capture
token usage; output must be JSON `{"input_tokens": N, "output_tokens": N}`.

**script** (has `run`) — Runs a shell command. Used for tests, linters, validators, or
any deterministic check. Available in both host and container workflows. Default timeout: 30m.

**workflow** (has `workflow_name`) — Triggers a named workflow run and blocks until it
completes. Available in both host and container workflows. Dispatch is always handled by
the daemon orchestrator, which [resolves the target](modules.md#calling-a-module-directly)
(binds, then project workflows, then built-ins for a bare name) and routes it to the host
executor or container pool as appropriate. This timeout
applies to the *entire* dispatched sub-workflow run, not a single step, so when no explicit
`timeout` is set the default is derived from the target workflow instead of the flat 30m
leaf-step default: the sum of the target's own step timeouts (a nested `workflow_name`
step without a `timeout` counts as its own target's sum), plus a fixed dispatch
overhead (container/worktree setup) — so a child workflow with genuinely long step
timeouts (e.g. a 45m step followed by a 1h step) isn't silently capped by an unrelated
30m outer limit. `cloche validate` warns if an *explicit* `timeout` you set is shorter
than that sum. Time spent
[waiting at a poll step](#waiting-inside-a-called-workflow) does not count against this
timeout. If the applied timeout (explicit or derived) does fire, it produces a
`"timeout"` result like any other step, and the daemon logs which step was killed and
what timeout applied, so it isn't mistaken for a hung agent.
`workflow_name` may also be `"module::workflow"`, which calls a module's workflow
without a bind (see [modules.md](modules.md#calling-a-module-directly)). The module must be
[loaded](modules.md#loaded-and-ignored-modules): without a bind, that takes a
`module <name> { }` block in `.cloche/project.cloche`. The derived
timeout resolves the target as the call does, so it covers bound and `"module::workflow"`
targets; the `validate` timeout warning covers only project workflows named directly and
does not follow nested calls.
A called workflow's environment is, lowest to highest: the daemon's environment, an enclosing
call's env, the module's `module` block, bind settings, then the step's `with { env.X ... }`
(see [Env settings](modules.md#env-settings), including which steps see it).
Optional: `prompt_step` — the name of a preceding step whose output is passed as the
prompt to the dispatched workflow, overriding the default prompt selection.
Optional: `repos` — see
[Step-level `repos`](#step-level-repos).

**poll** (has `poll`) — Polls a script at a fixed interval until a decision is available.
Requires `poll` (the polling script/command) and `interval` (poll frequency, e.g. `"5m"`).
The script exit code and stdout determine the outcome: exit 0 with no wire output means
pending (poll again); non-zero exit with no wire output follows the `fail` wire; any exit
with wire output follows the named wire. Default timeout: 72h. See
[Poll Step](#poll-step) below.

All step types support an optional `repository` config key (string). Setting it to a
repository name (as declared in `[[repositories]]` in `config.toml`) pins the step to
that specific repository's workspace. When omitted, the runtime uses the project default.

All step types support a `timeout` config key (any `time.ParseDuration` value, e.g.
`"45m"`, `"2h"`). When a step exceeds its timeout, it produces a `"timeout"` result. If
no `timeout` wire is declared, the implicit wire routes to `abort`.

All step types also support a `token-limit` config key (integer). This caps the maximum
**output** tokens the step may produce. Input tokens are not counted against the limit.
When a step exceeds its token-limit, it produces a `"token-limit"` result. If no
`token-limit` wire is declared, the implicit wire routes to `abort`. You can also set a
workflow-level `token-limit` to cap cumulative output tokens across all steps.

Default values:
- Per-step: 500 000 output tokens
- Workflow-level: 2 000 000 output tokens

Sentinels:
- `token-limit = -1` — disables enforcement (unlimited output tokens)
- `token-limit = 0` — aborts immediately without running the step/workflow

You can override the default per-step abort target for all steps at once with a
workflow-level shorthand wire:

```
// Route all steps' token-limit result to a recovery step instead of abort
token-limit -> handle-limit
```

`parked` is a reserved result name, like `done`/`abort`: steps cannot declare or wire
it. It is produced when the daily budget cap parks an in-flight run — the run suspends
(state `parked`) instead of completing or failing, and `cloche resume` continues it from
the interrupted step. If the task is started again as a new attempt (by a client or by the orchestration loop) instead of being
resumed, the budget-parked run is cancelled and stops counting as resumable. Runs parked
by `cloche loop stop --hard` are not affected.
A host run whose stored row is parked when its workflow reaches its own end (for example `dev` fails and `unclaim` succeeds) is recorded as failed or succeeded, not left parked; a run parked by the budget cap stays parked even if the killed step reports `fail` and the workflow then ends itself. The startup sweep still leaves parked runs alone.

A step with more than one of `prompt`, `run`, `workflow_name`, or `poll`, or none of them,
is a parse error.

## DSL Syntax

```
workflow develop {
  container {
    image = "my-project:latest"
    agent_command = "claude"
  }

  step implement {
    prompt = file(".cloche/prompts/implement.md")
    results = [success, fail]
  }

  step test {
    run = "make test && make lint"
    results = [success, fail]
  }

  step fix {
    prompt = file(".cloche/prompts/fix.md")
    max_attempts = 3
    results = [success, fail, give-up]
  }

  // Wiring: step:result -> next_step
  implement:success -> test
  implement:fail    -> abort
  test:success      -> done
  test:fail         -> fix
  fix:success       -> test
  fix:fail          -> abort
  fix:give-up       -> abort
}
```

### Descriptions

A workflow and each of its steps may carry a `description = "..."` documentation string
(quoted string, at most once per block; a non-string or duplicate is a parse error). It is
not passed to the step runner. `cloche workflow` shows the first line after each
workflow name, `cloche workflow <name>` prints the full text under the workflow and step
headings, and the web Workflows tab shows it in the step panel (the workflow's text when no
step is selected). A `module` block in `project.cloche` takes one too; see
[modules](modules.md#loaded-and-ignored-modules).

```
workflow develop {
  description = "Implement a task, then test it."

  step test {
    description = "Runs the suite; failures go to fix."
    run = "make test"
    results = [success, fail]
  }
}
```

## Agent Declarations

Workflows can declare named agents at the workflow level. An agent specifies a `command`
(required) and optional `args`. Steps reference agents by identifier via the `agent`
config key, avoiding repetition of agent configuration across multiple prompt steps.

```
workflow develop {
  agent haiku_claude {
    command = "claude"
    args = "-p --dangerously-skip-permissions --model claude-haiku-4-5"
  }

  agent codex {
    command = "codex"
    args = "--full-auto"
  }

  step implement {
    prompt = file(".cloche/prompts/implement.md")
    agent = haiku_claude
    results = [success, fail]
  }

  step review {
    prompt = file(".cloche/prompts/review.md")
    agent = codex
    results = [success, fail]
  }

  implement:success -> review
  implement:fail    -> abort
  review:success    -> done
  review:fail       -> implement
}
```

**Agent block fields:**

| Field | Required | Description |
|-------|----------|-------------|
| `command` | yes | The agent command to run (e.g. `claude`, `codex`, `ollama`) |
| `args` | no | Arguments passed to the agent command |

**Resolution:** When a step references an agent via `agent = <identifier>`, the agent's
`command` and `args` are expanded into `agent_command` and `agent_args` on the step.
Step-level `agent_command` and `agent_args` still override the agent declaration. The
full resolution order is: step-level > agent declaration > workflow-level block >
`CLOCHE_AGENT_COMMAND` env var > default `claude`.

**Validation:** Duplicate agent names within a workflow are a parse error. An agent
declaration without a `command` field is a parse error.

## Prompt Templates

Prompt files referenced by `prompt = file("...")` in an agent step are evaluated as
templates before the agent is invoked. The `{{ }}` syntax injects runtime values into
prompts without requiring the agent to fetch them.

### Syntax

| Form | Meaning |
|------|---------|
| `{{ $name }}` | Variable lookup: built-in first, then KV store |
| `{{! cmd }}` | Run `cmd` via `sh -c`; substitute stdout (30 s timeout) |
| `{{@ path }}` | Read file at `path`; substitute its contents verbatim |
| `$$` | Literal `$` — only inside `{{! ... }}`; left untouched elsewhere |

Whitespace inside `{{ }}` is trimmed: `{{$x}}` and `{{ $x }}` are equivalent.

Inside `{{! }}` and `{{@ }}` bodies, bare `$name` references resolve against
the same built-in / KV tiers as `{{ $name }}`. For example,
`{{@ $temp_file_dir/data.csv }}` expands `$temp_file_dir` first, then reads
the resulting path. The `{{` and `}}` characters that happen to appear inside
a directive body are **literal** — they are not nested directives and flow
through to the shell or file path verbatim. The parser still balances `{{`/`}}`
so the outer directive terminates at its real closing pair even when the body
contains brace pairs (e.g. `{{! echo '{{ $foo }}' }}` with KV `foo=bar` runs
`echo '{{ bar }}'` and yields `{{ bar }}`).

File contents and shell stdout are **not** re-templated.

### Built-in Variables

| Variable | Value |
|----------|-------|
| `$task_id` | Task identifier |
| `$run_id` | Run identifier |
| `$step_name` | Name of the current step |
| `$workdir` | Working directory for the step |
| `$prev_output` | Preceding step's output. For an agent predecessor this is only its final message, not the stream-json transcript; script output is passed verbatim. Both on the host and in containers; output longer than 64 KiB keeps its last 64 KiB, behind a truncation note. With several candidates (the `prompt_step` step first, then the source of each incoming wire in wiring order) the first one whose output log exists in this attempt is used |
| `$task_description` | Content of the user prompt (`--prompt` flag) |
| `$repos` | The `CLOCHE_REPOS` list: the repositories (or components) the container holds; empty when the run did not select any |
| `$subset_paths` | The `CLOCHE_SUBSET_PATHS` list: the paths present, relative to their repository when the run selected [components](USAGE.md#components); empty otherwise |
| `$result_nonce` | Per-step random nonce that frames this step's `CLOCHE_RESULT` marker (`CLOCHE_RESULT:{{ $result_nonce }}:<name>`) — see [Result Protocol](USAGE.md#result-protocol) |

Built-ins shadow any KV key with the same name. All other `{{ $name }}` lookups go to
the KV store (via the gRPC client — the same store that `clo get` and `cloche get`
read). A variable that resolves in neither tier fails the step before the agent runs.

### Shell Directive

`{{! cmd }}` runs `cmd` via `sh -c` in the step's working directory. Stdout has all trailing
newlines stripped and is inserted. Stderr is written to the step log. A non-zero
exit fails the step before the agent runs.

`$$` is rewritten to `$` after inner variable resolution, so
`{{! echo $$HOME }}` runs `echo $HOME`.

### File Directive

`{{@ path }}` reads `path` (workDir-relative unless absolute) and inserts its contents
verbatim. The inserted content is not re-templated.

### Error Behavior

Any unresolvable directive fails the step before the agent is invoked. The attempt
counter still increments, and `max_attempts` / `give-up` still apply. Error messages
name the directive and cause:

```
prompt template: {{ $missing_thing }}: variable not defined (built-in or KV)
prompt template: {{@ data.csv }}: open data.csv: no such file or directory
prompt template: {{! curl -fsSL ... }}: exit status 22
```

### Legacy Placeholders

The single-brace forms `{task_description}` and `{previous_output}` still work but emit
a deprecation warning per step. Prefer `{{ $task_description }}` and `{{ $prev_output }}`.

## Files outside git: `.clocheinclude`

Git transport carries tracked files. Files git does not hold (game assets, caches keyed
on inputs) reach the container only if you list them in `.clocheinclude` at the project
root:

```
# untracked or ignored files copied into /workspace at the same path
local/seed.db
build/cache.bin
data/*.csv
!data/secret.csv
```

- Gitignore-style patterns; a leading `!` removes files an earlier pattern selected.
  Read from the live project directory on every run.
- Only untracked or ignored regular files are copied. A pattern that matches a tracked
  file does nothing, and symlinks are skipped.
- Multi-repo projects: patterns are project-root relative, so `services/api/.env.local`
  names that file in the repository at `services/api` (a `[[repositories]]` path).
- **In only.** Nothing matching `.clocheinclude` is copied back. Generated untracked
  files leave a container only by being written to its run directory,
  `/workspace/.cloche/runs/<run-id>/` (mounted from the host), after which a
  host-side copy step moves them where they belong. Changing untracked host files
  always takes a host-side action.
- **Never list credentials here.** The agent can read every file it names (see
  [SAFETY.md](SAFETY.md)).
- `cloche validate` and `cloche doctor` warn when a pattern matches nothing or names a
  tracked path.

The files are copied into `/workspace` at container start, after the base commit is pushed,
on both the live-copy and clean-snapshot paths, and are owned by the agent user.
Files outside the run's repository selection or copy-only paths are not included. An
`.cloche/overrides/` file at the same path wins. An included file left unchanged is
dropped from the result branch; an edited one is kept.

## Repository Declarations

Repositories are configured in `.cloche/config.toml` as `[[repositories]]` entries, not
in `.cloche` workflow files. There is no `repository` DSL block.

A task chooses the repositories it needs. Workflows don't declare them, so one
workflow can serve every repository in a project. The exception is a `workflow` step that
asks for a [different set](#step-level-repos).

- **`list-tasks`** — a task's optional `repos` field (see the table above).
- **`cloche run --repos a,b`** — for runs with no task. The list applies to every
  container the run dispatches.

A run's list is fixed when its attempt is created, and a resumed attempt inherits it. It
decides three things:

- **Container copy** — only the listed repositories, plus their `depends_on`, are copied
  in. All containers in an attempt use the same list, except those of a step with its own
  [`repos`](#step-level-repos).
- **Extraction** — result branches are created only for the listed
  repositories, not for those that came in through `depends_on`. A container workflow
  started directly by `cloche run` publishes a branch in the project root, and in listed
  nested repositories only with a [base branch](USAGE.md#task-base-branch).
- **The project root** — a root repository (`path = "."`) is an ordinary repository: it
  is copied whole and extracted only when it's listed. Otherwise only `.cloche/`,
  `CLAUDE.md`, `AGENTS.md`, `.claude/` and the root-level tracked files come from the root
  (see [the trimmed wrapper root](USAGE.md#the-trimmed-wrapper-root), including what happens
  to edits there). A project that doesn't configure its root as a repository never gets all
  of it, with or without a list.

**Components.** `repos` also accepts the names of `[[components]]` (named path subsets of
one repository, see [USAGE.md](USAGE.md#components)). Selecting a component narrows that
repository to a path set: the component's paths, its transitive `depends_on` components'
paths and the repository's `shared` paths. Selecting the repository, or the repository and
one of its components, is the whole tree. The set is recorded on the attempt when it is
created and a resumed attempt inherits it. A component path missing at the base commit
fails the dispatching step, naming the path.

**What a subset run may land.** The path set is also the landable set. Extraction compares
the result with the base commit, and any added, modified or deleted path outside the set
(a new top-level directory, or a file fetched with `git sparse-checkout add` and edited)
fails it. The error names every such path, nothing is published for that repository, and
the container is kept. Widen the task's `repos` and run again. In a root repository,
`.cloche/`, `CLAUDE.md`, `AGENTS.md` and `.claude/` land as they do in any run. Other
root-level files are in the container but land only if the set names them (see
[components](USAGE.md#components)).
The check uses the set recorded on the attempt, so editing `config.toml` during a run or
before a resume does not change it. `cloche extract` applies it to the project-root
repository's set (`--no-git` copies the files unchecked). The console files a component run
under the component's repository.

A dependency or shared edit that lands can break components the container never had. A
global check is opt-in per workflow (CLOCHE-A192): Cloche does not detect or block a run
that changes `shared` or dependency paths. To run such a check, give a workflow
[step `repos`](#step-level-repos) that hold more of the repository; it starts from the
run's earlier results.

Two `depends_on` rules sit side by side:

- **Component `depends_on`** — the dependency is part of the same repository, so its edits
  land on the repository's one result branch.
- **Repository `depends_on`** — the dependency is copied as context and gets no result
  branch, so its edits do not land.

A run with no list gets every configured repository. A name not in `config.toml` fails
before any container starts: `cloche run` rejects the request, and a task's run fails the
step that dispatches the container, through that step's `fail` wiring.

A container whose list narrows the copy has `CLOCHE_REPOS` set to the repositories it
holds, available in prompts as `{{ $repos }}`. Agent steps are told to report failure and
name the repository they need rather than work around a missing one.

A container narrowed to [components](USAGE.md#components) also has `CLOCHE_SUBSET_PATHS`
(`{{ $subset_paths }}`), the paths it holds, and `CLOCHE_REPOS` lists the component
names. The container's git has the real base commit, but blobs outside those paths are not
present. Agent steps get a preamble telling them to end the step in `fail` naming the path
or component they need when something is missing, not to recreate or vendor files, and not
to use `git sparse-checkout add`.

### Step-level `repos`

A `workflow` step in a **host** workflow may list the repositories and components its
sub-workflow needs, with the same names and meaning as a task's `repos`:

```
step global-check {
  workflow_name = "global-check"
  repos         = ["mono"]               // or ["billing", "ledger"]
  results       = [success, fail]
}
```

- The list is exact. It is not merged with the run's list, so a step can widen, change or
  narrow what its sub-workflow holds. Containers, extraction, `CLOCHE_REPOS` and
  `CLOCHE_SUBSET_PATHS` all follow it; naming only whole repositories sets no
  `CLOCHE_SUBSET_PATHS`. It applies to everything the sub-workflow dispatches.
- The step gets its own container, shared only with steps that have the same selection
  and `container.id`.
- A step without `repos` keeps the dispatching run's list.
- `cloche validate` rejects a name that is not in `config.toml`. At run time such a name,
  or a component path missing at the base commit, fails the step through its `fail`
  wiring.
- It works on a `workflow` step in a host workflow and in a container workflow (see
  "In a container workflow" below). In a container workflow the called workflow must be a
  container workflow, and the dispatching workflow's container must already be running:
  put the step after one that ran in it.
- Naming repositories or components ties the workflow to one project's `config.toml`.
  That is why there is no workflow-wide `repos` field: leave the list off a workflow meant
  to be shared.

**Where such a step starts and lands.** Its containers start from the result published so
far: per repository, the tip of `child_branch:<repo>` (or `child_branch`), else the run's
base commit. So `develop -> check -> merge` tests and fixes what `develop` produced. A
published branch that no longer exists fails the step.

- When the step succeeds, `child_branch` and `child_branch:<repo>` are repointed at its
  branch, which holds the earlier work plus its changes. Repositories it did not select
  keep their keys and stay in `child_repos`.
- When it fails, the keys keep the earlier result. Unlike other sub-workflows, the keys do
  not name its branch while it runs.
- Changes outside its set fail it; earlier changes outside its set are left as they were.
- The published result only moves forward. A step is refused if it lacks commits published
  since it started (for example two such steps in parallel).
- After such a step, give later container work its own `container.id`. Reusing a container
  from before it fails that step if it changes anything, as `merge` would not see the
  changes.
- `cloche resume` of a failed step rebuilds its container with the same selection and seed
  commit, whatever `config.toml` and `child_branch` say by then. If the published branch
  has gained commits since, the resumed step is refused: resume from an earlier step.

**In a container workflow.** The step's container starts from the dispatching container's
work so far, not from the result branch:

- When the step starts, the container's work is captured as a checkpoint commit (the same
  copy-out, restore and landing check as a final extraction). A change outside the
  workflow's landable set fails the step and names the paths; the container is kept. The
  step's container is seeded with that commit and the step's own paths.
- If the step succeeds, its changes (files changed, added and deleted since the
  checkpoint) are copied into the dispatching container from the host-side result commit,
  never from the step's container. On failure nothing is copied back. If the step's container changed a repository the dispatching container does not extract, the step fails with an error naming that repository, since those changes could not be carried back; a repository it left unchanged is ignored. The checkpoint and
  the step's branch are deleted when the step ends; `child_branch` is not touched. The
  workflow's own extraction lands its work and the copied-back fixes on its one branch.
- A change outside the dispatching container's paths widens it first. For each such path
  the whole smallest unit holding it is added: the component whose `paths` contain it,
  else the repository's `shared` path, else the top-level directory (or the file itself
  at the root). `depends_on` is not followed. The unit is copied in from the result commit
  (a large component is a large copy), the sparse checkout grows, and the container's
  landable set grows with it, so its extraction lands the fix. Steps that run afterwards
  get the widened list in `CLOCHE_SUBSET_PATHS` and `{{ $subset_paths }}`; processes
  already running keep the old one. If widening fails the step fails with the error. Each
  repository's widening is recorded as it succeeds, so a failure on a later repository
  keeps the earlier ones.
- `cloche resume` rebuilds the step's container with the same seed commit, restores the
  widened set, and does not copy a step's changes back twice.

The `repos` workflow field is no longer supported: it's accepted, ignored, and reported
as a warning by `cloche validate` and in the daemon log.

## Key Properties

**Step type is inferred from content.** A `prompt` field makes it an agent step; a `run`
field makes it a script step; a `poll` field makes it a poll step.

**Steps declare their possible results.** A step decides at runtime which result to
report. The graph engine follows the wiring to determine the next step.

**Wiring is separate from step definitions.** This enables inserting new steps between
existing ones by rewiring — without modifying either step.

**Graphs are validated after parsing.** The parser itself only checks syntax; graph
validation (all declared results wired, no steps orphaned, an entry point exists) runs
when the engine loads the workflow and in `cloche validate`.

## Parallel Branches (Fanout)

Wire one result to multiple targets for concurrent execution:

```
test:success -> lint
test:success -> quality
```

## Collect (Join)

Synchronize parallel branches:

```
collect all(lint:success, quality:success) -> done
collect any(lint:success, quality:success) -> done
```

`all` fires when every condition is met. `any` fires when at least one is.

## Token Limits

Cloche can automatically abort a run when an agent exhausts a token budget. Token limits
are injected implicitly — every step automatically gains a `token-limit` result and wire
that routes to `abort` unless overridden.

**Workflow-level token limit** — set a per-run token budget at the top of a `workflow`
block:

```
workflow develop {
  token-limit = 100000
  ...
}
```

This stores the budget in `wf.Config["token-limit"]` and is available to the runtime.

**Step-level token limit** — override the budget for a specific step:

```
step implement {
  prompt      = file(".cloche/prompts/implement.md")
  token-limit = 50000
  results     = [success, fail]
}
```

**Overriding the abort target** — by default, a token-limit event routes to `abort`. Use
a global wire directive to redirect it to a different step (e.g. a cleanup or summary
step):

```
token-limit -> release-task
```

This directive appears at the workflow level alongside other wiring lines, not inside a
`step` block. When set, every step whose `token-limit` result has not been wired
explicitly will route to `release-task` instead of `abort`.

> **Note:** Only `token-limit ->` is supported as a global wire shorthand. A
> `timeout -> <target>` line at the workflow level is parsed without error but has no
> effect — the runtime only consults the global wire config for `token-limit`. To
> redirect timeout events for a specific step, use a step-level wire:
> `<stepname>:timeout -> <target>`.

## Image Blocks

A project can declare **named images**, each with its own Dockerfile, build context and
build args. `image` is a top-level statement, accepted in any `.cloche` file but
conventionally in `.cloche/project.cloche`:

```
image web {
  dockerfile = "services/web/Dockerfile"   // relative to the project root
  context    = "services/web"              // default: the project root
  args.PYTHON_VERSION = "3.12"             // optional build args, one per args.NAME
}

image cli {
  dockerfile = ".cloche/cli.Dockerfile"
}
```

| Key | Required | Meaning |
|---|---|---|
| `dockerfile` | yes | Path to the Dockerfile, relative to the project root. |
| `context` | no | Build context directory, relative to the project root. Defaults to the project root. |
| `args.NAME` | no | A `--build-arg NAME=value`. Values are quoted strings. |
| `prewarm` | no | A non-negative integer. Parsed and validated, but it has **no effect yet**; `cloche validate` prints a note when it is set. |

**Names.** An image name is an identifier. `default` is reserved: it is the implicit
image built from `.cloche/Dockerfile` and cannot be redeclared. Each name may be
declared once across all of the project's `.cloche` files.

**Tags.** Cloche tags each declared image `<project-image>-<name>`, where
`<project-image>` is the project's image tag (the one built from `.cloche/Dockerfile`).
For example, `image web` in a project whose image is `myproj-cloche-agent` is tagged
`myproj-cloche-agent-web`. `default` keeps the project's existing tag, so a project with
only `.cloche/Dockerfile` sees no change.

**Selecting an image.** A workflow's or step's `container { image = "<value>" }` (see
[step-level `container {}`](#workflow-level-configuration-blocks)) resolves in this
order:

1. A declared image name (or `default`): built if stale, then the run uses its tag.
2. Anything else is a raw Docker reference used as-is: pulled if missing, **never built**.

**KV-templated images.** An `image` value may contain `{{ $key }}`, which reads `key`
from the run's KV store. This is the same store `cloche set` writes and host prompt
templates read. A host step can then pick the image for a later container workflow in
the same run:

```
step choose {
  run     = "cloche set image web"
  results = [success]
}
```

```
workflow develop {
  container {
    image = "{{ $image }}"
  }
  ...
}
```

The key is read when a step that uses the image is about to start. For a step-level
image, that is when that step starts, not when the workflow starts. The resolved value
then follows the two rules above, so `web` builds the declared image and `alpine:3.20`
is pulled. A template can be part of a value, for example `python:{{ $ver }}-slim`.
Unlike prompt templates, image templates read only the KV store. Built-ins such as
`$task_id` are not available. Containers are tracked per resolved image, so two runs
with different values run in different images. A resume reads the resumed run's KV
and reuses the container it pre-started for that image.

If a key is not set, the step fails before any image is built or pulled and before
any container starts:

```
image "{{ $image }}": KV key "image" is not set
```

`cloche validate` cannot know KV values, so it skips the image-name check for
templated values.

Rule 2 changes how an undeclared name behaves: Cloche used to build any `container { image }`
tag from `.cloche/Dockerfile`. If a workflow names an undeclared image that matches a
local tag Cloche built, `cloche validate` warns and tells you to declare it with an
`image` block.

**Caching.** Each image is cached under its own tag. Cloche rebuilds it when its
Dockerfile contents or build args change (the `cloche.dockerfile.hash` label covers the
Dockerfile plus the args sorted by name, so reordering `args` lines does not rebuild),
when it was built from another project directory, or when its local base image changed.
Changes to other files in the build context do not trigger a rebuild. A fresh result is remembered per daemon process for each tag, source directory, Dockerfile+args hash and base image ID, so later starts cost one base-image inspect instead of four; a changed Dockerfile, args or base image misses the cache and runs the full checks. Only fresh results are cached. The cache does not re-check the image itself: if you remove a project image by hand, the next start may fail at container creation (which drops the cached result), and a hand re-tag goes unnoticed while the cached result applies. Build args are
passed to `docker build` as `--build-arg NAME=value`.

### Validation

`cloche validate` reports these errors, naming the file and the image:

- `image default { ... }`: `"default" is reserved for .cloche/Dockerfile`.
- The same name declared twice: reported in the later file (`project.cloche` is read
  first, then the other files in name order).
- No `dockerfile` key.
- A negative `prewarm` (a non-integer `prewarm` is a parse error).

## Workflow-Level Configuration Blocks

Workflows support a configuration block at the workflow level to set defaults for all
steps. The block name depends on the workflow location:

**`container {}`** — For container workflows. Sets container image and agent command.

```
workflow develop {
  container {
    image = "my-project:latest"
    agent_command = "claude"
    agent_args = "-p --dangerously-skip-permissions"
  }
  ...
}
```

Recognized keys: `id`, `image`, `agent_command`, `agent_args`, `network_allow`. Unknown keys are silently ignored, except keys cloche used to read and no longer does, which `cloche validate` rejects (see the changelog). `image` names a declared image or a raw Docker reference; see [Image Blocks](#image-blocks). `network_allow` limits the container's network to the listed hosts (HTTPS only; `host` or `host:port`, `*.example.com` allowed) and the daemon, through an egress sidecar; without it the network is unrestricted (`["*"]` counts as no list). `cloche validate` rejects a malformed `network_allow` host, warns on `"*"` mixed with other hosts, and warns when a prompt step's workflow lists hosts without `api.anthropic.com`. A workflow with a restricted network may not declare services. The sidecar runs from its own checksum-verified image and is disclosed by `cloche validate`; see [SAFETY.md](SAFETY.md#network-sidecars).

> **Note:** `memory` is parsed and stored but has
> no effect at runtime: containers have no memory limit.

A workflow may declare either a `host {}` block or a `container {}` block, not both;
declaring both is a parse error (`workflow "<name>" has both "host" and "container" blocks`).

**`host {}`** — Declares a workflow as a host workflow. Can appear in any `.cloche` file.
Sets agent defaults for agent steps running on the host machine. An empty `host {}` block
(no keys) is valid and simply marks the workflow as host-side.

```
workflow main {
  host {
    agent_command = "claude"
  }
  ...
}
```

Recognized keys: `agent_command`, `agent_args`. Unknown keys are silently ignored.

Step-level `agent_command` and `agent_args` override workflow-level defaults. The
resolution order is: step-level > agent declaration > workflow-level block >
`CLOCHE_AGENT_COMMAND` env var > default `claude`.

**Step-level `container {}`** — A `container { … }` block may also appear inside an
individual step body. The parser stores its keys with a `"container."` prefix on the
step's config map. Only `image` takes effect: the step runs in that image instead of the
workflow's, resolved by the same rules (a declared image name, `default`, or a raw Docker
reference; see [Image Blocks](#image-blocks)). Other step-level container keys are ignored.

Each (container id, image) pair gets its own container per attempt. In the example below,
`research` runs in a `my-project:research` container and `implement` in a
`my-project:latest` container. Later steps on either image reuse that image's container.
A step with no `image` runs in the workflow's image, as before.

When a step runs in a different container than the step before it (an image switch), the
workspace is handed over first. The container that ran the previous step is the
**workspace owner**. Cloche copies the owner's whole `/workspace` into the new container,
replacing what was there, so the step sees every earlier edit and deletion. The new
container then becomes the owner. Steps in the same container never sync. The copy is a
plain full copy with no size cap, so switching images in a very large checkout is slow.

If the copy fails, the step fails with a `workspace sync` error. The owner's workspace is
untouched and it stays the owner. A prompt step that switches containers starts a fresh
agent session. Agent sessions stay in the container they ran in. KV and `temp_file_dir`
need no sync.

Results are extracted from the final owner: the container that ran the container id's last
step, whichever image it uses.

```
workflow develop {
  container {
    image = "my-project:latest"
    agent_command = "claude"
  }

  step research {
    prompt = file(".cloche/prompts/research.md")
    container {
      image = "my-project:research"
    }
    results = [success, fail]
  }

  step implement {
    prompt = file(".cloche/prompts/implement.md")
    results = [success, fail]
  }

  research:success -> implement
  research:fail    -> abort
  implement:success -> done
  implement:fail    -> abort
}
```

## Mail Blocks

A workflow lists the mailboxes its steps may use in a `mail` block:

```
workflow dev {
  mail {
    send = ["alerts", "design-review"]
    read = ["dev-notes"]
  }
  ...
}
```

Both keys take a list of strings and each may appear once; the block may appear once per workflow. Entries
are mailbox names or addresses (`"alerts"` and `"@alerts"` are the same). Any mailbox may be listed, including
another project's.

- `send` — the addresses `clo mail send` (and `cloche mail send` in a host step) may send to. Sending to
  anything else, including the project's own mailbox, is refused.
- `read` — mailboxes `clo mail check`, `clo mail show` and `clo mail search` may read, in addition to the project's own mailbox, which is always
  readable without being listed. Reading any other mailbox is refused.

A step also always reads mail delivered to its own [task address](USAGE.md#task-addresses) (the reserved `agents` mailbox, narrowed to that one address), with no `mail` block; listing `agents` under `read` grants nothing more, and another task's mail is never readable. A task address is never a valid `send` or `read` entry: a step may only reply to a message it received, and `cloche validate` reports an entry in the form of a task address (a UUID).

A refusal is an error naming the workflow's `mail` block. If the project's `.cloche` file holding the block cannot be read or parsed, the error is that read or parse error, with the file path, not a "not listed" refusal. Listing a mailbox in `send` does not let a step read it, nor
the reverse. Callers are identified by a per-run secret or the human mail key, so a step cannot pass as a human or another run, but a host-workflow step runs as your user (see [Agent mail in SAFETY.md](SAFETY.md#agent-mail)). `cloche validate` warns about an entry that no mailbox has. See [`clo mail`](USAGE.md#clo-in-container-kv-cli).

## Service Blocks

A container workflow can declare support containers, such as a database for its tests,
with `service <name> { ... }` blocks in its body:

```
workflow develop {
  container { image = "web" }

  service db {
    image = "postgres:16"                 // raw Docker reference or a declared image name
    env.POSTGRES_PASSWORD = "dev"
    ready = "pg_isready -U postgres"     // run inside the service; exit 0 = healthy
    ready_timeout = "60s"                // default 60s
  }

  step seed {
    run = "psql -h db -U postgres -f db/fixtures.sql"
    results = [success, fail]
  }
  step test {
    run = "go test ./..."
    results = [success, fail]
  }

  seed:success -> test
  seed:fail    -> abort
  test:success -> done
  test:fail    -> abort
}
```

| Key | Meaning |
|-----|---------|
| `image` | Required. A declared image name (see [Image Blocks](#image-blocks)) or a raw Docker reference, resolved the same way as `container { image }`. |
| `env.NAME` | An environment variable for the service container. Repeat for more. |
| `ready` | A command run inside the service every second until it exits 0. Without it the service counts as ready once it is running. |
| `ready_timeout` | How long `ready` may keep failing, as a Go duration (`"90s"`, `"2m"`). Default `60s`. |

All values are quoted strings.

- **Lifecycle:** services start once per attempt, before the first container of a workflow
  that declares them. Each attempt gets a Docker network `cloche-<attempt>`; every agent
  container of the attempt joins it, and each service joins with its name as a network
  alias, so a step reaches the service above at `db:5432`.
- **Readiness:** the first step runs only after every service is ready, so a seed step
  needs no wait loop of its own. A service that fails to start or is not ready within
  `ready_timeout` fails the step, with the last 50 lines of its logs in the run log.
- **Teardown:** services are removed when the attempt ends, including on failure or
  cancel. A run with `--keep-container` keeps them, labelled `cloche.keep=true`. A failed
  attempt keeps its stopped agent containers for debugging, so the `cloche-<attempt>`
  network is removed with the last of them (`cloche delete`); after a successful attempt
  it goes with the services. Service containers and the network carry the label
  `cloche.attempt=<attempt id>`. Services orphaned by a daemon restart are removed at the
  next startup (see [Container Isolation Model](USAGE.md#container-isolation-model)).
- **Isolation:** services publish no host ports and get no project files, auth files, KV
  or volumes. Load fixtures from an ordinary step, like `seed` above.

### Validation

`cloche validate` reports these errors, naming the workflow and the service:

- No `image` key.
- The same service name declared twice in one workflow.
- A `ready_timeout` that is not a positive duration.
- An unknown key (for example `ports` or `files`), or a key set twice.
- Any service in a workflow with a `container { network_allow = [...] }` list: its container
  runs on the egress sidecar's internal network, which services cannot join.
- Any service in a host workflow.

## Container IDs

Every container workflow has a **container id** that identifies which shared container it
uses for a given run attempt. The id is set via the `id` key in the `container {}` block.
If no `id` is declared, the workflow uses the implicit default id `_default`. All
container workflows sharing the same id and image run inside the same container per
attempt. Under one id, each image gets its own container, and `/workspace` is synced
between them when the image switches (see
[step-level `container {}`](#workflow-level-configuration-blocks)).

```
workflow develop {
  container {
    id    = "dev-env"
    image = "my-project:latest"
  }
  ...
}

workflow review {
  container {
    id = "dev-env"   // shares the same container as "develop"
  }
  ...
}
```

### Parallel calls of one container workflow

When steps of one run call the same container workflow at the same time (e.g. a fanout to
several `workflow_name` steps), each overlapping call gets its own container, child run id
and extract branch. The first call keeps the usual names; the others add a suffix to the
child run id (`<attempt>-dream-2`, `-3`, ...) and to the container id (`-call2`, `-call3`,
...), which also names the `cloche/<attempt>-<container>` branch. A call that starts after
another finished reuses the first call's names, and so its container.

### Cross-Workflow Validation

`cloche validate` enforces that all workflows sharing a container id **and image** have
consistent configuration. The rules apply per (id, image) pair, because each pair runs in
its own container. Exactly one of the following must hold for any group of workflows with
the same id and image:

**(a) All have full config and it is identical** — every workflow in the group provides
the same set of container config keys with the same values.

**(b) One has full config, others declare only `id`** — exactly one workflow provides
the image and agent settings; the rest reference the id with no other config.

**(c) All declare only `id`** — none of the workflows provide any container config
beyond the id field itself.

Any other combination (e.g. two workflows sharing an id and image with different
`agent_command` values) is a validation error. Two workflows sharing an id with different
`image` values are valid: each image gets its own container.

A workflow that declares only the id runs in the image the other workflows of that id
declare (case (b)), so it keeps sharing their container. If those workflows declare
different images, it runs in the `default` image.

## Host Workflow Example

A two-phase host workflow setup with `list-tasks` and `main` (this is the default
scaffold generated by `cloche init`). Landing the result is the `merge` module's job:
`merge-result` squashes the run's branch into one commit on the base branch (by default
local `main`, or the checked-out branch in a repository without one; retrying if
the base moved) and deletes the branch; `discard-result` deletes the branch without
landing it. A conflict makes `merge-result` create a worktree at the base tip with the squashed
merge's conflicts in files, publish `worktree_path` and `base_branch`, run the module's
`fix-merge` agent step, land the agent's commit as the one squashed commit and remove the
worktree; if the fix fails the worktree is removed, the base is untouched and the run
branch is kept. See
[modules.md](modules.md#the-merge-module).

```
bind {
  merge-result   = merge       # the merge module vendored by cloche init
  discard-result = merge
}

workflow list-tasks {
  host {}

  step get-tasks {
    run     = "python3 .cloche/scripts/get-tasks.py"
    results = [success, fail]
  }

  get-tasks:success -> done
  get-tasks:fail    -> abort
}

workflow main {
  host {}

  step claim-task {
    run     = "python3 .cloche/scripts/claim-task.py"
    results = [success, fail]
  }

  step prepare-prompt {
    run     = "python3 .cloche/scripts/prepare-prompt.py"
    results = [success, fail]
  }

  step develop {
    workflow_name = "develop"
    results       = [success, fail]
  }

  step merge {
    workflow_name = "merge-result"
    results       = [success, fail]
  }

  step close-task {
    run     = "python3 .cloche/scripts/close-task.py"
    results = [success, fail]
  }

  step discard {
    workflow_name = "discard-result"
    results       = [success, fail]
  }

  step unclaim {
    run     = "python3 .cloche/scripts/unclaim.py"
    results = [success, fail]
  }

  claim-task:success     -> prepare-prompt
  claim-task:fail        -> abort
  prepare-prompt:success -> develop
  prepare-prompt:fail    -> unclaim
  develop:success        -> merge
  develop:fail           -> discard
  discard:success        -> unclaim
  discard:fail           -> unclaim
  merge:success          -> close-task
  merge:fail             -> unclaim
  close-task:success     -> done
  close-task:fail        -> unclaim
  unclaim:success        -> abort
  unclaim:fail           -> abort
}
```

The daemon runs `list-tasks` to discover work (output is JSONL), picks an open task,
and runs `main` with `CLOCHE_TASK_ID` set. The `list-tasks` script prints one JSON
object per line to stdout. Post-run cleanup steps (merging, closing
tickets, etc.) belong directly in `main`.

## Execution Model

**Container workflows** are executed by the daemon, which walks the workflow graph and
dispatches each step to the `cloche-agent` running inside a Docker container. The daemon
sends `ExecuteStep` commands over a bidirectional `AgentSession` gRPC stream; the agent
executes the step and sends back a `StepResult`. The daemon then follows the wiring to
the next step. All steps in the same container ID share one container per attempt.
File state accumulates naturally across steps.

**Host workflows** (those with a `host { }` block) are parsed and executed by the daemon
on the host machine. Any `.cloche` file may contain host workflows; the daemon
orchestrates them in two phases (list-tasks → main). Script steps run via
`sh -c`. Their working directory defaults to the **main git worktree** (i.e. the main
branch checkout), even if the project directory is a linked worktree on a different
branch, so that host-workflow scripts from main are used for all runs. This is a
default, not an invariant: the daemon resolves it with `MainWorktreeDir()`, which falls
back to the project directory on any error (not a git repository, `git` unavailable,
`git worktree list` failing). Scripts that care which tree they are operating on should
resolve it at runtime rather than assume. Workflow steps (`workflow_name`)
dispatch container runs through the daemon. Environment variables (`CLOCHE_TASK_ID`,
`CLOCHE_PROJECT_DIR`, `CLOCHE_RUN_ID`, `CLOCHE_ATTEMPT_ID`) are injected into all step
types — script, poll, and agent. Agent steps receive these variables directly in
the agent process, so agents running as host-workflow steps can invoke `cloche get/set`
to read and write the run's KV store. `CLOCHE_PROJECT_DIR` still points to the actual
project directory.

**Recorded step input.** Agent steps record their rendered prompt as the step's input.
Script and poll steps have no single text, so the executor records a summary instead
(`internal/stepinput`): a script step's command, its `CLOCHE_*` environment variables
with values, the *names only* of other environment variables (so tokens are not copied
into run metadata), and the KV keys present (no values); a poll step's `interval` and
condition after interpolation.

## Poll Step

A `poll` step pauses a workflow until an external decision is available. Instead of
blocking a long-running process, it polls a user-supplied script at a fixed interval
until the script reports a decision, the step times out, or the script fails. Typical
use cases: waiting for a code review, an approval gate, a CI run, or a ticket
transition.

Poll steps work in both host and container workflows. In a host workflow, the daemon's
poll coordinator drives the polling. In a container workflow, the in-container agent
runs a standalone polling loop.

### Declaration

Like other step types, a poll step is inferred from its fields: the presence of `poll`
makes it a poll step. A poll step must not include `prompt`, `run`, or `workflow_name`
— those are parse errors (a step can have exactly one type keyword).

| Field      | Required | Description |
|------------|----------|-------------|
| `poll`     | yes      | Shell command to invoke on each poll. Run via `sh -c`, so pipes, redirection, and shell builtins all work. Can be a path to a script (`scripts/check.sh`), an inline command (`gh pr view 123 --json state -q .state`), or anything sh accepts. |
| `interval` | yes      | Poll frequency as a Go duration — any value accepted by [`time.ParseDuration`](https://pkg.go.dev/time#ParseDuration), e.g. `"30s"`, `"5m"`, `"1h"`. Invalid durations fail at parse time; values under `1s` draw a validation warning. |
| `timeout`  | no       | Overall step timeout. Default `72h` (vs. `30m` for agent/script steps, or the target-workflow-derived default for `workflow_name` steps — see above). When the step exceeds its timeout it produces a `"timeout"` result. |
| `results`  | no       | Declared wire names. Always implicitly includes `timeout` if omitted. Your declared list must cover every `CLOCHE_RESULT:<name>` value the script can emit, plus `fail` if your script can exit non-zero without a marker. |

```
step code-review {
  poll     = "scripts/check-pr-review.sh"
  interval = "5m"
  timeout  = "48h"
  results  = [approved, fix]
}

code-review:approved -> merge
code-review:fix      -> address-feedback
code-review:timeout  -> escalate     // or omit; default routes to abort
```

### Reporting results

The polling script reports a decision exactly like a script step: print
`CLOCHE_RESULT:<wire-name>` on its own line. Markers are read from the script's
**combined** stdout+stderr; the last marker line wins; marker lines are stripped from
the captured output before it is written to the step output file.

**Exit semantics:**

| Exit code | `CLOCHE_RESULT` marker | Outcome |
|-----------|------------------------|---------|
| 0         | none                   | **Pending** — try again after `interval`. |
| 0         | `<name>`               | **Decision** — follow the named wire. |
| non-zero  | none                   | **Failure** — follow the `fail` wire. |
| non-zero  | `<name>`               | **Decision** — follow the named wire. The non-zero exit is ignored when a marker is present. |

Exit 0 with no marker is what makes a `poll` step a `poll` step: it's the "not yet"
signal that tells the orchestrator to keep polling.

### Polling cadence

The first poll fires immediately when the step starts. After each pending result the next poll is scheduled on its own
timer for `interval` after the previous poll completed, so the cadence is the configured
`interval` regardless of the orchestration loop's tick rate, and a waiting run is still
polled, and can finish, after the loop is stopped. The executor goroutine is
parked on a result channel and does not consume a process or thread between polls. In a
container workflow the standalone loop sleeps until the next poll is due, likewise.

The shortest honoured `interval` is 1s; a shorter one produces a config warning from
validation (`poll interval ... is below the minimum poll interval 1s`).

**Overlapping invocations.** If a poll is still running when the next interval comes
due, that interval is skipped. If a single invocation runs longer than 4× `interval`
(three consecutive skips), the step produces a `fail` result and follows the `fail`
wire.

**Concurrency slot.** In a host workflow, a run parked at a poll step gives up its
`concurrency` slot (see `[orchestration] concurrency` in `.cloche/config.toml`) for the
duration of the poll, so the orchestration loop can use it to launch other work. When
the poll resolves (decision or timeout), the run reacquires a slot — ahead of any
brand-new task launches — before the workflow continues, and its state moves back from
`waiting` to `running`. If the loop that launched the run has been stopped, the run
continues without waiting for a slot.

### Waiting inside a called workflow

A container workflow cannot wait for the host by itself, but it can call a host workflow
(a project or [module](modules.md) one) that has a poll step:

```
step ask {
  workflow_name = "mymodule::ask"
  timeout       = "72h"
  results       = [success, fail]
}
```

This works both when a host workflow dispatched the container workflow and when it was
started with `cloche run`. While the called workflow waits, the calling run is `waiting`,
the poll script runs on the host, and the calling container stays running and idle with
its workspace intact. Waiting containers do not count against `concurrency`, so several
can accumulate and use memory; the task stays claimed. The call returns `success` or
`fail`.

**Time spent waiting at a poll step does not count against the `timeout` of any enclosing
`workflow_name` step**, so `timeout = "100m"` on a call does not cut off a wait for a human
answer:

- It applies to every poll step, on the host or in a container, at any depth of calls, and
  to both explicit and derived timeouts.
- Agent and script time is limited as before, and adds up across the waits. A step's
  `skip` command counts too. A container image built with a `cloche-agent` that does not
  report [step input](USAGE.md#cloche-status) cannot say when `skip` ends, so for a
  container poll step with `skip` the whole step counts until the image is rebuilt.
- In a host workflow, the time spent getting a [concurrency slot](#polling-cadence) back
  after the poll resolves does not count either.
- With parallel branches, the caller's clock stops only while no agent or script step is
  running anywhere under the call.
- The poll step's own `timeout` (72h unless it sets one) still applies. When it expires
  the poll step reports `timeout`, and the called workflow's wiring decides what follows.

`cloche validate` still counts poll step timeouts when it
[compares an explicit `timeout` with the target workflow](USAGE.md#cloche-validate), so it
can warn about a call whose only long step is a poll.

Each wait and step log belongs to its [call path](#call-paths), so a workflow can be
called more than once in a run, and its step names may match the caller's.

### Call paths

A step run by a `workflow_name` step is identified by the calling steps' names and its
own, joined with `:` — `consult:wait-for-answer`, or `develop:consult:wait-for-answer`
when a host workflow's `develop` step started the workflow that has `consult`. A run's own
steps keep their bare names. `cloche status`, the console and the poll records show these
names, and `cloche logs <attempt>:<workflow>:<call path>` reads one step's log. Logs nest
one directory per calling step:

```
.cloche/logs/<task>/<attempt>/develop.log                          # the whole call
.cloche/logs/<task>/<attempt>/develop/consult/wait-for-answer.log  # one step of it
```

A bare name that only called workflows ran (`cloche logs <attempt>:<workflow>:implement`)
shows that step from every call. Inside a container, step logs stay at
`.cloche/output/<step>.log`, shared by the calls using that container; each call's own
share is also kept under `.cloche/output/calls/`. A container image built with an older
`cloche-agent` keeps no per-call copy, so calls sharing its container see each other's
container step logs until the image is rebuilt.

### Timeout

The default step timeout is 72 hours. Override it with the `timeout` field, same as any
other step type. When the timeout expires the step produces a `"timeout"` result. The wait
does not count against the timeout of any `workflow_name` step that
[called this workflow](#waiting-inside-a-called-workflow).

A `timeout` wire and an implicit `timeout` result are added automatically if you
don't declare them explicitly — the implicit wire routes to `abort`. Declaring an
explicit `code-review:timeout -> <step>` wire suppresses the implicit `abort` wire.

### Script execution environment

Poll scripts run under `sh -c` in both host and container workflows. In a host
workflow, the working directory defaults to the **main git worktree** of the project
(same rule, and same fallback, as host-workflow script steps). In a container
workflow, the working directory is `/workspace/`. The following environment
variables are injected on every invocation:

| Variable              | Host | Container | Description |
|-----------------------|:----:|:---------:|-------------|
| `CLOCHE_PROJECT_DIR`  | yes  | yes       | Absolute path to the project directory. |
| `CLOCHE_RUN_ID`       | yes  | yes       | Run ID for the current workflow run. |
| `CLOCHE_TASK_ID`      | yes  | no        | Task ID being processed (if the workflow was launched from a task). |
| `CLOCHE_ATTEMPT_ID`   | yes  | no        | Attempt ID for the current run attempt. |

The script inherits the rest of the process environment, minus any existing
`CLOCHE_RUN_ID` from the parent process.

### Reading run context

Poll scripts can read values written to the run's KV store by earlier steps via
`cloche get <key>` (host-side). Container steps in the same run write with
`clo set <key> <value>`. The KV store is persisted for the lifetime of the run.

```bash
# In an earlier container step (e.g. create-pr):
clo set pr_id 1234

# In the polling script:
pr_id=$(cloche get pr_id)
state=$(gh pr view "$pr_id" --json state -q .state)
case "$state" in
  MERGED) echo "CLOCHE_RESULT:approved" ;;
  CLOSED) echo "CLOCHE_RESULT:rejected" ;;
  *)      ;;  # still open → exit 0 with no marker → pending
esac
```

### Idempotency

Poll scripts are invoked **once per interval for the lifetime of the step** — which can
easily be dozens or hundreds of invocations over a 72-hour window. Any side effect
(posting a comment, sending a notification, creating a ticket) must be guarded so it
runs at most once. The typical pattern is to use the KV store to record that the side
effect has occurred:

```bash
if [ "$(cloche get notified_reviewer)" != "yes" ]; then
  slack-notify "@reviewer PR ready"
  cloche set notified_reviewer yes
fi
```

### Visibility in `cloche list` / `cloche status`

While a `poll` step is active, its run's state is set to `waiting`, which `cloche list`
and `cloche status` surface distinctly from `running`. The daemon also records
`last_poll_at`, the poll count and the step's [call path](#call-paths) in the `PollStore`
so you can see how long the step has been waiting and when it last polled.

### Complete example

```
workflow review-and-merge {
  host {}

  step create-pr {
    run     = "python3 .cloche/scripts/create-pr.py"
    results = [success, fail]
  }

  step code-review {
    poll     = "python3 .cloche/scripts/check-review.py"
    interval = "5m"
    timeout  = "48h"
    results  = [approved, changes-requested]
  }

  step address-feedback {
    workflow_name = "fix-review-feedback"
    results       = [success, fail]
  }

  step merge {
    run     = "python3 .cloche/scripts/merge-pr.py"
    results = [success, fail]
  }

  step escalate {
    run     = "python3 .cloche/scripts/notify-oncall.py"
    results = [success]
  }

  create-pr:success             -> code-review
  create-pr:fail                -> abort
  code-review:approved          -> merge
  code-review:changes-requested -> address-feedback
  code-review:timeout           -> escalate
  address-feedback:success      -> code-review      // re-poll after pushing fixes
  address-feedback:fail         -> abort
  merge:success                 -> done
  merge:fail                    -> abort
  escalate:success              -> abort
}
```

## Skip Scripts

Any step (agent, script, workflow, or poll) may declare an optional `skip`
command. The skip command runs **before** the step's real work and decides whether the
step should be bypassed entirely.

```
step create-pr {
  run  = "scripts/open-pr.sh"
  skip = "gh pr view --json state -q .state | grep -q OPEN"
  results = [success, fail]
}
```

### Semantics

| Skip outcome | Behaviour |
|---|---|
| Exit 0, no marker on stdout or stderr | Skip the step. Follow the `success` wire. |
| Exit 0, `CLOCHE_RESULT:<wire>` emitted | Skip the step. Follow the named wire. |
| Exit non-zero | Run the step normally. |
| Timeout (90 s), signal, or crash | Treated as non-zero. Run the step normally. |

The wire name marker reuses the same `CLOCHE_RESULT:<name>` syntax as script and poll
steps. Marker lines are stripped from captured output.

### Execution location

Skip scripts run **in the same location as the step itself**:

- **Host workflow steps** — the daemon runs the skip script on the host, with the same
  `CLOCHE_*` environment variables as host script steps.
- **Container workflow steps** — `cloche-agent` runs the skip script inside the
  container, in `/workspace/`, with the container's environment and `clo` access to
  the run's KV store. The container is started before the skip script runs.

### Lifecycle notes

- **`max_attempts`**: a skipped invocation does not consume an attempt. Only actual
  executions (non-skipped) count against the limit.
- **Resume**: a previously-skipped step is replayed from its recorded wire on resume.
  The skip script does not re-run.
- **Timeout**: the skip script has a hardcoded 90 s timeout. Any failure runs the step
  normally — a broken gate never silently swallows work.
- **Status**: skipped steps appear distinctly in `cloche status` and `cloche list`,
  marked as `skipped` rather than `completed` or `error`.
- **Logs**: skip output is captured to `<name>.skip.log` alongside the step's
  regular log.

### What skip cannot do

- **Abort the run.** To abort from a skip, emit a wire that the workflow routes to
  `abort`. The skip script itself cannot abort directly.
- **Configure the skip timeout.** It is hardcoded at 90 s.
- **Bypass container startup.** The container is always started before the skip script
  runs. There is no host-side fast-path.

## Built-in KV Keys

The daemon automatically sets the following KV keys. They are available to
host-side scripts via `cloche get <key>` and to container steps via
`clo get <key>`.

Seeded before the first step of every run:

| Key | Value | Description |
|-----|-------|-------------|
| `task_id` | task ID | The task this run belongs to (same as `CLOCHE_TASK_ID`). |
| `attempt_id` | attempt ID | The current attempt. |
| `run_id` | run ID | The current run. |
| `workflow` | workflow name | The workflow being executed (host runs). |
| `temp_file_dir` | `.cloche/runs/<run-id>` | Scratch directory for temp files too large for the 1 KB KV value limit. The daemon creates this directory at run start. Because it lives inside `.cloche/runs/`, it is already covered by the standard gitignore pattern. |

Updated by the host executor as steps run:

| Key | Value | Description |
|-----|-------|-------------|
| `prev_step` | step name | Name of the most recently completed step. |
| `prev_step_exit` | exit code | Exit code of the most recently completed step. |
| `<workflow>:<step>:result` | wire name | The result each completed step reported (e.g. `main:merge:result` → `success`). |

Set before each step of a host workflow run, depending on its [base branch](USAGE.md#task-base-branch):

| Key | Value | Description |
|-----|-------|-------------|
| `run_base_branch` | branch name | The run's base branch, which `merge-result` (merge module) lands on. Without one, set to `main` (if absent) only when every selected repository has a local `main` and at least one has another branch checked out; otherwise unset, and `merge-result` picks local `main`, else the checked-out branch, per repository. If it cannot be written, the step fails. |
| `vertical_base_branch`, `current_base_branch` | branch name | Seeded with the run's base branch for [workflow scripts](design/vertical-workflow.md#configuration). Only an absent key is written, so scripts and `cloche set` own the value afterwards. Not set without a base branch. If a key cannot be read or written, the step fails. |

Published after a container sub-workflow (a `workflow_name` step) completes,
under the host run's scope so host steps can read them. For a step with
[`repos`](#repository-declarations) the branch keys are written only when it succeeds:

| Key | Value | Description |
|-----|-------|-------------|
| `child_run_id` | run ID | The container sub-workflow's run ID. |
| `child_branch` | `cloche/<attempt>-<container>` | Branch the daemon pre-created (as a ref only; no worktree) and extracted the container's results onto. |
| `child_repos` | comma-separated names | Repos the sub-workflow declared (multi-repo runs). |
| `child_branch:<repo>` | branch name | Per-repo result branch (multi-repo runs). |
| `child_repo_path:<repo>` | path | Per-repo host path (multi-repo runs). |

Convention keys set by the generated scaffold scripts (not by the daemon):

| Key | Set by | Description |
|-----|--------|-------------|
| `task_prompt_path` | `prepare-prompt.py` | Path to the task description file under `temp_file_dir`; read in-container via `clo get`. |
| `merged_sha` | `merge-result` (merge module) | SHA of the squashed commit landed on the base branch (comma-separated for multi-repo runs; also `merged_sha:<repo>`). |
| `worktree_path` | `merge-result` (merge module) | The worktree holding the conflicts (set only on a conflict); feeds the fix-merge prompt as `{{ $worktree_path }}`. |
| `base_branch` | `merge-result` (merge module) | The branch being merged into (set only on a conflict); feeds the fix-merge prompt as `{{ $base_branch }}`. |

Use `temp_file_dir` for intermediate files that need to be passed between steps:

```bash
# host script — write a large file
output="$(cloche get temp_file_dir)/review-feedback.md"
generate-feedback > "$output"
cloche set review_feedback_path "$output"

# container step — read it back
feedback_path=$(clo get review_feedback_path)
cat "$feedback_path"
```

## Git History (`git_history`)

A step may set `git_history` to choose how much git history the workflow's
container clone carries:

```
step investigate {
  prompt      = file(".cloche/prompts/investigate.md")
  git_history = "full"      # "shallow" (default) | "full"
  results     = [success, fail]
}
```

- `"shallow"` (the default when the key is absent): the container's repository holds
  the base commit only; the host pushes the tip and nothing older.
- `"full"`: the container's repository has the full history up to the base commit
  (for steps that run `git log`, `git blame` or `git bisect`). Every workspace is
  seeded shallow; when a `"full"` workflow is about to run its first step, the
  daemon deepens a shallow workspace in place: it pushes the base commit's
  ancestors into the container and removes `.git/shallow`. The working tree, the
  index and commits already made in the container (by an earlier shallow workflow,
  say) are untouched. Deepening happens at most once per workspace, and earlier
  shallow workflows pay nothing: only the workflow that asks for history does the
  work. The next attempt starts shallow again. If the push fails, the run fails
  with an error saying that deepening the workspace history failed.

**One step's `"full"` applies to the whole workflow's container.** A workflow's
steps share one container, so if any step sets `git_history = "full"`, every step
in that workflow, including steps that say `"shallow"` or set nothing, runs in a
container with full history.

How it works: the container is seeded by pushing the base commit from the host into a
repository initialised in the container (see
[run-isolation/architecture.md](run-isolation/architecture.md)). The seed push sends
only that commit's tree; deepening then pushes the base's parents (and their
ancestors) from a per-run scoped repository, so the container sees the base's
history and no other run's objects. When the base was delivered as a filtered pack
(hidden paths), history attaches to the real base commit, and deepening sends the parents' history
through the same `sparse:oid` filter, so older blobs of hidden paths never reach the
container either. Commits an
agent makes in a shallow repository work normally. Extraction never uses the
container's history: it fetches the container's tree and commits it on top of the
base commit, so shallow and full containers extract the same way. During
extraction, symlinks the container wrote that are absolute or point outside the
tree, and new submodule entries, are dropped rather than published; an entry
identical to one already tracked at the base commit is kept.

Any other value is rejected: `cloche validate` and the parser report the step name
and the allowed values (`"shallow"` and `"full"`).
