# Modules

A module is a shareable, swappable package of workflows, scripts and prompts. A workflow
call names a *slot* (`workflow_name = "claim-task"`), and a `bind` decides which
workflow fills it. Design: [`docs/plans/2026-10-13-modules-design.md`](plans/2026-10-13-modules-design.md).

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
exports     = ["list-tasks", "claim-task", "close-task", "release-task", "create-task", "update-task"]  # callable from outside
requires    = ["gh", "jq"]          # host binaries; `cloche validate` and `cloche doctor` check them
credentials = ["GH_TOKEN"]          # secrets expected in the credentials mechanism (warning if unset)
uses        = []                    # slots the module calls but does not provide
```

Workflows not listed in `exports` are private. Module workflows are reachable only
through a bind; they never collide with project workflow names.

### README sections

Every module has a `README.md` with these sections: **Provides** (exported workflows and
their contracts), **Inputs and configuration**, **Prerequisites** (host binaries and
what the container image needs) and **Credentials**. `cloche module add` prints the
Prerequisites section. Cloche never installs a module's prerequisites.

### Paths

`file("prompts/x.md")` in a module `.cloche` file resolves against the module root. Every
`run` command of a module workflow gets `CLOCHE_MODULE_DIR` (host path on the host, the
`/workspace/...` path in a container), so scripts call `"$CLOCHE_MODULE_DIR/scripts/x.sh"`.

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

The right-hand side is a module name (its export named after the slot), `module:workflow`,
or a project workflow. Scope depends on position: top level of `.cloche/project.cloche`
is the project root (and the only scope the daemon's phases use), top level of another
file covers that file's workflows, inside `workflow { }` covers that workflow, inside
`step { }` covers that call. Binds are dynamic: the innermost bind wins across nested
calls, except `bind!`. An unbound slot falls back to a project workflow, then a built-in.

### Group binds

A group bind routes every slot in a built-in group to one module's same-named export:

```
bind qa = saga       # ask, await-answer, read-answer
bind tasks = beads-tasks   # list-tasks, claim-task, close-task, release-task, create-task, update-task
```

`qa` and `tasks` are reserved group names: a project workflow or module export may not
use them as a slot name. A per-slot bind in the same scope beats a group bind.

### Bind settings

A bind may carry literal environment settings that reach the slot's run:

```
bind qa = saga { env.SAGA_PROJECT = "cloche" }
```

For a group bind the settings apply to every slot in the group. The settings come from
the bind that wins resolution, so an inner-scope bind's settings replace an outer one's.
A bind setting satisfies a contract `env:` requirement. Env precedence, lowest to highest:
the daemon's environment, an enclosing call's env, the winning bind's settings, then the
step's own `with` block.

> **Credentials:** bind settings are literal text in a checked-in `.cloche` file. Do not
> put secrets there; `cloche validate` warns when a bind sets a variable the module lists
> as a credential. Keep credentials in the daemon's environment.

## Task trackers (standard contract)

The daemon's orchestration loop resolves these phases through `project.cloche`:

| Workflow | `kv:` | `out:` | Notes |
|---|---|---|---|
| `list-tasks` | — | `tasks_path` | File of task JSONL. A task's optional `repos` field names the repositories its containers need; optional `priority` (0 = most urgent) and `labels` let the daemon spot urgent tasks (priority `0` or an `urgent` label) for `[orchestration] emergency` slots. An optional `base_branch` field or a `base:<branch>` label sets the task's [base branch](USAGE.md#task-base-branch). `beads-tasks` and `github-tasks` pass `labels` through (`beads-tasks` also sets `base_branch` when there is exactly one `base:` label) but don't set `repos`; a project that wants it wraps or replaces `list-tasks`. |
| `claim-task` | `task_id` | `task_title`, `task_body_path` | Runs before `main`. Lost claim: end in `fail` with `claim_status = unavailable`; the daemon skips the task for the dedup window. |
| `close-task` | `task_id` | — | Also the dashboard's "Close in tracker". |
| `release-task` | `task_id` | — | Also the dashboard's release action, and run at daemon startup for tasks whose loop runs the restart orphaned. |
| `create-task` | `title` | `new_task_id` | Optional `kv:` inputs: `body`, `priority` (0–4, 0 most urgent), `labels` (comma-separated; priority `0` adds the `urgent` label), `signal_source`, `signal_key`. A source+key is stored on the task (a `signal:<source>:<hash>` label) so `update-task` can find it again. Writes the new task's id as `new_task_id`. |
| `update-task` | `action` | `task_found` | `action = update`: needs `target_task_id`; optional `comment`, `priority`, `add_labels`, `remove_labels`. `action = find`: needs `signal_source` and `signal_key`; writes `task_found` (`true`/`false`) and, when found, the open task's `found_task_id`, so a repeat signal attaches instead of creating. `action = get`: needs `target_task_id`; read-only; writes `task_found` and, when found, `task_labels` (comma-separated) and `task_status` (the daemon uses it to check a DRA's domain label). |

`create-task` and `update-task` are for callers outside the loop (signal handling, DRAs).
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

## Questions (the `qa` contract)

`bind qa = <module>` fills three slots. `cloche questions` and the daemon's
`POST /api/projects/{name}/questions/ask|await|read` routes (project signal token required)
run them as host workflows with the bind's env settings.

| Slot | `kv:` | `out:` | Behavior |
|---|---|---|---|
| `ask` | `questions_file` | `question_ids` | `questions_file` is a JSON file `{title, context, questions: [{prompt, detail, options}], backend}` (`backend` is opaque to cloche). Creates one question per entry; `question_ids` is one id per line, in order. |
| `await-answer` | `question_ids` | `questions_open` | **Non-blocking.** `question_ids` is one id per line; `questions_open` lists those with no answer (empty when all are answered). |
| `read-answer` | `question_id` | `answer_path` | Path to a file holding the answer text. **Ends `fail` when there is no answer.** When a human and a judge both answered, it returns the human's. |

A slot whose workflow ends in a failed state is reported as an error, not as "no answer yet":
the 404 body carries `failed_step`, `output_tail` (last 8 KiB of that step's output) and `log_path`,
and `cloche questions` prints the failing step, the last 20 lines of its output and the log path.
When `CLOCHE_TASK_ID` and `CLOCHE_ATTEMPT_ID` are set (sent as `X-Cloche-Task-Id` /
`X-Cloche-Attempt-Id`), the daemon also writes the step output to
`.cloche/logs/<task>/<attempt>/<step>.log` and appends it to that attempt's `full.log`, so
`cloche logs` and `cloche poll` show it. Without a calling run you get the error and tail but no log file.

The module may also ship `asking.md` (how to ask well) and `judge.md` (how a judge should
answer) at its root; `cloche questions guide [--judge]` serves them. `cloche validate` warns when
a module bound to `qa` has no `judge.md`, since the judge has nothing to follow for it. With no module bound
to `qa`, `ask` fails with "no qa backend is bound ... add `bind qa = <module>`".

### The judge

After a successful `cloche questions ask`, the daemon starts one run of the built-in host workflow
`judge` for the new ids. Its prompt is cloche's generic rules, then the bound module's `judge.md`,
then the ids to judge. The rules: cite sources; never replace a human answer; leave a question
unanswered when unsure; state a false premise as the answer; leave permission requests unanswered
unless a prior ruling you can cite covers them. `judge.md` is where a module says how to read and
record answers in its tracker, so it should say that; cloche adds no answering command of its own.

The run is recorded like any other (run history, token usage). It does not start when the daily
budget gate is closed or the module has no `judge.md`. A judge that fails changes nothing: the
questions stay unanswered and the ask still exits 0.

A project replaces the built-in by defining a host workflow named `judge` (same mechanism as
`handle-notification`). It gets the ids as KV `question_ids` (one per line) and the module's
`judge.md` as `judge_guide`, read with `cloche get`.

### Conformance

`internal/module/qaconformance` is a shared suite every backend module should pass: ask,
open, answer, none-open, read, and human-beside-judge. Implement its `Backend` interface
(run the three slots, plus a way to answer through the module's own tool) and call
`qaconformance.Run(t, newBackend)`. Its embedded `stubmodule/` (scripts over a `qa-stub`
tool) is the reference implementation and the suite's own test.

## Asking in Saga: the `saga` qa backend

`.cloche/modules/saga` is a `qa` backend over Saga. Bind it to the `qa` slot and give it
the Saga project:

```
bind qa = saga { env.SAGA_PROJECT = "cloche" }
```

`cloche questions ask|await|read` then run the module's workflows. Design:
[`docs/plans/2026-11-13-qa-backends-design.md`](plans/2026-11-13-qa-backends-design.md).

| Workflow | `kv:` | `out:` | Notes |
|---|---|---|---|
| `ask` | `questions_file` | `question_ids` | One `saga ask -p $SAGA_PROJECT -f <feature> --file <file> --json` batch; the feature is the file's `backend.feature`. |
| `await-answer` | `question_ids` | `questions_open` | One non-blocking `saga show <id> --json` per id; open means no answer yet. |
| `read-answer` | `question_id` | `answer_path` | Writes the ruling in force to a file, a human's answer preferred over an agent's (the latest if none is human's). The file has a `Selected: <labels>` line for chosen options, then the text; either alone when only one is present. Fails when unanswered. |

Requires `saga` and `jq` on the host `PATH`. See the module README.

## The `merge` module

`.cloche/modules/merge` lands a finished run's result branch on the base branch and is
vendored by `cloche init` (this repo's own host workflow binds to it too). The base
branch is the run's [base branch](USAGE.md#task-base-branch), else each repository's
local `main`, else the branch checked out there. An older vendored copy differs; see
[updating it](USAGE.md#task-base-branch).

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
cloche module list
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
| Lists `.gitworktrees/` in `.gitignore` or `.clocheignore` | Keep it if the project creates its own worktrees there; otherwise harmless |

Extraction also now refuses (and reports as Refused) symlinks that are absolute or escape
the tree and new submodule entries a container wrote, unless the base commit has the
identical entry.
