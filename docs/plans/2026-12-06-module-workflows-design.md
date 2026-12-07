# Module workflows as steps, and asking as a module

Status: Approved by Lucas in Saga (CLOCHE-A298).

Modules add workflows that any workflow calls as an ordinary sub-workflow step
(CLOCHE-A270, CLOCHE-A279). They add no CLI commands (CLOCHE-A271). Asking questions
leaves the engine and becomes the `ask` workflow of a module, built on that.

Design only. This doc has no other tasks' sections.

## What exists today

- A `workflow_name` step names a slot. Resolution is step, workflow, file, caller frames,
  `project.cloche` root, project workflow, built-in (`internal/module/resolve.go`).
  A bind target is `module` or `module:workflow`.
- `qa` and `tasks` are group binds hardcoded in the engine (`domain.BindGroups`).
- Every installed module is loaded and checked, whether bound or not (`module.Load`).
- A host run waiting at a poll step releases its loop slot (`docs/workflows.md`). A daemon
  restart fails it (`FailStaleRuns`). The daily budget park leaves it alone.
- Container steps share the host run's KV and its `.cloche/runs/<run-id>/` directory, which
  is bind-mounted (`internal/adapters/docker/runtime.go`).
- `cloche questions` runs the `ask`, `await-answer` and `read-answer` slots, and the daemon
  then starts a `judge` run (`internal/host/judge.go`).

## 1. The `::` reference

```
step review-ask { workflow_name = "ask"        results = [success, fail] }  # bound module
step slack-ask  { workflow_name = "slack::ask" results = [success, fail] }  # that module

bind ask = slack::ask     # new spelling
bind ask = slack:ask      # old spelling, still accepted
```

(CLOCHE-A275.)

**Parsing.** `workflow_name` is a string; it is split at `::`. Both halves must be
non-empty names, with at most one `::`. A single colon in `workflow_name` is an error that
suggests `::`. The bind parser accepts `::` or `:`. Group (interface) binds still take a
bare module name.

**Resolution.**

| Reference | Resolves to |
|---|---|
| `m::w` | Export `w` of loaded module `m`. Binds, including `bind!`, are not consulted. Inside module `m`, `m::w` may also name a private workflow. |
| `w` | The winning bind, then a project workflow, then a built-in. A module that is loaded but not bound is never picked (CLOCHE-A251, CLOCHE-A280). |

**Which bind wins.** As today (CLOCHE-A291): an inner scope beats an outer one, `bind!` beats
what is beneath it, and in one scope a per-slot bind beats an interface bind. When two
interface binds in the same scope point at modules that both provide `w`, `validate` fails
until the steps write `module::w` or a per-slot or inner-scope bind chooses
(CLOCHE-A276, CLOCHE-A291).

**Validation errors** (CLOCHE-A279):

```
workflow "dev" step "ask": undefined workflow "ask" (module slack declares it: add `bind ask = slack` or write "slack::ask")
workflow "dev" step "ask": module "slack" is not loaded: add `module slack { }` to .cloche/project.cloche
workflow "dev" step "ask": module "slack" does not export "ask"
workflow "dev" step "ask": "ask" is provided by bound modules saga and slack: write "saga::ask" or "slack::ask"
```

A call inside a module that only the caller's binds can satisfy stays a warning, as today.
Contract, `with` and result-wiring checks apply to `m::w` as they do to bare names.

**Run ids and records.** Child run ids use the workflow part only (`ask`), because `:`
already separates the parts of composite ids. Inner steps are recorded and logged on the
calling run, as for any sub-workflow (CLOCHE-A270).

**Built-ins (CLOCHE-A266).** Modules add no commands. The ruling is extended to workflows
(approved in CLOCHE-A298): `validate` also fails when a loaded module exports the name of
a built-in workflow (such as `intent-scan`, which backs `cloche intent scan`, or
`handle-notification`). Project workflows may still override built-ins as today.

**No opt-in.** Host and container workflows may call any module workflow (CLOCHE-A277).

## 2. The `module` block and "loaded"

```
# .cloche/project.cloche
bind qa = saga { env.SAGA_PROJECT = "cloche" }
module slack   { env.SLACK_CHANNEL = "#cloche" }
module audit   { }
```

(CLOCHE-A265.) The block is allowed only at the top level of `project.cloche`, once per
module. It holds literal `env.X` settings and may be empty.

