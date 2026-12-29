# Cloche Usage

Cloche runs containerized workflows for autonomous coding agents. You define a
workflow graph in the `.cloche` DSL, Cloche copies your project into a Docker
container, runs the workflow steps (agent prompts and shell scripts), and extracts
results to a git branch.

## Core Concepts

- **Workflow**: A directed graph of steps connected by named-result wiring.
- **Step**: A unit of work. Type is inferred: `prompt` = agent step, `run` = script step, `workflow_name` = workflow step.
- **Result**: A named outcome reported by a step (e.g. `success`, `fail`, `needs-research`). Steps declare their possible results; the engine follows wiring based on the reported result.
- **Wiring**: Maps `step:result` pairs to the next step. Separate from step definitions.
- **Terminals**: `done` (success) and `abort` (failure) are built-in terminal targets.

## Workflow DSL

Workflow files use the `.cloche` extension and live in `.cloche/`. The first step
declared is the entry point. Graphs are validated at parse time (all results wired,
no orphans, entry point exists).

### Minimal Example

```
workflow develop {
  step implement {
    prompt = file(".cloche/prompts/implement.md")
    results = [success, fail]
  }

  step test {
    run = "make test 2>&1"
    results = [success, fail]
  }

  implement:success -> test
  implement:fail -> abort
  test:success -> done
  test:fail -> abort
}
```

### Step Configuration

