# Multiple Images and Support Services Design

**Date:** 2026-12-03
**Status:** Design, round 3 (all rulings applied; no open questions)

Rulings applied:

| Ruling | Decision | Where it is used |
|---|---|---|
| CLOCHE-A203 | Workspace sync ships as a plain full copy now; it switches to copy-on-write when that work lands | "Containers per image, with workspace sync" |
| CLOCHE-A204 | Services get no built-in fixture loading; workflows load fixtures from a step | "Support services" |
| CLOCHE-A205 | Pre-warmed containers are per image and opt-in: each `image` block may set its own warm count (default 0) | "Pre-warmed containers per image" |
| CLOCHE-A208 | After a daemon restart, a startup sweep removes the services and networks of attempts that are no longer running, except runs kept with `--keep-container` | "Support services" (After a daemon restart) |

## Problem

A project can build only one image: `.cloche/Dockerfile`
(`internal/adapters/docker/build.go:EnsureImageWithOutput`, which `EnsureImage` calls,
hardcodes the path). A repo whose parts need
different toolchains, such as a Python web service and a Rust CLI that ship together, has to
cram both into that one image. A workflow can name another image with `container { image }`,
but the pool still builds `.cloche/Dockerfile` under that tag (`pool.go:SessionFor` →
`ensureImage`), so the name silently gets the wrong contents. The step-level `container {}`
block is parsed but nothing reads it. A workflow also has no way to start support
containers such as a Postgres instance for its tests.

## Solution

A project declares **named images** in `.cloche/project.cloche`, each with its own Dockerfile
and build context. Cloche builds and caches each one by hash, as it does `.cloche/Dockerfile`
today; that file stays the implicit image `default`. Workflows and steps select an image by
name, and the name may be a KV template (`{{ $image }}`) so a task can pick its image in an
earlier host step.

A step that names a different image from the one its workflow runs in gets that image's
container for the attempt. Cloche **syncs the workspace** into it first, so edits carry over
in step order. Workflows can also declare **`service` blocks**: support containers started
per attempt on a private network, reachable by name, started only once healthy, and removed
with the attempt.

## Design Details

### Named images

New top-level statement, accepted in any `.cloche` file but conventionally in
`project.cloche`:

```
image web {
  dockerfile = "services/web/Dockerfile"   // relative to the project root
  context    = "services/web"              // default: the project root
  args.PYTHON_VERSION = "3.12"             // optional build args
  prewarm    = 2                           // optional warm containers (CLOCHE-A205), default 0
}

image cli {
  dockerfile = ".cloche/cli.Dockerfile"
}
```

- **Parsing:** `internal/dsl/parser.go` gains `parseImage` beside `parseBind`, called from the
  file-level loop in `ParseFile`. The result lands in a new `domain.Image{Name, Dockerfile,
  Context, Args}` list on the parsed project.
- **Names:** an image name is an identifier. `default` is reserved for `.cloche/Dockerfile` and
  cannot be redeclared. A duplicate name is a validate error.
- **Tags:** Cloche tags each built image `<project-image>-<name>`, for example
  `wrapped_cloche-cloche-agent-web`. `default` keeps today's tag, so existing projects see no
  change.
- **Building:** `EnsureImage`/`EnsureImageWithOutput` take the Dockerfile path, context and args instead of deriving
  them. The cache key (`cloche.dockerfile.hash`) covers the Dockerfile contents plus the
  sorted build args. The source-dir and base-image staleness checks stay as they are.
- **Cache scope:** a change to a context's files (other than the Dockerfile) does not trigger
  a rebuild, the same as today; the existing image rebuild/clean modes cover that.

### Selecting an image

`container { image = "<value>" }` at workflow or step level resolves in this order:

1. A declared image name (or `default`): build if stale, then use its tag.
2. Anything else is a raw Docker reference, used as-is: pulled if missing, never built.

Rule 2 fixes today's bug where any tag was built from `.cloche/Dockerfile`. It is a behaviour
change for a project that relied on that: `cloche validate` warns when a workflow names an
undeclared image that has a matching local tag built by Cloche, and says to declare it.

Step-level image selection takes effect. `executor.go` already reads
`wf.Config["container.image"]` around the pool-key code (`poolKey := d.attemptID + ":" +
wf.ContainerID()`). The step's `step.Config["container.image"]`, when set, overrides it
for that step.

### Task-chosen images: KV templates