A module is **loaded** when it is installed and either has a `module` block or is the
target of a bind in any scope of the project or of another loaded module. Otherwise it is
**ignored**: it cannot be referenced, and `validate` and `doctor` skip its `requires`,
`credentials`, README and interface checks. A `module::workflow` step does not load a
module by itself. A block naming a module that is not installed is an error. A block that
sets a listed credential draws the same warning as a bind.

**Env, lowest to highest:** daemon, enclosing call, `module` block, bind settings, step
`with`. A `m::w` call also gets the settings of a root bind that points `w` (or its
interface) at `m`, so `saga::ask` and a bare `ask` bound to saga behave alike.

## 3. Interfaces

```toml
# .cloche/modules/saga/module.toml
name      = "saga"
interface = "qa"
exports   = ["ask", "ask-async", "await-answer", "read-answer"]
requires  = ["saga", "jq"]
```

- `interface` is the name a module implements; `exports` are its workflows; each
  workflow's `contract` is its signature (CLOCHE-A258, CLOCHE-A261).
- `bind <interface> = <module>` binds every export of that module. The module must declare
  that interface.
- The engine's built-in `qa` and `tasks` lists are removed. `saga` declares `qa`;
  `beads-tasks` and `github-tasks` declare `tasks`. Vendored copies must be updated.
  The daemon's loop still calls its phases by name (`list-tasks`, `claim-task`, ...).
- A workflow may not be named like a declared interface (replaces the reserved-name rule).

**Validate.** The first bound implementation defines the interface: the first matching
bind in `project.cloche`, else the first in file-name order. Another provider `P` is
compatible when, for every workflow of the definition, `P` exports it, requires no extra
`kv:` and writes every `out:`. `env:` is provider configuration and is not compared.

| Provider | Incompatible with | Result |
|---|---|---|
| Loaded, not bound or referenced | the definition | warning |
| Bound or referenced by `::` | the calls that reach it (missing export, unsupplied `kv:`, unwritten `out.` key) | error |
| Bound or referenced, calls all satisfied | the definition only | warning |

## 4. The saga workflows

The `qa` interface is four workflows. `ask` posts, reaches the judge, waits and returns
the answers (CLOCHE-A264, CLOCHE-A273, CLOCHE-A274, CLOCHE-A281). `await-answer` and
`read-answer` stay exported, with the post-only `ask-async` beside them, so that a
workflow can post, end, and check later from another run (CLOCHE-A289, CLOCHE-A296). Every
question module implements all four.

| Workflow | `kv:` | `out:` | Behavior |
|---|---|---|---|
| `ask` | `questions_file` | `question_ids`, `answers_path` | Post, judge, wait, collect. |
| `ask-async` | `questions_file` | `question_ids` | Post and judge, then return. |
| `await-answer` | `question_ids` | `questions_open` | One non-blocking check, as today. |
| `read-answer` | `question_ids` | `answers_path` | Writes the same JSON answers file as `ask`. Fails if any id is unanswered (CLOCHE-A297). Today it takes one `question_id` and writes plain text to `answer_path`. |

| Input | Meaning |
|---|---|
| `questions_file` | Question file directly inside the calling run's `temp_file_dir`. Format unchanged: `{title, context, questions: [{prompt, detail, options}], backend}`. |
| env `SAGA_PROJECT` | From the bind or `module` block. |
| env `SAGA_FEATURE` | Used when the file has no `backend.feature`. A caller can set it with `with { env.SAGA_FEATURE from my_feature }`. |
| env `SAGA_JUDGE` | `off` skips the judge. Default on. |