| Key | Type | Description |
|-----|------|-------------|
| `prompt` | string or `file("path")` | Prompt template. Makes this an agent step. |
| `run` | string | Shell command. Makes this a script step. |
| `workflow_name` | string | Workflow to dispatch: a name (resolved by [binds](modules.md#binds), then project workflows, then built-ins) or `"module::workflow"` ([that module's workflow](modules.md#calling-a-module-directly); the module must be [loaded](modules.md#loaded-and-ignored-modules)). Makes this a workflow step. Available in both host and container workflows. |
| `results` | ident list | Declared result names, e.g. `[success, fail, give-up]`. |
| `max_attempts` | integer | Max retries before automatic `give-up` result, e.g. `2`. |
| `timeout` | string | Step timeout as Go duration, e.g. `"30m"`, `"2h"`. Default: 30m (poll steps 72h; workflow steps are [derived from the target](workflows.md#step-types)). Time spent waiting at a poll step does not count against the timeout of any enclosing `workflow_name` step (see [Waiting inside a called workflow](workflows.md#waiting-inside-a-called-workflow)). |
| `token-limit` | integer | Maximum **output** tokens for this step. Produces a `"token-limit"` result (implicitly wired to `abort`) when exceeded. Default: 500 000. `-1` disables enforcement; `0` aborts immediately without running the step. |
| `agent_command` | string | Agent binary name(s), comma-separated for fallback chains, e.g. `"claude,gemini"`. |
| `agent_args` | string | Override default agent arguments. |
| `resume_args` | string | Whitespace-separated arguments that resume a specific session when a step continues a conversation; `{session}` is replaced by the captured session id. Default: `--resume {session}` for `claude` (matched on the command's base name, so `/usr/bin/claude` counts), none for other agents. Takes precedence over a resume command the agent reports itself (see below). |
| `continue_args` | string | Arguments that continue the latest conversation when no session id is known (or no `resume_args` syntax exists). Default: `-c`. Also takes precedence over a reported resume command. |
| `agent` | identifier | Reference a named agent declared in the workflow's `agent` block. Expands into `agent_command` and `agent_args`. Step-level `agent_command`/`agent_args` still override it. |
| `usage_command` | string | Shell command to run after an agent step completes to capture token usage. Output must be JSON: `{"input_tokens": N, "output_tokens": N}`. If absent or the command fails, usage is not tracked. Overrides any adapter-level default (e.g. from `[agents.codex]` in `config.toml`). |
| `prompt_step` | string | For workflow steps: which preceding step's output to use as the prompt. |
| `repos` | string list | For workflow steps in host workflows: the repositories and components the sub-workflow's containers hold, instead of the run's list. See [Step-level `repos`](workflows.md#step-level-repos). |
| `repository` | string | Repository name (from `[[repositories]]` in `config.toml`) this host workflow step touches. Used only to attribute the run to that repo's console sub-tab (see [Repo sub-tabs](web-dashboard.md#repo-sub-tabs)) when the workflow itself doesn't declare `repos`; it does not change which files the step can access. |
| `poll` | string | Polling script/command. Makes this a poll step; requires `interval`. See [Poll Step](workflows.md#poll-step). |
| `interval` | string | Poll frequency as Go duration, e.g. `"5m"`. Used with `poll`. |
| `skip` | string | Shell command run before the step; exit 0 bypasses the step (follows `success` wire or a `CLOCHE_RESULT:<name>` marker). Exit non-zero runs the step normally. See [Skip Scripts](workflows.md#skip-scripts). |
| `poll` | string | Shell command that makes this a poll step. See [Poll Step](workflows.md#poll-step). |
| `interval` | string | Poll step interval as a Go duration. Used with `poll`. |

**Agent-reported resume command (OSC 7577).** If a prompt step's agent writes `ESC ] 7577 ; <command line> BEL` (or terminated by `ESC \`) to its stdout, e.g. `claude --resume abc123`, Cloche stores the last such command line under the run KV key `_help.agent_resume_cmd.<name>`, where `<name>` is the base name of the command line's first token. When the step later resumes the conversation (retry or marker recovery), if the first token's base name matches the command being resumed, it is dropped and the remaining tokens are used as the resume args, with no `resume_args` config needed. This replaces the built-in defaults (both `--resume <session-id>` and `-c`); an explicit `resume_args` (when a session id is known) or `continue_args` still wins. Only stdout is scanned, and no pseudo-terminal is allocated, so the agent (or a wrapper) must emit the sequence on stdout. A report is only used when resuming the agent that made it: with a fallback chain (e.g. `agent_command="claude,gemini"`) or a later step using another agent, the other agent keeps its own defaults.

`token-limit` is also accepted at workflow level (alongside `repos`).

A step must have exactly one of `prompt`, `run`, `workflow_name`, or `poll`.

### The `file()` Function

`file("path")` reads the file at the given path relative to the working directory
(`/workspace/` in containers) at execution time, not parse time. Use it for prompt
templates:

```
prompt = file(".cloche/prompts/implement.md")
```

### The `container {}` Block

Can appear at step level or workflow level. Keys are stored with a `container.` prefix.

**Step level** — per-step container config:
```
step code {
  prompt = file(".cloche/prompts/implement.md")
  container {
    image         = "custom-agent:v2"
    memory        = "4g"
  }
  results = [success, fail]
}
```

`network_allow` is not honoured at step level: only the workflow-level list is enforced, and a step-level list is stored but ignored. Put it in the workflow-level `container {}` block.

**Workflow level** — defaults for all steps:
```
workflow develop {
  container {
    agent_command = "gemini"
    image         = "myregistry/myimage:v2"
    memory        = "4g"
    network_allow = ["docs.python.org", "api.example.com"]
  }
  ...
}
```

Commonly used keys: `id`, `image`, `memory`, `network_allow`, `agent_command`, `agent_args`. Container keys are free-form: any `container { key = value }` is stored as `container.<key>`, and only the keys read by the runtime have an effect. Keys cloche used to read and no longer does are rejected by `cloche validate` (see the changelog).

> **Note:** `memory` is parsed and stored but not yet enforced at runtime. `network_allow` is
> enforced: outbound traffic (HTTPS only) is limited to the listed hosts and the daemon, through an
> egress sidecar. A workflow with no `network_allow` has unrestricted network access. A workflow
> with a restricted network may not declare services. See [SAFETY.md](SAFETY.md).

### The `host {}` Block

Declares a workflow as a host workflow. Can appear in any `.cloche` file. Keys are stored
with a `host.` prefix. Configures agent defaults for agent steps running on the host.
An empty `host {}` block (no keys) is valid and simply marks the workflow as host-side.

```
workflow main {
  host {
    agent_command = "claude"
  }
  ...
}
```

Supported keys: `agent_command`, `agent_args`. Step-level `agent_command` and
`agent_args` config keys override the workflow-level `host {}` defaults.

### Repository Declarations

Repositories are declared in `config.toml` via `[[repositories]]` entries (see
[`[[repositories]]`](#repositories-1) in the configuration reference below). There is
no `repository` block in the `.cloche` DSL.

**Choosing repositories for a run** — a task lists what it needs in the `repos` field of
its `list-tasks` JSONL line, and a run with no task uses `cloche run --repos a,b`. Only
those repositories, plus their `depends_on`, are copied into the run's containers, and
only the ones listed get result branches. No list means every configured repository; an
unknown name fails before a container starts. A root repository (`path = "."`) is copied
whole only when listed; otherwise a container gets `.cloche/` and the root's agent
instructions. See `docs/workflows.md` for the details.

### Agent Declarations

Workflows can declare named agents at the workflow level. An `agent` block names a
reusable agent configuration so that multiple prompt steps can reference it without
repeating the command and arguments each time.

**Syntax:**

```
workflow develop {
  agent haiku_claude {
    command = "claude"
    args    = "-p --dangerously-skip-permissions --model claude-haiku-4-5"
  }

  agent codex {
    command = "codex"
    args    = "--full-auto"
  }

  step implement {
    prompt  = file(".cloche/prompts/implement.md")
    agent   = haiku_claude
    results = [success, fail]
  }

  step review {
    prompt  = file(".cloche/prompts/review.md")
    agent   = codex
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
| `command` | yes | The agent binary to run (e.g. `claude`, `codex`, `ollama`). |
| `args` | no | Arguments passed to the agent command. |

**Using an agent in a step:** Set `agent = <identifier>` on any prompt (agent-type)
step. The identifier must match a name declared in an `agent` block in the same
workflow. The `agent` key is not valid on script or workflow steps.

**Resolution order:** `agent = <identifier>` expands the declaration's `command` and
`args` into the step's `agent_command` and `agent_args`. The full resolution order
from highest to lowest priority is:

1. Step-level `agent_command` / `agent_args`
2. `agent = <identifier>` declaration
3. Workflow-level block (`container { agent_command }` or `host { agent_command }`)
4. `CLOCHE_AGENT_COMMAND` environment variable
5. Default: `claude`

**Validation rules:**
- Referencing an undeclared agent identifier is a **validation error**.
- Only prompt (agent-type) steps may use the `agent` key — using it on a script or
  workflow step is a **validation error**.
- Duplicate agent names within a workflow are a **parse error**.
- An `agent` block without a `command` field is a **parse error**.

See also: [docs/workflows.md](workflows.md) for full DSL grammar details.

### Wiring Syntax

Connect steps with `step:result -> next_step`:

```
implement:success -> test
implement:fail -> abort
test:success -> done
test:fail -> fix
```

### Retry Loops

Wire failures back to earlier steps:

```
test:fail -> fix
fix:success -> test    // retry the test
fix:fail -> abort
```

Use `max_attempts` to cap retries. When exhausted, the step returns `give-up`:

```
step fix {
  prompt = file(".cloche/prompts/fix.md")
  max_attempts = 2
  results = [success, fail, give-up]
}
```

### Parallel Branches (Fanout)

Wire one result to multiple targets for concurrent execution:

```
test:success -> lint
test:success -> quality
```

### Collect (Join)

Synchronize parallel branches:

```
collect all(lint:success, quality:success) -> done
collect any(lint:success, quality:success) -> done
```

`all` fires when every condition is met. `any` fires when at least one is.

### Comments

Line comments with `//`:

```
// This is a comment
implement:success -> test  // inline comment
```

## Result Protocol

Steps report results by printing a marker line to stdout:

```
CLOCHE_RESULT:<name>
```

For example: `CLOCHE_RESULT:success`, `CLOCHE_RESULT:needs-research`, `CLOCHE_RESULT:give-up`.

Rules:
- The **last** `CLOCHE_RESULT:` line wins if multiple are printed.
- Marker lines are **stripped** from captured output (not passed to logs or downstream steps).
- The result name must match one of the step's declared `results`.
- For script steps with no marker: exit 0 = `success`, exit non-zero = `fail`.
- For agent steps: a marker (regardless of exit code) is used as the result. Without a marker, the adapter falls back to the next agent in the fallback chain (or returns `fail` if last) — this includes exit 0, since an agent that exits 0 without a marker can't be trusted as a success. Exception: if the command exited 0 with substantive output but no marker (and no `error_during_execution` report), the adapter first issues one recovery turn — resuming the same session and asking it to print only the marker — before falling back or failing; see [Fallback Chains](#fallback-chains).
- **Agent steps use a nonced marker**, `CLOCHE_RESULT:{{ $result_nonce }}:<name>` (see [Prompt Assembly](#prompt-assembly)), not the bare form above. A free-form coding agent's own transcript can otherwise reproduce the literal string `CLOCHE_RESULT:success` while grepping code, editing test fixtures, or discussing this very protocol; framing the marker with a per-step random nonce means only a line the agent deliberately copied from its own instructions counts, so quoted or incidental mentions elsewhere in the transcript are left alone as ordinary text. Poll and skip steps are author-controlled and keep the unnonced form.
- **Host workflow script (`run`) steps also receive a per-invocation nonce**, exported as `CLOCHE_RESULT_NONCE`, so a script that shells out to another command (e.g. a `cloche` subcommand) can frame its marker as `CLOCHE_RESULT:$CLOCHE_RESULT_NONCE:<name>` to stay immune to unrelated `CLOCHE_RESULT:` text elsewhere in its own output (echoed source, etc.). The executor prefers a nonce-framed marker when present, falling back to the bare form for scripts that don't use it — existing unnonced scripts keep working unchanged.

## Prompt Assembly

When an agent step runs, Cloche assembles a prompt from these sections (joined by blank lines):

1. **Step template**: The step's `prompt` content (inline string or resolved `file("path")`), after `{{ }}` template expansion (see below).
2. **User request**: The `--prompt` text (stored as `.cloche/runs/<task-id>/request.txt` for host workflows, `prompt.txt` for container workflows) followed, in host workflows, by the previous step's output (`prompt.txt`), prefixed with `## User Request`. Skipped if the template consumed it via `{{ $task_description }}`.
3. **Result selection**: Lists the step's declared results with instructions to print exactly one `CLOCHE_RESULT:{{ $result_nonce }}:<name>` marker. Only added when the step declares `results`.
4. **Marker protocol reminder**: If nothing assembled so far mentions `CLOCHE_RESULT:` (no declared `results`, and no manual mention in the template), a generic reminder is appended instructing the agent to print the nonced `CLOCHE_RESULT:{{ $result_nonce }}:success` or `...:fail` — since an exit-0 run without a marker is still treated as `fail` (see Result Protocol above).

The nonce is generated once per step (persisted under `.cloche/runs/<task-id>/result_nonce/`) and reused across retries and resumes of that step, so a resumed conversation — which is only given a short "retry" prompt, not the full instructions again — still submits a marker the classifier recognizes. It's also exported to the agent process as `CLOCHE_RESULT_NONCE`, for custom `agent_command` scripts that construct their own marker.

The assembled prompt is passed to the agent command via stdin.

### Prompt Template Expansion

Prompt files support `{{ }}` directives that are evaluated before the agent is invoked:

| Form | Meaning |
|------|---------|
| `{{ $name }}` | Variable lookup: built-in (`$task_id`, `$run_id`, `$step_name`, `$workdir`, `$prev_output` (preceding step's output, last 64 KiB; host and container), `$task_description`, `$result_nonce`, `$repos`, `$subset_paths`), then KV store |
| `{{! cmd }}` | Run `cmd` via `sh -c`; substitute stdout (30 s timeout) |
| `{{@ path }}` | Read file at `path`; substitute its contents verbatim |
| `$$` | Literal `$` inside `{{! ... }}` only |

Any unresolvable directive fails the step before the agent runs. See [Prompt Templates](workflows.md#prompt-templates) in the workflows reference for full details.

## Agent Command Resolution

Priority (highest to lowest):
1. Step-level `agent_command`
2. `agent = <identifier>` declaration (expands to `agent_command` / `agent_args`)
3. Workflow-level config block (`container { agent_command }` for container workflows, `host { agent_command }` for host workflows)
4. `CLOCHE_AGENT_COMMAND` environment variable
5. Default: `claude`

### Fallback Chains

Comma-separated commands are tried in order:

```
agent_command = "claude,gemini,codex"
```

- **Command not found / failed to start** — try next command
- **Exit 0 with substantive output but no `CLOCHE_RESULT` marker** (and no `error_during_execution` report) — issue one recovery turn first: resume the same session (`--resume <session-id>` for `claude`, `-c` otherwise; override per step with `resume_args` / `continue_args`) and ask it to print only the marker; the prompt lists the step's declared results as the only valid names. If the recovery turn produces a declared result, use it (no fallback); if it answers with an undeclared name (e.g. `done`) it is treated like a missing marker (the step resolves to `fail` rather than aborting the run); otherwise, try next command as below.
- **Exit 0 or non-zero, without a `CLOCHE_RESULT` marker** (including no output at all, or an `error_during_execution` report) — try next command
- **Exit 0 or non-zero, with a `CLOCHE_RESULT` marker** — use that result (no fallback)
- **All commands fail to start** — step returns an error
- **Last command crashes without marker** — step returns `fail`

Known agents (e.g. `claude`) get default arguments automatically. Unknown agents receive the prompt on stdin with no flags. Some default arguments are overridable via `agent_args`; others are required and always injected. See [Built-in Agents](built-in-agents.md) for the full argument reference.

### Agent Setup Guides

For detailed container setup instructions per agent:

- [How to set up Claude Code](agent-setup-claude.md) — OAuth token from `.cloche/credentials/claude.env`, read at each container start (`claude setup-token`), no API key needed
- [How to set up Codex](agent-setup-codex.md) — API key configuration

## Workflow Locations

**Container workflows** (the default) run inside Docker via `cloche-agent`. Steps may
be `agent`, `script`, or `workflow` type.

**Host workflows** (declared with a `host { }` block) run on the host machine as the
daemon. Any `.cloche` file can contain host workflows. Steps may be `agent`, `script`,
or `workflow` type. The `workflow_name` step type dispatches a named workflow run
and blocks until it completes. Script steps
execute with their working directory set to the main git worktree, so host-workflow
fixes on main are available to in-flight runs even if they branched earlier.

A single file may contain **multiple named workflows**. The daemon uses up to two
host workflow phases for orchestration:

| Phase | Workflow name | Purpose |
|-------|--------------|---------|
| 1 | `list-tasks` | Discover available work. Output is JSONL (one task per line). |
| 2 | `main` | Do the work. Receives a task ID via `CLOCHE_TASK_ID` env var. |

Additionally, a **`release-task`** host workflow may be defined. This is not part of the
automatic orchestration loop — it is invoked on demand (e.g. from the
web dashboard) to release a stale claimed task back to `open` status. A task is
considered stale when it has `in_progress` status but no active worker is running for
it (e.g. after a failed run or daemon restart). The daemon also runs it at startup for
orphaned loop runs (see [`release-task`](#release-task--releasing-stale-claims)). The
workflow receives `CLOCHE_TASK_ID`.

Similarly, a **`close-task`** (or **`cancel-task`**) host workflow may be defined for
the dashboard's "Close in tracker" needs-you action, marking a task done/cancelled from
outside `main` — e.g. giving up on a task with too many repeat failures. Also invoked
on demand, also receives `CLOCHE_TASK_ID`. The dashboard disables the action with a
hint when a project defines neither name.

**`claim-task`** (optional) runs before `main` for each picked task. It declares
`kv: task_id` and `out: task_title`, `out: task_body_path`; the outputs are passed on
to `main`. A lost claim ends in `fail` with `claim_status = unavailable`, which the
daemon treats as "skip this task for the dedup window", not an error. If no
`claim-task` resolves, the phase is skipped and `main` claims the task itself.
`list-tasks` may write `tasks_path` (a JSONL file) instead of printing to stdout;
stdout parsing remains as a fallback. All of these phases, plus `release-task` and
`close-task`, resolve through the root binds in `project.cloche`, so a tracker module
can provide them (see `docs/plans/2026-10-13-modules-design.md`).

Only `main` is required. If `list-tasks` is absent, the daemon runs `main`
continuously using an untracked sentinel task.

### User-specific overrides

`~/.config/cloche/<basename>-<hash>/` mirrors `<project>/.cloche/` and lets one user override
or extend the shared project config. `<basename>` is the project directory's basename and
`<hash>` is the first 8 hex digits of the SHA-256 of its absolute, cleaned path, so two
projects both named `app` get different directories. The plain `~/.config/cloche/<basename>/`
is still used when no qualified directory exists, but it is shared by every project with that
basename, so cloche logs a warning (once per directory and project per process) naming the directory and the qualified name to rename it to.
It is optional; when absent nothing changes.

- **`config.toml`** is decoded over the project's `config.toml`, so it may be partial: only
  the keys it sets override (including zero values such as `false` or `0`). `[[repositories]]`
  and `[[components]]` entries merge by `name`: a same-name entry replaces the project's,
  others are added. A parse error names the user file.
- **Workflows** (`*.cloche`) in the user directory are loaded by `cloche validate`, the
  daemon (host and container runs), the container start and the web dashboard alongside the
  project's. A user workflow with the same name replaces the project's; others are added.
  The daemon reads them at run time, so a user-only workflow can be run with `cloche run`.
  Their `image` blocks (in user workflow files or the user `project.cloche`) resolve like the
  project's. A user file replaces the project file of the same name for images too: the project
  file's `image` blocks are not read, and if a user file redeclares an image name, the user's
  declaration wins. A user workflow's `git_history` setting is honoured for container runs.
- **Prompts and scripts** referenced by workflows (`file(".cloche/prompts/x.md")`, a `run`
  command naming `.cloche/scripts/x.sh`, bare or in one pair of single or double quotes,
  separated by any whitespace) resolve in the project's `.cloche/` first, then in the user
  directory's mirror. A `run` word rewritten to the user directory's copy is single-quoted,
  so a path with spaces stays one word; words containing quotes, `\`, `$` or backticks
  inside are left as written. For container runs the user directory's files are copied into
  the container's `.cloche/` (a project file at the same path is not overwritten, a user
  workflow replaces the project's); like overrides, they stay out of result branches.
  `config.toml` is read by the daemon and not copied.

`cloche validate` also checks the user `config.toml` for unknown keys. It warns, without
failing, when a project-defined workflow's step calls a workflow defined only in the user
directory, since teammates won't have it.

### list-tasks Output Format

The `list-tasks` workflow's final step output is parsed as JSONL. Each line is a JSON
object:

| Field | Required | Description |
|-------|----------|-------------|
| `id` | yes | Unique task identifier |
| `status` | yes | One of `open`, `closed`, `in-progress` |
| `title` | no | Short summary |
| `description` | no | Full description |
| `metadata` | no | Arbitrary key-value pairs |
| `repos` | no | Repository names the task needs (see [Repository Declarations](#repository-declarations)) |
| `priority` | no | `0` is the most urgent |
| `labels` | no | Tracker labels, e.g. `urgent` or [`base:<branch>`](#task-base-branch) |
| `base_branch` | no | Git branch the task's work is based on (see [Task base branch](#task-base-branch)); empty or omitted defers to the `base:` label |

The daemon picks the first task with status `open` and runs `main` with that task's
ID set in `CLOCHE_TASK_ID`. Tasks are deduplicated within a timeout window to prevent
rapid reassignment of the same task.

### Task base branch

Set the git branch a task's work is based on with the `base_branch` field of its
`list-tasks` line, or by labelling the tracker task `base:<branch>` (with beads:
`bd label add <id> base:release/1.x`). `cloche status <task-id>` shows it; with none
stored it shows `main`, even for a repository with no local `main`, where the run
[uses HEAD](#task-base-branch). The `beads-tasks` module and the `get-tasks.py` that `cloche init` generates
pass `labels` through and print `base_branch` when there is exactly one `base:` label; the
`github-tasks` module passes `labels` only. A custom `list-tasks` workflow must print one
of the two. `cloche init` does not overwrite an existing `get-tasks.py`; to update an older
one, add `"labels": task.get("labels") or []` to the object it prints.

An empty or omitted field defers to the label. A field and a label may both be given if
they name the same branch; naming different branches fails the dispatch.

The task loop reads the field and label each time it dispatches the task, so changing or
removing them takes effect on the next dispatch. `cloche run --issue <id>` uses the stored
value; with `--base <branch>` it uses that branch instead and stores it, until the next
dispatch by the task loop. Both are checked against the `--repos` selection in the same way
as a label.

When set, the branch must exist locally or as `origin/<branch>` (nothing is fetched) in
each repository the task lists in `repos`, in every `[[repositories]]` entry when it lists
none, or in the project directory when none are configured. A missing branch, an invalid
branch name, a second `base:` label (even with the field set) or a field and label that
disagree fails the dispatch: no `claim-task` or `main` step
runs, there is no fallback to another branch, and the attempt is recorded as failed with
the reason (`cloche poll <task-id>` prints it in full). It counts as a failed attempt for `stop_on_error` and
`max_consecutive_failures`. The task keeps its previously stored base branch.

**Which branch a run uses.** The branch a run starts from is also the one its result lands
on:

1. `cloche run --base <branch>`.
2. Otherwise the task's base branch: for a task-loop dispatch its field or label, for
   [`cloche run --issue <id>`](#cloche-run) the value stored on the task.
3. Otherwise the default, local `main`, even when another branch is checked out. A repository
   with no local `main` (say it uses `master`) uses its checked-out HEAD instead;
   `origin/main` alone does not count. Each repository is decided on its own.

A branch named by 1 or 2 that cannot be resolved is an error, never replaced by the default.
The default is not stored on the task. A resumed run keeps the choice of the run it resumes.

For a run with a base branch, each repository in the `--repos` selection (every `[[repositories]]`
entry when omitted, or the project directory when none are configured), and each repository
copied with them through `depends_on`, is seeded from the
tip of the local branch, else of `origin/<branch>`, and its result branch is cut at that
same commit (a `depends_on` repository gets no result branch). Nothing is fetched. A project
root that is not selected is seeded from its HEAD. The default follows the same split:
`depends_on` repositories use local `main` too.
This covers a container workflow and the container workflows a host workflow starts;
resuming the run keeps the branch. A host workflow resolves it when its first container
needs it and keeps that commit for the rest of the run. If the branch can no longer be
resolved when it is needed, the run (in a host workflow, the step starting the container)
fails naming it; there is no fallback to HEAD. Your checkout is not
switched or modified, and host steps, workflow files, `.cloche/overrides/` and
`.clocheinclude` files still come from it.

With the default, each selected repository that has a local `main` is seeded from its tip and
the others from HEAD.

**Merging.** A host workflow run with a base branch has the branch name in its run context as
`run_base_branch`, and the [`merge` module](modules.md#the-merge-module) lands the result on
that branch; a resumed run does the same. Without that key the module lands on each
repository's local `main`, or on the checked-out branch where there is none. (The daemon also
sets the key to `main` for a default run whose repositories all have a local `main` that is
not checked out in at least one of them.) A checked-out branch that is not the target is not
switched or modified.

**Update an older vendored `merge` module.** `cloche init` does not overwrite an existing
copy: replace `.cloche/modules/merge` with the one from the current cloche repository, review
the diff and commit it. The copy is current if
`grep -r has_local_main .cloche/modules/merge/scripts` finds a match. An older copy lands on
the checked-out branch when `run_base_branch` is unset, which is wrong when only some
repositories of a run have a local `main`; a copy that never reads `run_base_branch` does so
for every base branch. Landing there puts the base branch's unmerged commits on your checkout
too. Merge scripts of your own must follow the same rules.

### Stacking branches

To build changes on top of each other, give each layer its own branch, cut from the one
below, and run with `--base` on that branch. This assumes a workflow that lands with
`merge-result`, such as the `main` workflow `cloche init` generates:

```bash
git branch feature/a main
cloche run main --issue <task-a> --base feature/a

git branch feature/b feature/a       # after A has landed on feature/a
cloche run main --issue <task-b> --base feature/b

git branch feature/c feature/b
cloche run main --issue <task-c> --base feature/c
```

`feature/a` holds A, `feature/b` holds A and B, and `feature/c` holds all three. `main` is
untouched until you land the stack yourself, for example with
`git checkout main && git merge feature/c`. Under the task loop, name each task's layer
branch in its `base_branch` field or `base:` label; the branch must exist when the task is
dispatched.

### Host Workflow Example

A two-phase host workflow setup (this is the default scaffold generated by `cloche init`):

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

The `list-tasks` script prints JSONL to stdout. The `main` workflow
receives the task ID and handles all phases of work including any post-run
cleanup. There is no worktree-creation step: the daemon pre-creates the
result branch (and, for now, a worktree) around the `develop` sub-workflow and publishes
`child_branch` in the KV store; the `merge` module (`merge-result`) consumes them
(see [docs/init/5-how-changes-land.md](init/5-how-changes-land.md)).

### Host Step Environment Variables

| Variable | Description |
|----------|-------------|
| `CLOCHE_PROJECT_DIR` | Absolute path to the project directory on the host. |
| `CLOCHE_PREV_OUTPUT` | Path to the output file from the immediately preceding step. |
| `CLOCHE_RUN_ID` | Workflow ID for this workflow execution (e.g. `a133:develop`). |
| `CLOCHE_TASK_ID` | Task ID assigned by the daemon (set for the `main` phase). |
| `CLOCHE_ATTEMPT_ID` | Attempt identifier for this run. |
| `CLOCHE_GIT_AUTHOR_NAME` | Git author/committer name from `[git] name`. Only set when configured. |
| `CLOCHE_GIT_AUTHOR_EMAIL` | Git author/committer email from `[git] email`. Only set when configured. |
| `CLOCHE_GIT_SSH_COMMAND` | Pre-composed `ssh -i <key> -o IdentitiesOnly=yes` from `[git] ssh_key`. Only set when configured. Use as `GIT_SSH_COMMAND="$CLOCHE_GIT_SSH_COMMAND" git push …`. |

### Container Environment Variables

| Variable | Description |
|----------|-------------|
| `CLOCHE_RUN_ID` | Workflow ID for this workflow execution (e.g. `a133:develop`). |
| `CLOCHE_TASK_ID` | Task ID assigned by the daemon. Set when the container run is associated with a task. |
| `CLOCHE_ATTEMPT_ID` | Attempt identifier for this container run. Used for unique container naming. |
| `CLOCHE_PROJECT_DIR` | Working directory for script steps. |
| `ANTHROPIC_API_KEY` | Passed through from the host if set. |
| `CLOCHE_AGENT_COMMAND` | Overrides the default agent command inside the container. |

## Setting Up Host Workflows

Host workflows are the orchestration layer that ties everything together. When you
run `cloche init`, a two-phase host workflow (`list-tasks`, `main`) is generated along
with Python scripts for task management. You can adapt these scripts to connect to
your task tracker of choice.

The daemon recognizes two host workflow names and runs them in order:

1. **`list-tasks`** — discover available work
2. **`main`** — execute the work (including any post-run cleanup)

An optional workflow, **`release-task`**, can be defined for releasing stale claimed
tasks back to open status. It is not part of the automatic loop — it runs on demand,
triggered via `POST /api/projects/{name}/tasks/{id}/release`, and at daemon startup for
tasks whose loop runs the restart orphaned.

An optional workflow, **`close-task`** (or **`cancel-task`**), can be defined as the
dashboard's "close in tracker" contract — marking a task done/cancelled from outside
the main pipeline, e.g. giving up on a task with too many repeat failures. Like
`release-task`, it's not part of the automatic loop; it runs on demand, triggered via
`POST /api/projects/{name}/tasks/{id}/close`. If neither name is defined, the
dashboard's "Close in tracker" action stays disabled with a hint.

These host workflows can live in any `.cloche` file(s). Only `main` is required;
`list-tasks`, `release-task`, and `close-task`/`cancel-task` are optional.

### `list-tasks` — Discovering Work

The `list-tasks` workflow runs first. Its job is to query your task tracker (issue
tracker, project board, ticket queue, etc.) and output a list of available tasks.

**When it runs:** The daemon calls `list-tasks` at the start of each orchestration
loop iteration, before launching any new `main` runs.

**Output format:** The final step must print JSONL (one JSON object per line) to
stdout. Each line represents a task:

```json
{"id": "PROJ-42", "status": "open", "title": "Fix login bug", "description": "Users report..."}
{"id": "PROJ-43", "status": "in-progress", "title": "Add caching", "description": "..."}
{"id": "PROJ-44", "status": "open", "title": "Update docs", "description": "..."}
```

The daemon picks the first task with `status: "open"` and passes it to `main`.
Tasks that were recently assigned are deduplicated within a timeout window (default
5 minutes) to prevent the same task from being picked repeatedly.

**How to configure:** Replace `.cloche/scripts/get-tasks.py` with a script that
queries your task tracker (Linear, Jira, GitHub Issues, etc.) and outputs JSONL:

```
workflow list-tasks {
  host {}

  step get-tasks {
    run     = "python3 .cloche/scripts/get-tasks.py"
    results = [success, fail]
  }

  get-tasks:success -> done
  get-tasks:fail    -> abort
}
```

**If omitted:** The daemon runs `main` continuously using an untracked sentinel
task (no task ID assignment). This is fine for simple use cases where you trigger
runs manually with `cloche run`.

### `main` — Executing Work

The `main` workflow does the actual work. This is the only required host workflow
and is always generated by `cloche init`.

**When it runs:** After `list-tasks` selects a task (or immediately if `list-tasks`
is absent). The daemon sets the `CLOCHE_TASK_ID` environment variable from the
selected task.

**How to configure:** A typical `main` workflow claims the task, then dispatches a
container workflow:

```
workflow main {
  host {}

  step claim-task {
    run     = "python3 .cloche/scripts/claim-task.py"
    results = [success, fail]
  }

  step develop {
    workflow_name = "develop"
    results       = [success, fail]
  }

  claim-task:success -> develop
  claim-task:fail    -> abort
  develop:success    -> done
  develop:fail       -> done
}
```

The `workflow_name` step type dispatches a container workflow run and blocks until
it completes. You can add steps before or after the container workflow — for example,
steps to mark the task in-progress in your tracker before the run, or cleanup steps
after it completes.

### `release-task` — Releasing Stale Claims

The `release-task` workflow handles releasing tasks that are stuck in `in_progress`
status without an active worker. This happens when a run fails, the daemon restarts,
or a container is lost.

**When it runs:** On demand, via `POST /api/projects/{name}/tasks/{id}/release`, and at
daemon startup. On startup the daemon fails every run the previous daemon left
pending/running/waiting; for each such run started by the orchestration loop (not by
hand) with a task id, it runs `release-task` once per (project, task) before the loops
start, so their first pass sees the task open again. Runs the previous daemon's graceful
shutdown (`cloche shutdown`) cancelled are released the same way: they are stored as
`cancelled` with the error message `daemon shutting down`, and the startup sweep picks them
up (the marker is cleared only after the task's release succeeds, so a failed release is
retried at the next startup). A user stop carries no marker, so its claim is kept. A failed
release is logged as a warning and startup continues.

Also at startup, after that sweep, the daemon cancels every pending, waiting or parked run whose task the tracker reports closed (looked up once per task through `update-task` with `action = get`), so a task closed in the tracker while the daemon was down does not leave an unclearable run. The sweep runs in the background so it never blocks startup. Each lookup is bounded to 30 seconds and the whole sweep to 2 minutes; when the overall limit expires the remaining tasks are skipped (their runs are left alone) and a warning is logged. A task the tracker doesn't know, a failed or timed-out lookup, or a project with no `update-task` phase leaves the run alone (logged as a warning). Parked runs (`cloche loop stop --hard`, the daily budget) are left alone, except a run an older version parked on a help thread, which is failed (see [`[help]`](#help-removed)).
The daemon sets `CLOCHE_TASK_ID` to the task being released.

**How to configure:**

```
workflow release-task {
  host {}

  step release-task {
    run     = "bash .cloche/scripts/release-task.sh"   # or bind release-task to a tracker module (docs/modules.md)
    results = [success, fail]
  }

  release-task:success -> done
  release-task:fail    -> abort
}
```

### `handle-notification` — Receiving Feedback Signals

Feedback signals (a red `main`, an error in a deployed app, a failing monitor) enter
cloche through one HTTP endpoint. Cloche accepts signals; it never fetches them. Whoever
owns a source writes a small adapter that turns its events into the format below and
posts them with `curl`. There is no CLI command for sending.

```
POST /api/projects/{name}/signals
Authorization: Bearer <token>
Content-Type: application/json
```

| Field | Required | Meaning |
|-------|----------|---------|
| `source` | yes | Who is reporting: `ci-main`, `sentry`. Letters, digits, `.`, `_`, `-`; up to 128 chars. |
| `key` | yes | Your uniqueness key. Two signals with the same `source` and `key` are the same problem; cloche only compares them. Up to 512 bytes. |
| `severity` | yes | `low`, `high` or `urgent`. |
| `title` | yes | One line, up to 300 bytes. |
| `evidence` | no | Text: log lines, failing tests, metric values. Up to 64 KiB. |

Unknown fields, unknown severities and missing required fields get `400` with a message
naming the problem. A missing or wrong token (or an unknown project) gets `401`. A
request body over 128 KiB gets `413`. Success is `202` with `{"id": <n>, "coalesced": <bool>}`.

```bash
curl -X POST "http://localhost:8080/api/projects/my-project/signals" \
  -H "Authorization: Bearer $(cloche signals token)" \
  -H "Content-Type: application/json" \
  -d '{"source": "ci-main", "key": "main-red", "severity": "urgent",
       "title": "main is red: 3 tests fail in internal/host",
       "evidence": "--- FAIL: TestRunner ..."}'
```

**The token.** Each project has its own bearer token, generated on first use and stored
under `~/.config/cloche/signal-tokens/` (mode `0600`). `cloche signals token` prints it;
`cloche signals token --rotate` replaces it, and the old one stops working at once (no
daemon restart). A project with no token yet rejects every request. See
[SAFETY.md](SAFETY.md#signal-intake-token).

**What happens to a signal.** The daemon stores it, answers the request, then runs the
host workflow `handle-notification` with the signal as input. If the same `source` and
`key` arrive while a handler for them is still running, the signal is added to that run
(`"coalesced": true`) instead of starting another, so a burst of 500 identical errors is
one handler run. Every signal is stored either way. A signal arriving after the handler
finishes starts a new run.

Stored signals are kept for 30 days: the daemon deletes older ones when it starts.

Handler runs are limited: at most 8 at once, and 30 started per hour for one project and
source. Past either limit the request gets `429` and the signal is stored but not
handled; signals that join a running handler don't count. Each handler run is recorded,
so a failed one shows in `cloche list` as a failed `handle-notification` run.

The workflow reads the signal from KV keys: `signal_source`, `signal_key`,
`signal_severity`, `signal_priority` (`urgent`→0, `high`→1, `low`→3), `signal_title`,
`signal_evidence`, `signal_json` (the whole object), and `signal_count`
(1, rising as identical signals join the run).

**The default workflow** ships built in and does the least useful thing: no thresholds,
no muting, no model step.

1. `lookup`: ask `update-task` for an open task carrying this source and key.
2. Found: `comment` adds the occurrence to that task.
3. Not found: `create` calls `create-task` with the title and evidence unchanged,
   priority from the severity, and the source and key
   recorded so the next occurrence finds the task.

Both go through whichever tracker module `project.cloche` binds (`beads-tasks`,
`github-tasks`). To change the behaviour, define your own host workflow named
`handle-notification` in `.cloche/`; it overrides the built-in. For example, add a
prompt step to filter noise or rewrite the task.

Work that needs code changes always ends as a tracker task, so it goes through the
budget, tests and review. A signal never stops or pauses a run.

#### Signal sources shipped with cloche

**Repeated failure (daemon).** When a task's failed attempt makes it reach the
repeat-failure threshold (`[attention] repeat_failure_threshold`, default 3 — the point
"Needs you" flags it), the daemon posts a signal to itself: source `cloche`, severity
`high`, key `<task id>:<failed step>`, title "Find out why task T keeps failing at step S".
`handle-notification` then creates that task (or comments on the open one with the same
key). A single failed run is not a signal, and only the attempt that reaches the threshold
signals, so further failures don't repeat it. The failed step is the deepest failing step of
the latest attempt: the last failing step of the deepest failed descendant run (newest
first at the same depth), else the host's own failing step.
Run listings carry no step data, so the daemon loads the steps from the captures of the
attempt's host run and its descendants; if there are none, the step is reported as `unknown`.

**`check-main` (timer workflow).** A host workflow in `.cloche/host.cloche` that runs the
full suite against `main`'s HEAD in a container (`check-main-suite`) on a timer, and on red
posts an urgent signal: source `ci-main`, key `main-red`, with the failing tests and the
commit range since the last green check. Start it once with `cloche run check-main`; it
loops. It is not auto-dispatched by `cloche loop`, and nothing pauses on red.

`check-main-suite` runs `go test ./...`, then the Chromium layout tests
(`npm run test:e2e` in `internal/adapters/web`) when `npm` is present. It installs Chromium
first (`npx playwright install chromium`), because the JS tests skip, and exit 0, where
Chromium can't launch. The step fails if `test:e2e` reports zero passing tests
(`require-e2e-pass.sh`). The dev check runs only `npm test`.

- *Timer.* Cloche has no time trigger yet (CLOCHE-A114), so the `wait` poll step compares
  the clock with a target timestamp that the `schedule` step sets after each round.
  `CLOCHE_CHECK_MAIN_INTERVAL` (seconds, default `21600`) is the period; it is approximate.
- *Skips.* If `main`'s HEAD hasn't moved since the last check, the round is skipped. So is
  a round where the project root isn't a clean checkout of `main` (the container copies the
  project root, so it would not be testing `main`'s HEAD).
- *Posting.* The report step uses the project's signal token (`cloche signals token`) and
  `CLOCHE_HTTP` (default `localhost:8080`); override with `CLOCHE_SIGNAL_URL` and
  `CLOCHE_SIGNAL_PROJECT` (project name, default the project directory's basename). It needs
  `python3` and `curl`. A red HEAD is recorded as checked only once the post succeeds, so a
  failed post is retried.
- *State* lives in `.cloche/runs/_check-main/` (`next_at`, `last_checked_sha`,
  `last_green_sha`).

### `close-task` / `cancel-task` — Closing or Cancelling from the Dashboard

Either workflow name handles the dashboard's "Close in tracker" needs-you action —
marking a task done or cancelled in your tracker without waiting for (or going
through) the normal `main` pipeline. A common use is giving up on a task that has
failed too many times in a row (the `repeat-failure` attention kind) or a stale
claim you'd rather close out than release back to the loop.

**When it runs:** On demand, via `POST /api/projects/{name}/tasks/{id}/close`. The
daemon sets `CLOCHE_TASK_ID` to the task being closed. If a project defines neither
`close-task` nor `cancel-task`, the dashboard disables the action with a hint instead
of failing at click time.

**How to configure:** Reuse the same script your `main` pipeline's own close step
calls on success, if you have one:

```
workflow close-task {
  host {}

  step close-task {
    run     = "bash .cloche/scripts/close-task.sh"
    results = [success, fail]
  }

  close-task:success -> done
  close-task:fail    -> abort
}
```

A typical release script returns the ticket to `open` status and unassigns the owner
in your task tracker.

**If omitted:** The Release button will not function. Stale tasks must be manually
unclaimed in your task tracker.

### Putting It All Together

The two-phase model enables fully automated task pipelines:

1. The orchestration loop calls `list-tasks` to find open work
2. It picks an open task and launches `main` with the task context
3. `main` prepares a prompt, dispatches a container workflow, and handles cleanup
4. The loop repeats, picking the next open task

Start the loop with `cloche loop` and monitor tasks with `cloche tasks`. The
`--max` flag controls how many `main` runs execute concurrently.

## Complete Example: Container Workflow with Parallel Validation

```
workflow develop {
  step implement {
    prompt = file("prompts/implement.md")
    results = [success, fail]
  }

  step test {
    run = "bundle exec rake test 2>&1"
    results = [success, fail]
  }

  step lint {
    run = "bundle exec rubocop 2>&1"
    results = [success, fail]
  }

  step quality {
    run = "python3 scripts/quality-check.py 2>&1"
    results = [success, fail]
  }

  step fix {
    prompt = file("prompts/fix.md")
    max_attempts = 2
    results = [success, fail, give-up]
  }

  implement:success -> test
  implement:fail -> abort

  test:success -> lint
  test:success -> quality
  test:fail -> fix

  lint:fail -> fix
  quality:fail -> fix
  collect all(lint:success, quality:success) -> done

  fix:success -> test
  fix:fail -> abort
  fix:give-up -> abort
}
```

## Container Isolation Model

- **Files in**: the host pushes the run's base commit (the tip of its [base branch](#task-base-branch); by default local `main`, or HEAD without one) into a git repository initialised in `/workspace/` over `docker exec` (no bind mounts, no host-side checkout or copy). Only that commit's tree crosses: no older history and no other run's objects, so the container's `.git` holds one commit (a `git_history = "full"` workflow deepens the workspace in place before its first step; see [workflows.md](workflows.md#git-history-git_history)). Tracked paths hidden by an unselected repo or a copy-only run are left out by sending a filtered pack of the same base commit instead (all trees, only the blobs of the kept directories) into a partial clone with a cone sparse checkout: the container's `HEAD` is still the host's base commit, `git ls-files` lists the hidden paths, their contents are not in the container, and `git status` is clean. Cone mode always includes the files directly in the repository root. Nested `[[repositories]]` get their own push into their own directory. **Uncommitted changes and untracked files never reach the container** unless `.clocheinclude` names them (see [workflows.md](workflows.md#files-outside-git-clocheinclude)); if the push fails the run fails (CLOCHE-A236) rather than copying the live tree. Override files from `.cloche/overrides/`, the prompt and auth are copied in afterwards. Container images need git 2.27 or newer (cone-mode sparse checkout and `sparse:oid` pack filters); `cloche doctor` checks the project image.
- **Overrides stay out of results**: overrides shape the container's environment, not the run's output. Cloche records a hash of each file it writes from `.cloche/overrides/` (in `/etc/cloche/overrides.json`, outside `/workspace`, owned by root). At extraction, any of those files the agent left unchanged is put back as it was at the base commit, or removed if the base commit didn't have it, so it never reaches `cloche/<run-id>`. An override file the agent edited is kept and committed like any other change.
- **Merging config overrides**: a file in `.cloche/overrides/` named with `.merge` just before its extension is merged into the matching project file instead of replacing it. `.claude/settings.merge.json` merges into `.claude/settings.json`; `app.merge.yaml` into `app.yaml`; `pyproject.merge.toml` into `pyproject.toml`. Supported formats are JSON, YAML (`.yaml`/`.yml`) and TOML. Merging follows JSON Merge Patch (RFC 7386): maps merge recursively, scalars and lists replace the project's value, and `null` deletes a key (YAML `null`/`~`; TOML has no null, so TOML merges can't delete keys). If the project file doesn't exist, or isn't copied into the container (repo selection), the merge applies to an empty document and the host file is never read. The merged file is re-serialised (sorted keys, no comments) and, like any override, left out of the result branch unless the agent edits it. Any problem fails the run at container start rather than falling back to a copy: a merge file or target that doesn't parse, a top level that isn't a map, a YAML file with more than one document or non-string keys, an unsupported extension, or a plain override and a merge file for the same target. `cloche validate` runs the same checks.
- **Files out**: On completion, the daemon commits the container's `/workspace` inside the container (`git add -A`, `commit --no-verify`), fetches that commit into a per-run scoped bare repository (`.cloche/runs/<run-id>/git/`, objects shared with your repo), validates the tree, re-authors it as one cloche commit on the branch tip and moves the `cloche/<run-id>` branch with a compare-and-swap. The branch is always cut at the commit the container was seeded with, even if your repository has moved on since, so merging it keeps work that landed during the run. In a host workflow, a container whose seeded commit the daemon cannot establish publishes nothing, and the step fails with the reason in its log; this includes a parked container resumed from its committed image. Nothing is copied out of the container and no worktree is created: cost follows the size of the change, and the daemon logs per-phase timings. If the agent made commits inside the container, their messages are preserved in the squash commit (like `git merge --squash`); its history and authorship are not used. When no container commits exist, the commit message includes a file-change summary instead. If the container's `.git` is missing or damaged, the tree is built from a throwaway git dir in the container's `/tmp` instead (nothing is written to `/workspace`). Two extractions onto one branch do not lose each other: if the branch moved meanwhile, the results are merged (an overlapping edit fails the extraction rather than overwriting).
- **Refused entries**: symlinks whose target is absolute or escapes the tree, and submodule entries, are dropped from the result unless the base commit already has the identical entry; they are reported as Refused.
- **Deletions on the way out**: a file tracked at the run's base commit but absent from the container's tree is landed as a deletion, whether the agent used `git rm` or plain `rm`. The former mass-deletion guard and its environment-variable override are gone: the result is read from the container's git, not from a copy that could be incomplete.
- **Claude auth**: nothing is copied from `~/.claude`. The container environment carries `CLAUDE_CODE_OAUTH_TOKEN` (from `.cloche/credentials/claude.env`, read at each start, see [agent-setup-claude.md](agent-setup-claude.md)); `ANTHROPIC_API_KEY` in the daemon's environment is also passed through. Host hooks, model, permissions and plugins never reach a container, so an agent step is driven by its prompt alone.
- **Credentials env files**: <a id="credentials-env-files"></a>every `*.env` file directly under `.cloche/credentials/` (dotenv: `KEY=VALUE` lines, blank lines and `#` comments skipped, optional `export ` prefix and surrounding quotes) is read from the live project dir at each container start, and its variables are set in the container's environment, so every step and interactive console sees them. Dropping in or editing a file needs no image rebuild. All files go to every container; there is no per-workflow selection, so keep a credential that only some images need out of this directory and copy it in their Dockerfiles. Files are read in filename order and a later file wins over an earlier one; `CLOCHE_EXTRA_ENV` and a workflow's own `env` win over any file. A malformed line fails the start with an error naming the file and line (never the value). Values are passed with `docker create --env-file` on a mode-600 temp file that is deleted right after, so they stay out of the host's process list, `cloche logs` and the daemon log; `docker inspect` on the container still shows them.
- **Network**: Containers have network access (needed for API calls).
- **Cleanup**: Containers are removed after successful runs unless `--keep-container` is set. Failed runs always keep their container. Support services declared with `service` blocks follow the same rule (see [Service Blocks](workflows.md#service-blocks)).
- **Orphaned services**: at startup, after marking attempts left running by the previous daemon as failed, `cloched` removes the support-service containers (labelled `cloche.attempt`) of every attempt that is not running. Services started with `--keep-container` (`cloche.keep=true`) are left alone. The attempt's network is removed only if no container is still attached, so a failed attempt's kept agent container keeps it. A sweep failure is logged as a startup warning and does not stop the daemon.

Your project directory is never modified by the container.

## Token Usage

Cloche tracks token consumption per agent step and exposes aggregate metrics in `cloche
status`, the web dashboard, and a dedicated gRPC endpoint.

### What Is Tracked

Each completed agent step records:

| Metric | Description |
|--------|-------------|
| `input_tokens` | Tokens sent to the agent (prompt) |
| `output_tokens` | Tokens returned by the agent (completion) |
| `agent_name` | Which agent ran the step (e.g. `claude`, `codex`) |

These are stored per step execution and can be aggregated over any time window.
`agent_name` is the resolved agent command — if the step used `agent = <identifier>`,
this is the alias's expanded `command`, not the alias itself. Rows where the agent
can't be determined (e.g. usage recorded by an older `cloche-agent` build, or the
step's workflow file is no longer on disk) are labeled `unattributed` rather than
left blank.

### How Tracking Works Per Agent

**Claude Code** — token usage is extracted automatically from the
`--output-format stream-json` result event. No extra configuration needed.

**Other agents** — use the `usage_command` step config key (or set it globally in
`config.toml` under `[agents.<name>]`) to run a shell command after each agent step.
The command must print JSON to stdout:

```json
{"input_tokens": 1234, "output_tokens": 567}
```

If the command is absent or fails, usage for that step is not tracked. Execution
continues normally regardless.

### Token Usage in `cloche status`

**Overview mode** (`cloche status` with no arguments) shows a per-agent burn rate
section at the bottom if any usage data exists for the last hour:

```
Token usage (last 1h):
  claude     4,521 in / 2,103 out   6,624 total   ~18.2k/hr
  codex      1,200 in /   890 out   2,090 total   5.7k/hr
```

Each row shows the agent name, input/output token counts, total tokens, and the
burn rate (total tokens per hour over the last hour). The burn rate uses `Xk/hr`
notation for values ≥ 1,000 and `X/hr` for smaller values, prefixed with `~` when
the total includes tokens streamed from a step that's still running (a live
estimate, not yet superseded by that step's final recorded usage). The section is
omitted entirely when no usage data is available.

**Task status** (`cloche status <task-id>`) includes a `Tokens` line showing total
consumption across all attempts for that task, broken down by agent:

```
Tokens:  8,714 (claude: 6,624 / codex: 2,090)
```

This line is omitted if no usage data exists for the task.

### Token Usage in the Web Dashboard

The Status page's engine strip shows the burn rate. For scripting, use the `GetUsage`
gRPC endpoint below.

### `GetUsage` gRPC Endpoint

The daemon exposes a `GetUsage` RPC on the `ClocheService` for programmatic access:

```protobuf
rpc GetUsage(GetUsageRequest) returns (GetUsageResponse);

message GetUsageRequest {
  string project_dir    = 1; // empty = global (all projects)
  string agent_name     = 2; // empty = all agents
  int64  window_seconds = 3; // 0 = all time; >0 = seconds back from now
}

message GetUsageResponse {
  repeated UsageSummary summaries = 1;
}

message UsageSummary {
  string agent_name    = 1;
  int64  input_tokens  = 2;
  int64  output_tokens = 3;
  int64  total_tokens  = 4;
  double burn_rate     = 5; // tokens per hour (0 when window_seconds = 0)
  bool   in_flight     = 6; // true if this includes a still-running step's streamed usage
}
```

**Filtering:**

| Field | Effect |
|-------|--------|
| `project_dir` | Limit to a single project. Empty returns global totals. |
| `agent_name` | Limit to a single agent. Empty returns all agents (one summary per agent). |
| `window_seconds` | Time window ending now. `0` means no time filter (all-time totals, burn rate is 0). |

**Example:** fetch the last-hour burn rate for all agents in the current project:

```go
resp, err := client.GetUsage(ctx, &pb.GetUsageRequest{
    ProjectDir:    "/path/to/my-project",
    WindowSeconds: 3600,
})
for _, s := range resp.Summaries {
    fmt.Printf("%s: %.0f tokens/hr\n", s.AgentName, s.BurnRate)
}
```

## Where to find logs

**Run (task) logs**

- `cloche logs <id> [--step <name>] [--type full|script|llm] [--follow|-f] [--limit|-l <n>]`
  (see [`cloche logs`](#cloche-logs)). `<id>` is a run, task or attempt ID. `--follow`
  streams over the daemon's gRPC connection; it does not need `CLOCHE_HTTP`.
- On disk, per attempt: `<project>/.cloche/logs/<task-id>/<attempt-id>/` holds
  `full.log` (all steps), one `<step>.log` per step (container steps are named
  `<workflow>-<step>.log` / `<workflow>-llm-<step>.log`), and `<step>.log.latest`
  (the output of the most recent invocation of a step that loops). See the layout
  under [Project Layout](#project-layout) below.
- Per-run working state: `<project>/.cloche/runs/<run-id>/` (for example the scoped
  git repository under `git/`).
- A failed run keeps its container and its `cloche/<run-id>` branch for inspection;
  successful containers are removed unless `--keep-container` is set.
- Host `run` script steps capture stdout and stderr together, and that combined
  output is what lands in the step log.
- A prompt step that fails before the agent produces output (prompt template assembly
  error, agent failing to start) writes the error to the step log. In a container the
  error is also sent to the run's log stream. On host runs the adapter has no status
  writer, so the step log is the only run-level destination; the host executor
  additionally logs any step that returns an error (step name, run id, error) to the
  system log of the process running it (`cloched`), except when the run was cancelled. A script or poll step that
  cannot be started (or a poll step with an invalid interval) writes the error to
  its step log as well, whether the poll runs standalone or under the shared poll coordinator.

**System logs**

- `cloched` (daemon): `~/.config/cloche/cloched.log` (override with `CLOCHE_LOG`).
  Written when the daemon is launched by `cloche shutdown --restart`. Under systemd the
  unit is `cloched.service`, so use `journalctl -u cloched` as well. A daemon started
  by `make install` writes to the same file.
  The daemon forces its stdout/stderr to append mode at startup, so truncating
  the log while it runs no longer leaves a hole. Set `CLOCHE_LOG_MAX_BYTES` to
  rotate by size (the old file becomes `cloched.log.1`; default: no rotation).
  Rotation applies to the file the daemon's stdout actually points to (for example one
  set by a systemd `StandardOutput=append:` or a shell redirect), not necessarily the
  default path. If that path can't be determined (stdout is a pipe, or the file was
  deleted), rotation is skipped with a warning. If writing the log fails, the daemon
  warns once (on its original stderr, e.g. the journal; best-effort, dropped if that
  stderr is full, and not inherited by child processes) and discards that output rather
  than blocking; later output is still written, so a transient error such as a full disk
  does not lose the log for good.
  If a log from an older daemon contains NUL bytes, plain `grep` reports
  "binary file matches" or prints nothing: use `grep -a`.
- Web dashboard: `http://<host>:8080` when `CLOCHE_HTTP` (or `[daemon] http` in
  `~/.config/cloche/config`) is set; see [web-dashboard.md](web-dashboard.md).
- Other state under `~/.config/cloche/`: `cloche.db` (run store), `config`,
  `budget.json`.

## CLI Reference

Every subcommand supports `--help` (or `-h`) to show detailed usage, flags, and
examples. Use `cloche help <command>` for the same output:

```
cloche --help              # top-level overview
cloche help run            # detailed help for "run"
cloche run --help          # same as above
```

### `cloche network`

```
cloche network show <run-or-attempt-id> [--project <dir>]
cloche network build
cloche network domains [--project <dir>]
cloche network domains clear [--project <dir>]
cloche network allow [<workflow>] [--project <dir>]
```

`domains` lists the host names the project's containers asked to reach, with counts, first and
last seen, and refused or allowed for a restricted container; `domains clear` empties the list;
`allow` prints a `network_allow = [...]` line for the workflow's `container` block, built from
the hosts its runs requested (it writes no file). It is recorded only with `[network]
record_domains = true` (see [`[network]`](#network)), and it misses connections to bare IP
addresses; see [SAFETY.md](SAFETY.md#recording-domains).

A run has a network sidecar only when its workflow sets `container.network_allow` or its
project records domains; nothing is set up otherwise. `show` prints the domains requested,
allowed and blocked, the sidecar's log, the disclosures in force, its image id, arguments and
checksums with the result of the check, and its customisations (such as a CA directory and the
config file it came from). `build` checks the sidecar's files against the checksums compiled
into cloche and builds its image if missing (`make install` runs it); there is no way to skip
the check. Building is serialised by a lock file (`ensure.lock`) under the sidecar root, so
concurrent first runs, or a run alongside `build`, wait for one build instead of racing. A CA directory is set only in `~/.config/cloche/config` under `[sidecar] ca_path`,
never from a project; it is mounted read-only into the sidecar and, for runs with a network allowlist, the agent container (runs without one get no CA). `SSL_CERT_DIR`/`SSL_CERT_FILE` replace the container's default trust store so `ca_path` must be a complete bundle or directory that includes the public roots, not just your CA; a directory also needs OpenSSL hashed names (`c_rehash`) for non-Go clients. `NODE_EXTRA_CA_CERTS` is set for a bundle file only (additive for Node); Node gets no extra CA when `ca_path` is a directory. A CA-only bundle file still works for Node but breaks other clients. `cloche validate` and the first run after a change print a notice for
workflows that set up a sidecar. See [SAFETY.md](SAFETY.md#network-sidecars).

### `cloche init`

Set up or refresh a Cloche project. Safe to run on any project, including ones
already using Cloche — it will not overwrite existing files.

```
cloche init [-n | --new] [--install-shell-helpers]
            [--workflow <name>] [--base-image <image>]
            [--agent <cmd>] [--include-home-directory] [--no-llm]
            [--non-interactive] [--ssh-key <path>] [--no-commit]
```

**Core behavior (always, no flags needed):** Creates the `.cloche/` directory
structure if missing, creates or updates `.cloche/config.toml` (setting
`active = true`), adds `.gitignore` entries for runtime state, and registers
the project with the daemon, so it is listed before its first run. If the daemon
is not running, init still succeeds and reports the project as not registered; it
is registered on the next `cloche init`. Init also creates the project's general
mailbox (see [`[mail]`](#mail)); an existing mailbox is shared, and an unreachable
daemon only prints a note. Other commands (`cloche status`,
`cloche project`, the loop) never register a project, so a purged project stays
purged.

| Flag | Default | Description |
|------|---------|-------------|
| `-n`, `--new` | false | Generate workflow files, Dockerfile, prompt templates, and scripts. First-project experience. Existing files are skipped. |
| `--install-shell-helpers` | false | Install shell completion scripts and add sourcing lines to `.bashrc` / `.zshrc`. One-time per-machine setup. |
| `--workflow <name>` | `develop` | Workflow name (only with `--new`). Creates `.cloche/<name>.cloche`. |
| `--base-image <base>` | `cloche-agent:latest` | Base Docker image for the generated Dockerfile (only with `--new`). |
| `--agent <cmd>` | _(see below)_ | Agent command for the init analysis phase and the workflow-building session (only with `--new`; overrides config and env). Renamed from `--agent-command`, which is now rejected as an unknown flag. |
| `--include-home-directory` | false | Let the workflow-building agent also read `~/.claude/skills`, `~/.claude/commands` and installed plugins (only with `--new`). |
| `--no-llm` | false | Skip the LLM-assisted placeholder filling phase (only with `--new`). |
| `--no-commit` | false | Skip the automatic scaffold commit (only with `--new`). |
| `--non-interactive` | false | Skip all interactive prompts (required for CI / scripted use). |
| `--ssh-key <path>` | _(unset)_ | Write `ssh_key = "<path>"` into `.cloche/config.toml`. Works with or without `--non-interactive`. Path is written verbatim; `~` is expanded by the daemon at runtime. |

**`--new` scaffolding:** Creates `.cloche/` with workflow file, Dockerfile,
prompt templates (`implement.md`, `fix-tests.md`), host
workflows (`host.cloche`), Python scripts (`get-tasks.py`, `claim-task.py`,
`prepare-prompt.py`, `close-task.py`, `unclaim.py`), the `merge` module vendored at
`.cloche/modules/merge/` (`merge-result`, `discard-result`),
a bundled copy of the [docs/init/](init/README.md) tutorials at
`.cloche/docs/init/`, `.cloche/version`,
and `cloche_init_test/cloche/test_cloche.py`. Skips existing files.

**Beads bootstrap:** `--new` also sets up [beads](https://github.com/steveyegge/beads)
as the task tracker: if the `bd` CLI is installed and `.beads/` does not exist,
it runs `bd init` and creates two starter validation tasks (the second depends
on the first). If `bd` is missing, init prints a warning with install
instructions and still generates the scaffold; re-run `cloche init --new` after
installing to create the starter tasks. The tracker is swappable — see
[docs/init/6-swapping-the-task-tracker.md](init/6-swapping-the-task-tracker.md).
The [docs/init/](init/README.md) tutorial series walks through the whole
generated setup.

**Scaffold commit:** `--new` finishes by committing the generated files
(`Add cloche scaffold`), because containers are seeded by pushing the last
commit — uncommitted and untracked files are invisible in-container unless
`.clocheinclude` names them.
Skipped with `--no-commit`, outside a git repository, or when staged changes
are present (init prints guidance in each case). The project image builds
automatically on first use (same auto-build as standalone runs), so a manual
`docker build` before the first loop is optional.

Three generated files contain `TODO(cloche-init)` placeholders:

- **`.cloche/Dockerfile`** — dependency installation block with commented examples
  for Python, Node.js, Go, Java, and Ruby.
- **`.cloche/<name>.cloche`** — the `test` step `run` command.
- **`.cloche/prompts/implement.md`** — the `## Project Context` section describing
  your project's language, test command, and key conventions.

After scaffolding with `--new` (and after the agent-built workflow below, if it succeeds), `cloche init` invokes the configured LLM client
to analyze the project (reading `go.mod`, `package.json`, `Makefile`, etc.) and
fill in these placeholders automatically. LLM command resolution order:

1. `--agent` flag
2. `CLOCHE_AGENT_COMMAND` environment variable
3. Global config `[daemon]` `llm_command`
4. `claude` if available on PATH

The LLM phase has a 30-second timeout and is non-fatal — if no LLM is available or
the phase fails, a warning is printed and the placeholders are left for manual
editing. Use `--no-llm` to skip the phase entirely (for CI or scripted setups).

Only files that still carry a `TODO(cloche-init)` marker are sent to the LLM and
rewritten. An agent-built workflow with no placeholders is left exactly as built,
even if the LLM's answer includes a `.cloche/<name>.cloche`.

**Building the workflow from your existing agent material:** on an interactive
`--new` (a terminal, no `--non-interactive`), if the project has `AGENTS.md` or
`CLAUDE.md` (root or nested), `.claude/{skills,commands,agents}/`,
`.codex/prompts/`, `.agents/skills/`, `.cursor/rules/` or `.cursorrules`, init
offers to have an agent build the first workflow from them. Init lists the known
agents (`claude`, `codex`, `opencode`) found on PATH and asks which to use,
then runs it as a full session on the host with a built-in prompt (10 minute
limit, progress bar). The agent copies only what the workflow uses into
`.cloche/prompts/<origin>/` (e.g. `claude_commands/`, `claude_skills/<name>/`),
adapts the copies as Cloche step prompts, and extends the standard
`dev -> test -> [fix -> test, review] -> done` scaffold where it finds more
task types or stages. Home directory paths are read only with
`--include-home-directory` or after a separate yes/no question. The result is
checked with the workflow parser; an invalid, failed or timed-out result is
discarded (existing `.cloche/` files are never overwritten) and the standard
scaffold is kept. Nothing is committed when the agent built the workflow:
review with `git status`/`git diff` and commit, because containers only see
committed files. With `--non-interactive` or no terminal this is skipped and
init prints the `cloche init-workflow` command; plain `cloche init` prints the
same hint when it finds such material.

### `cloche init-workflow`

```
cloche init-workflow [--agent <cmd>] [--include-home-directory]
                     [--workflow <name>] [--non-interactive]
```

Runs only the workflow-building session described above, in a project already
set up with `cloche init --new`. Without `--agent`, a terminal session asks which
agent on PATH to use; otherwise the `CLOCHE_AGENT_COMMAND` / `llm_command` /
`claude` resolution applies. Output is left uncommitted.

Files already in `.cloche/` are never overwritten: if the agent rewrites or
deletes one, the original is restored and the agent may only add new files. The
agent is told to write only inside `.cloche/` but this is not enforced while it
runs, so the command compares the project before and after. Changes outside
`.cloche/` are listed as a warning; they are reverted if generation fails, and
left in place (for you to review with `git status`/`git diff`) if it succeeds.
Paths are judged relative to the project directory, so this also holds when the
project is a subdirectory of a larger git repository; warnings name project-relative paths.

Use `grep -r 'TODO(cloche-init)' .cloche/` to find any remaining placeholders.

Also creates `~/.config/cloche/config` (global daemon config) if it does not already
exist. The default config enables the web dashboard on `localhost:8080`. Skipped if
the file already exists.

### `cloche doctor`

Diagnose Cloche infrastructure.

```
cloche doctor [--project <dir>] [--verbose] [--timeout <duration>]
```

Runs checks in order and prints a status line for each. Exits with code 1
if any check fails. Project config, Workflow syntax, Container egress, Modules, Image source dir, Project image
build, and Agent binary only run when the current (or `--project`) directory
contains a `.cloche/` subdirectory.

| Check | Description |
|-------|-------------|
| Docker | Runs `docker info` to verify the Docker daemon is reachable. |
| Base image | Checks whether `cloche-base:latest` (or `cloche-agent:latest`) exists locally. |
| Daemon | Calls `GetVersion` over gRPC to verify the daemon is reachable. Address from `CLOCHE_ADDR` or default `0.0.0.0:50051`. |
| Git SSH key | Loads the merged config and checks that the `[git] ssh_key` file (if configured) exists and is readable. Soft check (warning, not fatal). |
| Beads CLI (bd) | Checks whether `bd` is on `PATH`. Soft check (warning, not fatal) — the generated task workflow reads tasks from beads. |
| Host git | Fails if `git` is missing or older than 2.38 (the `merge` module needs `git merge-tree --write-tree`); warns if the version can't be parsed. |
| Project config | Loads `.cloche/config.toml`, reports parse errors, warns if `active = false` or `TODO(cloche-init)` markers remain. |
| Workflow syntax | Parses all `.cloche/*.cloche` files using the same logic as `cloche validate`. |
| Network sidecar files | Lists the SHA-256 of the sidecar's Dockerfile and each fixed input and `ok`, or `MISMATCH` with both checksums (and a non-zero exit) when a file differs from the checksums compiled into cloche. |
| Container egress | Informational. Lists each workflow whose containers run behind the egress sidecar (`network_allow` set) and the hosts they may reach; otherwise reports unrestricted. |
| Modules | For each [loaded module](modules.md#loaded-and-ignored-modules) (ignored ones are skipped), fails if a `requires` binary is not on `PATH`; warns (not fatal) if a declared credential is not set in the environment. Suggests installing the binaries, or setting credentials in the environment or `CLOCHE_EXTRA_ENV`. Also fails on a `module` block naming a module that is not installed. |
| Image source dir | Warns (not fatal) when the existing project image was built from a different source directory. The next `EnsureImage` call will rebuild it automatically. |
| Project image build | Calls `EnsureImage` to build or confirm the project Docker image. |
| Agent binary | Starts a short-lived container from the project image, runs `cloche-agent --version`, and warns if the baked-in agent version differs from the host version. |

Each failing check prints actionable remediation steps inline.

| Flag | Description |
|------|-------------|
| `--verbose`, `-v` | Print details for all checks (version, etc.). |
| `--project <dir>` | Run against the specified project directory instead of the current working directory. |
| `--timeout <duration>` | Timeout for the agent binary check and each image git probe (default `60s`). The container is always cleaned up. |

### `cloche run`

Launch a workflow run.

```
cloche run <workflow>[:<step>] [--prompt "..."] [--title "..."] [--issue ID] [--repos a,b] [--base branch] [--keep-container]
```

| Argument / Flag | Description |
|-----------------|-------------|
| `<workflow>` | Workflow name. Resolves to `.cloche/<name>.cloche`, or a built-in workflow (e.g. `handle-notification`) not overridden by a project file of the same name. |
| `<workflow>:<step>` | Run starting at a specific step within the workflow. |
| `--prompt "..."`, `-p` | Inline prompt written to `.cloche/runs/<task-id>/` (`request.txt` for host workflows, `prompt.txt` for container workflows); host agent steps, sub-workflows and later loop rounds all receive it. A top-level host rerun of the same task ID without `--prompt` removes the earlier `request.txt`, so it never sees the old prompt; a run started from inside another host step (e.g. `cloche run` in a step) leaves the parent's `request.txt` untouched. |
| `--title "..."` | One-line summary for status display. Auto-generated if omitted. |
| `--issue ID`, `-i` | Associate an existing task/issue ID with the run. Without this flag, a User-Initiated task is created automatically. |
| `--repos a,b` | Comma-separated repository names (from `[[repositories]]`) the run touches. |
| `--base <branch>` | Set the task's [base branch](#task-base-branch), replacing a stored one. An invalid name, or a branch missing from a selected repository, fails the command before any task, attempt or run is created. The selected repositories are [seeded from it](#task-base-branch) and the result lands on it. Without `--base`, a run with `--issue` uses the task's stored base branch, else the default: local `main`, or HEAD in a repository without one. See [Stacking branches](#stacking-branches). |
| `--keep-container` | Keep container on success (failed runs always keep it). |

Must be run from inside a git repository. The daemon auto-rebuilds the workflow's image
when its Dockerfile or build args change (`.cloche/Dockerfile` by default, or a declared
`image` block); an undeclared `container { image }` is pulled if missing and never built.
A `{{ $key }}` in `container { image }` is first read from the run's KV store.
See [Image Blocks](workflows.md#image-blocks).

The command prints the workflow ID, task ID, and attempt ID on success. Use the task ID
with `cloche status`, `cloche logs`, and `cloche list`.

The daemon walks a container workflow's steps itself, sending each to the agent in the
container, so `workflow_name` steps work as they do under a host workflow: a called host
workflow runs on the host, and a run waiting at its poll step shows as
[`waiting`](workflows.md#waiting-inside-a-called-workflow). The result lands on the branch
`cloche/<workflow-id>`.

### `cloche resume`

Resume a failed workflow run from a specific step.

```
cloche resume <task-id> [--no-rebuild | --clean]
cloche resume <workflow-id> [--no-rebuild | --clean]
cloche resume <step-id> [--no-rebuild | --clean]
```

| Argument | Description |
|----------|-------------|
| `<task-id>` | Bare task or run ID (no colons, e.g. `cloche-k4gh`). Resolves to the latest attempt's failed run and resumes from the first failed step. |
| `<workflow-id>` | Colon-separated workflow identifier. Accepted formats: `attempt:workflow` (e.g. `a133:develop`) or `task:attempt:workflow` (e.g. `TASK-123:a41k:develop`). Resumes from the first failed step. |
| `<step-id>` | Colon-separated step identifier: `attempt:workflow:step` (e.g. `a133:develop:review`). Resumes from that specific step. |

| Flag | Description |
|------|-------------|
| _(none)_ | Rebuild the container fresh and re-apply the snapshot. |
| `--no-rebuild` | Reuse the committed container and snapshot. |
| `--clean` | Rebuild the container without the snapshot. Mutually exclusive with `--no-rebuild`. |

A run whose task the tracker reports closed is not resumed: the command fails naming the task and that it is closed, and no new attempt starts. A failed status lookup, or a project with no `update-task` phase, does not block the resume (the lookup is the phase's read-only `action = get`; see [modules.md](modules.md#task-trackers-standard-contract)).

**Prerequisites:** The run must be in a failed state. For container workflows, the
container must still exist (failed runs keep their containers by default).

A step is considered failed — and therefore resumable — if it produced either an `error`
result (the step crashed) or a `fail` result via normal wiring (e.g. wired to `abort`).
When resolving the resume step automatically, the earliest such step is chosen; if it ran
inside a called workflow, resume starts at the run's own `workflow_name` step that made the
call.

**How resume works:** Resume creates a new Attempt (with a fresh attempt ID) rather
than modifying the failed run. The previous attempt and its run record remain in their
failed state for lineage tracing. The new attempt's `PreviousAttemptID` field points
back to the old attempt. The command returns the new workflow ID and new attempt ID.

- **Host workflows:** Successful step outputs from the previous attempt are copied into
  the new attempt's directory. The new run executes from the resume step forward, with
  those copied outputs available via `CLOCHE_PREV_OUTPUT`. If a skipped step is a
  `workflow_name` step, the new run also gets what that call handed back: the old run's
  `child_*` KV keys (so the merge can find the result branches), the keys the called
  workflow declares as `out:` or the step copies with `from out.<key>`, the files in the
  old run's `temp_file_dir` (copied to the new one, with those keys repointed; symlinks
  are skipped), and the logs of the called steps.
- **Container workflows:** Each container from the failed attempt is committed to a
  Docker image (`docker commit`), capturing its filesystem state. New containers are
  started from those images (named `cloche-resume:<attemptID>-<containerID>`). The
  daemon engine re-walks the workflow graph: completed steps are skipped and their
  results pre-loaded from the database; remaining steps are dispatched to the new
  containers. Committed images are removed when the new attempt succeeds or the run is
  explicitly deleted; they are kept on failure so the user can resume again.

**Step-specific resume behavior:**

| Step type | Behavior |
|-----------|----------|
| script | Reruns the script fresh. Updated scripts are picked up. |
| prompt | Resumes the conversation instead of starting a new one. The agent receives a `resume=true` flag via the `ExecuteStep` message and continues the existing LLM conversation rather than starting fresh. |
| workflow | Same as script — starts the step again, passing values from previous steps' output. |

Steps that completed successfully before the resume point are skipped; their results
are replayed through the wiring so downstream steps receive the same inputs.

### `cloche status`

```
cloche status [<task-id>] [--all]
cloche status <step-id> --input
```

Without an ID, shows a daemon status overview. With a task ID, shows the latest attempt
status for that task. With a step ID and `--input`, prints the input that step ran with
(see [Step inputs](#step-inputs)).

| Argument | Output |
|----------|--------|
| Task ID | Task status, title, base branch (`Base:    <branch>`, the git branch the task's work is based on; `main` when none is set. Set another with the `base_branch` list-tasks field or a [`base:<branch>` label](#task-base-branch)), project, latest attempt ID, result, end timestamp, and total tokens consumed across all attempts (omitted if no usage data). When the task is `waiting` at a poll step, also shows the step name, time since last poll, and poll count (e.g. `Waiting: code-review — last polled 4m ago (3 polls)`). |
| _(none)_ | Daemon version, web dashboard status (`Web: http://<addr>` if up, or `Web: DOWN (<error>)` if configured but its listener is down), run statistics (past hour: `Runs (past hour): N / M succeeded`, where M counts succeeded and failed runs only; runs still in progress are shown as a separate `, K in progress` suffix, and cancelled runs are left out), active tasks with attempt IDs and in-progress runs shown as composite IDs (e.g. `cloche-1234:aj19:main`), a "Needs you" section (see below), and per-agent token burn rate for the last hour (omitted if no usage data). In a project directory, also shows project name, concurrency, loop state, a `Slots: <busy>/<max> busy · <queued> queued` line reporting orchestration loop concurrency-slot usage, and the count of resumable (parked) runs. The web dashboard line is omitted entirely if the dashboard isn't configured (`CLOCHE_HTTP`/`[daemon] http` unset). |

| Flag | Description |
|------|-------------|
| `--all` | Show global stats instead of project-specific stats (overview mode only). |
| `--input` | Print the recorded input of the step the ID names, one block per execution attempt (oldest first). The ID must resolve to a step: `<attempt>:<workflow>:<step>`, `<task>:<attempt>:<step>` or `<task>:<attempt>:<workflow>:<step>`. `<step>` may be a [call path](workflows.md#call-paths); a bare name that ran in several called workflows (and not as the run's own step) is rejected with the call paths to choose from. |
| `--no-color` | Disable ANSI color output. Set `CLOCHE_FORCE_COLOR=1` to force color on even when stdout is not a terminal. |

#### Step inputs

Every step records the exact input it ran with, just before it starts, as run metadata
(stored with the run and deleted with it — see `cloche project purge`). This is the
post-interpolation text, so it answers "what did the agent actually see?" without
reconstructing it from the template:

| Step type | Recorded input |
|-----------|----------------|
| agent (prompt) | The fully rendered prompt: template filled in, `{previous_output}` substituted, result-marker instructions appended. |
| script | The command line; every `CLOCHE_*` environment variable with its value; the *names* of all other environment variables (values are never recorded — the inherited environment can hold tokens); and the names of the KV keys a `cloche get` could read. |
| poll | The interval and the condition command. |

A step that is retried or resumed (park/resume, `max_attempts`) gets a new attempt with
its own input, so the original prompt and the retry prompt are both kept:

```
$ cloche status a3f7:develop:implement --input
=== a3f7-develop:implement · attempt 1 · prompt · 2026-10-08T17:02:11Z ===
## Standing project requirements
...
```

In the web console each step chip carries an `in` affordance that opens the same
inputs in the action panel. Inputs are deliberately kept apart from log output
(`cloche logs`, the console log pane): logs are what a step *produced*, inputs are
what it was *given*, and a prompt interleaved with log lines could be mistaken for
instructions by an agent that later reads those logs. Agent steps additionally keep
writing `<step>.prompt.md` next to their transcript for now.

#### "Needs you"

Overview mode includes a `Needs you (N):` section (omitted when empty) listing items
that require human action, derived by `internal/attention`:

| Kind | Meaning | Actions shown |
|------|---------|---------------|
| `stale-claim` | The task tracker still shows a task in-progress but no pending/running run is claiming it. | `release` |
| `repeat-failure` | A task still open in the tracker has hit the consecutive-failure threshold. The signal's evidence names the failing step and ends with the last 20 lines of that step's captured output, when any. | `retry`, `close` |
| `long-poll` | A poll step has been waiting longer than the configured threshold. | `logs`, `cancel` |
| `builtin-failures` | A user-initiated built-in workflow (e.g. `handle-notification`) has failed repeatedly within the failure window. | `retry`, `logs` |
| `budget` | The daemon's daily usage cap is reached (see [`[budget]`](#budget)). Daemon-wide, so it belongs to no project, task or run; the reason names the cap, today's usage, and when the day's window clears. Also raised when usage can't be read (the cap is then not enforced) and while runs parked by the cap wait to be resumed. | _(none; `cloche resume` continues parked runs)_ |
| `mail-reply` | A mail message that expects a reply has none yet (read or not; see [`cloche mail`](#cloche-mail)). Daemon-wide, so it belongs to no project, task or run; the reason names the mailbox and subject, and the age is how long the message has waited. It disappears once the message is replied to or, for a question message in a qa mailbox, answered. | _(none; `cloche mail reply`)_ |

Each line shows the kind, the task or run ID, the reason, and how long it's been
waiting. Thresholds are configured via `[attention]` in `config.toml` (see below).

#### `Unread mail:` section

When any mailbox has unread messages, overview mode (project and global views) prints an
`Unread mail:` section just under the `Budget:` line, one line per mailbox with its unread
count:

```
Unread mail:
  ops: 3
  reviews: 1
```

Mailboxes with nothing unread are not listed, and the section is omitted when nothing is
unread (or the daemon has no mail store).

#### `Budget:` line

When a daily cap is configured (see [`[budget]`](#budget)), overview mode prints a
`Budget:` line (project and global views) just under the run statistics:

```
Budget: 4.0% of 10% daily cap used today
Budget: OVER CAP — 10.3% of 10% daily cap used; launches paused, in-flight runs parked at 14:35; clears at 00:00 (in 9h30m)
Budget: OVER CAP — 11.0% of 10% daily cap used; launches paused, in-flight runs parked; clears at 00:00 (in 8h12m)
```

"Used today" is the share of the weekly usage allowance consumed since the first
reading of the local day (the figure behind Claude Code's `/usage`, covering the whole
account, not only cloche's runs). The line is omitted when no cap is set. If the usage
figure can't be read, the line says so and launching is **not** blocked.

While over the cap, "Needs you" also carries a `budget` item with the same text; it lists any runs the cap parked until they are resumed.

### `cloche list`

```
cloche list [flags]
```

Lists tasks for the current project directory, most recently created first, with
status, attempt count, and latest attempt ID. Pass `--all` to show tasks across all
projects. Use `--runs` to show a flat run listing instead of the task-oriented view.

| Flag | Description |
|------|-------------|
| `--all` | Show tasks from all projects (default: current project only). |
| `--project, -p DIR` | Filter by project directory. |
| `--state, -s STATE` | Filter by task status (`pending`, `running`, `waiting`, `succeeded`, `failed`, `cancelled`, `parked`). |
| `--issue, -i ID` | Filter by task/issue ID. |
| `--limit, -n NUM` | Limit the number of results returned. |
| `--runs` | Show flat run listing instead of task-oriented view. |

Default output columns: task ID, type, status, attempt count, latest attempt ID, title.
Type is `built-in` for a task whose runs are for a built-in workflow (e.g. a synthetic
task created for an automatic trigger) — it isn't a user-facing work
item, just marked so it isn't mistaken for one — or `-` otherwise.
With `--runs`: workflow ID, workflow, state, type, origin, task ID, title, error. Type is
`host` or `container`. Origin is `user` for a run dispatched by an explicit request
(`cloche run`/`resume`) or `auto`
for one dispatched by the orchestration loop or an automated trigger, with `(built-in)` appended when the workflow itself is built-in.

### `cloche logs`

```
cloche logs <id> [--type <full|script|llm>] [--step <name>] [-f] [-l <n>]
```

The first argument accepts any level of the ID hierarchy:

| Form | Example | Scope |
|------|---------|-------|
| Task ID | `shandalar-1234` | Logs for the latest attempt |
| Attempt ID | `a3f7` | Logs for that attempt |
| Workflow ID | `a3f7:develop` | Logs for that workflow run |
| Step ID | `a3f7:develop:implement` | Logs for that step |

Legacy composite `task:attempt[:step]` is also accepted. A step of a called workflow is
named by its [call path](workflows.md#call-paths), e.g. `a3f7:main:develop:implement`.

| Flag | Description |
|------|-------------|
| `--type <full\|script\|llm>` | Log type filter. |
| `--step, -s <name>` | Filter logs to only those from the named step. |
| `--follow, -f` | Follow mode: display existing logs then continue streaming new lines as they arrive (like `tail -f`). |
| `--limit, -l <n>` | Display only the last n lines of output. |

Flags are combinable: `cloche logs a3f7:develop:implement -l 20 -f`

Without `-f`, displays all logs captured to date and exits (even for active runs). With `-f` on an active run, existing logs are sent first, then new output is streamed in real time via gRPC until the run completes.

Log streaming is backed by `internal/logstream`. Inside the container, a `Writer` records timestamped, type-prefixed entries (`status`, `script`, `llm`) to `full.log`. On the daemon side, a `Broadcaster` fans log lines to multiple concurrent subscribers (CLI follow mode, web dashboard live view), retaining an in-memory history for each active run; the history is released when the run finishes. Each run's retained history is capped at `logstream.DefaultHistoryCap` (5000 lines) — older lines are evicted from memory as new ones arrive, but stay readable from the on-disk `full.log`. Each line gets a sequence number, so a dashboard subscriber that reconnects (e.g. after a network blip) resumes from where it left off instead of replaying everything; if the gap has fallen out of the retained window, the subscriber is told to resync rather than being served a silently incomplete stream. The broadcaster runs for the lifetime of the workflow run and is closed when the run completes or the daemon shuts down. Each log line is parsed for tool-call blocks (`ParseClaudeStream`) before being forwarded to subscribers so the web dashboard can format agent output distinctly from plain script output.

Before the agent container even starts, the daemon ensures the workflow's image (see `EnsureImage`): a declared image, or the project image from `.cloche/Dockerfile`, is rebuilt if its Dockerfile or build args changed; a raw Docker reference is pulled if missing. This runs as a pseudo-step named `image-build`: the combined stdout/stderr of `docker build` (or `docker pull`) is streamed live to the run's log (as `script`-typed lines under the `image-build` step), and a final `status` line reports either `image <name> ready`, `image <name> up to date`, or the build failure. The output is also persisted to `.cloche/logs/<task-id>/<attempt-id>/image-build.log` and indexed like any other step log, so `cloche logs <id> --step image-build` and the web dashboard's step output view (`GET /api/runs/{id}/steps/image-build/output`) show it — including for attempts that failed during the build and never reached the agent.

### `cloche failure-summary`

```
cloche failure-summary <task-id>
```

Prints why the task's latest attempt failed: the failing step (the deepest failed child run's step, else the host run's) and the last 20 lines of that step's output, such as the `error:`, `REBASE CONFLICT` or `FATAL:` line of a failed `land`. If no output was captured it says so instead. Scripts such as `unclaim.sh` can post this text as the comment on the task.

### `cloche poll`

```
cloche poll <id> [id...] [--no-color]
```

Block until all specified targets finish. Polls every 2 seconds. Exits 0 if all runs succeeded, 1 if any failed or were cancelled.

Accepts any level of the ID hierarchy:

| Form | Example | Behaviour |
|------|---------|-----------|
| Task ID | `shandalar-1234` | waits for the most recent run of that task |
| Attempt ID | `a133` | waits for that attempt |
| Workflow ID | `a133:develop` | waits for that specific workflow run |
| Step ID | `a133:develop:review` | waits until that step completes, then exits 0 |

Polling a step ID is useful for waiting on a long-running step without waiting for the whole run to finish.

| Flag | Description |
|------|-------------|
| `--no-color` | Disable ANSI color output (also respects the `NO_COLOR` env var). Set `CLOCHE_FORCE_COLOR=1` to force color on even when stdout is not a terminal. |

With a single ID, prints step-level progress. With multiple IDs, displays a compact status summary (e.g. `id1: running`) and re-prints whenever a state changes. Use `cloche logs` for detailed output of individual runs.

### `cloche stop`

```
cloche stop <task-id>
```

Stop all active runs for a task. Container runs have their container terminated; host runs (including user-initiated runs) have their execution cancelled gracefully — if the active step declares a `fail` result, the engine walks the fail-branch wires (e.g. cleanup or unclaim steps) before the run transitions to `cancelled`. A host script step (`run`, a `poll` script, the skip command or a task-listing script) runs in its own process group, and cancelling it kills that whole group with SIGKILL, so child processes the script started (e.g. `go test` under `bash land-test.sh`) do not outlive the stop. Not applied on Windows.

The run and its attempt are marked `cancelled` before the container is stopped or the host run cancelled. If either write fails, the daemon logs the failure, the command returns an error, nothing is stopped or cancelled for that run (its container keeps running), and the run is restored to its previous active state so the stop can be retried (a retry does not report "no active runs").

Once its runs are cancelled, the stop also closes the task in the tracker through the project's `close-task` phase (once per task). A task the tracker already reports closed is not closed again, so a stuck run of a closed task can still be cleared. A project with no close contract logs a warning and the stop still succeeds; any other close failure is returned as an error (the runs stay cancelled).

A failure on one run does not abort the others: the remaining runs of the task are still stopped, and the errors for any runs that failed are reported together at the end.

### `cloche delete`

```
cloche delete <container-or-run-id>
```

Delete a retained Docker container by container ID or run ID.

### `cloche extract`

```
cloche extract <id> [--at <dir>] [--branch <name>] [--no-git]
```

Extracts the container's `/workspace`. The container must still exist — run the workflow with `--keep-container` to retain it.

**Git mode (default):** Creates a branch at the run's base SHA and commits the container's result on top of it (the fetch-based extraction described under "Files out"). No worktree or directory is created; check the branch out yourself if you need files (`git worktree add --detach <dir> <branch>`). If the run's project-root repository has a [component](#components) path set, a change outside it fails the command, naming the paths; `--no-git` copies the files unchecked.

**`--no-git` mode:** Performs a plain file copy with no git operations. Requires `--at`.

| Flag | Default | Description |
|------|---------|-------------|
| `--at <dir>` | _(none)_ | Target directory (must be empty or nonexistent). Only with `--no-git`, where it is required; git mode rejects it. |
| `--branch <name>` | `cloche/<runID>` | Branch name to create (git mode only). |
| `--no-git` | _(off)_ | Skip branch and commit. Only copy files. Requires `--at`. |

`<id>` accepts the same forms as `cloche status` and `cloche logs`: run ID, task ID, attempt ID, or composite `task:attempt`.

On success, prints:
```
Extracted to: <absolute-target-dir>   # --no-git only
Branch: <branch-name>                  # omitted when --no-git
```

### `cloche health`

```
cloche health [--project <dir>]
```

Show per-project pass/fail summary. Requires `CLOCHE_HTTP` (or `[daemon] http` in the global config); there is no default address.

| Flag | Description |
|------|-------------|
| `--project <dir>` | Scope the summary to one project directory, instead of listing all registered projects. The daemon maps the directory to its registered project, so this works from any checkout. |

If the HTTP request fails, `cloche health` falls back to `GetVersion` over gRPC to tell
apart a fully-down daemon from one whose web dashboard listener is down (e.g. stuck
retrying a bind failure): in the latter case it reports `web dashboard is down (<error>);
daemon is otherwise healthy (version <version>)` instead of a generic connection error.

### `cloche mail`

```
cloche mail create NAME [--type general|qa] [--address ADDR]...
cloche mail boxes
cloche mail list MAILBOX [--task ID]
cloche mail show ID [--json]
cloche mail show ID --attachment NAME --out PATH
cloche mail send ADDRESS --subject S [--body B] [--expects-reply] [--attach FILE]...
cloche mail send ADDRESS --subject S --questions FILE [--expects-reply]
cloche mail answer ID --answers FILE
cloche mail check [MAILBOX] [--peek] [--task ID] [--json]
cloche mail search WORDS... [--mailbox MAILBOX]
cloche mail reply ID [--subject S] [--body B] [--expects-reply]
cloche mail unread ID
cloche mail delete ID
cloche mail delete-mailbox NAME [--with-messages]
```

Mail is stored by the daemon, so every subcommand needs a running daemon. A mailbox has a
name, a type (`general` or `qa`, fixed at creation) and one or more addresses (`@name`);
an address points at exactly one mailbox. A human may use every mailbox. Humans are identified by the daemon's mail key (read by `cloche` from `~/.config/cloche/mail-key`) and steps by a per-run secret in `CLOCHE_RUN_SECRET`; a request with neither is refused (see [Agent mail in SAFETY.md](SAFETY.md#agent-mail)).

| Subcommand | What it does |
|------------|--------------|
| `cloche mail create` | Create a mailbox. `--type` defaults to `general`. `new`, `new-mailbox` and `agents` are reserved names and are refused, as is any name or address in the form of a task address (a UUID). With no `--address`, the address is `@NAME`. `--address` may repeat. |
| `cloche mail boxes` | List mailboxes with their type and addresses. The reserved `agents` mailbox, which the daemon creates and nobody can delete, holds the mail of every task address and lists no addresses. |
| `cloche mail list` | List a mailbox's messages (id, state, sender, subject), read and unread, oldest first. A question shows `, answered` once answered. Does not change read state. `cloche mail list agents --task ID` lists one task's mail (given by task id or alias); an unknown task is refused. |
| `cloche mail show` | Print one message: sender, address, subject, thread, reply id, body and its attachments. `--json` prints one JSON object instead: `id`, `subject`, `sender` (`human`, or `project`/`task`/`run`/`step`, with `alias`), `sent_at`, `thread`, `expects_reply`, `reply_id`, `read_at`, `answered_at`, `attachments` (`{name, size}`), `address_alias`, the task addresses `address` and `sender_address` (UUIDs, for agent mail) and `answers` (the answers-file list of `{id, prompt, selected, other, text, author}`), plus `body`. Empty optional fields are left out; `subject`, `expects_reply`, `attachments`, `answers` and `body` are always present. Text output shows a task address only as its alias. With `--attachment NAME --out PATH` it writes that attachment to a new file instead (an existing path is never overwritten). |
| `cloche mail send` | Send to an address. `--subject` is required. The body is `--body`, or stdin when piped; with neither (stdin is a terminal) or with an empty stdin it is an error; an explicit `--body ""` is allowed. The sender is recorded as your OS user. `--expects-reply` flags that an answer is wanted; on a question message in a qa mailbox, answering it (`cloche mail answer` or the web UI) counts as the reply, so it stops being listed as awaiting one. `--attach FILE` (repeatable) attaches a file: the daemon copies it into its own store (`mail-attachments`, beside its database) at send time, so it outlives the run. Only regular files are accepted, never symlinks; any refused file rejects the whole message with an error naming it. No size or count limit. A host user may name any host path; a step's `clo mail send --attach` is limited to its own run directory. |
| `cloche mail send --questions` | Send a question batch (the question-file format of `docs/modules.md`) to a `qa` mailbox. A `qa` mailbox refuses a message with no batch, and a `general` mailbox refuses one. `show` prints the batch and its answers. |
| `cloche mail answer` | Record the answers in an answers file (a list of `{id, prompt, selected, other, text, author}`) on a question message, once. Answered is separate from read: `check` and `show` never answer a question. |
| `cloche mail check` | Print the mailbox's unread messages and mark them read in the same operation. Running it twice in a row returns the messages once; the second run prints `no new mail`. `--peek` prints the unread messages and leaves them unread, so a following plain `check` prints the same messages; it is how a person looks at mail an agent is waiting on without consuming it (a step may pass it too; it is harmless). `cloche mail check agents --task ID --peek` peeks at one task's mail by task id or alias. `show`, `list` and `search` never change read state. A person names a mailbox; from a step the mailbox is optional (see [Task addresses](#task-addresses)). With `--json` it prints a JSON list (`[]` when there is no new mail), one entry per message with the same fields as `show --json` except `body`: a list carries metadata only, and a body is read one message at a time with `show ID`. |
| `cloche mail search` | Find earlier messages, read or unread, whose subject, body, question text or answer text contain every word given (case-insensitive), across all mailboxes or only `--mailbox`. Each result shows its replies and answers. Copies delivered to a step's task address are not searched, so a reply or answer is found once, on the message it answers. Attachment contents are not searched. Does not change read state; prints `no results` when nothing matches. |
| `cloche mail reply` | Reply to a message, in its thread. `--subject` defaults to `Re: <original subject>`. The body comes from `--body` or piped stdin, as for `send` (empty stdin without `--body` is an error). A message has at most one reply; a second reply is refused. A message in a `qa` mailbox cannot be replied to (it takes only question batches); use `cloche mail answer`. When the message was sent by a step, the reply is also delivered to that step's task address in the same thread (the step's next `check` returns it once); likewise `cloche mail answer` delivers one answer message holding every answer. A reply or answer to a message sent by a person delivers nothing extra. With `--expects-reply`, only one of the stored reply and its delivered copy is listed as awaiting a reply. |
| `cloche mail unread` | Mark a message unread, so the next `check` returns it again. |
| `cloche mail delete` | Delete a message. Nothing is ever deleted automatically. |
| `cloche mail delete-mailbox` | Delete a mailbox and its addresses, which can then be reused. A mailbox that holds messages is refused, with the count, because the store is the record of what was asked and decided; `--with-messages` deletes it together with its messages, replies, answers and attachments. Host only: not on `clo`, and refused for an agent step. A project's own mailbox may be deleted; `cloche init` creates it again, and `cloche validate` reports a workflow `mail` block that still names a deleted mailbox. |

When `--body` is absent, `send` and `reply` read the body from standard input.

Run from a workflow step (`CLOCHE_RUN_ID` is set, as it is for host agent and script steps), `cloche mail`
is an agent's command, not a human's: it follows the same [access rules as `clo mail`](#clo-in-container-cli),
and the sender recorded is the step's project, task, run and step.

#### Task addresses

Every task that uses mail has an address the daemon minted for it: a random UUID, kept only in the daemon's
store with the project directory and task id it belongs to. It is per task, not per run, so every run and
attempt of the task shares it. It is not derived from the task or run id, and nobody can create, claim, add
or remove one. All task addresses resolve to the reserved `agents` mailbox; each message records the address
it was delivered to, and every message a step sends records the sender's task address, set by the daemon from
the authenticated run.

People never see the UUID as a name. Wherever a task address is printed (`list`, `show`, `check`, `search`, the
web UI) it is an alias built from the task and its latest run's attempt, such as `@wrapped_cloche-bzyq (6gom)`;
only `show --json` carries the UUID. A person addresses a task by alias or by task id (`cloche mail send
'@wrapped_cloche-bzyq (6gom)' ...`, `cloche mail send wrapped_cloche-bzyq ...`, or the task field of the
web New mail page); an alias that matches more than one task (the same task id in two projects) is refused,
with the candidates listed. A person may also send to a task address itself. Nothing is deleted
automatically: a finished task's mail stays in `agents`.

### `cloche workflow`

```
cloche workflow [--project <dir>]
cloche workflow <name> [--project <dir>]
```

List all workflows or render a specific workflow as an ASCII-art graph.

| Flag | Default | Description |
|------|---------|-------------|
| `--project <dir>`, `-p` | current directory | Project directory to search for workflows. |

With no arguments, lists all workflows grouped by type (container or host), including
built-in workflows (e.g. `handle-notification`) not overridden by a project-defined workflow of
the same name — labeled `(built-in)`. With a workflow name, renders the workflow graph
showing step boxes, wiring, and result paths.
Wires are colorized: green for `success`, red for `fail`/`failed`,
blue/yellow/orange/magenta for other results. Wires to the same destination are merged
for readability.

### `cloche validate`

Validate project configuration and workflow definitions.

```
cloche validate [--project <path>] [--workflow <name>]
```

| Flag | Default | Description |
|------|---------|-------------|
| `--project <path>` | current directory | Project directory to validate. |
| `--workflow <name>` | _(all)_ | Validate only the named workflow instead of all workflows. |

Checks performed:

- **config.toml** — parses correctly, fields are valid. The [user override](#user-specific-overrides) `config.toml` is checked too.
- **Workflow files** — syntax, result wiring completeness, terminal coverage (all paths reach `done`/`abort`), no orphan steps, config key validation.
- **File references** — prompt `file()` paths resolve to `.cloche/prompts/`, script `run` paths resolve to `.cloche/scripts/`.
- **Cross-file consistency** — `workflow_name` references in steps resolve to defined workflows, or to a slot named by a bind (at project-root, file, workflow or step scope; an interface bind names its module's exports). A `module::workflow` reference must name an export of a loaded module (a private workflow only from inside that module), and a name that only loaded, unbound modules export is an error. `project.cloche` holds only root binds and `module` blocks and is not parsed as a workflow file.
- **workflow_name timeout fit** (warning, all workflows only) — a `workflow_name` step's explicit `timeout` is checked against the target workflow's own step timeouts summed; if the explicit timeout is shorter, the sub-workflow could be killed before its own steps can time out. The sum includes poll step timeouts, although [waiting at a poll step does not count](workflows.md#waiting-inside-a-called-workflow) against the caller, so the warning can be ignored when only a poll step accounts for the difference.
- **Modules, binds and contracts** (all workflows only) — only [loaded modules](modules.md#loaded-and-ignored-modules) are checked beyond parsing; a `module` block must be at the top level of `project.cloche`, name an installed module, appear once and hold only literal `env.X` settings (one that sets a credential warns); each `module.toml` parses, its `exports` exist and it has a README; `requires` binaries are on `PATH` (error; `cloche doctor` checks this too); bind targets exist and a bare target is not ambiguous between a module and a project workflow; no module exports a built-in workflow name; a call is not left with two interface-bound providers in one scope; an interface bind (`bind qa = …`, `bind tasks = …`) targets a module that declares that `interface`, and no workflow is named like an interface a loaded module declares; a bind setting that names a module credential warns; for each `workflow_name` step the bound workflow's `contract` is checked against what is available at that point (`success`/`fail` wired; `kv:` inputs seeded, supplied by `with`, or declared as `out:` upstream — an input only a script step might write is a warning, an input nothing could provide is an error; an `env:` input not supplied by a `module` block, bind settings, `with` or the caller's contract is a warning; `out.<key>` remaps must name declared outs).
- **Interface providers** (all workflows only) — loaded modules declaring the same `interface` are compared with the one that [defines it](modules.md#compatibility-between-providers): a missing export, extra `kv:` input or unwritten `out:` is a warning. A call whose winning interface bind points at a module lacking the called workflow is an error.
- **Mail block** (warning) — a workflow's [`mail` block](workflows.md#mail-blocks) names an address that no mailbox has. Skipped when the daemon cannot be reached.
- **Shared mailbox** (warning) — the project's [mailbox](#mail) is also another registered project's. Registered directories that no longer exist or have no `.cloche` directory are ignored. A `config.toml` that fails to load (this project's or another's) is itself reported as a warning. Skipped when the daemon cannot be reached.
- **Q&A mailbox** (all workflows only) — a `bind qa = mail` (or a step's `with`) must name a mailbox in `env.QA_MAILBOX` that exists and is a `qa` mailbox; otherwise an error names the fix (`cloche mail create <name> --type qa`). Without the daemon the existence check is skipped with a warning. See [the `mail` module](modules.md#asking-through-mail-the-mail-module).
- **Module warnings** — exported workflow without a contract, vendored module content that no longer matches the `modules.lock` hash, and `credentials` not set in the environment or `CLOCHE_EXTRA_ENV`.

Exits 0 and prints "All configuration valid." on success. Exits 1 and prints each error with file path on failure. Warnings (e.g. the timeout fit check, or a project workflow calling a user-only workflow) print to stderr with a `WARNING:` prefix but do not affect the exit code.

### `cloche project`

Show project info and config.

```
cloche project [--name <label>]
cloche project repos list [--name <label>]
cloche project purge [<dir>] [--name <label>] [--yes]
```

By default, looks up the project by the current working directory. Use `--name` to look
up a project by its registered label instead.

| Flag | Default | Description |
|------|---------|-------------|
| `--name <label>` | _(cwd lookup)_ | Look up project by label (e.g. `cloche`) instead of directory. |

`cloche project` output includes: config settings (active, concurrency, stagger, dedup,
stop_on_error, max_consecutive_failures), orchestrator loop state (running or stopped),
currently active runs, known container and host workflow names,
and a `Repositories:` section listing each repository's name, path, and URL when
repositories are declared in `config.toml`. When no `[[repositories]]` section is present
in `config.toml`, a deprecation warning is printed with instructions for adding the
configuration. When the loop is halted due to `stop_on_error`, `max_consecutive_failures`,
or a container infrastructure failure (image build failure, container crash, unexpected
exit, or stuck workflow detected), the halt error message is displayed.

`cloche project repos list` prints the repository table in isolation:

```
NAME                  PATH                            URL
backend               ./repos/backend                 https://github.com/example/backend
frontend              ./repos/frontend
```

`cloche project purge` removes a project from Cloche: it permanently deletes every
record the daemon holds for it — runs, step executions, tasks, attempts, log-file
metadata, KV, help threads, activity — so it no longer appears in `cloche list` or the
console's tab strip. A project is just its run history, so this is the only way to
retire one (finished experiments, deleted checkouts); it reappears automatically if
you run something there again. The daemon refuses while the project's orchestration
loop is running or any run is pending/running — stop those first. Files under the
project's own `.cloche/` directory are not touched. Asks for confirmation unless
`--yes` is given. The same action is available in the console under **Tools ▸ Remove
project…** for the active project.

| Flag | Default | Description |
|------|---------|-------------|
| `<dir>` | _(cwd)_ | Project directory to purge. |
| `--name <label>` | | Purge by label instead of directory. |
| `--yes`, `-y` | | Skip the confirmation prompt. |

**Project CLI rendering.** `cloche project repos list` output is rendered by
`internal/projectcli` (`WriteReposList`), which formats the repository list as a
fixed-width table. The package is an internal rendering helper with no public API.

### `cloche module`

Install and manage workflow modules. All subcommands are local file operations on `.cloche/` (no daemon needed), and nothing in a module is executed at install or update time.

An installed module is used only once it is [loaded](modules.md#loaded-and-ignored-modules): a bind targets it, or `.cloche/project.cloche` has `module <name> { }`. **Breaking:** a project that calls `"m::w"` without binding `m` must add that block.

```
cloche module add <git-url>[@ref] [--project <dir>]
cloche module add <path> [--project <dir>]
cloche module list [--project <dir>]
cloche module update <name> [<ref>] [--yes] [--project <dir>]
cloche module remove <name> [--project <dir>]
```

| Subcommand | Description |
|------------|-------------|
| `add` | Resolves a git source to a commit, vendors it into `.cloche/modules/<name>/`, and records name, source, ref, commit, and content hash in `.cloche/modules.lock`. A local path is recorded as `path:<dir>` and used in place. Prints the module README's Prerequisites section; cloche does not install prerequisites. |
| `list` | Shows installed modules (name, source, ref, commit). |
| `update` | Fetches the latest commit for the recorded ref (or `<ref>`), shows the full diff of the module's files, and asks before applying. `--yes`/`-y` skips the prompt. Warns if the vendored copy has local edits. |
| `remove` | Removes the lock entry and the vendored directory (a local-path module's directory is left untouched). |

Vendored files are not committed automatically — review and commit them along with `.cloche/modules.lock`.

### `cloche get`

```
cloche get <key>
```

Get a value from the daemon's gRPC-backed KV store. Requires the `CLOCHE_TASK_ID`
environment variable (`CLOCHE_ATTEMPT_ID` and `CLOCHE_RUN_ID` are also used if set).
Exits 1 if the key is not found.

Lookup falls back through progressively broader scopes until the key is found:

1. `(taskID, attemptID, runID)` — exact run scope
2. `(taskID, attemptID, "")` — attempt scope
3. `(taskID, "", "")` — task scope

This means values pre-seeded with `CLOCHE_TASK_ID=… cloche set …` before a workflow
starts are visible to steps running inside that workflow, even though those steps carry
non-empty attempt and run IDs.

Lookup falls back through progressively broader scopes: per-run → attempt-scoped →
task-scoped. This means values written at task scope (e.g. with
`CLOCHE_TASK_ID=<id> cloche set <key> <value>` before a run starts) are visible to
nested sub-workflows even when their attempt and run IDs differ from the writer's.

### `cloche set`

```
cloche set <key> <value|->
cloche set <key> -f <file>
```

Set a value in the daemon's gRPC-backed KV store. Requires the `CLOCHE_TASK_ID`
environment variable (`CLOCHE_ATTEMPT_ID` is also used if set).
Pass `-` as the value to read from stdin (trailing newlines are trimmed).
Pass `-f <file>` to read the value from a file.

#### Auto-Seeded Keys

The following keys are written automatically and can be read with `cloche get`:

**Run-level** (set once at run start):

| Key | Value |
|-----|-------|
| `task_id` | Task identifier |
| `attempt_id` | Attempt identifier |
| `workflow` | Current workflow name |
| `run_id` | Run identifier |

A host workflow run with a [base branch](#task-base-branch) also has
`run_base_branch` (the branch name), set before each of its steps. `vertical_base_branch` and
`current_base_branch` are seeded with the same name if absent; scripts may change them.
A run without a base branch may also have `run_base_branch` set to `main` (see
[Merging](#task-base-branch)).

**Step-level** (updated before each step):

| Key | Value |
|-----|-------|
| `prev_step` | Name of the step that triggered this one (empty for the entry step) |
| `prev_step_exit` | Result of that step (empty for the entry step) |

**Step result tracking** (set after each step completes):

| Key | Value |
|-----|-------|
| `<workflow>:<step>:result` | Result code of the completed step (e.g. `develop:implement:result = success`) |

**Sub-workflow results** (set after a `workflow_name` step targeting a container workflow completes):

| Key | Value |
|-----|-------|
| `child_run_id` | Run ID of the child container workflow; used to locate the `cloche/<run-id>` git branch with extracted results |
| `child_branch` | Git branch name where the container workspace was extracted (e.g. `cloche/<attemptID>-<containerID>`); set before the sub-workflow runs so merge scripts can reference it before `child_run_id` is available. A step with `repos` sets it only when it succeeds |

All auto-seeded keys are fully writable — scripts can overwrite them with `cloche set`.

### `clo` (In-Container CLI)

`clo` is a lightweight binary available inside containers for reading and writing the
daemon's KV store, and for the mail its workflow allows, without needing the full `cloche` client.

```
clo get <key>              Print value to stdout; exit 1 if not found
clo set <key> <value>      Set a key
clo set <key> -            Read value from stdin (trailing newlines trimmed)
clo set <key> -f <file>    Set a key from file contents
clo keys                   List all keys in the current run namespace
clo mail send ADDRESS --subject S [--body B] [--expects-reply] [--attach FILE]...
                           Send mail to an address the workflow's mail block lists
clo mail check [MAILBOX] [--json]   Print unread mail and mark it read; with no MAILBOX, the step's own task
                           address and the project mailbox. --json lists metadata and answers, no bodies
clo mail show ID [--json]  Print one message the step may read, by id, with its body; does not change
                           read state. --json output is the same as cloche mail show --json
clo mail reply ID [--subject S] [--body B] [--expects-reply]
                           Reply to a message the step received; delivered to its sender's address
clo mail search WORDS... [--mailbox MAILBOX]
                           Find earlier mail (with replies and answers) in the mailboxes the
                           workflow may read; does not change read state
clo -v / --version / version   Print version
```

`clo mail` sends and reads mail from a step. Which mailboxes a step may use is set by the
workflow's [`mail` block](workflows.md#mail-blocks): it may check its project's own mailbox without
listing it, plus the mailboxes under `read`; it may send only to the addresses under `send`. `clo mail search` covers exactly the mailboxes it may check (without `--mailbox`, all of them; naming any other is refused). Anything
else is refused with an error naming the workflow's `mail` block, and nothing is sent or marked read.
The daemon works out the project, task, workflow and step from `CLOCHE_RUN_ID`, so the sender recorded on
a message is that run's project, task, run and step and cannot be chosen by the step. When a run has
several steps active at once, set `CLOCHE_STEP` to say which one is acting. A step always reads mail delivered to its own task address, with no `mail` block: `clo mail check` with no
mailbox reads it (and the project mailbox; if the second read fails after the first returned mail, that mail is returned rather than lost, and the failed one is read by the next check), and naming `agents` or its own address in `check` or `search` is the
same. A step cannot read, list or search another task's mail in `agents`, by any command, and listing `agents`
under `read` grants nothing more. A step may not send to a task address (a `mail` block entry in that form is
reported by `cloche validate`); it may only `reply` to a message it received, either delivered to its own
address or in a mailbox it may read, and the reply goes to the original sender's address. If the original was sent by a person to the step's own task address, there is no address to reply to, so the reply is refused (invalid argument) and nothing is stored; send to a mailbox instead. `clo mail show ID` (and `cloche mail show ID` in a host step) prints one message by id, read or unread, and leaves its read state alone: a step may show exactly the messages it could `check`, those delivered to its own task address or in a mailbox it may read, and any other id, existing or not, gets the same refusal. A step cannot
mark or delete a message by id, or list or create mailboxes. If `body` is absent, `send` reads it from
standard input. `--attach FILE` (repeatable) attaches a file from the run's own directory, the one mounted in the
container at `/workspace/.cloche/runs/$CLOCHE_RUN_ID/` (`.cloche/runs/<run-id>/` on the host). `clo`
maps the path before sending: a relative path is relative to the step's working directory (`/workspace`), an
absolute one must lie inside that run directory, and any other path is refused by `clo`; it sends the path
relative to the run directory, and the daemon resolves it there. The daemon copies it at send time, so it outlives the run. A path
outside the run directory, or reached through a symlinked parent, is refused with one error that does not say
whether the file exists; symlinks and non-regular files are refused too, naming the file.

`clo` reads `CLOCHE_ADDR`, `CLOCHE_TASK_ID`, `CLOCHE_ATTEMPT_ID`, and `CLOCHE_RUN_ID`
from the environment, and `CLOCHE_RUN_SECRET` (the per-run mail credential). The Docker adapter sets them automatically.

`clo get` uses the same scope fallback as `cloche get`: per-run → attempt-scoped →
task-scoped. Values written at task scope before a run starts are visible to container
steps even though they run under a different run ID.

### `cloche tasks`

```
cloche tasks [--project <dir>]
```

Show the task pipeline and assignment state for an orchestration loop. Displays
upcoming/open tasks, which tasks are assigned to which runs, and auto-assignment
state. Requires `CLOCHE_HTTP` (talks to the daemon's web API).

| Flag | Default | Description |
|------|---------|-------------|
| `--project <dir>` | current working directory | Project directory to query tasks for. The daemon maps the directory to its registered project, so this works from any checkout. |

#### `cloche tasks create | update | find`

```
cloche tasks create --title <t> [--body <b> | --body-file <f>] [--priority <0-4>]
                    [--label <l>]... [--source <s> --key <k>] [--project <dir>]
cloche tasks update <task-id> [--comment <c>] [--priority <0-4>]
                    [--add-label <l>]... [--remove-label <l>]... [--project <dir>]
cloche tasks find --source <s> --key <k> [--project <dir>]
```

Run the project's bound `create-task` / `update-task` tracker phase on demand (see
[modules.md](modules.md)). `create` prints the new task id. `find` prints the id of the
open task recorded for that signal source and key, or exits `1` if there is none, so a
repeat signal can `update` it instead of creating a duplicate.

### `cloche signals`

```
cloche signals token [--rotate] [--project <dir>]
```

Show (or with `--rotate`, replace) the bearer token for a project's signal-intake endpoint
(see [`handle-notification`](#handle-notification--receiving-feedback-signals)). Reads and
writes `~/.config/cloche/signal-tokens/` directly; the daemon need not be running. There
is no command for sending a signal: use `curl`.

### `cloche loop`

Start or stop the daemon's orchestration loop. The loop automatically picks up
tasks from the pipeline and runs them.

```
cloche loop [--max <n>]
cloche loop once
cloche loop stop [--hard]
cloche loop status
```

| Flag | Default | Description |
|------|---------|-------------|
| `--max <n>` | config value | Maximum concurrent runs. Defaults to the value in `.cloche/config.toml`. |

`cloche loop once` launches the next ready task, then stops the loop itself, leaving
the launched run to continue in the background. Exits 0 once a task is launched, or 1
if nothing was assignable. Track the run with `cloche poll` or `cloche list`.

`cloche loop stop` disables the loop. Running tasks are not cancelled. The stopped
state is persisted to `.cloche/.loop-stopped`; if the daemon restarts while the loop
is stopped, in-flight runs are **not** auto-resumed.

`cloche loop stop --hard` stops the loop and immediately parks all resumable
(`pending`, `running`, `waiting`) runs so they will not fire automatically if the
daemon restarts. Parked runs have state `parked` and can be inspected with
`cloche list --runs`. Use this before rebuilding or restarting the daemon.

`cloche loop status` shows the current loop state, including a
`Slots: <busy>/<max> busy · <queued> queued` line reporting orchestration loop
concurrency-slot usage and a `Resumable runs` count of parked runs that would otherwise
fire on daemon restart.

When `stop_on_error` or `max_consecutive_failures` triggers a stop, run `cloche loop`
again to restart the loop.

`cloche loop` fails with an error if the project directory is nested inside another
project that already has an active loop — use the outermost project's directory to
avoid duplicate task contention.

### `cloche activity`

Show the project activity log — attempt and step lifecycle events with timestamps and outcomes.

```
cloche activity [--project <dir>] [--since <duration|time>] [--until <time>] [--json]
```

| Flag | Default | Description |
|------|---------|-------------|
| `--project <dir>`, `-p` | current directory | Project directory to read the log from. |
| `--since <value>` | _(all)_ | Show only entries on or after this time. Accepts a Go duration (`24h`, `7d`, `30m`) or an RFC3339 timestamp. |
| `--until <time>` | _(all)_ | Show only entries on or before this RFC3339 timestamp. |
| `--json` | false | Output raw JSONL instead of the table view. |

Reads activity entries from the daemon's SQLite database (opened directly, not via
gRPC — set `CLOCHE_DB` to point at a non-default database path, default
`~/.config/cloche/cloche.db`; must match the database the daemon is using). Events are
recorded automatically by the orchestration loop and host workflow runs. Output columns:
`TIME`, `KIND`, `TASK`, `ATTEMPT`, `WORKFLOW`, `STEP`, `OUTCOME`.

Event kinds: `attempt_started`, `attempt_ended`, `step_started`, `step_completed`,
and (in databases written by older versions) the retired `help_*` kinds.

**Activity log subsystem.** Implemented in `internal/activitylog/`. A `Logger` wraps an
`Appender` (the SQLite `ActivityStore`) and records `Entry` values for each event. Each
entry carries a timestamp, the event kind, and relevant IDs (task, attempt, workflow,
step). `step_completed` entries also include the result name (e.g. `success`, `fail`).
`attempt_ended` entries include the final attempt state (e.g. `succeeded`, `failed`).
All writes go through the daemon's store; the log is per-project (keyed by project
directory).

```
cloche activity
cloche activity --since 24h
cloche activity --since 7d
cloche activity --since 2026-03-01T00:00:00Z
cloche activity --project /path/to/project
cloche activity --json
```

### `cloche version`

Print version information for all Cloche components.

```
cloche version
cloche -v
cloche --version
```

Displays the CLI version, queries the running daemon for its version (via gRPC),
and runs `docker run --rm --entrypoint cloche-agent <image> -v` to get the agent
version from the project's container image. If the daemon is unreachable or the
image doesn't exist, the corresponding version shows `<unavailable>`. Version
mismatches between components produce warnings on stderr.

The daemon and agent binaries also support standalone version output:

```
cloched version       # prints daemon version
cloched -v            # prints daemon version
cloche-agent version  # prints agent version
cloche-agent -v       # prints agent version
```

### `cloche shutdown`

Sends a shutdown signal to the daemon. Refuses to shut down if any host or container
run is active, and names the active runs, unless `--force` is specified.

```
cloche shutdown [--force|-f] [--restart|-r]
```

Flags:
- `-f`, `--force` — Shut down even if runs are still active. Active host runs are
  cancelled and the CLI prints `cancelled N run(s): <ids>`. Container runs are not
  stopped; the daemon exits without waiting for them.
- `-r`, `--restart` — Relaunch the daemon after stopping it (or start it if it is not
  already running). The CLI waits for the old daemon to exit before launching the new one
  (to avoid two daemons running simultaneously), then detaches the new process. The new
  daemon's stdout/stderr are redirected to `~/.config/cloche/cloched.log` (override with
  `CLOCHE_LOG`).

`cloche shutdown` and SIGTERM/SIGINT to `cloched` take the same path. The daemon
cancels every host run (including loop-dispatched runs) and stops all orchestration
loops. A cancelled host run starts no further step, fail-branch steps such as
`unclaim` included, and is recorded as failed ("workflow cancelled: daemon shutting
down"). Its claim is left for the restart release. The daemon keeps serving gRPC
while it waits up to 15s for host runs to finish (set `CLOCHE_SHUTDOWN_GRACE`, a Go
duration such as `5s`, to change this). It then stops the gRPC server gracefully and
forces the stop after 5s, so it exits within about 20s.

### `cloche console`

Starts an interactive agent session in a fresh container using the project's image and
setup (project files, auth credentials, overrides) — same environment as a workflow run,
without running a workflow.

```
cloche console [--agent <command>]
```

Flags:
- `--agent <command>` — Override the agent command to run inside the container. Defaults
  to the same resolution chain as workflow runs: workflow config → `CLOCHE_AGENT_COMMAND`
  env var → `claude`.

The terminal is put into raw mode and I/O is forwarded bidirectionally through the daemon.
Terminal resize events (SIGWINCH) are forwarded automatically. When the session ends, the
container is kept — it does not appear in `cloche list`, but can be deleted with
`cloche delete <container-id>` or `docker rm <id>`. The container ID is printed on exit.

Must be run from inside a git repository with a `.cloche/` directory.

### `cloche debug`

Inspect the running daemon via its debug HTTP server. The debug server must be enabled first.

```
cloche debug <subcommand> [--debug-addr <addr>]
```

**Subcommands:**

| Subcommand | Description |
|------------|-------------|
| `goroutines` (alias: `dump`) | Print a full goroutine stack dump from the daemon (pprof output). |
| `state` | Print a summary of active runs, loops, goroutine count, and container sessions. |

**Debug server address resolution** (first match wins):
1. `--debug-addr <addr>` flag
2. `CLOCHE_DEBUG` environment variable
3. `[daemon] debug` in `~/.config/cloche/config`

**Enable the debug server on cloched:**

```
cloched --debug-addr localhost:7778
CLOCHE_DEBUG=localhost:7778 cloched
# or in ~/.config/cloche/config: [daemon] debug = "localhost:7778"
```

### `cloche complete`

Low-level helper used by shell completion scripts. Not intended for direct use.

```
cloche complete --index <n> [-i <n>] -- <word0> <word1> ...
```

Prints one completion candidate per line for the word at position `<n>` in the
command line. Static candidates (subcommands, flags, and project workflow names
read from the local `.cloche/`) are always computed first and take precedence,
since a daemon reached over `CLOCHE_ADDR` may be answering for a different
filesystem view of the project (e.g. from inside a container). If the daemon
is reachable, its dynamic candidates (task IDs, workflow names, attempt IDs)
are merged in after, with duplicates dropped.

**Context-aware filtering:** The daemon filters candidates based on the subcommand:
- `status` and `poll` — only suggest tasks that are currently running or completed
  within the last ~10 minutes.
- `stop` — only suggests currently running tasks.
- `logs`, `resume`, `delete` — suggest recent runs (last 20).

**Fuzzy matching:** Candidates are matched against the typed prefix using
colon-delimited component matching. For example, typing a partial attempt ID
like `1fka` will expand to the full composite ID `task-abc:1fka`, so you don't
need to know the task ID prefix to tab-complete an attempt.

The shell integration is set up by running `cloche init --install-shell-helpers`, which writes
`~/.cloche/completions/cloche.bash` (for bash) and `~/.cloche/completions/_cloche`
(for zsh) and offers to append the sourcing snippet to `~/.bashrc` or `~/.zshrc`.
This is a one-time per-machine setup and is not required for each project.

## Project Layout

```
my-project/
├── .cloche/
│   ├── develop.cloche        # Container workflow
│   ├── host.cloche           # Host orchestration workflows (contain host { } blocks)
│   ├── Dockerfile            # Container image definition
│   ├── config.toml           # Project configuration
│   ├── version               # Schema version marker (used for upgrade checks)
│   ├── prompts/              # Prompt templates
│   │   ├── implement.md
│   │   └── fix-tests.md
│   ├── scripts/              # Host-side scripts
│   ├── docs/init/            # Bundled getting-started tutorials
│   ├── overrides/            # Files copied (or *.merge.* merged) on top of /workspace/
│   │   ├── CLAUDE.md         # Container-specific CLAUDE.md (optional)
│   │   └── .claude/settings.merge.json  # Keys merged into .claude/settings.json (optional)
│   ├── runs/
│   │   └── <task-id>/        # Runtime state (gitignored)
│   │       ├── request.txt   # --prompt text of a host workflow, kept for the whole run
│   │       └── prompt.txt    # User prompt / previous step's output (path helpers: internal/runcontext; KV data lives in the daemon's SQLite store, not here)
│   └── logs/
│       └── <task-id>/        # Grouped by task (ticket or user-initiated run)
│           └── <attempt-id>/ # One directory per attempt
│               ├── full.log                  # Unified log (all steps)
│               ├── image-build.log           # docker build output (pre-agent pseudo-step)
│               ├── <workflow>-<step>.log     # Per-step script output
│               ├── <workflow>-llm-<step>.log # Per-step LLM conversation
│               ├── <step>.log                # A host step, or a whole workflow_name call
│               └── <step>/                   # Logs of the steps that call ran, nested per call
├── cloche_init_test/
│   └── cloche/
│       └── test_cloche.py    # Validation tests for the Cloche setup
├── .beads/                   # Beads task tracker state (created by bd init)
├── src/                      # Project source (untouched by Cloche)
└── .git/
```

## Project Configuration Reference

`.cloche/config.toml` is the per-project configuration file (created by `cloche init`).

| Key | Default | Description |
|-----|---------|-------------|
| `active` | `false` | Set to `true` to auto-start the orchestration loop when the daemon starts. If multiple active projects are nested (one is a subdirectory of another), only the outermost project's loop is started. |

### `[orchestration]`

| Key | Default | Description |
|-----|---------|-------------|
| `concurrency` | `1` | Maximum concurrent container runs. Runs parked at a `poll` step release their slot for the duration of the poll and reacquire one (ahead of new task launches) once it resolves — see [Poll Step](workflows.md#poll-step) — so they don't count against this limit while waiting. |
| `emergency` | `0` | How many urgent tasks may launch above `concurrency` (`0` = off). A task is urgent when its list-tasks entry has priority `0` or an `urgent` label (`create-task` adds the label for priority 0). An urgent task launches at once while fewer than `concurrency + emergency` tasks are in flight; emergency tasks count against `concurrency`, so no ordinary task starts until the total is back under `concurrency`. With `0`, urgent tasks only go to the front of the queue. Whether the daily budget cap stops emergency launches is `[budget] emergency_overflow`. `cloche status` shows use in the Slots line: `Slots: 6/5 busy · 1/1 emergency · 0 queued`. |
| `stagger_seconds` | `1.0` | Delay (seconds) between consecutive run launches. |
| `dedup_seconds` | `0` | Window (seconds) to suppress re-assigning the same task ID. |
| `stop_on_error` | `false` | Halt the orchestration loop on the first unrecovered error. |
| `max_consecutive_failures` | `3` | Stop the loop after this many consecutive failed runs. Run `cloche loop` to restart. |

### `[budget]`

The daemon-wide daily usage cap. It lives in the **global** daemon config
(`~/.config/cloche/config`), not in a project's `config.toml`: one cap for the whole
daemon, not per project. Disabled unless `usage_percent_per_day` is set.

```toml
# ~/.config/cloche/config
[budget]
usage_percent_per_day = 10
grace = "30m"
emergency_overflow = false
```

| Key | Default | Description |
|-----|---------|-------------|
| `usage_percent_per_day` | `0` (no cap) | Share of the subscription's **weekly** usage allowance that may be used per day, in percent. `20` is used up in 5 days, `14` (1/7) runs out just as the allowance resets, `10` leaves headroom. Resolution is about 1%, so caps below 1 aren't meaningful. |
| `grace` | `"30m"` | Duration string. How long runs already in flight may continue once the cap is hit, before they are parked. |
| `emergency_overflow` | `false` | `true` lets emergency tasks launch past the cap; `false` stops them like everything else. Only applies when `[orchestration] emergency` is above 0, and only to emergency slots: urgent tasks launch past the cap while a slot is free; nothing else does. |

**How usage is measured.** The daemon reads the "Current week" percentages
printed by `claude -p "/usage"` (a few seconds, no model call, no tokens; see
`docs/plans/spikes/2026-11-usage-allowance.md`) every two minutes, and takes the
fullest window (a per-model window can run out before the all-models one). Launch
decisions and `cloche status` use the last reading, so the gate can lag by up to two
minutes. "Used today" is that
percentage minus the reading at the start of the local day (persisted in
`~/.config/cloche/budget.json`, so a daemon restart keeps it). When the weekly window
resets mid-day the baseline restarts at zero. Because the figure comes from the
account, interactive Claude Code sessions count too. Because the allowance is readable,
there are no token-estimate settings (weekly allowance size, per-model weights). This
covers the Claude allowance only.

**When the cap is hit:**

- **No new runs launch**: loop tasks (and any other daemon-launched work) wait.
  Launching **resumes on its own** when usage is back under the cap, which happens when
  the local day rolls over (the baseline resets) or the weekly window resets.
- **`cloche run` by hand still works**, with a `warning:` on stderr.
- **Runs in flight get `grace` to finish.** After that they are parked (runs waiting
  on a poll step spend nothing and are left alone), with the same
  state change as `cloche loop stop --hard` (state `parked`): the loop attempt's engine
  is cancelled and its containers stopped, and the step that was interrupted is
  recorded. Continue a parked run with `cloche resume <run-or-task-id>`; it restarts
  from the interrupted step as a new attempt, and the parked run is marked cancelled.
  If usage drops back under the cap before `grace` ends, nothing is parked.
- **It shows up**: a `Budget:` line and a `budget` "Needs you" item in `cloche status`.
  The item stays, naming the parked runs, until each is resumed.

If the usage can't be read (e.g. the output format changed), nothing is blocked: the
cap is not enforced. The failure is logged, shown in the `Budget:` line, and raised as
a `budget` "Needs you" item. The per-window (5-hour) cap and
per-project caps are not implemented.

### `[agents.codex]`

Per-agent config for the Codex agent. See [How to set up Codex](agent-setup-codex.md) for full details.

| Key | Default | Description |
|-----|---------|-------------|
| `usage_command` | _(unset)_ | Shell command run after each Codex step to capture token usage. Output must be JSON: `{"input_tokens": N, "output_tokens": N}`. |

### `[help]` (removed)

The help channel (the in-container ask command and its MCP tool, the thread commands and
dashboard panel, Slack delivery, parking a run on a thread) is gone; questions go through
ask steps. A leftover `[help]` section (including `[[help.channel]]`) in the daemon or
project config is ignored: the daemon logs a warning naming the file and starts normally.

**Upgrading.** A run an older version had parked on a help thread cannot be resumed.
At startup the daemon fails it with a message saying to use an ask step (and releases
its task claim like any other failed run). Threads the old version stored stay in the
database, unread; `cloche project purge` still deletes a project's rows. Runs parked by
the daily budget (or `cloche loop stop --hard`) are not touched, and `cloche resume`
works as before.

### `[network]`

| Key | Default | Description |
|-----|---------|-------------|
| `record_domains` | `false` | Record the host names the project's containers ask to reach: DNS lookups of an unrestricted container (through a DNS forwarder sidecar) and the allowed and refused hosts of a restricted one. |

Off by default; with it off nothing is recorded and containers start exactly as without the
feature. Because `.cloche/config.toml` is merged with your own
`~/.config/cloche/<basename>-<hash>/config.toml` ([user override](#user-specific-overrides)),
you can turn it on for yourself without committing
it for the team. It takes effect at once for every run of the project. View the list with
`cloche network domains` or the project page's "Domains requested"; it is for building a
`network_allow`, not for enforcement. It records lookups, so it misses bare IP addresses and
DNS over HTTPS, and a lookup is not proof that a connection was made. See
[SAFETY.md](SAFETY.md#recording-domains).

### `[mail]`

Each project has a general mailbox, created by `cloche init` (agent mail). It is
named after the repository (the last element of the `origin` URL, or the
directory name when there is no origin), unless `name` is set. A user override
file can change it.

| Key | Default | Description |
|-----|---------|-------------|
| `name` | _(repository name)_ | Name of the project's mailbox. |

Two projects, or two checkouts of one repository, may share a mailbox; nothing is
refused. `cloche validate` prints a warning when the project's mailbox is also
another registered project's. If the daemon is down, `cloche init` skips creating
the mailbox and says so; run it again once the daemon is up.
When the mailbox already exists, `cloche init` says it is sharing it only if it is a
general mailbox with that name. If the address `@name` is held by a differently named
mailbox, if a mailbox of another type (such as Q&A) has the name, or if the lookup
fails, it prints a warning instead; init still completes.

### `[git]`

Identity used for cloche-authored git commits: the extraction commit made when
results are pulled out of a container, and the scaffolded rebase/merge scripts
that run on the host. Per-project values override the same keys in the global
config at `~/.config/cloche/config`. When both are unset, commits attribute to
`cloche <cloche@local>`.

Use a distinct identity (for example a dedicated GitHub bot account or a
`users.noreply.github.com` email) to keep agent-authored commits separable from
your own and to let GitHub treat agent PRs as reviewable by you.

| Key | Default | Description |
|-----|---------|-------------|
| `name` | _(unset)_ | `GIT_AUTHOR_NAME` / `GIT_COMMITTER_NAME` for cloche-authored commits. When unset, the runtime falls back to `cloche`. |
| `email` | _(unset)_ | `GIT_AUTHOR_EMAIL` / `GIT_COMMITTER_EMAIL` for cloche-authored commits. When unset, the runtime falls back to `cloche@local`. |
| `ssh_key` | _(unset)_ | Path to a private key used for `git push` in workflow scripts. `~` is expanded. |

Host scripts receive the resolved identity and push credentials as env vars:

| Env var | When set | Meaning |
|---------|----------|---------|
| `CLOCHE_GIT_AUTHOR_NAME` | `[git] name` is configured | Pass to `GIT_AUTHOR_NAME` / `GIT_COMMITTER_NAME` when making commits. |
| `CLOCHE_GIT_AUTHOR_EMAIL` | `[git] email` is configured | Pass to `GIT_AUTHOR_EMAIL` / `GIT_COMMITTER_EMAIL` when making commits. |
| `CLOCHE_GIT_SSH_COMMAND` | `[git] ssh_key` is configured | Pre-composed `ssh -i <key> -o IdentitiesOnly=yes`. Workflow scripts that push should do `GIT_SSH_COMMAND="$CLOCHE_GIT_SSH_COMMAND" git push …`. |

The convention: any workflow script that commits or pushes on the bot's behalf
should honor these env vars with a local fallback (so it still works when
nothing is configured). The `merge` module's scripts follow this pattern.

### `[attention]`

Controls the thresholds used to derive the "Needs you" set shown by `cloche status`
(see above), the `/api/projects` and `/api/projects/{slug}/attention` dashboard endpoints,
and the daemon's `GetAttention` RPC.
See `internal/attention` for the derivation logic.

Per-project thresholds go in a project's `.cloche/config.toml`:

| Key | Default | Description |
|-----|---------|-------------|
| `repeat_failure_threshold` | `3` | Consecutive failed attempts for a task (or failed runs for a built-in workflow, within `builtin_failure_window`) before it's flagged. |
| `long_poll_threshold` | `"2h"` | Duration string (e.g. `"2h"`, `"90m"`); a poll step waiting longer than this is flagged. |
| `builtin_failure_window` | `"24h"` | Duration string bounding how far back built-in workflow runs are considered for the repeated-failure check. |

All of the above endpoints and the RPC answer from a per-project cache the daemon
refreshes in the background (see `internal/attention.Cache`) rather than running each
project's tracker on every request — a project that hasn't been refreshed yet reports
an empty set with `computed_at` unset rather than blocking. The cache itself recomputes
on a timer (plus immediately after a run reaches a terminal state), configured daemon-wide in `~/.config/cloche/config` (not a per-project file):

| Key | Default | Description |
|-----|---------|-------------|
| `refresh_interval` | `"60s"` | Duration string; how often every registered project's attention set is recomputed. |
| `max_parallel_refresh` | `4` | How many projects refresh concurrently, so one slow tracker script can't delay the rest. |

### `[[repositories]]`

Declares the source-code repositories available to the project. Each entry is a
TOML array-of-tables item:

```toml
[[repositories]]
name = "backend"
path = "./repos/backend"

[[repositories]]
name = "frontend"
path = "./repos/frontend"
```

| Key | Default | Description |
|-----|---------|-------------|
| `name` | _(required)_ | Identifier used to select this repository: a task's `repos` field or `cloche run --repos`. |
| `path` | _(required)_ | Path relative to the project root. |
| `depends_on` | `[]` | Repositories this one needs. A run selecting it also gets them, transitively, in its containers, without result branches unless they're also selected. Unknown names and cycles are errors. |
| `shared` | `[]` | Repo-relative paths (root build manifests, lockfiles, workspace files) every [component](#components) of this repository gets. Absolute paths and `..` are errors. Ignored for a run that selects the whole repository. |
| `url` | _(unset)_ | Remote URL (informational; not used by the runtime). |

Repositories appear in `cloche project` output and in `cloche project repos list`.

A `[[repositories]]` entry must be a git checkout of its own. A path that is only a plain
subdirectory of another git repository is a config error (`cloche validate`, `cloche doctor`)
that points at `[[components]]`.

### The trimmed wrapper root

When a run's containers don't get the project root repository (the run's repo list leaves
it out, or the root isn't in `[[repositories]]` at all, and no listed repository
`depends_on` it), they still get a trimmed copy of it: `.cloche/`, `.claude/`, `AGENTS.md`,
`CLAUDE.md` and, because the checkout is cone-mode, every root-level tracked file
(`.gitignore`, `README.md` and so on). The root's other directories, and their blobs, are
left out. The nested repositories the run copies are delivered separately.

What happens to an edit in that trimmed root depends on how the container run started:

- **Host-dispatched runs** (a host workflow step starts the container workflow) never
  extract an unselected root, so no branch can hold an edit to any of its files, including
  those under `.cloche/` and `.claude/`. The step fails instead of dropping it, with an
  error naming the changed paths (CLOCHE-Q367). The check covers uncommitted changes and
  commits made in the container since the seeded base. If the container's changes can't be
  listed, the step fails too rather than passing unchecked. Edits are not expected outside
  the selected repos. Files the daemon itself creates, under `.cloche/output` and
  `.cloche/runs`, are not counted, even when the project's `.gitignore` doesn't ignore
  them; other `.cloche/` paths still are.
- **Direct runs** (`cloche run` of a container workflow) publish the project root's
  `cloche/<run-id>` branch whether or not the root is listed. An edit to one of these files
  lands there, with no landable-set check.

Agents aren't expected to edit the root unless it's selected. If a task has to change it,
configure it as a repository (`path = "."`) and include it in the task's `repos`.

### `[[components]]`

A component is a named subset of one repository, for a monorepo where a task needs only
part of the tree:

```toml
[[repositories]]
name   = "mono"
path   = "./repos/mono"
shared = ["go.mod", "go.sum"]

[[components]]
name       = "billing"
repo       = "mono"
paths      = ["services/billing"]
depends_on = ["money-lib"]

[[components]]
name  = "money-lib"
repo  = "mono"
paths = ["libs/money"]
```

| Key | Default | Description |
|-----|---------|-------------|
| `name` | _(required)_ | Selects the component in a task's `repos`, `cloche run --repos` or a [step's `repos`](workflows.md#step-level-repos). Component and repository names share one namespace; a clash is an error. |
| `repo` | _(required)_ | The `[[repositories]]` entry the component belongs to. It must sit inside the project root. |
| `paths` | _(required)_ | Files or directories, relative to the repository, without `..`. Each must exist at the base commit. |
| `depends_on` | `[]` | Other components of the same repository, resolved transitively. Unknown names, cycles and components of another repository are errors. |

Selecting a component records a **path set** on the attempt: the component's paths, those
of its transitive `depends_on` components, and the repository's `shared` paths. The set is
fixed when the attempt is created, and a resumed attempt keeps it even if the config
changes. Selecting the repository itself, or the repository and one of its components,
means the whole tree, and no path set is recorded. An unknown name fails before a
container starts; a component path missing at the base commit fails the step that
dispatches the container, naming the path.

Component `depends_on` is not repository `depends_on`. A component pulled in by
`depends_on` is part of the repository's one result branch, and edits to it land. A
repository pulled in by `depends_on` is only copied as context and gets no result branch.

The path set also limits what the run may change. A result that adds, modifies or deletes
anything outside it is not published, the run or dispatching step fails naming every such
path, and the container is kept (see
[what a subset run may land](workflows.md#repository-declarations)).

`cloche validate` and `cloche doctor` report: an unknown component `repo`, a
component/repository name clash, an absolute or `..` path, a path missing at HEAD, unknown,
cyclic or cross-repository `depends_on`, and a component of a repository outside the
project root.

**Delivery.** A repository with a path set is seeded through a filtered pack: the container
gets the real base commit (`HEAD` is a commit the host has) and all of its trees, but only
the blobs of the path set plus the repository's root files, in a cone-mode sparse
checkout. `git status` is clean, `git ls-files` still lists the paths outside the set
(so "excluded" is distinguishable from "does not exist"), and they are absent from the tree
and the object store. A repository without a path set is pushed whole. A file path in a
component (rather than a directory) brings in its whole parent directory.

**Root files.** Cone-mode checkout always holds the files directly in a repository's root,
so a components run gets every root-level tracked file of that repository (`README.md`,
`.gitignore`, lockfiles and so on) whatever `shared` lists. Directories outside the path
set, and their blobs, are left out. Holding a root file does not make it landable:
editing or deleting a root file outside the landable set fails the run, naming the file.
A root file listed in `shared` (or in a selected component's `paths`) is in the set, so the
edit lands. When the monorepo is the project root, `CLAUDE.md` and `AGENTS.md` land too.

The check happens when the repository's result is extracted. A direct `cloche run` of a
container workflow without a [base branch](#task-base-branch) extracts only the project
root, so for a monorepo nested under it nothing is checked and no edit to it is published.

The agent is told what it has: `CLOCHE_REPOS` lists the selected component names (and any
other repositories), `CLOCHE_SUBSET_PATHS` lists the paths present, relative to their repository (prefixed `<repo>:` when more than one repository is narrowed)
(comma-separated, `{{ $subset_paths }}` in prompts), and agent prompts of such a run get
a preamble telling the agent to end the step in `fail` naming the path or component it
needs, never to recreate or vendor files from outside the set, and not to run
`git sparse-checkout add`. `CLOCHE_SUBSET_PATHS` is unset, and the preamble absent, when
no repository is narrowed.

A run's console repo sub-tab (see [Repo sub-tabs](web-dashboard.md#repo-sub-tabs)) is
decided by `internal/domain.ResolveRunRepositories`, which unions whichever of these
signals apply, in order: (a) the workflow declared exactly one `repos` entry; (b) the
run's `project_dir` is itself one of these `path` values — the "`cloche run` invoked
from inside a sub-repo" case, folded back into the parent project; (c) a step's
`repository` config key, or a repo a container sub-workflow actually extracted results
into; (d) the workflow declares more than one `repos` entry, in which case it's
attributed to all of them. A run can therefore belong to more than one repo's sub-tab.
A selected component counts as its repository; components get no sub-tabs of their own.
A run matching none of these is "unattributed": it appears only under "all repos" and is
counted separately there rather than silently vanishing from every repo tab.

## `cloched` Flags

| Flag | Default | Description |
|------|---------|-------------|
| `--debug-addr <addr>` | _(unset)_ | Enable the pprof + state debug HTTP server on this address (e.g. `localhost:7778`). Also settable via `CLOCHE_DEBUG` env var or `[daemon] debug` in the global config. |

## Environment Variable Reference

### Daemon Configuration

| Variable | Default | Description |
|----------|---------|-------------|
| `CLOCHE_ADDR` | `0.0.0.0:50051` | gRPC listen address |
| `CLOCHE_DB` | `~/.config/cloche/cloche.db` | SQLite database path |
| `CLOCHE_RUNTIME` | `docker` | `docker` or `local`. The `local` runtime launches `cloche-agent` as a subprocess instead of a Docker container, which avoids Docker for fast dev iteration. **Limitations:** `Attach` is unimplemented (returns an error), `Logs` returns empty output, and `Remove` is a no-op. The console command and log streaming from active runs do not work in local mode. Set `CLOCHE_AGENT_PATH` to point at the `cloche-agent` binary when using this mode. |
| `CLOCHE_IMAGE` | `cloche-agent:latest` | Default Docker image |
| `CLOCHE_HTTP` | `localhost:8080` (via global config) | HTTP address for web dashboard. Not started unless set. |
| `CLOCHE_AGENT_PATH` | _(auto)_ | Path to `cloche-agent` binary (local runtime) |
| `ANTHROPIC_API_KEY` | _(unset)_ | Passed into Docker containers |
| `CLOCHE_EXTRA_MOUNTS` | _(unset)_ | Extra bind mounts (comma-separated `host:container`) |
| `CLOCHE_EXTRA_ENV` | _(unset)_ | Extra env vars (comma-separated `KEY=VALUE`) |
| `CLOCHE_DEBUG` | _(unset)_ | Enable the pprof debug HTTP server on this address (e.g. `localhost:7778`). Equivalent to `--debug-addr`. |

### Client Configuration

| Variable | Default | Description |
|----------|---------|-------------|
| `CLOCHE_ADDR` | `0.0.0.0:50051` | Daemon gRPC address |
| `CLOCHE_HTTP` | _(unset)_ | Daemon HTTP address. Only `cloche tasks*` falls back to `localhost:8080` when unset; other commands (e.g. `cloche health`) need it set. |

### Host Step Runtime Variables

Set by the daemon for each host step script invocation.

| Variable | Description |
|----------|-------------|
| `CLOCHE_PROJECT_DIR` | Absolute path to the project directory on the host. |
| `CLOCHE_RUN_ID` | The run ID for this workflow execution. |
| `CLOCHE_PREV_OUTPUT` | Path to the output file from the immediately preceding step. |
| `CLOCHE_TASK_ID` | Task ID assigned by the daemon (set for the `main` phase). |
| `CLOCHE_ATTEMPT_ID` | Attempt identifier for this run. |
| `CLOCHE_GIT_AUTHOR_NAME` | Git author/committer name (set when `[git] name` is configured). |
| `CLOCHE_GIT_AUTHOR_EMAIL` | Git author/committer email (set when `[git] email` is configured). |
| `CLOCHE_GIT_SSH_COMMAND` | Pre-composed `ssh -i <key> -o IdentitiesOnly=yes` (set when `[git] ssh_key` is configured). Use as `GIT_SSH_COMMAND="$CLOCHE_GIT_SSH_COMMAND" git push …`. |

### Container Runtime Variables

Injected into the container by the daemon at startup.

| Variable | Description |
|----------|-------------|
| `CLOCHE_RUN_ID` | The run ID for this workflow execution. |
| `CLOCHE_TASK_ID` | Task ID assigned by the daemon. Set when the container run is associated with a task. |
| `CLOCHE_ATTEMPT_ID` | Attempt identifier for this container run. Used for unique container naming. |
| `CLOCHE_PROJECT_DIR` | Working directory inside the container (`/workspace`). |
| `CLOCHE_AGENT_COMMAND` | Overrides the default agent command inside the container. |
| `CLOCHE_ADDR` | Daemon gRPC TCP address (e.g. `host.docker.internal:50051`). Used by `clo get`/`clo set` inside the container. |
| `ANTHROPIC_API_KEY` | Passed through from the host environment if set. |

## Dockerfile Requirements

The container image must have:
- `cloche-agent` binary at `/usr/local/bin/cloche-agent`
- `clo` binary at `/usr/local/bin/clo`
- `git` installed
- An `agent` user (cloche wraps commands with `chown` + `su agent`)
- `/workspace` as the working directory
- Your project's build dependencies and the agent binary (e.g. `claude`)

## Build Commands

```
make build          # Build cloche, cloched, cloche-agent, clo to bin/
make test           # Run all tests
make test-short     # Run tests (skip slow ones)
make lint           # Run go vet
make proto          # Regenerate gRPC code from protobuf
make docker-build   # Build the cloche-agent Docker image
make install        # Build, install to ~/.local/bin/, restart daemon
make clean          # Remove bin/
```

The `TestDockerRuntime_*` tests are skipped, not failed, without a Docker
daemon or their image. Run `make docker-base` first to build `cloche-base:latest`. The BDD scenario that runs all of `go test ./...` from inside the
`features` package is skipped unless `CLOCHE_TEST_WHOLE_SUITE=1`.
