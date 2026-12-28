# Modules

A module is a shareable, swappable package of workflows, scripts and prompts. A workflow
call names a *slot* (`workflow_name = "claim-task"`), and a `bind` decides which
workflow fills it, or names a module's workflow directly (`workflow_name = "slack::ask"`,
see [Calling a module directly](#calling-a-module-directly)). Design: [`docs/plans/2026-10-13-modules-design.md`](plans/2026-10-13-modules-design.md).

## Module layout

```
.cloche/modules/github-tasks/
├── module.toml
├── README.md             # required
├── tasks.cloche          # workflows, including the exported ones
├── scripts/
└── prompts/
```

### `module.toml`

```toml
name        = "github-tasks"
description = "Task tracker backed by GitHub Issues (gh)"
interface   = "tasks"               # the interface the module implements (optional)
exports     = ["list-tasks", "claim-task", "close-task", "release-task", "create-task", "update-task"]  # callable from outside
requires    = ["gh", "jq"]          # host binaries; `cloche validate` and `cloche doctor` check them
credentials = ["GH_TOKEN"]          # secrets expected in the credentials mechanism (warning if unset)
uses        = []                    # slots the module calls but does not provide
```

Workflows not listed in `exports` are private. Module workflows are reachable only
through a bind or a `module::workflow` reference; they never collide with project
workflow names. An export may not take the name of a built-in workflow (`handle-notification`, ...): `cloche validate` fails. Project workflows may still
override built-ins.

### README sections

Every module has a `README.md` with these sections: **Provides** (exported workflows and
their contracts), **Inputs and configuration**, **Prerequisites** (host binaries and
what the container image needs) and **Credentials**. `cloche module add` prints the
Prerequisites section. Cloche never installs a module's prerequisites.

### Paths

`file("prompts/x.md")` in a module `.cloche` file resolves against the module root. Every
`run`, `skip` and `poll` command of a module workflow gets `CLOCHE_MODULE_DIR` (host path
on the host, the `/workspace/...` path in a container) and the
[settings of the bind](#bind-settings) that selected it, so scripts call
`"$CLOCHE_MODULE_DIR/scripts/x.sh"`. A container workflow can call a module workflow that
[waits at a poll step](workflows.md#waiting-inside-a-called-workflow). Time spent waiting
there does not count against the `timeout` of any enclosing `workflow_name` step.

## Loaded and ignored modules

Installing a module (`.cloche/modules/<name>/`, or a `path:` entry in `modules.lock`) does
not by itself make it usable. A module is **loaded** when it is installed and either

- `.cloche/project.cloche` has a `module <name> { }` block for it, or
- it is the target of a `bind` in any scope of the project, or of another loaded module.

```
# .cloche/project.cloche
bind qa = saga { env.SAGA_PROJECT = "cloche" }   # loads saga
module slack   { env.SLACK_CHANNEL = "#cloche" } # loads slack, binds nothing
module audit   { }                               # may be empty
```

Every other installed module is **ignored**: it cannot be referenced, and `cloche validate`
and `cloche doctor` do not check its binaries, credentials, README or exports. (Its
`module.toml` and `.cloche` files must still parse.) A `"m::w"` step does not load `m`:

```
workflow "dev" step "ask": module "slack" is not loaded: add `module slack { }` to .cloche/project.cloche
```

A `module` block is allowed only at the top level of `.cloche/project.cloche`, once per
module, and holds only literal `env.NAME = "value"` settings. A block naming a module that
is not installed is an error, and a block that sets a listed credential draws the same
warning as a bind.

Block settings reach every run of the module's workflows that a step or the daemon calls,
whether by `"m::w"` or through a bind. See [Env settings](#env-settings).

### Upgrading

**Breaking:** earlier versions loaded every installed module.

| If a project has… | Change it to… |
|---|---|
| A module used without a bind (`workflow_name = "m::w"`) | Add `module m { }` to `.cloche/project.cloche` |

## Contracts

```
workflow close-task {
  contract {
    kv:  task_id          # required KV key
    env: GH_TOKEN         # required env var
    out: some_key         # KV key written when the workflow ends in done
  }
  ...
}
```

`contract` is optional. Results are always `success` (reached `done`) and `fail`
(reached `abort`). Inputs are checked before the child starts and `out:` keys when it
ends in `done`; `cloche validate` checks compatibility statically.

## Calling a module directly

```
step review-ask { workflow_name = "ask"        results = [success, fail] }  # bound module
step slack-ask  { workflow_name = "slack::ask" results = [success, fail] }  # that module
```

`"m::w"` is export `w` of [loaded](#loaded-and-ignored-modules) module `m`, from host and container workflows alike.
No bind, `bind!` included, affects which workflow runs; a `project.cloche` bind pointing `w`
at `m` still supplies its [env settings](#env-settings). Inside
module `m`, `m::w` may also name a private workflow. Both halves must be names, with
exactly one `::`; a single `:` is an error. Contract, `with` and result-wiring checks apply
as they do to a bare name.

The child run id takes the workflow part only (`<attempt>-ask`, not `<attempt>-slack::ask`),
because `:` separates the parts of composite ids. As with any sub-workflow, the inner steps
are recorded and logged on the calling run.

A bare name resolves to the winning bind, then a project workflow, then a built-in. A
module that is not bound is never picked: if only a loaded module exports the name,
`validate` says to bind it or write `module::workflow`.

## `with`

A `workflow_name` step can remap inputs and outputs:

```
step review {
  workflow_name = "code-review"
  with {
    task_id       from ticket_id          # child kv task_id <- caller kv ticket_id
    env.MODEL     = "opus"                # literal into an env var
    feedback_path from out.review_path    # caller kv <- child's output
  }
  results = [success, fail]
}
```

## Binds

```
bind code-review = ruby-review      # one bind
bind {                              # several
  list-tasks = beads-tasks
}
bind! lint = standardrb-lint        # forced: beats every bind beneath it
```

The right-hand side is a module name (its export named after the slot), `module::workflow`
(the older `module:workflow` means the same), or a project workflow. Scope depends on position: top level of `.cloche/project.cloche`
is the project root (and the only scope the daemon's phases use), top level of another
file covers that file's workflows, inside `workflow { }` covers that workflow, inside
`step { }` covers that call. Binds are dynamic: the innermost bind wins across nested
calls, except `bind!`. An unbound slot falls back to a project workflow, then a built-in.

### Interfaces

A module names the interface it implements with `interface = "<name>"` in `module.toml`.
Its `exports` are that interface's workflows, and each workflow's `contract` is its
signature. `bind <interface> = <module>` binds every export of the module:

```
bind qa = saga             # ask, ask-async, await-answer, read-answer
bind tasks = beads-tasks   # list-tasks, claim-task, close-task, release-task, create-task, update-task
```

The engine has no list of interfaces: any name works, and the shipped modules declare `qa`
(`saga`), `tasks` (`beads-tasks`, `github-tasks`) and `merge` (`merge`). The daemon still
calls its phases by name (`list-tasks`, `claim-task`, ...).

- The module must declare the interface. Binding it to a module that does not is an error:
  `validate` fails, and so does a call that nothing else provides. A copy vendored before
  `interface` existed has no such line: update it (`cloche module update <name>` for a
  module added from git; otherwise replace the copy or add the line).
- An interface bind covers only what the module exports; other names resolve as if the bind
  were not there. Its target is a bare module name.
- No workflow may be named like an interface that a [loaded module](#loaded-and-ignored-modules)
  declares. Ignored modules reserve nothing.
- A per-slot bind in the same scope beats an interface bind.

Two interface binds in one scope that point at different modules providing the called slot
are ambiguous: `validate` fails, and the call fails at run time, until the step writes
`module::workflow` or a per-slot or inner-scope bind chooses. In `project.cloche` this also
stops the daemon from calling that phase by name; `validate` warns, and a per-slot bind
fixes it.

### Compatibility between providers

`cloche validate` compares the [loaded](#loaded-and-ignored-modules) modules that declare the
same interface. The first bound implementation **defines** it: the first interface bind in
`project.cloche`, else the first in the other `.cloche` files by file name (within a file,
top-level binds before workflow and step binds, which go by workflow and step name). An
interface that no project file binds has no definition and is not compared.

Another provider is compatible when, for every workflow of the definition, it exports it,
requires no extra `kv:` (keys every run is seeded with, such as `task_id`, do not count) and
writes every `out:`. `env:` is provider configuration and is not compared. A workflow with no
`contract` requires and writes nothing.

| Provider | Incompatible with | Result |
|---|---|---|
| Loaded, not bound or referenced | the definition | warning |
| Bound or referenced by `::` | the calls that reach it (missing export, unsupplied `kv:`, unwritten `out.` key) | error |
| Bound or referenced, calls all satisfied | the definition only | warning |

```
WARNING: module "slack": differs from interface "qa" as defined by module "saga": does not export "read-answer"
workflow "dev" step "read": bind qa = slack: module "slack" does not export "read-answer"
```

The second line is the error for a workflow that binds `qa = slack` and calls `read-answer`:
at run time the call would pass over `slack` to whatever else provides the name. A per-slot
bind (`bind read-answer = saga`) states that choice and clears the error. Calls are checked
against the binds written in their step, workflow, file and `project.cloche`, not against a
caller's. An unsupplied `kv:` that an upstream script step might write stays a warning.

### Env settings

A bind and a [`module` block](#loaded-and-ignored-modules) may carry literal environment
settings:

```
bind qa = saga { env.SAGA_PROJECT = "cloche" }
module saga    { env.SAGA_JUDGE = "off" }
```

A `module` block also accepts `description = "..."` (a quoted string, once). It documents the
module and is shown by `cloche module list`.

A call of a module workflow sees, lowest to highest:

1. the daemon's environment
2. the env of an enclosing call
3. the module's `module` block
4. bind settings
5. the step's own `with` block

Because the block ranks above an enclosing call, a nested call into the same module gets
the block's value again, not the one the outer call passed.

Which bind settings apply:

- **A bare name** (`"ask"`): those of the bind that wins resolution, so an inner-scope
  bind's settings replace an outer one's. An interface bind's settings apply to every export
  of the module.
- **`"m::w"`**: those of a `project.cloche` bind that points `w`, or an interface covering it, at `m`
  (a per-slot bind beats the interface bind). So `"saga::ask"` and a bare `"ask"` bound to
  saga behave alike. Binds in other scopes, and binds to other modules, add nothing.

The same applies to the phases the daemon calls by name, and to `cloche run <name>` when a
`project.cloche` bind redirects a project host workflow of that name.
Block and bind settings satisfy a contract `env:` requirement, both at run time and in
`cloche validate`.

In a container workflow these variables, like `with` env, reach `run` steps only; agent
steps, `poll` steps and `skip` commands do not see them.

> **Credentials:** these settings are literal text in a checked-in `.cloche` file. Do not
> put secrets there; `cloche validate` warns when a bind or block sets a variable the
> module lists as a credential. Keep credentials in the daemon's environment.

## Task trackers (standard contract)

The daemon's orchestration loop resolves these phases through `project.cloche`:

| Workflow | `kv:` | `out:` | Notes |
|---|---|---|---|
| `list-tasks` | — | `tasks_path` | File of task JSONL. A task's optional `repos` field names the repositories (or `[[components]]` of one) its containers need; optional `priority` (0 = most urgent) and `labels` let the daemon spot urgent tasks (priority `0` or an `urgent` label) for `[orchestration] emergency` slots. An optional `base_branch` field or a `base:<branch>` label sets the task's [base branch](USAGE.md#task-base-branch). `beads-tasks` and `github-tasks` pass `labels` through (`beads-tasks` also sets `base_branch` when there is exactly one `base:` label) but don't set `repos`; a project that wants it wraps or replaces `list-tasks`. A component task's container holds only the component's paths (`CLOCHE_SUBSET_PATHS`, `{{ $subset_paths }}`); an agent that needs another path ends its step in `fail` naming it. |
| `claim-task` | `task_id` | `task_title`, `task_body_path` | Runs before `main`. Lost claim: end in `fail` with `claim_status = unavailable`; the daemon skips the task for the dedup window. |
| `close-task` | `task_id` | — | Also the dashboard's "Close in tracker". |
| `release-task` | `task_id` | — | Also the dashboard's release action, and run at daemon startup for tasks whose loop runs the restart orphaned. |
| `create-task` | `title` | `new_task_id` | Optional `kv:` inputs: `body`, `priority` (0–4, 0 most urgent), `labels` (comma-separated; priority `0` adds the `urgent` label), `signal_source`, `signal_key`. A source+key is stored on the task (a `signal:<source>:<hash>` label) so `update-task` can find it again. Writes the new task's id as `new_task_id`. |
| `update-task` | `action` | `task_found` | `action = update`: needs `target_task_id`; optional `comment`, `priority`, `add_labels`, `remove_labels`. `action = find`: needs `signal_source` and `signal_key`; writes `task_found` (`true`/`false`) and, when found, the open task's `found_task_id`, so a repeat signal attaches instead of creating. `action = get`: needs `target_task_id`; read-only; writes `task_found` and, when found, `task_labels` (comma-separated) and `task_status`. |

`create-task` and `update-task` are for callers outside the loop (signal handling).
(These key names avoid `task_id`, which the host executor seeds with the phase's own name.) They are run on demand through the daemon: `cloche tasks create`, `cloche tasks update`
and `cloche tasks find` (HTTP API `POST /api/projects/{name}/tasks/create|update`, which needs the project's
signal token as a bearer token; the CLI reads it from `~/.config/cloche/signal-tokens/`). A `signal_source` input that isn't 1–128 characters of letters, digits, `.`, `_` or `-` is rejected with `400`.

`main` stays project-owned and reads `task_title` / `task_body_path`. This repo ships two
implementations, `.cloche/modules/beads-tasks` and `.cloche/modules/github-tasks`.
Switching trackers is a `project.cloche` edit only:

```
bind {
  list-tasks   = github-tasks      # was beads-tasks
  claim-task   = github-tasks
  close-task   = github-tasks
  release-task = github-tasks
  create-task  = github-tasks
  update-task  = github-tasks
}
```

Transition fallbacks (removed in a future minor release): without `tasks_path` the
daemon parses `list-tasks` stdout; without a resolvable `claim-task` phase, `main` claims
the task itself.

## Asking questions: the Saga module's interface

Cloche itself does not know how to ask a question. The Saga module (`.cloche/modules/saga`)
and the [`mail` module](#asking-through-mail-the-mail-module)
each declare `interface = "qa"` with four workflows in its own `module.toml`, and
`bind qa = saga` fills them. A workflow calls them as ordinary sub-workflow steps:

```
step ask {
  workflow_name = "ask"
  results       = [success, fail]
}
```

| Slot | `kv:` | `out:` | Behavior |
|---|---|---|---|
| `ask` | `questions_file` | `question_ids`, `answers_path` | Posts the file, waits at a `poll` step until every question is answered, and writes the answers file. Ends `fail` on a refused file, a failed post, a failed check or a timeout, leaving the questions open. |
| `ask-async` | `questions_file` | `question_ids` | Posts and returns without waiting. |
| `await-answer` | `question_ids` | `questions_open` | **Non-blocking.** `question_ids` is one id per line; `questions_open` lists those with no answer (empty when all are answered). |
| `read-answer` | `question_ids` | `answers_path` | Writes the same answers file as `ask`. **Ends `fail` when any id is unanswered.** |

- **Question file:** JSON `{title, context, docs, questions: [{prompt, detail, options, docs, attach}], backend}`
  (`backend` is opaque to cloche), directly inside the calling run's `temp_file_dir`. One
  question is created per entry; `question_ids` is one id per line, in order. A backend
  refuses a bad file before posting anything: it needs a `title`, at least one question, a
  `prompt` in each, a `label` on every option, and no other keys. Both modules also accept `docs`
  (list of strings, on the batch or a question) and `attach` (on a question):
  existing regular files (no symlinks), as paths relative to the project. In the saga
  module `attach` is one string. In the mail module it is one string or a list of
  strings, so a question can carry several files; they must have distinct file names. A
  question file that should work with either backend keeps to one string.
- **Answers file:** `answers-<first id>.json` in `temp_file_dir`, a list in id order of
  `{id, prompt, selected, other, text, author}`. `selected` lists the chosen option labels
  (`[]` when unused), `other` and `text` are `""` when unused, and `author` is the
  backend's own author string. When a human and a judge both answered, it is the human's.
- **File safety:** a container can write the run directory. A backend copies the question
  file without following links and refuses anything but a regular file there, and writes
  the answers file outside the run directory, then renames it into place.

## Asking in Saga: the `saga` module

Bind it as `qa` and give it the Saga project:

```
bind qa = saga { env.SAGA_PROJECT = "cloche" }
```

Design: [`docs/plans/2026-12-06-module-workflows-design.md`](plans/2026-12-06-module-workflows-design.md) §4.
Its four workflows:

| Workflow | Notes |
|---|---|
| `ask` | One `saga ask -p $SAGA_PROJECT -f <feature> --file <file> --json` batch (feature: the file's `backend.feature`, else `$SAGA_FEATURE`), then a check every 60s for up to 72h. |
| `ask-async` | The same post, without the wait. |
| `await-answer` | One `saga show <id> --json` per id; open means no answer yet. |
| `read-answer` | The ruling in force, a human's preferred over an agent's (the latest if none is human's); deprecated answers are ignored. `author` is Saga's `human` or `agent`. |

**Bad files.** `ask` and `ask-async` fail, posting nothing, on a file that is not one JSON
object of the shape above with a title, at least one question, a prompt in each, a label on
every option and no other keys (`description` and `recommended` are allowed on an option).
YAML is refused.

**Judge.** `ask` and `ask-async` run a host agent step (`claude`) over the new questions
before they wait or return. Its prompt holds the judging rules (cite sources; never replace a
human answer; leave a question unanswered when unsure; state a false premise as the answer; leave
permission requests unanswered unless a prior ruling you can cite covers them) followed by the
module's judge guide file; it reads the ids with `cloche get question_ids`. It is a step of the calling run, so it shows in that run's usage
and the budget park treats it like any agent step. A judge that fails, times out or hits
its token limit never fails the ask. The judge reads question text an agent wrote; for
human-only questions switch it off with `env.SAGA_JUDGE = "off"` on the bind, the `module`
block or the step. 

**Restart.** A daemon restart fails a waiting run. `ask` records the ids it posted in
`.cloche/runs/saga-asked/`, keyed by task and a hash of the question file plus the content of every doc and attachment
it names. No container mounts that directory. A later attempt of the task that asks the
identical file with unchanged docs and attachments (also after a timeout) reuses the ids and
posts nothing. A second identical ask within one attempt, a reworded file, an edited doc or
attachment, and `ask-async` always post new questions. Runs with no task from a tracker
each get a task of their own, so they never share ids. To force a new post, change the file,
a doc or an attachment, or delete the directory.

Requires `saga` and `jq` on the host `PATH`, and `claude` for the judge. See the module README.

## Asking through mail: the `mail` module

`.cloche/modules/mail` implements the same `qa` interface over `cloche mail`, with the same `kv:` inputs and
`out:` outputs, so `bind qa = mail` and `bind qa = saga` are interchangeable. It has no judge: a workflow that
wants one adds an agent step before `ask`.

The questions go to a `qa` mailbox, named by an `env.` value on the bind, which a step's `with` may override
(as `env.SAGA_PROJECT` is for saga, which ignores this one):

```
bind qa = mail { env.QA_MAILBOX = "questions" }
```

```
cloche mail create questions --type qa
```

| Slot | Behavior |
|---|---|
| `ask` | Posts the question file as one message (with every file its questions `attach`; a question may attach one file or a list of them), then checks every 60s for up to 72h until every question is answered, and writes the answers file. |
| `ask-async` | Posts and returns without waiting. |
| `await-answer` | One non-blocking check; open means no answer yet. |
| `read-answer` | Writes the same answers file as `ask`; ends `fail` when any id is unanswered. |

When a step posts the batch, answering also delivers one message to that step's task address in the same thread, carrying every answer in the answers-file format (read it with `clo mail check --json`); the answers stay recorded once on the question message.

Question ids are `<message id>.<n>`. A person answers in the UI or with `cloche mail answer`. When `QA_MAILBOX` is
unset, or names a mailbox that does not exist or is not a `qa` mailbox, `ask` and `ask-async` fail before posting,
with an error naming the fix, and `cloche validate` reports it (the existence check needs the daemon; without it
validate warns). The module reads answers from the message delivered to the run's own task address (`cloche mail check --json`), so multi-line answers and labels containing `, ` read back exactly. A check consumes the message, so the module keeps each answer in `.cloche/runs/mail-answers/<task id>/`: later polls, the collect step and a later attempt of the same task still find it. The module stores every valid answer in a delivered batch before it reports a problem: a bad question id or a failed write is skipped with an error on stderr and the step then ends `fail`, and output of `cloche mail check` that cannot be parsed ends the step `fail` with an error. The daemon, not the module, refuses a mailbox that does not exist or is not a `qa` one, because a step may not list mailboxes. A question counts as answered when its answer has a selection, an `other` or a `text`; an empty answer leaves it open.

Requires `cloche` and `jq` on the host `PATH`. See the module README.

## The `merge` module

`.cloche/modules/merge` lands a finished run's result branch on the base branch and is
vendored by `cloche init` (this repo's own host workflow binds to it too). The base
branch is the run's [base branch](USAGE.md#task-base-branch), else each repository's
local `main`, else the branch checked out there. An older vendored copy differs; see
[updating it](USAGE.md#task-base-branch).

It declares `interface = "merge"`, so in a project that loads it no workflow may be named
`merge`.

```
bind {
  merge-result   = merge
  discard-result = merge
}
```

| Workflow | `kv:` | `out:` | Notes |
|---|---|---|---|
| `merge-result` | reads `child_branch`, or `child_repos` with `child_branch:<repo>` and `child_repo_path:<repo>`; optionally `run_base_branch` | `merged_sha` | Per repo: `git merge-tree --write-tree` (the run base pinned with `--merge-base` on git 2.40+), `git commit-tree` on the base tip. The base branch is `run_base_branch` (one name for every repo) or, without it, per repo: local `main`, else the checked-out branch. A checked-out base moves with `git merge --ff-only` in the repo; any other moves by `git update-ref` compare-and-swap, leaving the checkout alone. A base known only as `origin/<branch>` becomes a local branch (nothing is fetched or pushed); one that does not exist, or is checked out in another worktree, fails the step with nothing landed. One squashed commit per run; a moved base is recomputed and retried; the run branch is deleted on success. Multi-repo runs land in every extracted repo (`merged_sha` is comma-separated, plus `merged_sha:<repo>`). No worktree is created for a clean merge. `.gitworktrees/cloche/<suffix>` is removed if the daemon made one and never read. A tree that adds a symlink pointing outside the repository is refused (nothing lands). A conflict (`merge-tree` exits 1) lands nothing yet: the module creates the only worktree it ever makes, at `<repo>/.gitworktrees/merge/<suffix>` on the base tip, runs `git merge --squash <run branch>` there to leave the conflicts in files, publishes `worktree_path`, `base_branch` and `merge_conflict_repo`, and runs its `fix-merge` agent step (`prompts/fix-merge.md`, agent `claude`). `collect-fix` then checks the agent made one commit on the base with no conflict markers or unsafe symlinks, parks it under `refs/cloche/merge-fix/<branch>` and removes the worktree; `merge-result` re-runs and lands that commit as the one squashed commit. Every repo lands only once none conflicts, so a failed fix (worktree removed, base untouched, run branch kept) leaves all repos unchanged. |
| `discard-result` | same keys | — | Deletes the run branch, any daemon worktree, and any conflict worktree or parked resolution the module made. |

Neither declares a `kv:` contract: a multi-repo run publishes no bare `child_branch`.
Needs git 2.38 or newer on the host.

**Migrating a project's own scripts:** a scaffold `merge.py`, `cleanup.py` or `fix-merge.md`
can be deleted. Copy `.cloche/modules/merge` from a current cloche (`cloche module add <path>`
or copy the directory), add the `bind` above, and point the host workflow's merge step at
`workflow_name = "merge-result"` and its cleanup step at `discard-result`.

## CLI

```
cloche module add <git-url>[@ref] | <path>   # vendor into .cloche/modules/<name>/, record in modules.lock
cloche module list                           # adds a DESCRIPTION column when a module block has one
cloche module update <name>                  # shows the diff of scripts and prompts, asks first
cloche module remove <name>
cloche validate                              # parse, bind, contract, requires and lockfile-hash checks
```

Git modules are pinned to a commit in `.cloche/modules.lock` and committed. Local-path
modules are used in place. Nothing in a module runs at install or update time; review
the diff before merging, as for any agent output.

## Migrating from the daemon's worktree

Since the fetch-based extraction release (minor version bump; backward-incompatible for
scripts that read `.gitworktrees/cloche/<suffix>`) the daemon no longer creates a worktree.
The result of a container sub-workflow is the branch named by `child_branch`, a ref only.
Written so that an agent maintaining a project's scripts can apply it.

| Before | After |
|---|---|
| The daemon creates `.gitworktrees/cloche/<suffix>` at the start of a run and extracts into it | No worktree. The result is the branch named by `child_branch` |
| `child_branch`, `child_branch:<repo>`, `child_repo_path:<repo>`, `child_repos` | Unchanged |
| The branch has one commit per extraction | Unchanged on the branch; the `merge` module squashes on landing |
| `merge.py` / `merge-to-base.sh` rebase in the worktree; `cleanup.py` removes it | `merge-result` and `discard-result` slots of the `merge` module |
| `worktree_path` is set by `merge.py` before the rebase | Set by the `merge` module, and only on a conflict |
| Results are `docker cp`'d out of the container, and a mass deletion is refused unless an environment variable overrides it | Results are fetched with git; the guard and the variable are gone |
| `cloche extract <id> [--at <dir>]` creates a worktree | Creates only the branch; `--at` is rejected without `--no-git` |

What a project's scripts need:

| If a script… | Change it to… |
|---|---|
| Is an unmodified scaffold `merge.py`, `cleanup.py` or `fix-merge.md` | Delete it; run `cloche module add merge` and call `merge-result` / `discard-result` from the host workflow |
| Fails when the worktree directory is missing (`if not os.path.isdir(worktree_dir)`) | Remove the check; test for the branch instead (`git rev-parse --verify <branch>`) |
| Rebases or merges in the daemon's worktree | Use the `merge` module, or `git merge-tree --write-tree` |
| Runs tests, a review or a PR command inside the worktree | Create one first: `git worktree add --detach <dir> <child_branch>`, and remove it afterwards |
| Reads a file from the result | `git show <child_branch>:<path>` |
| Removes the daemon's worktree to save space | Delete the step |
| Relies on untracked or ignored files being in the container (assets, caches) | List them in `.clocheinclude` |
| Expects untracked files a container generated to appear on the host | Have the container step write them to `.cloche/runs/<run-id>/` and add a host step that copies them into place |
| Lists `.gitworktrees/` in `.gitignore` | Keep it if the project creates its own worktrees there; otherwise harmless |

Extraction also now refuses (and reports as Refused) symlinks that are absolute or escape
the tree and new submodule entries a container wrote, unless the base commit has the
identical entry.