```
workflow ask {
  contract {
    kv:  questions_file
    env: SAGA_PROJECT
    out: question_ids
    out: answers_path
  }
  host { agent_command = "claude" }

  step post {
    run     = "bash \"$CLOCHE_MODULE_DIR/scripts/ask.sh\""
    results = [success, fail]
  }
  step judge-gate {
    run     = "bash \"$CLOCHE_MODULE_DIR/scripts/judge-gate.sh\""
    results = [judge, skip, fail]
  }
  step judge {
    prompt  = file("prompts/judge.md")
    results = [success, fail]
  }
  step wait {
    poll     = "bash \"$CLOCHE_MODULE_DIR/scripts/wait.sh\""
    interval = "60s"
    timeout  = "72h"                       # CLOCHE-A295
    results  = [answered, fail]
  }
  step collect {
    run     = "bash \"$CLOCHE_MODULE_DIR/scripts/read.sh\""
    results = [success, fail]
  }

  post:success       -> judge-gate
  post:fail          -> abort
  judge-gate:judge   -> judge
  judge-gate:skip    -> wait
  judge-gate:fail    -> wait
  judge:success      -> wait
  judge:fail         -> wait
  judge:timeout      -> wait
  judge:token-limit  -> wait
  wait:answered      -> collect
  wait:fail          -> abort
  wait:timeout       -> abort
  collect:success    -> done
  collect:fail       -> abort
}
```

- **post** validates the file (the checks now in `cmd/cloche/questions.go` move here).
- **judge** is an agent step on the host. Its prompt holds the generic rules now in the
  engine (cite sources; never replace a human answer; leave open when unsure; state a
  false premise as the answer; leave permission requests open without a citable ruling)
  followed by saga's current `judge.md`. It reads the ids with `cloche get question_ids`.
  A judge failure never fails the ask. It is now a step of the calling run, so the budget
  park treats it like any other agent step.
- **wait** runs the same check as `await-answer` and prints `CLOCHE_RESULT:answered` when
  no id is open.
- **collect** shares `read.sh` with `read-answer`. It writes JSON to a file in
  `temp_file_dir` and puts the path in the KV key `answers_path` (CLOCHE-A290). The file
  is named `answers-<first id>.json`, so earlier rounds stay readable:

```json
[{"id": "CLOCHE-Q1", "prompt": "...", "selected": ["Short name"], "text": "...", "author": "human"}]
```

  A human's answer is preferred over a judge's, as `read.sh` does today.

**The `ask` caller gets** `success` with both `out:` keys, or `fail` (bad file, posting
failed, poll failed, or no answer in 72 hours). On a timeout the questions stay open in
Saga (CLOCHE-A295). There is no separate "unanswered" result.

**`ask-async`** is the `post`, `judge-gate` and `judge` steps, ending in
`done`. The caller continues once the judge has finished. KV does not outlive the
attempt, so a workflow that checks later saves `question_ids` itself. The caller of
`await-answer` branches on `questions_open` in a script step, since a sub-workflow
returns only `success` or `fail`.

**Conformance.** `internal/module/qaconformance` keeps its checks for post, open and read,
and gains one for the blocking `ask`, answered by the stub while it waits.

**File safety.** A container can write the run directory, and may still be running. The
scripts copy the question file into a private temp directory without following links
(`cp -P`) and refuse the copy unless it is a regular file and not a symlink. The path
must be directly inside the run's `temp_file_dir`. The answers file is written outside
the run directory and renamed into place, so a planted symlink is replaced, never
written through.

**Judge exposure.** The judge is a host agent that reads question text an agent wrote.
Today's judge does the same. Set `SAGA_JUDGE = "off"` for human-only questions (this
replaces `--no-judge` and `[questions] judge = false`).

**Restart (CLOCHE-A293).** A daemon restart fails a waiting run, as it does today. `ask`
records the posted ids, keyed by task and a hash of the question file, in
`.cloche/runs/saga-asked/`, which is mounted into no container. A later attempt of the
task that asks the identical file reuses the ids and does not post again. This also
covers an attempt after a timeout. A second identical ask within one attempt, and a
reworded file, are posted as new questions.

## 5. Calling it

An agent asks by ending its step with a question file and a result the workflow wires to
an `ask` step (CLOCHE-A273, CLOCHE-A279). The next agent step is a new session; it reads
the `answers-*.json` files in `temp_file_dir`. `max_attempts` on the agent step bounds the
number of rounds.

The agent does:

```
dir=$(clo get temp_file_dir)
# write $dir/questions.json
clo set questions_file "$dir/questions.json"
# end with result: asked
```

**Container workflow** (the usual case; a container sub-workflow can only return
`success` or `fail` to its caller, so the `ask` step sits inside it):

```
workflow implement {
  container { agent_command = "claude" }

  step write {
    prompt       = file(".cloche/prompts/implement.md")
    max_attempts = 5
    results      = [success, asked, fail, give-up]
  }
  step ask {
    workflow_name = "ask"
    results       = [success, fail]
  }

  write:success -> done
  write:asked   -> ask
  write:fail    -> abort
  write:give-up -> abort
  ask:success   -> write
  ask:fail      -> abort
}
```