The image value may contain `{{ $key }}`, resolved from the run's KV store when the container
is about to start. This uses the same reader host prompt templates use (`hostKVReader`):

```
step pick-image { run = "cloche set image $(scripts/label-to-image.sh)" }  // host workflow

workflow develop {
  container { image = "{{ $image }}" }
}
```

- An unresolved key fails the step before any container starts:
  `image "{{ $image }}": KV key "image" is not set`.
- A resolved value is then looked up by the rules in "Selecting an image".
- `cloche validate` cannot check a templated value's name, so it skips that check for such
  values.

### Containers per image, with workspace sync

Today the pool key is `<attempt>:<container id>`, built in `executor.go` and, for the
resume pre-start, in `server.go` (`poolKey := run.AttemptID + ":" + wf.ContainerID()`, which
must keep the same format so the engine reuses the pre-started session). It becomes
`<attempt>:<container id>:<image name>` in both places, so one attempt can hold one container per (container id, image) pair. Workflows sharing
a container id still share containers. The existing cross-workflow validation rules in
`docs/workflows.md` ("Cross-Workflow Validation") apply per (id, image) pair.

The executor tracks the **workspace owner** for each attempt and container id: the container
that ran the most recent step. Before a step runs in a different container of the same id:

1. Cloche streams `/workspace` out of the owner (`Runtime.CopyTarFrom`).
2. It empties the target's `/workspace`, so deletions carry over, and streams the tar in
   (`Runtime.CopyTarTo`).
3. The target becomes the owner.