A **host workflow** is wired the same way around a host agent step.

**While the `ask` step waits:**

- The run's state is `waiting` and it releases its loop slot (loop-dispatched runs).
- The `ask` workflow runs on the host. The calling container **stays running and idle**,
  with its workspace intact (CLOCHE-A292). Waiting containers do not count against
  `concurrency`, so several can accumulate and use memory.
- The task stays claimed, so the loop does not start it again.

**Timeouts (CLOCHE-A294).** Time spent waiting at a poll step, any poll step, does not
count against the timeout of any enclosing `workflow_name` step. Agent and script time is
limited as before. Without this, a caller such as
`step write { workflow_name = "design-write" timeout = "100m" }` would kill the wait.

**Engine fixes this needs** (all found in the current code):

1. Poll scripts do not receive module env (`runPollScript` omits `CLOCHE_MODULE_DIR` and
   bind settings), so a module's poll step cannot run.
2. The derived timeout of a `workflow_name` step looks only at project workflows. A
   bound or `::` module workflow gets 30m. It must use the resolved workflow, and
   include nested calls.
3. Poll sessions are keyed by run id and step name, and step logs by step name. Two calls
   in one run, or an inner step named like a caller's step, collide. Key both by call path.
4. In a loop-dispatched run, a poll step's first check fires only on a loop tick
   (`PollCoordinator.Register`). If the loop is stopped when the run reaches `wait`, it
   never checks. The first check must not depend on the loop.

## 6. DRA wake-ups

A DRA asks through an `ask` step inside its wake-up run and stays awake until the answer
arrives (CLOCHE-A278, CLOCHE-A282). The generated container workflows (`internal/dra`)
become, in effect:

```
step wake      { prompt = "..."  results = [success, asked, fail] }   # resume or fresh
step ask       { workflow_name = "ask"  results = [success, fail] }
step answered  { prompt = "..."  results = [success, asked, fail] }   # same session

wake:success     -> done
wake:asked       -> ask
wake:fail        -> abort
ask:success      -> answered
ask:fail         -> answered       # told that no answer came
answered:success -> done
answered:asked   -> ask
answered:fail    -> abort
```

- A DRA's `ask` can wait up to 72 hours (CLOCHE-A295), and its enclosing step timeouts
  pause meanwhile (CLOCHE-A294).
- `answered` resumes the session `wake` used, with `max_attempts` bounding the rounds.
- A failed ask goes to `answered`, not to `abort`, so it does not trigger the "resume
  failed, start fresh" fallback and ask again.
- Other events queue in the inbox until the wake-up ends, as ruled (CLOCHE-A282). The
  wake-up credential stays valid because a `waiting` run is active.
- `cloche dra wait questions` is removed with `cloche questions`. A pending `questions`
  wait at upgrade ends with a `failed` wait event that says to use `ask`.
- Nothing else about DRAs changes; `cloche tasks` and the domain rules stay in the engine
  (CLOCHE-A262, CLOCHE-A263).

**Validate rule.** If the project has at least one DRA (`.cloche/dras/<name>/`), a bare
`ask` must resolve at the project root, through a bind or a project workflow; a module
that is only loaded does not count. The resolved workflow must need no `kv:` beyond
`questions_file` and must write `answers_path`, which the wake-up prompts rely on.

```
error: DRAs are defined (.cloche/dras/performance) but no "ask" workflow is: add `bind qa = <module>` to .cloche/project.cloche
```

## 7. Removal and migration

**Removed with the cut-over** (CLOCHE-A263, CLOCHE-A272, CLOCHE-A281):

- `cloche questions ask|await|read|guide`, `.cloche/questions.ids`, the
  `/api/projects/{name}/questions/*` and `/api/dra/questions/*` routes.
- The built-in `judge` workflow, the judge launcher, the generic rules, `judge.md` and
  `asking.md` handling, its `validate` warning and `[questions] judge`. `asking.md` stays
  in saga as a file that prompts may reference.
- `cloche dra wait questions` and its built-in poll.

**Removed last: the whole help channel** (CLOCHE-A257, CLOCHE-A259, CLOCHE-A279): `clo
ask`, the `ask_user` MCP tool and its injection into containers, `cloche threads`, the
dashboard thread panel, Slack delivery and `[help]` config, and parking a run on a thread.
Parking for the daily budget, `cloche resume` and the reserved `parked` result stay.
A run parked on a thread at upgrade is failed with a message. Stored threads are left in
the database, unread. A leftover `[help]` section draws a warning, not a startup failure.

**What a project must change:**

| If it has… | Change it to… |
|---|---|
| A vendored `saga`, `beads-tasks` or `github-tasks` | Update it, so it declares `interface` |
| A module used without a bind | Add `module <name> { }` |
| A script calling `cloche questions ask` | A `workflow_name = "ask"` step, or `"ask-async"` if the run should not wait |
| `--no-judge` or `[questions] judge = false` | `env.SAGA_JUDGE = "off"` on the bind or step |
| A poll step or script calling `cloche questions await` / `read` | Delete it if using `ask`; otherwise an `await-answer` or `read-answer` step |
| A project `judge` workflow | Move its prompt into the question module |
| A prompt or charter mentioning `clo ask`, `ask_user` or `cloche questions` | End the step with a question file and `asked` |
| Its own `qa` module | Declare `interface = "qa"` and provide the four workflows in section 4 |

**This project (the wrapper's `.cloche/`):**

- `design.cloche`: after `write`, a script step branches. With a question file it saves
  a copy as `.cloche/design/<id>.asked.json`, runs an `ask` step
  (`with { env.SAGA_FEATURE from design_feature }`, `SAGA_JUDGE = "off"`), stages the
  answers, removes both question files and runs `write` again. Without one it publishes.
  A retry that finds a saved file goes straight to `ask` with it, so after a restart or
  timeout no agent runs and nothing is posted twice (CLOCHE-A293). `design-submit.sh`
  keeps its symlink checks and its publish check, and loses the asking.
  `design-stage.sh` loses its `cloche questions await` guard.
- Vertical workflows: `vertical-questions.sh` goes; agents end `asked` into an `ask` step;
  `unclaim.sh` loses its "asked" path. Where no host step saves the question file, a
  retry may post reworded questions again (CLOCHE-A293).
- `ready-tasks.sh`: remove the open-questions filter.
- `saga-smoke`: one `ask` step. `questions-smoke`: agent `asked` into `ask`.
- Prompts that say "do not use `ask_user` or `clo ask`" and the intent requirements that
  describe `cloche questions`, the judge or `dra wait questions` become outdated.
- **Landing hazard:** `modules.lock` uses `saga` and `beads-tasks` from `repos/cloche` in
  place, so a module change on main reaches the running daemon at once. Stop the loop,
  let rounds with open questions finish, then land, install, migrate and restart.

## 8. Implementation phases (tickets not yet created)

| # | Ticket | Depends on | Version |
|---|---|---|---|
| 1 | `::` in `workflow_name` and binds: parsing, resolution, run ids, errors, built-in name check | - | minor |
| 2 | `module` block, loaded set, env precedence, `validate`/`doctor` skip ignored modules | 1 | minor |
| 3 | `interface` in `module.toml`, comparison rules, remove `BindGroups`, update vendored modules and `init` | 2 | minor |
| 4 | Waiting inside sub-workflows: the four engine fixes in section 5; test a container workflow calling `ask`, both dispatched by a host workflow and run directly (the direct path was not verified for this design) | 1 | build |
| 5 | Poll waits excluded from enclosing timeouts | 4 | build |
| 6 | Saga workflows: blocking `ask`, `ask-async`, `read-answer`, judge step, answers file, reuse after restart, conformance suite | 3, 4, 5 | minor |
| 7 | Remove `cloche questions`, its routes, the judge and `dra wait questions` | 6, 8 | minor |
| 8 | DRA wake-up `ask` step and validate rule | 6 | build |
| 9 | Migrate this project's workflows, scripts and prompts | 7, 8 | none |
| 10 | Remove the help channel | 9 | minor |

Tickets 6, 7 and 8 land together, in one release: 6 changes what the `ask` and
`read-answer` slots do, which `cloche questions` depends on. Each ticket updates the docs it affects
(`modules.md`, `workflows.md`, `dras.md`, `USAGE.md`).

## Open questions

None. The design was approved as a whole in CLOCHE-A298.