- **Extraction:** results are extracted from the owner at the end of the attempt
  (`prepareExtractWorktrees` and the extraction path read the owner's container ID, not the
  first session's).
- **Plain copy first (CLOCHE-A203):** a sync is a full copy of `/workspace` and costs about as
  much as a container start's project copy. It happens only when consecutive steps use
  different images, never between steps in the same container. There is no size cap. When the
  copy-on-write work in `2026-11-30-container-startup-speed-design.md` (§4.2) lands, sync
  switches to it; the step-level image feature does not wait for it. Very large checkouts are
  slow to switch images until then.
- **Untouched:** KV, `temp_file_dir` (bind-mounted on the host) and agent session state need no
  sync. An agent session does not follow a step into another container; a prompt step in a new
  container starts a fresh session.

### Support services

A workflow, or a container id through any one of its workflows, declares services:

```
workflow develop {
  container { image = "web" }

  service db {
    image = "postgres:16"                 // raw Docker reference or a declared image name
    env.POSTGRES_PASSWORD = "dev"
    ready = "pg_isready -U postgres"     // run inside the service; exit 0 = healthy
    ready_timeout = "60s"                // default 60s
  }
}
```

- **Lifecycle:** services start once per attempt, before the first container of a workflow
  that declares them. Each attempt gets a Docker network `cloche-<attempt>`. Every agent
  container of that attempt joins it, and each service joins with its name as a network alias,
  so the agent reaches it at `db:5432`.
- **Readiness:** Cloche runs `ready` inside the service every second until it exits 0 or
  `ready_timeout` passes. With no `ready` key the service counts as ready once running.
- **Teardown:** services are removed when the attempt ends, including on failure or cancel
  (`ContainerPool.CleanupAttempt`). A run kept with `--keep-container` keeps them, and they are
  removed with its main container. A failed run keeps its stopped agent containers for
  debugging (`CleanupAttempt` removes them only on success), and Docker cannot remove a network
  while a container is attached, so the `cloche-<attempt>` network is removed with the attempt's
  last agent container, in `Runtime.Remove`, the same way the DRA egress network is today
  (`teardownEgressFor`; `docs/dras.md`).
- **After a daemon restart (CLOCHE-A208):** `cloched` startup today only marks stale runs and
  attempts failed in the store (`FailStaleRuns`, `FailStaleAttempts` in `cmd/cloched/main.go`)
  and removes no Docker objects, so services of an attempt interrupted by a restart would keep
  running. A new startup sweep fixes this:
  - Service containers and the `cloche-<attempt>` network carry a `cloche.attempt=<attempt id>`
    label. Services of a run started with `--keep-container` also carry `cloche.keep=true`:
    the flag lives only in memory (`trackRun`, `CleanupAttempt`'s `keepContainer` argument) and
    is not stored, so the label is how the sweep knows to leave them alone.
  - In `cmd/cloched/main.go`, after `FailStaleAttempts`, the daemon lists containers and
    networks with a `cloche.attempt` label. It removes every service container whose attempt is
    not running in the store and is not labelled `cloche.keep=true`.
  - It then removes each such attempt's network if no container is attached. A failed attempt's
    stopped agent containers are kept for debugging and still hold the network; it goes with
    the last of them in `Runtime.Remove`, as in "Teardown".
  - A sweep failure is a startup warning, not fatal, like the store sweeps beside it.
- **Isolation:** services publish no ports on the host and get no project files, auth files or
  KV. They are ephemeral: no volumes outlive the attempt.
- **Fixtures (CLOCHE-A204):** services have no `files` or `init` key. A workflow loads
  fixtures such as an SQL dump from an ordinary step that connects to the service, after which
  later steps see the seeded data:

  ```
  step seed { run = "psql -h db -U postgres -f db/fixtures.sql" }
  ```

  Readiness guarantees the service accepts connections before the first step runs, so the
  seed step needs no wait loop of its own.
- **DRAs:** a workflow with `profile = "dra"` may not declare services (validate error). DRA
  containers sit behind the egress sidecar on an internal network, and widening that is
  separate work.
- **Code:** a new `docker/services.go` (start, health-poll, teardown), called from
  `ContainerPool.SessionFor` before `Runtime.Start`. `ports.ContainerConfig` gains `Network` and
  `Services`. The parser adds `service` to the workflow body (beside `parseWorkflowConfig`)
  with the same `key = value` and `env.X` handling binds use. The startup sweep
  (CLOCHE-A208) lives in `docker/services.go` too, called from `cmd/cloched/main.go`.

### Pre-warmed containers per image

The container start-up speed design keeps N pre-warmed idle containers per project, opt-in
(CLOCHE-A171, its §4.4-6 and §6.2). With named images, warm pools are per image and opt-in
(CLOCHE-A205):

- **Named images:** an `image` block's `prewarm = N` sets that image's warm count. The default
  is 0, so a declared image starts cold unless it opts in.
- **`default`:** it has no `image` block, so its count stays the project-level key from §6.2
  (`[containers] prewarm` in `.cloche/config.toml`). That key applies only to `default`, never
  to named images.
- **Claiming:** a container start (workflow or step level, including a templated image once
  resolved) claims a warm container of the same image if one is idle, otherwise starts cold.
  A warm container's image is part of what §4.4-6 checks before reuse: a rebuild of that image
  (new `cloche.dockerfile.hash`) discards its warm containers, as a project image change does
  there.
- **Raw Docker references** are not declared images and are never pre-warmed. Services are not
  pre-warmed either.
- **Order of work:** this only adds a per-image count to the speed design's step 6, which is not
  built yet. Until it is, `prewarm` on an `image` block is parsed and validated (a non-negative
  integer) but has no effect, and `cloche validate` says so.

### Error Handling

| Failure | Result |
|---|---|
| A named image fails to build | The step fails before start, with the `docker build` output in the step log (as today for `default`). |
| Unknown image name | `cloche validate` error; at run time, the step fails naming the image and the declared names. |
| Template key not set | The step fails before start (see "Task-chosen images"). |
| Workspace sync fails | The step fails with the copy error. The owner container is unchanged, so a retry or resume starts from intact state. |
| Service fails to start or never becomes ready | The step fails. Its last 50 lines of `docker logs` go into the run log, and the attempt's services are torn down (the network goes with the last agent container, see "Teardown"). |
| Service exits mid-run | Not monitored. Steps see connection errors; the logs are kept in the run log at teardown. |

## Alternatives Considered

- **Dockerfiles by naming convention** (`.cloche/<name>.Dockerfile`): needs no config, but
  allows no per-image build context or args. Rejected for the explicit `image` block.
- **An `[images]` section in `config.toml`:** keeps the DSL unchanged but splits image choice
  across two files. Rejected.
- **Per-workflow images only:** simplest, but forces a sub-workflow for every toolchain
  switch. Rejected in favour of step-level selection with sync.
- **Separate containers without sync:** cheapest, but edits silently diverge between images.
  Rejected.
- **A task label or a `--image` run flag** for task-chosen images: ties core to a tracker
  convention, or puts a burden on every caller. KV templates reuse existing machinery.
- **Docker Compose for services:** reuses a known format, but needs the compose plugin, and
  Cloche cannot vet a compose file's ports, mounts and privileges. Rejected for native
  `service` blocks; a compose escape hatch can be added later if needed.
