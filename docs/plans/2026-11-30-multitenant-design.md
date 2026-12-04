# Multitenant Cloche: Design

Status: **parts 1 to 3 of 5 (tenancy model; identity and access; remote
workflow runners) complete.**

Part 1: five Saga batches are answered: CLOCHE-B37 (CLOCHE-Q163 to
CLOCHE-Q170), CLOCHE-B42 (CLOCHE-Q188 to CLOCHE-Q192), CLOCHE-B48
(CLOCHE-Q201, CLOCHE-Q202), CLOCHE-B50 (CLOCHE-Q204 to CLOCHE-Q206) and
CLOCHE-B51 (CLOCHE-Q207). Their rulings are applied below and cited by answer
id (`CLOCHE-Ann`). No question for part 1 is open.

Part 2: one Saga batch is answered: CLOCHE-B52 (CLOCHE-Q208 to CLOCHE-Q215).
Its rulings are applied in sections 9 to 14 and listed in section 16.

Part 3: two Saga batches are answered: CLOCHE-B53 (CLOCHE-Q216 to
CLOCHE-Q219) and CLOCHE-B54 (CLOCHE-Q220 to CLOCHE-Q226). Their rulings are
applied in sections 17 to 27 and listed in section 29. No question for part 3
is open.

Parts of the design:

1. **Tenancy model: tenants, project ownership, users** (sections 1 to 6)
2. **User roles, authentication and API keys for the remote CLI** (sections 7
   to 16)
3. **Remote workflow runners** (sections 17 to 29)
4. to 5. To be written by later tasks

(The part 2 task edited this status block and the parts list above, and the
two forward references to part 2 in 4.5 and 4.1. The part 3 task edited this
status block and parts list again. Nothing else in parts 1 and 2 was
changed, except two rows part 3 adds to the matrix of 9.2 for runner pools
(CLOCHE-A226; marked there). Part 3 also replaces the `RuntimeFor` lookup
that 4.5 names, turns 4.5's tenant host container into a host environment,
and relaxes 4.6's "credentials only per container" for host environments
(CLOCHE-A228); it says so in 19.3, 25.1 and 25.3 instead of editing 4.5 and
4.6.)

---

## 1. Problem

Cloche today is a **single-user, single-host** tool. One `cloched` daemon runs
under the developer's own OS account, and everything it knows assumes it is
that person's daemon:

- **No identity at all.** The gRPC server (`cmd/cloched/main.go`, listening on
  `0.0.0.0:50051` by default, `config.DefaultAddr`) has no interceptor and no
  credentials. Anyone who can reach the port can start, cancel or purge runs
  for any project. The only tokens in the system are the per-run HMACs in
  `internal/mcpauth` and `internal/draauth`. They authenticate *runs*, not
  people.
- **A project is a host path.** Every store table keys projects by
  `project_dir`, the absolute path of the project's checkout on the daemon's
  host (`runs`, `tasks`, `attempts`, `activity_log`, `signals`,
  `repositories`, …; see `internal/adapters/sqlite/store.go` and
  `migrate_v2.go`). There is no projects table: `RunStore.ListProjects`
  derives the list from `SELECT DISTINCT project_dir FROM runs`. The daemon
  reads the project's `.cloche/` (workflows, `config.toml`, Dockerfile)
  straight off its own filesystem (`config.Load(projectDir)`), and the gRPC
  API sends `project_dir` strings (`api/proto`).
- **One global namespace for everything else.** Attempt IDs come from one
  `attempt_id_sequence`. Help threads are keyed by `(channel, name)`, where
  the channel is a project *name*, not a path. The Slack `channel_map` lives
  in the global config.
- **State lives in the user's home and project directories.** The database is
  `~/.config/cloche/cloche.db` (`config.DefaultDBPath`). Logs are files under
  `<project>/.cloche/logs/<task>/<attempt>/`
  (`internal/adapters/grpc/executor.go`). Global config is
  `~/.config/cloche/config`.
- **Credentials are the host user's.** Containers get the host's `~/.claude`
  credentials, filtered to the keys in `internal/adapters/docker/authfiles.go`,
  plus `ANTHROPIC_API_KEY` from the daemon's environment. Git pushes use the
  one `[git] ssh_key`.
- **One budget.** `internal/budget` caps daily usage daemon-wide, measured
  from one subscription's weekly usage figure (`claude -p "/usage"`).
- **Host workflows run as the daemon.** `docs/SAFETY.md` says host-side steps
  run "with the daemon's full OS privileges". That is acceptable when the
  daemon and its user are the same person. It is not acceptable when the
  daemon serves several.
- **SQLite is the ceiling.** One SQLite file with one writer serves every
  project. It is already slow for a single heavy user (note on CLOCHE-A187).

So Cloche cannot be shared. A team cannot point several people's CLIs at one
daemon, and one daemon cannot keep two organisations' code, logs, keys and
spend apart.

## 2. Goals

- G1. Introduce **tenants** as the unit of isolation and ownership, with
  **projects owned by exactly one tenant** and **users who belong to one or
  more tenants** (CLOCHE-A183).
- G2. Define the **isolation boundary** between tenants for data, containers,
  credentials, logs and budgets. Nothing one tenant does through Cloche may
  read or affect another tenant's state.
- G3. **Ship the self-hosted shape first** (one organisation runs a shared
  daemon for its own teams). Keep a model that still holds when tenants are
  unrelated and hostile, so a hosted service needs no redesign
  (CLOCHE-A182).
- G4. Keep local, single-person use about as simple as today: an install
  script and `cloche init` (CLOCHE-A184).
- G5. Every daemon gets projects from **git remotes** (CLOCHE-A185,
  CLOCHE-A196), and keeps a Cloche project's own config repo separate from the
  customer's code repos.
- G6. Move all storage to **PostgreSQL**, on laptops as well as shared
  daemons (CLOCHE-A187, CLOCHE-A199). Provide a migration path for existing
  SQLite databases, path projects and log directories.
- G7. Keep the store behind `internal/ports`, so the engine and the gRPC/web
  adapters see tenant scoping as a parameter, not a rewrite.

## 3. Non-goals

- Authentication mechanisms, user roles, API keys and CLI tenant selection.
  These are part 2. This part only defines *what* a user, a membership and a
  tenant are. Part 2 defines how a request proves who it comes from and which
  tenant it acts in.
- The UI for linking repositories and managing project config, which
  CLOCHE-A185 calls for. This part fixes the data model that UI edits. The UI
  itself belongs to a later part. The links live in the project repo's
  `config.toml` (CLOCHE-A197), so that UI edits them by committing.
- Billing, invoicing or payment integration.
- Changing the workflow DSL, step semantics or the container image contract.
- Cross-tenant sharing of projects, runs or modules.
- **A separate container runtime per tenant.** It is the stated long-term
  target (CLOCHE-A186), and section 4.5 keeps the seams for it. Building it is
  out of scope here.
- High availability or multiple daemon replicas. One daemon process per
  deployment is assumed.
- A budget ceiling across tenants. CLOCHE-A189 rules it out.

## 4. Tenancy and data model

### 4.1 Entities

```
Tenant 1 ──< Project 1 ──< Task ──< Attempt ──< Run ──< StepExecution
   │   │            └──< LinkedRepo, Signal, ActivityEntry, HelpThread, …
   │   └──< Credential (agent / git), each with its own budget cap
   └──< Membership >── User
```

| Entity | Key | Notes |
|---|---|---|
| `tenants` | `id` (opaque, e.g. `t_…`), `slug` (unique, human) | Owns projects, credentials, help-channel config. |
| `users` | `id`, unique login handle | Identity only. How users authenticate is part 2. |
| `memberships` | `(tenant_id, user_id)` | Many-to-many: a user may belong to several tenants (CLOCHE-A183). Its `role` column is defined in part 2 (section 9). |
| `projects` | `id` (opaque), `tenant_id`, `slug` (unique per tenant) | New table. Replaces "a project is whatever `project_dir` appears in `runs`". Holds the config-repo source (4.3). |
| `project_repos` | `(project_id, name)` | The code repos linked to a project (4.3). A read-only mirror of `[[repositories]]` in the project repo's `config.toml`, which is the source of truth (CLOCHE-A197). |
| `credentials` | `id`, `tenant_id`, `kind` (`anthropic_api_key`, `claude_login`, `git_ssh_key`, …) | Secret material, encrypted at rest with a key from a host key file (4.6, CLOCHE-A198). Agent credentials carry a budget (4.7). |

Every existing table that carries `project_dir` today gains a `project_id`
foreign key. `tenant_id` is reached through the project, and is also
denormalised onto the large run-history tables (`runs`, `attempts`, `tasks`,
`activity_log`) so the row-level policies in 4.2 can use it without a join.
Tables with no project column get one where they hold tenant data:

- `help_threads`: add `project_id`. Uniqueness becomes
  `(project_id, channel, name)`, so two tenants that each have a project
  called `api` cannot collide on the `api` channel.
- `context_kv`, `step_inputs`, `step_polls`, `log_files`, `attempt_logs`:
  reached through their task, attempt or run, which carry `project_id`.
- `attempt_id_sequence`: stays global. IDs stay unique across tenants, so an
  ID never resolves to another tenant's row by accident. Every lookup still
  checks ownership (4.2).

A user who belongs to several tenants always acts in exactly one tenant per
request. How the CLI names that tenant (profile or `--tenant`) is part 2.

### 4.2 Scoping rule

Every store call that reads or writes tenant data takes a **scope**: the
`tenant_id`, plus the project where relevant. The adapter resolves the scope
from the caller's authenticated identity and chosen tenant, never from a
request field the caller controls. In `internal/ports/store.go` terms:

- Methods keyed by project (`ListRunsByProject`, `ListTasks`, `QueryUsage`,
  `PurgeProject`, …) take a `ProjectID` instead of a `projectDir` string. The
  adapter has already checked that the project belongs to the caller's
  tenant.
- Methods keyed by a bare ID (`GetRun`, `GetAttempt`, `GetTask`, `GetThread`,
  …) take the tenant scope. They return *not found* when the row belongs to
  another tenant, the same answer as for a missing row, so IDs cannot be
  probed.
- Daemon-wide maintenance (`FailStaleRuns`, `FailStaleAttempts`,
  `PruneSignalsOlderThan`, ledger backfills) stays unscoped and can only be
  called from inside the daemon.
- `ListProjects` reads the `projects` table filtered by tenant, instead of
  deriving projects from run history.

**Second line of defence (PostgreSQL).** Because the model must hold against
hostile tenants (CLOCHE-A182), storage does not rely on `WHERE` clauses alone.
Every install uses PostgreSQL (CLOCHE-A199), so the same policies apply on a
laptop and on a shared daemon. Every tenant table gets a row-level security policy
`tenant_id = current_setting('cloche.tenant_id')`. The adapter runs each scoped
call in a transaction that sets `cloche.tenant_id` first, as a role without
`BYPASSRLS`. Daemon-wide maintenance uses a separate role that bypasses RLS.
A missed scope therefore returns nothing instead of another tenant's rows.

The run-scoped HMAC credentials (`mcpauth`, `draauth`) keep working unchanged
for callers inside containers. `draauth.Claims` gains the project ID, so a DRA
token is checked against the run's owning tenant.

### 4.3 Projects, config repos and code repos

Today a project's identity *is* its checkout path on the daemon host. That
cannot hold once users sit on other machines, because their CLI's `cwd` means
nothing to the daemon. CLOCHE-A185 picks **git remotes**, with two kinds of
repository kept apart:

- the **Cloche project repo**: `.cloche/` workflows, prompts, scripts and
  `config.toml`. This is the tenant's Cloche configuration.
- the **code repos**: the customer's own repositories that runs work on.

CLOCHE-A196 makes git remotes the **only** project source, on every daemon,
laptop installs included. There are no host-path projects and no
`source_kind` column. Runs never see uncommitted work. In practice this changes
less than it sounds: runs already seed containers from a clean clone pinned at
the project's committed `HEAD`, not from the live working tree
(`internal/adapters/grpc/snapshot_input.go`,
`docs/run-isolation/architecture.md` §3). What changes is where that commit
comes from: a fetch from the remote, not the user's own checkout.

Cloche already has the project/code split locally. A "wrapper" project lists
its code repos under `[[repositories]]` in `config.toml`, with `name`, `path`,
`url` and `depends_on` (`internal/config/config.go`, `RepositoryConfig`). Runs
already select repos by name (`runs.repositories`) and get result branches per
repo. The multitenant model builds on that instead of inventing a second one:

| Column / file | Meaning |
|---|---|
| `projects.config_url`, `projects.config_ref` | The Cloche project repo and the branch the daemon tracks. |
| `[[repositories]]` in the project repo's `config.toml` | The linked code repos: `name`, `url`, `ref`, `path`, `depends_on`. **This is the source of truth** (CLOCHE-A197), versioned with the workflows that depend on it. |
| `project_repos(project_id, name, url, ref, path, depends_on)` | A read-only mirror of `[[repositories]]` at the tracked ref, rebuilt by every sync, for queries and the UI. Nothing writes it except the sync. |
| `projects.git_credential_id`, `project_repos.git_credential_id` | Which of the tenant's git credentials (4.6) clones, fetches and pushes. The repo-to-credential choice is tenant data, not repo content, so it stays in the daemon. A `project_repos` row is matched to its credential by `name`. |

**Editing links.** The linking UI (a later part) edits `[[repositories]]` by
committing to the project repo's tracked ref with the project's git
credential, then triggering a sync (CLOCHE-A197). That credential therefore
needs write access to the project repo. A user can make the same change with
an ordinary commit and push.

**Always a separate project repo (CLOCHE-A207).** Every project has its own
Cloche project repo, and every code repo it works on is linked through
`[[repositories]]`. The shape most projects have today, `.cloche/` inside the
code repo with no `[[repositories]]`, is deprecated: Cloche config is kept out
of code bases so that workflows, credentials and other business-private
material do not leak into them (note on CLOCHE-A207). Concretely:

- There is no deprecation window (CLOCHE-A209). The migration (4.8) splits
  every existing single-repo project, so after the upgrade every project has
  the separate shape. Today `config.ResolveRepositories`
  (`internal/config/repos.go`) falls back to treating the project dir itself
  as the only repo. That fallback is removed. A project whose `config.toml`
  declares no `[[repositories]]` (for example one registered by hand after
  the upgrade) is refused at run start, with a message that points at
  `cloche repo add` and `cloche project split`.
- `cloche project split <dir>` turns a single-repo project into the separate
  shape. `<dir>` is a directory the user names, empty or new, in line with
  CLOCHE-A210: the user decides where project repos live. The command
  `git init`s it, copies `.cloche/` into it as its first commit, writes one
  `[[repositories]]` entry that links the old repo as the only code repo
  (with its network remote, or its local path under CLOCHE-A206), and
  re-points the project's `config_url` at the new repo. During migration the
  install script supplies `<dir>` after prompting the user, with a suggested
  default (4.8, CLOCHE-A212).
- A split **never touches the code repo** (CLOCHE-A211). `.cloche/` stays in
  it, and it also stays in the code repo's history, which is never
  rewritten. That copy is stale from the moment of the split: the daemon
  reads workflows only from the project repo. So while a linked code repo
  still contains `.cloche/`, `cloche doctor` and the run output warn about it,
  naming the repo and saying that edits there have no effect. The user deletes
  it when it suits them, and the warning stops.

**Checkout layout.** The daemon owns every checkout, which is host-side and
separate per repo (CLOCHE-A185):

```
<data_root>/tenants/<tenant_id>/projects/<project_id>/
    project/          # clone of the Cloche project repo (has .cloche/)
    repos/<name>/     # one clone per linked code repo
    logs/…            # run logs (4.5)
```

`config.Load` and `ResolveRepositories` keep working unchanged against
`project/`. The resolver maps each repo name to `repos/<name>` instead of a
path relative to the project dir. Per-run state that lives under
`.cloche/runs/<task-id>/` today (prompt, result nonce) stays in the
daemon's `project/` clone, where it is untracked, or moves under the
project's data directory. The implementation picks one, and the sync must
never clean it away.

**Sync.** The daemon fetches every repo of a project on an interval (default
a few minutes, set per daemon) and again before each attempt starts, so an
attempt sees the ref's current head. Workflow changes take effect when the
project repo's tracked ref moves. Nobody edits `.cloche/` on the daemon host.
Result branches, and the finalize merge into the code repo's main branch, are
pushed to the code repo's remote with the linked credential, as
`[git] ssh_key` does today. Host steps work on the daemon's clones, never on
a user's working tree.

**Remotes on a laptop (CLOCHE-A206).** On a laptop install, a user's repo
may have no network remote, or the user may want to run against commits that
are only local. A `single_user` daemon therefore accepts a local repository
path (or `file://` URL) as the remote of a project repo or a linked code repo.
It clones and fetches from that path like any remote, and pushes result
branches back to it, so local use works as it does today. Runs still see only
committed work. Shared daemons refuse local-path and `file://` URLs in every
case: a tenant must never be able to make the daemon clone another tenant's
directory. When an operator turns `single_user` off (4.4), projects with a
local-path remote stop starting runs and are listed by `cloche doctor` until
they are re-pointed at network remotes with `cloche project set-remote`.

### 4.4 Deployment shape

CLOCHE-A184 rules out a heavier local mode. Local use does not become harder,
and it does not need a separate daemon architecture. This draft therefore
uses **one daemon model**. A local install is a daemon with one tenant and one
user:

- **Install.** `make install` becomes (or calls) an install script. The
  script:
  - sets up storage. It starts a PostgreSQL container (Docker is already
    required) or takes the DSN of an existing server (CLOCHE-A199).
  - generates the secrets key file (4.6, CLOCHE-A198).
  - when the daemon has no users yet, prompts for an initial user and creates
    that user, a tenant named after them, and a membership.
  - writes `single_user = true` into the daemon config (see below).
  - migrates an existing install (4.8).

  Re-running it on an install that already has users skips the prompt.
- **`cloche init`** stays as close to today as CLOCHE-A207 allows. The user
  runs it in an empty or new directory, which becomes the project repo
  (CLOCHE-A210). It `git init`s the directory if needed and scaffolds
  `.cloche/` there, as today. It refuses to scaffold inside a directory that
  is already a code repo with other content, and points at the right shape
  instead. Code repos are linked with a new command, `cloche repo add
  <url-or-path> [--name <name>]`, which appends a `[[repositories]]` entry to
  `config.toml`. `cloche init` registers the project in the user's tenant
  with the project repo's remote URL (CLOCHE-A196), or its local path when it
  has no network remote (CLOCHE-A206). `cloche repo add` does the same for
  each code repo. This adds one step to today's flow: the user creates the
  project directory, then links a code repo. It may also set up local
  credentials, both the CLI's credential for talking to the daemon and the
  agent/git credentials of 4.6. The details of the CLI's credential belong to
  part 2 (CLOCHE-A184).
- **Shared daemon.** The same binary, configured by an operator. There is no
  install-time user. An admin command creates tenants and invites users.
  Daemon config holds only deployment settings: listen address, database
  DSN, `data_root`, runtime and the secrets key file path (4.6). Tenant
  settings (git identity, help channels, orchestration concurrency) move into
  tenant records. Project `config.toml` keeps its role and is read from the
  project repo.

**`single_user`.** This is the only behavioural switch between the two
setups. It decides where host steps run (4.5, CLOCHE-A195) and whether
local-path remotes are accepted (4.3, CLOCHE-A206). A daemon with
`single_user = true` refuses to create a second tenant or to add a second
member to its tenant. Without that refusal, one setting written at install
time would quietly let host steps of a later tenant run with the daemon's
privileges, which breaks the hostile-tenant model (CLOCHE-A182). To share
such a daemon, the operator turns the setting off. Host steps then move into
tenant host containers. Storage, scoping and RLS are the same in both setups
(CLOCHE-A199).

### 4.5 Isolation boundaries

| Resource | Today | Multitenant |
|---|---|---|
| **Database rows** | one SQLite file, keyed by `project_dir` | PostgreSQL on every install (CLOCHE-A187, CLOCHE-A199), scoped per 4.2 and enforced twice: adapter scope and RLS (CLOCHE-A182) |
| **Checkouts** | the user's own working tree | daemon-owned clones under `<data_root>/tenants/<tenant_id>/` from git remotes only (4.3, CLOCHE-A185, CLOCHE-A196) |
| **Logs and files** | `<project>/.cloche/logs/…` on the daemon host | under `<data_root>/tenants/<tenant_id>/projects/<project_id>/logs/`. The web handler (`internal/adapters/web/handler.go`, which today joins `run.ProjectDir` with `.cloche/logs`) resolves paths from the scoped run, never from request input. Any file a container writes is checked as a regular non-symlink file (`-f` and `! -L`) before the host copies or serves it, per standing requirement req-a308 |
| **Containers** | shared Docker runtime, shared `cloche-agent` image | **shared runtime now** (CLOCHE-A186). Containers are labelled with tenant and project, each tenant gets its own Docker network, and per-run egress policy stays as today. A tenant's containers mount only that tenant's checkouts and credentials |
| **Host workflows** | run as the daemon's OS user, full privileges | `single_user` daemon: on the host, as today. Shared daemon: in a **tenant host container** (CLOCHE-A195), described below |
| **Agent and git credentials** | the host user's `~/.claude`, `ANTHROPIC_API_KEY`, `[git] ssh_key` | **each tenant supplies its own** (CLOCHE-A188). Stored per tenant, encrypted at rest (4.6, CLOCHE-A198), injected only into that tenant's containers and git operations, never written to logs |
| **Budget** | one daily cap from one subscription | one cap per agent credential (4.7, CLOCHE-A189) |
| **Help channels** | global `[[help.channel]]`, `channel_map` by project name | per-tenant channel config. Thread names are scoped by project (4.1) |

**Tenant host container.** On a shared daemon, each tenant's host steps
(`host { }` workflows: main/finalize, judges, the DRA loop) run in one
long-lived container per tenant (CLOCHE-A195). The container:

- mounts only that tenant's `<data_root>/tenants/<tenant_id>/` checkouts, and
  gets only that tenant's credentials;
- reaches the daemon only through the authenticated API, with a credential
  scoped to the tenant (its form is defined in part 2, section 12.3), never
  through the database DSN or the Docker socket;
- runs on the tenant's Docker network;
- starts on demand and is stopped when idle.

Host scripts that assume the daemon's machine (absolute paths, tools that are
installed only on the host, direct `docker` calls) must be ported to run in
it. On a `single_user` daemon host steps run on the host as today, against
the daemon's clones (4.3). Files that host steps copy out of a container keep
the req-a308 checks.

**Runtime seam for the long term.** CLOCHE-A186 sets separate runtimes per
tenant (rootless Docker, VM or node) as the eventual target. To keep that
reachable, the container runtime is resolved per tenant: the engine asks a
`RuntimeFor(tenantID)` lookup for its `ports` container runtime instead of
holding one global client. Today every tenant maps to the shared runtime.
Later a tenant maps to its own runtime, and its tenant host container moves
with it, with no change to the engine.

**Known gap until then.** A shared Docker daemon is not a boundary against a
hostile tenant: a container escape, including from a tenant host container,
reaches every tenant. That matches CLOCHE-A182 (self-hosted first). The gap
must be documented in `docs/SAFETY.md` for operators, and closed by the
per-tenant runtime before Cloche is offered to unrelated customers.

### 4.6 Credentials

Per CLOCHE-A188, each tenant registers its own agent credentials (Anthropic
API key or Claude login files) and git credentials (SSH key or token). The
daemon's own `~/.claude`, `ANTHROPIC_API_KEY` and `[git] ssh_key` are never
injected into a tenant's runs. On a local install, the install-created tenant
gets the host user's existing credentials imported once by `cloche init`, with
the user's consent, so nothing visible changes (CLOCHE-A184).

- Projects and linked repos name the credential they use. A project names its
  default agent credential. Which credential a particular step or agent uses
  beyond that default is left to the part that covers agent configuration.
- Injection reuses today's paths: `authfiles.go` builds the filtered auth
  directory from the stored credential instead of the host's `~/.claude`, and
  the API key goes into the container environment exactly as today.

**Encryption at rest (CLOCHE-A198).** Each tenant has a data key, and every
credential of that tenant is encrypted with it (AES-256-GCM). The data keys
are stored in PostgreSQL wrapped by a **master key**. The master key comes from
a key file on the daemon host, or from an environment variable that holds the
same value:

- The install script (laptop) or the operator (shared daemon) generates it.
  It is readable only by the daemon's OS user, kept out of the database and
  out of `data_root`, and never mounted into any container, the tenant host
  containers included.
- The daemon refuses to start without it once any credential exists.
- Operators must back it up. If it is lost, every tenant re-enters its
  credentials. `docs/INSTALL.md` must say so.
- The master key is wrapped behind a small `ports` interface (wrap and unwrap
  a data key), so a KMS can replace the key file later. A KMS is out of scope
  here.

### 4.7 Budgets

CLOCHE-A189: caps belong to **agent credentials**, not to the daemon or to a
tenant as such. Each agent credential has an optional daily cap and its own
usage tracking. With one credential, the result equals today's global cap.
With several, each is capped on its own. There is no ceiling across tenants.

- `internal/budget.Monitor` becomes one monitor per agent credential, keyed by
  credential ID. `ClaudeReader` runs `claude -p "/usage"` with that
  credential's auth directory instead of the daemon user's.
- A **login** credential is measured as today, from the weekly usage
  percentage. An **API-key** credential has no `/usage` figure. It is measured
  from the token counts the store already records per step (`SaveCapture`,
  `AttemptTokenTotals`), with a cap in tokens per day.
- The launch check asks the monitor of the credential the run would use. An
  over-cap credential blocks only the runs that use it. Grace periods and
  emergency overflow keep their current meaning, per credential.

### 4.8 Migration of existing data

Existing single-user installs move into the tenant the install script creates
(4.4). There is no implicit `local` tenant. Every install ends up on
PostgreSQL with git-remote projects (CLOCHE-A199, CLOCHE-A196). The SQLite
adapter (`internal/adapters/sqlite`) survives only as the reader for this
migration, and is removed in a later release.

1. The install script finds the old `~/.config/cloche/cloche.db`, sets up
   PostgreSQL and the key file (4.4), and prompts for the initial user if
   none exists.
2. It runs `cloche admin migrate-sqlite`, which creates `tenants`, `users`,
   `memberships`, `projects`, `project_repos` and `credentials`, and copies
   every table from SQLite inside one transaction. A failure leaves the new
   database empty and the SQLite file untouched.
3. For each distinct `project_dir` across `runs`, `tasks`, `attempts`,
   `activity_log`, `signals` and `repositories` (excluding `.gitworktrees`
   paths, as `ListProjects` does today), it creates a `projects` row owned by
   the new tenant, with a `slug` taken from the base name (suffixed on
   collision). The project's git source is set as follows:
   - `config_url` is the project dir's `origin` remote, and `config_ref` is
     its current branch. Each `[[repositories]]` entry likewise takes its
     `url`, or the `origin` of its checkout.
   - A project or linked repo with no network remote uses its local path as
     the remote (CLOCHE-A206), so every existing project keeps working.
   - A project that already has `[[repositories]]` (a wrapper project) is
     already in the separate shape and migrates as it is.
   - A single-repo project (no `[[repositories]]`) does not have the
     separate shape that CLOCHE-A207 requires. The migration splits it
     automatically with `cloche project split` (4.3, CLOCHE-A209), so it
     keeps running from day one. **Where the new project repo goes
     (CLOCHE-A212):** the install script asks for a directory for each
     single-repo project, suggesting `../<repo>-cloche/`, a sibling of the
     code repo. The user accepts the suggestion or names another empty or new
     directory, so the user still chooses where project repos live
     (CLOCHE-A210). With `--yes`, or when the script is not run interactively,
     every suggestion is accepted without prompting. If a suggested directory
     already exists and is not empty, the script does not reuse it: it asks
     again, or, when not interactive, appends a numeric suffix
     (`-cloche-2`, …), as project slugs do on collision. The new repo has no
     network remote, so its local path is the project's `config_url`
     (CLOCHE-A206). The migration's summary lists every split project with
     its new project repo, and reminds the user that `.cloche/` in the code
     repo is now stale (CLOCHE-A211).
   - The daemon then clones each source into the project's data directory
     (4.3). The user's own working trees are left alone: a split leaves the
     code repo untouched (CLOCHE-A211).
4. It backfills `project_id` and `tenant_id` on every table and maps each
   `help_threads.channel` to the project whose name matches. Threads with no
   match keep an empty `project_id` and stay visible only inside that tenant.
5. It copies each project's `<project>/.cloche/logs/` into the project's
   `logs/` directory and rewrites the `log_files` paths. These files were
   written by containers, so the copy takes only regular non-symlink files
   (`-f` and `! -L`, req-a308) and reports anything it skipped. The originals
   are left in place.
6. It imports the host user's agent credentials and `[git] ssh_key` into the
   tenant, with consent (4.6), and gives every agent credential the old
   global daily cap (4.7).
7. The SQLite file is kept, renamed, as a backup.

In-flight runs are not carried over. The install script refuses to migrate
while the old daemon is running, and marks old runs that are still `running`
as failed, as `FailStaleRuns` does at startup today.

Moving a project from one daemon into a shared daemon's tenant is an explicit
`cloche admin import` step. It is never automatic.

## 5. Open questions

None for this part. Questions F1 to F11 were answered and applied: F1
(CLOCHE-A195), F2 (CLOCHE-A196), F3 (CLOCHE-A197), F4 (CLOCHE-A198), F5
(CLOCHE-A199) in CLOCHE-B42; F6 (CLOCHE-A206) and F7 (CLOCHE-A207) in
CLOCHE-B48; F8 (CLOCHE-A209), F9 (CLOCHE-A210) and F10 (CLOCHE-A211) in
CLOCHE-B50; F11 (CLOCHE-A212) in CLOCHE-B51. Authentication, roles and CLI
tenant selection are left to part 2 (section 3).

## 6. Rulings applied

| Question | Ruling | Applied in |
|---|---|---|
| CLOCHE-Q163 Who deploys? | CLOCHE-A182: both, self-hosted first | G3, 4.2 RLS, 4.4 `single_user`, 4.5 known gap |
| CLOCHE-Q164 User in several tenants? | CLOCHE-A183: yes, many-to-many | G1, 4.1 |
| CLOCHE-Q165 Local mode with no setup? | CLOCHE-A184: install script prompts for the initial user; `cloche init` mostly unchanged, may set up local credentials | G4, 4.4, 4.6, 4.8 |
| CLOCHE-Q166 Where does project code come from? | CLOCHE-A185: git remotes; Cloche project repo separate from customer code repos; daemon checks out and syncs; UI for linking needed | G5, 3, 4.3 |
| CLOCHE-Q167 Container isolation and host workflows | CLOCHE-A186: shared runtime now, separate runtime per tenant long term | 3, 4.5 |
| CLOCHE-Q168 Storage backend | CLOCHE-A187: PostgreSQL | G6, 4.2, 4.8 |
| CLOCHE-Q169 Whose credentials? | CLOCHE-A188: each tenant supplies its own | 4.5, 4.6 |
| CLOCHE-Q170 Budgets | CLOCHE-A189: caps per agent/key; no global cap across tenants | 3, 4.7 |
| CLOCHE-Q188 Host workflows on a shared daemon | CLOCHE-A195: run in a per-tenant host container; single-user installs keep running them on the host | 4.4, 4.5 |
| CLOCHE-Q189 Host-path projects | CLOCHE-A196: git remotes everywhere | G5, 4.3, 4.4, 4.8 |
| CLOCHE-Q190 Where repo links live | CLOCHE-A197: `config.toml` in the project repo; daemon mirrors it | 3, 4.1, 4.3 |
| CLOCHE-Q191 Master key source | CLOCHE-A198: key file on the daemon host | 4.1, 4.4, 4.6 |
| CLOCHE-Q192 Laptop storage | CLOCHE-A199: PostgreSQL everywhere; SQLite only to migrate, then removed | G6, 4.2, 4.4, 4.5, 4.8 |
| CLOCHE-Q201 Local-path remotes on a laptop | CLOCHE-A206: accepted on `single_user` daemons only; migration uses the path when there is no network remote | 4.3, 4.4, 4.8 |
| CLOCHE-Q202 Project repo as the only code repo? | CLOCHE-A207: always separate; the single-repo shape is deprecated, to keep Cloche config out of code bases | 4.3, 4.4, 4.8 |
| CLOCHE-Q204 How existing single-repo projects move | CLOCHE-A209: the migration splits them automatically; no deprecation window | 4.3, 4.8 |
| CLOCHE-Q205 Where a new project repo lives on a laptop | CLOCHE-A210: the user makes it; `cloche init` runs in an empty or new directory, `cloche repo add` links code repos | 4.3, 4.4 |
| CLOCHE-Q206 Does a split remove `.cloche/` from the code repo? | CLOCHE-A211: no; leave it, `cloche doctor` and run output warn until the user removes it | 4.3, 4.8 |
| CLOCHE-Q207 Where the migration puts split project repos | CLOCHE-A212: the install script prompts per project, suggesting `../<repo>-cloche/`; `--yes` or a non-interactive run accepts the suggestions | 4.3, 4.8 |

---

# Part 2: Identity and access

Part 2 builds on part 1's tenants, users and memberships (4.1). It defines who
may do what (roles), how people prove who they are (web login, CLI API keys),
how the CLI finds and talks to a remote daemon, and how the daemon's own
workloads (containers, DRAs, host steps, runners) authenticate. It also gives
each existing token mechanism a disposition.

Questions I1 to I8 were asked in Saga batch CLOCHE-B52 and are all answered.
Each section cites the ruling it relies on, and section 16 lists them. Seven
rulings took the recommended option. One did not: the operator is a
superuser who can see and act in every tenant (CLOCHE-A213, section 9.1).

## 7. Problem: what authenticates today

| Mechanism | Where | What it proves | Gap in a shared daemon |
|---|---|---|---|
| **None (gRPC)** | `cloched` gRPC on `0.0.0.0:50051` (`config.DefaultAddr`, bound to all interfaces so containers reach it via `host.docker.internal`). Every client uses `insecure.NewCredentials()` (`cmd/cloche/main.go`, `cmd/clo/main.go`, `internal/agent/session.go`) | Nothing | Anyone on the network can run, stop, purge or `Shutdown`. Container RPCs (`AgentSession`, `Get/SetContextKey`, `GetStepInputs`, `AskHelp`, `Complete`) trust the `task_id`/`attempt_id`/`run_id` the caller sends, so one container can write another run's context |
| **None (dashboard)** | HTTP listener (`[daemon] http`, default `localhost:8080`), `internal/adapters/web` | Nothing. `docs/SAFETY.md` says to bind it to loopback | Anyone who reaches it can stop, delete and start runs |
| **Dashboard token** | *Removed.* Added in `cae6ee6` (daemon-wide token, login page, Origin check, `cloche dashboard token`) and removed in `80d176c` ("auth comes back as its own story") | n/a | This part is that story |
| **Signal token** | `internal/signal/token.go`: one random `clo_sig_…` token per project, a `0600` file under `~/.config/cloche/signal-tokens/`, shown and rotated by `cloche signals token [--rotate]` | Caller may post signals and use `tasks/create|update` and `questions/*` for that project | Keyed by host path, which part 1 removes (4.3). Lives on the daemon's disk, so a remote user or a tenant host container cannot read it. Not tied to a person, so nothing records who used it |
| **MCP run token** (`internal/mcpauth`) | `hex(HMAC-SHA256(secret, run_id))`, given to containers as `CLOCHE_MCP_TOKEN` for `POST /mcp` (`ask_user`) | Caller is that run | Sound. Carries no tenant, so it relies on the run lookup |
| **DRA credential** (`internal/draauth`) | Signed claims `{run, project (a path), dra}`, domain-separated (`cloche-dra-v1`), given as `CLOCHE_DRA_TOKEN` for `/api/dra/*`, honoured only while the run is active | Caller is that DRA wake-up | Sound. `project` is a host path. Part 1 (4.2) already adds the project ID |

Both HMACs use one secret that `cloched` generates at each start
(`cmd/cloched/main.go`, `mcpSecret`). A restart therefore invalidates them,
which is harmless, because startup fails stale runs (`FailStaleRuns`).

## 8. Goals and non-goals

Goals:

- A1. Every request to the daemon, over gRPC or HTTP, is authenticated and
  carries an **identity** (a user, a service key, or a run) and **one tenant**
  (4.1). The store scope of 4.2 is derived from that, never from a request
  field.
- A2. A **role per membership** decides what a user may do in a tenant, and an
  explicit operator capability covers daemon-wide actions and, per
  CLOCHE-A213, every tenant.
- A3. **Web UI login** with server-side sessions.
- A4. **API keys** for the CLI, with a defined lifecycle: issue, list, expiry,
  rotation, revocation, storage on both sides.
- A5. The CLI can **target a remote daemon** and choose a tenant, over an
  encrypted connection.
- A6. Containers, DRAs, host steps and (in part 3) runners authenticate with
  short-lived, narrowly scoped credentials that the daemon mints.
- A7. A laptop install stays as simple as part 1 promised (CLOCHE-A184): the
  install script and `cloche init` set up the local credential, and the user
  never handles it by hand.

Non-goals:

- Fine-grained, per-project permissions or custom roles.
- Federation between daemons.
- The UI screens themselves (user lists, key pages). This part defines the
  model and API they use.
- The runner protocol. Part 3 defines it; section 12.5 only fixes how a runner
  proves who it is.
- A KMS for the master key (CLOCHE-A198 keeps a key file).

## 9. Roles and permissions

### 9.1 Roles

Two kinds of authority are kept apart:

- **Tenant roles** live on `memberships.role`. A user has exactly one role in
  each tenant they belong to (CLOCHE-A183). The roles are `admin`, `member`
  and `viewer` (CLOCHE-A214):
  - **viewer** reads projects, runs, logs and usage. It covers stakeholders
    and auditors who should watch but never spend the tenant's budget.
  - **member** also starts and stops runs, drives the loop, answers
    questions, creates tasks and registers projects.
  - **admin** also manages members, credentials, budget caps, service keys,
    tenant settings and project purge.
- **Operator** is a flag on `users` (`users.operator`), not a tenant role. It
  covers daemon-wide administration (tenants, user accounts, daemon health
  and shutdown) and, per **CLOCHE-A213**, it is a **superuser**: an operator
  can see and act in every tenant with the rights of that tenant's `admin`,
  without being a member. This makes support easy for a self-hosted team.

**Consequences of CLOCHE-A213**, settled here from the ruling and part 1:

- An operator acting in a tenant goes through the same scoped store path as
  anyone else (4.2): the request's principal carries the chosen tenant, and
  the adapter sets `cloche.tenant_id` to it. Operator access is *not* the
  RLS-bypassing maintenance role, so a missed scope still returns nothing.
- Operator access does not appear in the tenant's member list. What an
  operator *changes* is attributed to them, as any action is (a run's
  starter, a revoked key's revoker), and it is written to the daemon-wide
  audit log and the tenant's (14). Operator *reads* are not reported to the tenant; that is
  the trade the ruling accepted.
- Nobody, an operator included, can read back a stored credential's secret
  (4.6). The superuser can replace a credential, not exfiltrate it through
  the application.
- **Known gap for hosted use.** A superuser operator does not fit the
  hostile-tenant model of CLOCHE-A182: tenants cannot know who reads their
  code. As with the shared runtime (4.5), this is acceptable for the
  self-hosted shape and must change before Cloche is offered to unrelated
  customers. The permission table (below) keeps operator access as one
  separate column, so that later change is a change to one column, not to
  every check.

A tenant always has at least one `admin`. Removing or demoting the last one is
refused.

On a `single_user` daemon (4.4) the install-created user is both the
tenant's `admin` and an operator, so nothing is ever refused to them.

### 9.2 Permission matrix

✓ = allowed. "Own" = only the caller's own items. Roles per CLOCHE-A214; the
operator column per CLOCHE-A213. "Operator" means an operator acting without
a membership; an operator who is also a member gets the union of both.

| Action | viewer | member | admin | operator |
|---|---|---|---|---|
| View projects, tasks, runs, logs, diffs, usage, ledger, attention, intent docs | ✓ | ✓ | ✓ |✓ |
| Stream logs, open run console read-only | ✓ | ✓ | ✓ |✓ |
| Start, stop, resume and extract runs; `run-once`, `trigger`, release/close tasks | | ✓ | ✓ |✓ |
| Enable, disable, resume the loop; quiesce runs | | ✓ | ✓ |✓ |
| Answer questions and help threads; reply to threads | | ✓ | ✓ |✓ |
| Create and update tasks; post signals | | ✓ | ✓ |✓ |
| Read/write context keys | | ✓ | ✓ |✓ |
| Delete containers of the tenant's runs | | ✓ | ✓ |✓ |
| Register a project, `set-remote`, `repo add` (registration side), trigger sync | | ✓ | ✓ |✓ |
| Purge a project, delete a project | | | ✓ |✓ |
| Create, replace, delete agent and git credentials; set budget caps (4.6, 4.7) | | | ✓ |✓ |
| See that a credential exists (kind, name, created, last used) | | ✓ | ✓ |✓ |
| Read a credential's secret value | | | | |
| Invite, remove members; change roles | | | ✓ |✓ |
| Create, list, revoke **service keys** of the tenant (10.4, CLOCHE-A218) | | | ✓ | ✓ |
| Tenant settings (help channels, git identity, concurrency) | | | ✓ |✓ |
| Create, configure, drain, delete the tenant's **own runner pools**; create their enrolment codes; revoke their runners (21.1; second phase, CLOCHE-A226) *(added by part 3)* | | | ✓ | ✓ |
| Create, configure, drain, delete **operator runner pools**; choose the tenants they serve; revoke any runner (21.1, CLOCHE-A226) *(added by part 3)* | | | | ✓ |
| Manage own API keys and own web sessions | ✓ | ✓ | ✓ | ✓ |
| Create, rename, suspend, delete tenants | | | | ✓ |
| Create, suspend, delete user accounts; set operator flag | | | | ✓ |
| Add the first admin to a new tenant | | | | ✓ |
| Daemon status, version, `Shutdown`, daemon-wide maintenance | | | | ✓ |
| Read and act in any tenant without being a member (CLOCHE-A213) | | | | ✓ |

Nobody, including an admin or an operator, can read back a stored
credential's secret (4.6). It can only be replaced.

Every gRPC method and HTTP route maps to exactly one row. The mapping is a
table in code (method name → required permission), checked by one
interceptor (gRPC) and one middleware (HTTP). A method missing from the table
is refused, so a new RPC cannot ship unauthenticated by accident. A test
enumerates the registered gRPC methods and HTTP routes and fails on any that
is not in the table.

## 10. API keys

### 10.1 Shape and storage on the daemon

An API key is a random secret with a visible prefix and lookup ID:

```
clo_<kind>_<key_id>_<secret>
    kind:   u (user key), s (service key)
    key_id: 12 base32 chars, public, used for lookup and display
    secret: 32 random bytes, base32
```

The prefix makes leaked keys easy to find with secret scanners and in logs.
The daemon stores only `key_id` and `SHA-256(secret)` (a slow hash buys
nothing for 256-bit random secrets), and compares in constant time, as the
signal token does today. A key cannot be shown again after it is issued.

`api_keys` table:

| Column | Meaning |
|---|---|
| `key_id` | public ID, primary key |
| `secret_hash` | SHA-256 of the secret |
| `kind` | `user` or `service` |
| `user_id` | owner, for user keys |
| `tenant_id` | the one tenant the key acts in (CLOCHE-A216); null only for an operator key (10.2) |
| `role` | the most the key may do: for a user key at most the owner's current role in that tenant (or `admin` if the owner is an operator, CLOCHE-A213), checked on every request, so demoting a user demotes their keys |
| `project_id` | optional, service keys only: confines the key to one project |
| `scopes` | optional, service keys only: `signals:write`, `tasks:write`, `questions:write`, `read` (CLOCHE-A218) |
| `name` | human label, e.g. `laptop`, `ci-github` |
| `created_at`, `created_by`, `expires_at`, `last_used_at`, `last_used_ip`, `revoked_at` | lifecycle and audit |

API keys are a tenant table and carry RLS like the rest (4.2), except that
the authentication lookup by `key_id` runs before a tenant is known, in the
daemon-only role.

### 10.2 Scope

**A user key acts in exactly one tenant** (CLOCHE-A216). A user in three
tenants holds three keys, one per CLI profile (11.1). A stolen key exposes one
tenant, and the tenant's admin can see and revoke it (member keys are listed
on the tenant's member page). The profile fixes the tenant, so no `--tenant`
flag is needed on each call.

Operator keys follow the same rule:

- Daemon-wide operator methods (tenants, accounts, `Shutdown`, 9.2) need a
  key with **no tenant** (`tenant_id` null), owned by an operator. It can
  call only operator methods.
- To act inside a tenant, an operator who is not a member creates a key for
  that tenant like anyone else (`cloche login` picks the tenant, 11.2). Its
  role is `admin` while the owner keeps the operator flag (CLOCHE-A213), and
  it is listed on that tenant's key page like any other key acting there, so
  the tenant's admins can see and revoke it. Clearing the operator flag
  demotes such keys to nothing, and they stop working.
- On a `single_user` daemon, the one local key is issued with both the
  tenant and the operator capability, so the laptop user has one key.

### 10.3 Lifecycle

- **Issue.** From the CLI login flow (11.2, CLOCHE-A219), from the web UI (key page), or
  `cloche auth key create --name <n> [--role viewer] [--expires 90d]`. A key
  is shown once.
- **Expiry** (CLOCHE-A217). Every key has an expiry, 90 days by default. A
  tenant admin may set a tenant maximum (default 1 year), and the CLI warns
  from 14 days before expiry. Tenantless operator keys use a daemon-wide
  maximum with the same default, set in the daemon config. The laptop key from the install
  script is the exception: it does not expire, because it never leaves the
  machine and a laptop user should not be locked out by a calendar.
- **Rotation.** `cloche auth rotate [--profile p]` creates a new key with the
  same tenant, role and name, stores it in the profile, then revokes the old
  one. There is no overlap window for user keys: the CLI swaps atomically.
  Service keys rotate with an optional overlap (`--grace 24h`), so an
  external system can be updated before the old key stops working.
- **Revocation.** `cloche auth key revoke <key_id>`, or the web UI. It takes
  effect on the next request: there is no cache of key validity longer than
  a few seconds. Who can revoke: the owner (own keys), a tenant admin (any
  key acting in the tenant), an operator (any key, CLOCHE-A213; recorded in
  the daemon-wide audit log and in the tenant's).
- **Removal of a member** revokes their keys for that tenant. Suspending a
  user account revokes all their keys and sessions.
- **Last use** (`last_used_at`, IP) is updated at most once a minute per key
  and shown in key lists, so stale keys are easy to spot.

### 10.4 Service keys

Some callers are not people: a GitHub webhook relay posting signals, CI
creating tasks, a script answering questions. Today they use the per-project
signal token. **Tenant-owned service keys** replace it (CLOCHE-A218). A
service key belongs to the tenant, not to a person, so it survives people
leaving. It can be confined to one project and to scopes (`signals:write`,
`tasks:write`, `questions:write`, `read`), and its role is at most `member`.
A tenant admin creates, lists, rotates and revokes them. Signal intake,
`tasks/create|update` and `questions/*` accept a service key with the
matching scope, or a user key with `member` or above.

### 10.5 Storage on the client

The CLI keeps keys in `~/.config/cloche/credentials` (TOML, one table per
profile), created with mode `0600` in a `0700` directory, the same pattern as
`signal-tokens/` today. It never writes a key to `config`, the project repo,
or the environment of a run. `CLOCHE_API_KEY` in the environment overrides
the file, for CI. OS keychain storage is not in this part. It can be added
later behind the same lookup.

## 11. The CLI and a remote daemon

### 11.1 Profiles and targeting

The CLI's connection settings move from `CLOCHE_ADDR` alone to **profiles** in
`~/.config/cloche/config`:

```toml
default_profile = "work"

[profile.local]
url    = "https://127.0.0.1:50051"   # written by the install script
tenant = "me"

[profile.work]
url    = "https://cloche.example.org"
tenant = "platform"
```

Resolution, first match wins: flags (`--profile`, `--url`, `--tenant`), then
environment (`CLOCHE_PROFILE`, `CLOCHE_URL`, `CLOCHE_TENANT`, and
`CLOCHE_ADDR` as a deprecated alias of `CLOCHE_URL`), then
`default_profile`. The key comes from the profile's entry in `credentials`,
or `CLOCHE_API_KEY`. The key already fixes the tenant (CLOCHE-A216), so `tenant` in a profile is a check, not a
choice: a mismatch is an error that names both.

`cloche status` and `cloche doctor` print the profile, URL, tenant, user and
key expiry they used.

**Which project.** Remote users have no meaningful cwd (4.3). The CLI names
a project with `--project <slug>`. Without it, it looks for a project repo
in the cwd (a directory with `.cloche/`) and asks the daemon for the
tenant's project whose `config_url` matches that repo's `origin` URL or, on a
`single_user` daemon, its path (CLOCHE-A206). No match, or more than one, is
an error that lists the candidates. The CLI no longer sends `project_dir`.

### 11.2 Login flow

**Browser approval, with paste as a fallback** (CLOCHE-A219).

```
$ cloche login https://cloche.example.org
Open https://cloche.example.org/cli-login?code=WDJB-MJHT and approve.
Waiting... approved by alice in tenant "platform".
Saved profile "cloche-example-org" (key clo_u_7Q2M…, expires 2027-03-04).
```

1. The CLI calls an unauthenticated `StartCLILogin` with a key name and its
   hostname, and gets a short user code, a device code and a poll interval.
2. The user opens the URL, logs in to the web UI if needed (12.1), picks a
   tenant (if they are in several; an operator may pick any tenant,
   CLOCHE-A213) and a role (at most their own), and
   approves. The page shows the code, the CLI hostname and the request time,
   so the user can tell it is their own request.
3. The CLI polls `PollCLILogin` with the device code and receives the new key
   once. Codes expire after 10 minutes and are single-use.

Fallback: `cloche login <url> --key -` reads a key that the user created on
the web key page, for machines without a browser.

On a laptop, the install script creates the user and tenant (4.4) and
writes the `local` profile and its key directly. There is no login step
(CLOCHE-A184). `cloche init` checks that the profile works, and repairs it by
issuing a new local key if the daemon's database has none for it (it runs on
the daemon's host as the daemon's OS user, which is what authorises it).

### 11.3 Transport security

API keys and session cookies are bearer credentials, so they must not cross
a network in clear. **The daemon serves TLS itself** on both the gRPC and
HTTP listeners (CLOCHE-A220).

- An operator configures `[daemon.tls] cert` and `key` (their own CA or a
  public certificate), or puts a reverse proxy in front and binds the daemon
  to loopback.
- The daemon **refuses to start** with a non-loopback listener in plain text,
  unless `[daemon.tls] insecure_behind_proxy = true` declares that a proxy
  terminates TLS (then it trusts `X-Forwarded-*` only from configured proxy
  addresses).
- On a laptop, the install script generates a self-signed certificate for
  `localhost`, `127.0.0.1` and `host.docker.internal`, and pins it in the
  `local` profile (`ca = …`), so laptop traffic is encrypted with no user
  step. Containers get the same CA.
- The CLI verifies certificates normally, and a profile may pin a CA file for
  private CAs. There is no "skip verification" flag.

The gRPC listener must stay reachable from containers (that is why it binds
`0.0.0.0` today). With every RPC authenticated (9.2) and TLS on, that
exposure no longer hands out control of the daemon.

## 12. Authentication of each kind of caller

Every request ends up with a **principal**: `{kind, user_id | key_id |
run_id, tenant_id, project_id?, role or scopes}`. The gRPC interceptor and
the HTTP middleware build it, the permission table (9.2) checks it, and the
store scope (4.2) comes from it.

| Caller | Presents | Principal |
|---|---|---|
| CLI user | `authorization: Bearer clo_u_…` (gRPC metadata or HTTP header) | user, key's tenant and role |
| Web UI user | session cookie (12.1) | user, the tenant selected in the UI, membership role (`admin` for an operator, CLOCHE-A213) |
| External system | `Bearer clo_s_…` | service key, tenant, optional project, scopes |
| Container step, DRA wake-up | run credential (12.2) | run, its tenant and project, run scopes |
| Host step | run credential (12.3) | run, its tenant and project, host-run scopes |
| Runner (part 3) | runner key over TLS (12.5) | runner |

### 12.1 Web UI login

**Local passwords now, OIDC as a second login provider later**, both feeding
the same session model (CLOCHE-A215). OIDC (Google, Okta, Keycloak) is a
later provider that creates the same sessions; it is not built in this part.

- Passwords are hashed with argon2id. Login attempts are rate-limited per
  account and per source address. Accounts are created by invitation: an
  operator (new tenant's first admin) or a tenant admin creates an invite,
  which yields a one-time link, valid 7 days, where the invitee sets a
  password. An existing account that is invited to a second tenant just gets
  the membership (CLOCHE-A183).
- Password reset is an operator or tenant-admin action that issues a fresh
  one-time link. There is no email in this part, so links are passed on by
  hand.
- On a laptop the user never types a password: `cloche dashboard` (an
  authenticated CLI call) asks the daemon for a one-time login link, valid 60
  seconds, and opens it. This works on every daemon, so a CLI user can always
  reach the UI without a password.
- **Sessions** are random IDs in an `HttpOnly`, `Secure`, `SameSite=Lax`
  cookie, stored server-side (`web_sessions`: hashed ID, user, selected
  tenant, created, last seen, expiry). Idle timeout 12 hours, absolute 7
  days. Logout and revocation delete the row. A user can list and end their
  sessions.
- **CSRF.** State-changing routes require a matching `Origin` (as the removed
  `cae6ee6` implementation did) and a JSON content type. Bearer-key requests
  are exempt, because a browser cannot attach them by itself.
- **Tenant switching.** The UI shows a tenant picker for users with several
  memberships, and for operators, whose picker lists every tenant
  (CLOCHE-A213). The selected tenant is part of the session, and every page
  and API call is scoped by it. Project URLs carry the tenant slug
  (`/t/<tenant>/<project>/…`), so a shared link opens the right tenant or
  fails with *not found*.

### 12.2 Containers and DRAs: the run credential

Today two HMAC credentials (MCP and DRA) cover HTTP, and container gRPC calls
have none. This part unifies them into one **run credential** and puts it on
every call a run makes:

- `internal/runauth` (replacing `mcpauth` and `draauth`) mints signed claims
  `{v, run_id, attempt_id, task_id, tenant_id, project_id, kind, dra?,
  scopes}` with a per-kind domain-separation prefix, under the daemon's
  start-time secret as today. `kind` is `container`, `dra` or `host`.
- The daemon injects one token, `CLOCHE_RUN_TOKEN`, into every container.
  `cloche-agent`, `clo` and the agent session client send it as gRPC
  metadata. The `/mcp` endpoint and `/api/dra/*` accept it in place of
  `CLOCHE_MCP_TOKEN` and `CLOCHE_DRA_TOKEN`, which stay as aliases for one
  release.
- Container RPCs (`AgentSession`, `GetContextKey`, `SetContextKey`,
  `ListContextKeys`, `GetStepInputs`, `AskHelp`, `Complete`) take `run_id`,
  `task_id` and `attempt_id` **from the credential**, and ignore or reject
  request fields that disagree. This closes the cross-run gap in section 7.
- A run credential is honoured only while its run is active (as `draauth`
  is today) and can call only the methods for its `kind`. A container
  credential cannot start runs, list projects or read another run. A `dra`
  credential keeps today's DRA API scope.
- The secret stays per daemon start. A restart fails running runs anyway.

### 12.3 Host steps and the tenant host container

Host steps call the CLI (`cloche run`, `cloche tasks create`, `cloche
questions ask`, …) and today authenticate, where they do at all, with the
signal token read from the daemon's disk.

- Every host step process gets `CLOCHE_RUN_TOKEN` of kind `host`, plus
  `CLOCHE_URL`, in its environment. The CLI uses it when no user key is
  configured. A `host` credential acts as `member` in the run's tenant,
  limited to the run's project, for as long as the host run is active. That
  is what the autonomous loop needs (start child runs, create and update
  tasks, ask questions), and no more: it cannot manage members, keys or
  credentials, or purge.
- This is identical on a `single_user` daemon (steps on the host) and in a
  **tenant host container** (CLOCHE-A195). The tenant host container itself
  holds no standing credential: the daemon starts each host step in it with
  that step's run credential. This is the "credential scoped to the tenant"
  that 4.5 asked part 2 to define.
- Scripts that today run `cloche signals token` to get a bearer for
  `curl` use `$CLOCHE_RUN_TOKEN` instead.

### 12.4 Daemon-internal calls

The daemon calling itself (the engine dispatching through its own gRPC
server, the orchestration loop) does not go over the network and needs no
token. Daemon-wide maintenance keeps the separate RLS-bypassing role of 4.2.

### 12.5 Runners (part 3)

Part 3 designs remote workflow runners. For identity, this part fixes only:

- A runner **enrols** with a one-time enrolment code (valid 1 hour) created
  by whoever may own runners, and receives a **runner key**
  (`clo_r_<key_id>_<secret>`, stored hashed like API keys, rotatable and
  revocable, `last_used` tracked).
- The runner connects out to the daemon over TLS (11.3) and presents the
  runner key. The daemon never trusts a runner's claims about tenants: it
  sends each job with its run credentials (12.2), which the runner passes to
  the job's containers unchanged.
- Whether runners belong to a tenant or to the operator, and so who creates
  enrolment codes, is a part 3 question. It does not change the mechanism.

## 13. Disposition of existing mechanisms

| Mechanism | Disposition |
|---|---|
| Unauthenticated gRPC | **Replaced.** Every method needs a principal (12) and a permission (9.2). Clients switch from `insecure.NewCredentials()` to TLS (11.3) plus a bearer key |
| Unauthenticated dashboard | **Replaced** by web sessions (12.1). `docs/SAFETY.md` "bind it to loopback" advice is rewritten |
| Dashboard token (`cae6ee6`, removed in `80d176c`) | **Not revived.** Its Origin check carries into 12.1. Its daemon-wide shared token is replaced by per-user login |
| Signal token (`internal/signal/token.go`, `cloche signals token`) | **Replaced** by service keys (10.4, CLOCHE-A218) for external systems and by `CLOCHE_RUN_TOKEN` (12.3) for host steps. The migration (4.8) turns each existing project token into a service key of that project with scopes `signals:write`, `tasks:write`, `questions:write`, *keeping the same secret value accepted* under its old `clo_sig_` form (looked up by its hash, since it has no key ID) until it is rotated, so configured webhooks keep working. `cloche signals token` becomes `cloche auth service-key …`, with the old command printing the replacement for one release |
| `internal/mcpauth` | **Absorbed** into `internal/runauth` (12.2). `CLOCHE_MCP_TOKEN` stays as an alias for one release |
| `internal/draauth` | **Absorbed** into `internal/runauth` as kind `dra`, with tenant and project IDs instead of the path (4.2). `CLOCHE_DRA_TOKEN` stays as an alias for one release |
| Slack app tokens (`[[help.channel]] app_token_env`) | **Not an inbound credential**, so out of this mechanism. They become tenant credentials (4.6) with the per-tenant help config (4.5) |

## 14. Migration and laptop installs

Added to part 1's migration (4.8) and install script (4.4):

1. The install-created user gets the tenant's `admin` role and the operator
   flag (9.1, CLOCHE-A213, CLOCHE-A214).
2. The install script generates the local TLS certificate (11.3), issues a
   non-expiring local user key (10.3, exempt from CLOCHE-A217), and writes the `local` profile and
   `credentials` file (11.1). The user sees no prompt beyond 4.4's.
3. Each signal token in `signal-tokens/` becomes a service key (13), mapped
   to its project through the same `project_dir` mapping as step 3 of 4.8.
   The directory is kept as a backup and no longer read.
4. Old CLIs (no key, plain gRPC) get a clear error naming `cloche login` or
   the install script.

An audit log (`auth_events`: logins, failed logins, key created, rotated,
revoked, role changes, invitations) is written per tenant, and operator-level
events daemon-wide. Every state-changing action an operator takes inside a
tenant without being a member is written to both. Operator reads are not
logged to the tenant (9.1, CLOCHE-A213). Tenant admins see their tenant's
events in the UI.

## 15. Open questions for part 2

None. Questions I1 to I8 were asked in Saga batch CLOCHE-B52 and answered:
I1 (CLOCHE-A213), I2 (CLOCHE-A214), I3 (CLOCHE-A215), I4 (CLOCHE-A216), I5
(CLOCHE-A217), I6 (CLOCHE-A218), I7 (CLOCHE-A219), I8 (CLOCHE-A220).

Settled here without a question, because existing code, docs or rulings
already decide them:

- Every request is authenticated, laptop included: the gRPC port binds all
  interfaces so containers can reach it (`config.DefaultAddr`), so
  "loopback is trusted" does not hold, and CLOCHE-A184 already expects
  `cloche init` to set up local credentials.
- Keys are stored hashed on the daemon and in a `0600` file on the client,
  following the signal token's existing pattern (`internal/signal/token.go`,
  `docs/SAFETY.md`).
- Run credentials stay stateless HMACs under a per-start secret, the design
  `mcpauth` and `draauth` already use, extended with tenant and project IDs
  as 4.2 requires.
- How a superuser operator reaches a tenant (9.1, 10.2): through the normal
  scoped path with that tenant's ID, never the RLS-bypassing maintenance
  role, and through ordinary one-tenant keys. Both follow from CLOCHE-A213
  together with 4.2 and CLOCHE-A216.

## 16. Rulings applied (part 2)

| Question | Ruling | Applied in |
|---|---|---|
| CLOCHE-Q208 Cross-tenant operator? | CLOCHE-A213: operator is a superuser who can see and act in every tenant; known gap for hosted use | A2, 9.1, 9.2, 10.1, 10.2, 10.3, 11.2, 12, 12.1, 14 |
| CLOCHE-Q209 Tenant roles | CLOCHE-A214: `admin`, `member`, `viewer` | 9.1, 9.2, 14 |
| CLOCHE-Q210 Web UI login | CLOCHE-A215: argon2id passwords by invite link now, OIDC later on the same sessions | 12.1 |
| CLOCHE-Q211 Key bound to one tenant? | CLOCHE-A216: one tenant per key | 10.1, 10.2, 11.1 |
| CLOCHE-Q212 Key expiry | CLOCHE-A217: 90 days default, tenant maximum (default 1 year), 14-day warning, laptop key exempt | 10.3, 14 |
| CLOCHE-Q213 Replacement for signal tokens | CLOCHE-A218: tenant service keys, optionally per project, scoped, at most `member` | 9.2, 10.1, 10.4, 13, 14 |
| CLOCHE-Q214 Getting a key into the CLI | CLOCHE-A219: browser approval, `--key -` paste fallback | 10.3, 11.2 |
| CLOCHE-Q215 TLS | CLOCHE-A220: the daemon serves TLS; refuses plain text off loopback; self-signed and pinned on laptops | 11.3 |

---

# Part 3: Remote workflow runners

Part 3 lets a deployed Cloche run workflows on machines other than the
daemon's. It defines the runner model and its connection types, how runners
enrol, are scheduled and fail, how source, results, logs, container-to-daemon
traffic and secrets move between daemon and runner, where host workflows run,
and how tenants are kept apart on a runner. It builds on part 1's tenants and
isolation table (4.5) and on part 2's runner identity (12.5), TLS (11.3) and
run credentials (12.2).

**Status of this part: complete.** Both batches are answered: CLOCHE-B53
(CLOCHE-Q216 to CLOCHE-Q219) and CLOCHE-B54 (CLOCHE-Q220 to CLOCHE-Q226).
CLOCHE-A221 and CLOCHE-A223 shape the architecture: the daemon manages
local and remote runners through one abstraction, and a tenant's host
environment is a container image with a command-and-control shim that can
live on a machine other than the daemon's. The second batch settles the
rest: the daemon's own machine is reached through a local `cloche-runner`
too (CLOCHE-A225); pools are owned by operators first and by tenants in a
second phase (CLOCHE-A226); one host environment per tenant (CLOCHE-A227),
holding its own working copies and its tenant's host credentials
(CLOCHE-A228), on an extensible image (CLOCHE-A229), placeable on remote
runners from v1 (CLOCHE-A230); and the `local` pool serves tenants by
default (CLOCHE-A231). Section 29 lists every ruling.

## 17. Problem: where runs execute today

Every container a run uses, and every host step, runs on the daemon's own
machine:

- **One runtime, chosen at start.** `cmd/cloched/main.go:initRuntime` picks
  one `ports.ContainerRuntime` from `[daemon] runtime` / `CLOCHE_RUNTIME`:
  `docker` (`internal/adapters/docker`) or `local`
  (`internal/adapters/local`, which runs `cloche-agent` as a plain host
  process, with no container). The gRPC server and the container pool
  (`internal/adapters/docker/pool.go`) hold that one value.
- **The Docker adapter is the `docker` CLI on the daemon host.** Every
  operation is `exec.Command("docker", …)`: `create`, `cp`, `start`, `logs
  -f`, `wait`, `commit` (`runtime.go`, `extract.go`, `build.go`).
- **It assumes a shared filesystem.** `ports.ContainerConfig` carries host
  paths: `ProjectDir` (a clean-snapshot clone, tarred into `/workspace` by
  `copyProjectToContainer`), `HostProjectDir` (bind-mounted as
  `.cloche/runs/<run-id>`), `ExtraDirs` (local-path modules copied in),
  `Volumes` (a DRA's named session volume). Results come back the same way:
  `CopyFrom` of `.cloche/output` (`executor.go`), `CopyTarFrom` of
  `/workspace` for per-step snapshots (`snapshot.go`), and `docker cp` into a
  host worktree for extraction (`extract.go`). Images are built from the
  project's Dockerfile on the daemon host (`build.go:EnsureImageWithOutput`).
- **Containers dial back to the daemon.** The in-container agent opens the
  `AgentSession` stream and calls `GetContextKey`, `SetContextKey`,
  `GetStepInputs`, `AskHelp` and `Complete` on the daemon's gRPC port,
  reached as `host.docker.internal:50051` through `--add-host
  host.docker.internal:host-gateway` (`runtime.go`). The prompt adapter calls
  `/mcp`, and DRA wake-ups call `/api/dra/*`, on the HTTP port. Locked (DRA)
  containers reach those ports through their egress sidecar's
  `ForwardAddrs` (`ports.LockedConfig`).
- **Host steps are processes of the daemon.** `internal/host/executor.go`
  runs script and poll steps with `exec.CommandContext(ctx, "sh", "-c", …)`
  in the project directory, and agent steps through the prompt adapter, all
  inside `cloched`. The same executor writes run context straight into the
  store (`Store.SetContextKey`) and registers poll steps with the in-process
  `PollCoordinator`. Part 1 moves these processes into a tenant host
  container on shared daemons (4.5, CLOCHE-A195), still on the daemon host.
- **Credentials come from the daemon's environment.** `ANTHROPIC_API_KEY`
  is passed through from the daemon's environment, and the filtered
  `~/.claude` is `docker cp`'d in (`authfiles.go`). Part 1 replaces these
  with per-tenant credentials (4.6, CLOCHE-A188).
- **Containers outlive a run on the same host.** Failed runs and
  `--keep-container` runs keep their container for inspection, `DeleteContainer`
  and resume (`Commit` turns it into an image). DRA wake-ups reuse a named
  volume between wake-ups.

So one machine's CPU, memory and disk cap every tenant's concurrency, and
every tenant's code runs next to the daemon's database, data root and master
key file (4.6).

## 18. Goals and non-goals

Goals:

- W1. Containers of a run, and a tenant's host steps, can execute on
  **remote machines (runners)**, with the engine, executor decisions and
  workflow DSL unchanged.
- W2. **One runner abstraction in the daemon** that manages local and remote
  runners alike (CLOCHE-A221), reached through several **connection types**
  (local, static, SSH now; AWS, GCP next, CLOCHE-A222), with a stated way to
  add more.
- W3. Defined **enrolment, authentication, scheduling, capacity and failure
  handling** for runners.
- W4. A defined path for each kind of data: source, images, secrets, run
  files, logs, container-to-daemon traffic (KV, agent session, MCP, DRA),
  results and snapshots.
- W5. **Host and container workflows stay separate**, but a tenant's **host
  environment** is a container image driven by a shim, placed like any other
  environment, so it may live off the daemon's machine (CLOCHE-A223).
  **Tenant isolation on runners** holds the line part 1 drew (4.5,
  CLOCHE-A186).
- W6. A laptop install behaves exactly as today: everything runs on the
  laptop, with no network hop and no setup (CLOCHE-A184).

Non-goals:

- Changing the workflow DSL or the container image contract (as in part 1).
- An image registry. Runners build images themselves (23.3). A registry can
  be added later as a cache.
- Kubernetes or Nomad as a runner type. Section 20.3 shows how such a type
  would be added; none is designed here.
- Moving the daemon itself, its database or its own project clones off the
  daemon host. High availability stays out of scope (section 3).
- Running the host workflow *engine* outside the daemon. The daemon keeps
  deciding which host step runs next; only the step's processes move (19.5).
- The web UI screens for runners and pools. This part defines the model and
  API they use (part 4 builds tenant administration screens).

## 19. Runner architecture

### 19.1 Terms

| Term | Meaning |
|---|---|
| **Environment** | A place where a workflow's processes execute, driven through a shim. Two kinds: a **run container** (one per run of a container workflow, today's agent container) and a **host environment** (long-lived, runs a tenant's host workflows, CLOCHE-A223). |
| **Shim** | The process inside an environment that the daemon commands. In a run container it is today's `cloche-agent`. In a host environment it is `cloche-agent host` (19.5). Both talk to the daemon only over the run-credential-authenticated session (12.2, 12.3). |
| **Runner** | A `cloche-runner` process on a machine with a Docker engine. It creates, supervises and removes environments on that machine for the daemon. A runner is a principal of its own (12.5). |
| **Runner manager** | The daemon component (`internal/runners`) that is the single abstraction over every runner, local or remote (CLOCHE-A221): it tracks runners, places environments, and starts and stops machines through providers. |
| **Pool** | A named set of runners with one connection type and one owner, and the settings to grow and shrink it. Placement picks a pool, then a runner in it. |
| **Connection type** | How a pool's runners come to exist and reach the daemon: `local`, `static`, `ssh`, `aws`, `gcp` (section 20). Implemented by a *provider*. |
| **Placement** | The runner an environment is bound to. Fixed when it starts, kept for its life (22.3). |

### 19.2 Overview

CLOCHE-A221 asks that runners be managed by a process local to the Cloche
host, while what they execute may be local or on another machine (an EC2
instance, an SSH host), with one daemon abstraction for both. CLOCHE-A223
asks that a tenant's host environment follow the same model as container
environments: an image with a shim for command and control, which may sit on
a machine separate from the main Cloche service. The architecture has four
layers:

1. **Daemon** (`cloched`). The engine, the container executor and the host
   executor decide what runs, exactly as today. They no longer start
   processes or containers themselves: they ask the runner manager for an
   environment.
2. **Runner manager**, in the daemon. One interface for every runner. It
   holds the runner connections, the pools and the providers, and chooses
   placements (section 22).
3. **Runners**. One `cloche-runner` per machine. The daemon's own machine
   has one too (the `local` pool), started by `cloched` as a child process
   (CLOCHE-A225).
4. **Shims**, one per environment, which run the actual steps and talk back
   to the daemon through the runner's relay (23.4).

```
                     ┌──────────────────── daemon host ─────────────────────┐
 CLI / web UI ─TLS─▶ │ cloched                                              │
                     │  ├─ engine, container executor, host executor        │
                     │  │      │ "give me an environment for this run"      │
                     │  │      ▼                                            │
                     │  ├─ runner manager ─ pools, placement, providers     │
                     │  │      │  (static, ssh; aws, gcp next)              │
                     │  │      │ RunnerService (one protocol, 23.1)         │
                     │  ├─ PostgreSQL, data_root, master key file           │
                     │  │      │                                            │
                     │  └──────┼── unix socket ──▶ cloche-runner (local) ───┼─▶ run containers,
                     │         │                     (CLOCHE-A225)          │   host environments
                     └─────────┼────────────────────────────────────────────┘   (same as below)
                               │  remote runners dial out:
                               │  one TLS stream each, multiplexed
             ┌─────────────────▼──────── runner host (static / ssh / EC2) ──────┐
             │ cloche-runner                                                    │
             │  ├─ docker adapter (same code as the daemon's today)             │
             │  ├─ image cache (built here, keyed by content hash)              │
             │  ├─ relay: one endpoint per tenant network (23.4)                │
             │  └─ log spool (survives disconnects)                             │
             │                                                                  │
             │  ┌──── tenant A network ─────────────┐  ┌── tenant B network ──┐ │
             │  │ host environment A                │  │ run containers       │ │
             │  │   shim: cloche-agent host         │  │   shim: cloche-agent │ │
             │  │ run containers                    │  │                      │ │
             │  │   shim: cloche-agent              │  │                      │ │
             │  │      │ gRPC + HTTP                │  │      │               │ │
             │  │      ▼                            │  │      ▼               │ │
             │  │ relay endpoint A ─────────────────┼┐ │ relay endpoint B ────┼┐│
             │  └───────────────────────────────────┘│ └──────────────────────┘││
             │                                       └───────────┬─────────────┘│
             │                 tunnelled over the runner's stream to the daemon │
             └──────────────────────────────────────────────────────────────────┘
```

The daemon keeps everything authoritative: the database, its clones,
logs, extraction worktrees, credentials at rest and the master key. A runner
keeps what its live environments need, a rebuildable image cache, spooled
log bytes not yet acknowledged, and (for a host environment) the volume that
holds that environment's working copies and the tenant host credentials the
environment carries while it runs (25.3, CLOCHE-A228).

### 19.3 Daemon side: one manager, environments resolved per run

Part 1 (4.5) replaced the one global runtime with a `RuntimeFor(tenantID)`
lookup, as the seam for a separate runtime per tenant (CLOCHE-A186). This
part replaces that lookup with the runner manager. *(This changes the lookup
that 4.5 names; 4.5 itself is left unchanged, and its tenant-level mapping
becomes the pool eligibility of 22.1.)*

- **Container workflows.** The container executor and the container pool ask
  `RuntimeFor(run)`, which returns a `ports.ContainerRuntime` bound to the
  run's placement. It is implemented once, by a **runner-backed adapter**
  (`internal/adapters/runner`), which implements `ports.ContainerRuntime`
  and the optional interfaces the executor uses (`ImageEnsurerWithOutput`,
  `ContainerCommitter`, `ContainerCopier`, `TerminalResizer`,
  `ContainerSizer`, and the pool's `CopyTarFrom`/`CopyTarTo`) by sending
  commands over the runner's stream (23.1).
- **Host workflows.** The host executor asks `HostEnvFor(run)` for a new
  port, `ports.HostEnvironment`, bound to the host environment that serves
  the run (25.2). Its one essential method is `Exec(ctx, ExecSpec)
  (Process, error)`: run a command line in a directory with an environment,
  stream its output, return its exit code. `executeScript`,
  `runSkipScript`, `runPollScript` and the prompt adapter of
  `executeAgent` call it in place of `exec.CommandContext`.
- **What does not change.** The engine, the executors' decisions, the
  store writes the host executor makes (`SetContextKey`, step results), the
  `PollCoordinator` and the orchestration loop all stay in the daemon, as
  they are today. Only process and container execution moves.
- **No daemon paths cross the boundary.** `ContainerConfig` and `ExecSpec`
  no longer carry host paths the runtime must open itself. The runner-backed
  adapter turns each path into a stream before it leaves the daemon (23.2).

Every runner, local or remote, is reached through this one adapter and one
protocol (CLOCHE-A225). Today's in-process `docker.Runtime` and the process
runtime become code that `cloche-runner` runs, not code the daemon calls.
So every laptop exercises the same path a remote runner uses, and the
difference between working with local and remote environments is kept to
the transport under the stream (CLOCHE-A231's note). The one behaviour a
user can see differ is live run-file sharing with a running container: the
local runner shares the daemon's filesystem and keeps today's bind mount of
`.cloche/runs/<run-id>`, so laptops see no change (W6, CLOCHE-A184), while
a remote runner copies the run directory in and back (23.2).

### 19.4 The runner process

`cloche-runner` is a new binary built from this repo. It links the existing
Docker adapter, so a container started on a runner is created with exactly
the same `docker create` arguments, wrapper (`gosu`), locked profile and
egress sidecar as on the daemon host today. It:

- connects to the daemon and keeps one multiplexed gRPC stream open: a
  remote runner dials out over TLS (12.5); the local runner is started by
  `cloched` as a supervised child process and connects over a Unix socket in
  `data_root`, with no key and no TLS (CLOCHE-A225). If it exits, `cloched`
  restarts it with backoff and treats the gap as a disconnect (24.1);
- reports its version, OS/architecture, Docker version, capacity and free
  disk (22.2);
- creates run containers and host environments, executes the commands the
  daemon sends for them, and streams their output back;
- runs a **relay** that carries container-to-daemon traffic over its own
  connection (23.4), so environments never need a route to the daemon;
- builds and caches images (23.3);
- spools output to local disk until the daemon acknowledges it (24.1).

A remote runner holds no database, no daemon clone and no master key. The
only secret it stores on its own account is its runner key, in a `0600`
file. The one tenant secret a runner holds beyond a single container or step
is the host credential set of a host environment it runs, for that
environment's lifetime (25.3, CLOCHE-A228).

The runner and daemon exchange versions at connect. A runner whose protocol
major version differs is refused with a message naming the daemon's version.
The local runner is the daemon's own binary set and never drifts. The `ssh`
provider (and later `aws` and `gcp`) installs the matching runner binary
itself (20.1).

**Process mode.** On a `single_user` daemon the local runner can also run
environments as plain processes of the daemon's user, with no Docker: this
is today's `CLOCHE_RUNTIME=local` and today's host steps. It is accepted only
on `single_user` daemons (CLOCHE-A195, 4.4). A shared daemon refuses to start
a runner in process mode.

### 19.5 The shims

**Run containers** keep today's shim, `cloche-agent`, unchanged: it runs the
container workflow inside the container and calls back over `AgentSession`.

**Host environments** get a new shim mode, `cloche-agent host`
(CLOCHE-A223). Unlike a run container, a host environment does not run a
workflow by itself. It opens a `HostSession` stream to the daemon (through
the relay) and waits for commands:

| Daemon → shim | Shim → daemon |
|---|---|
| `Exec` (step ID, command line, working directory, environment, stdin, timeout, the step's run credential and agent credential) | output chunks with byte offsets, exit code |
| `Signal` (step ID, TERM/KILL) | acknowledgement |
| `Sync` (repositories to fetch to a commit, 25.3) | progress, resulting commit IDs |
| `PutFiles` / `GetFiles` (tar streams of the run directory, 23.2) | tar stream |
| `Ping` | `Pong` (busy steps, free disk) |

The daemon keeps the host engine and the store, so the decision of what runs
next, the KV writes, the poll coordinator and the loop's concurrency stay
exactly where `internal/host` has them today. The shim only executes. This
reading of "a shim for command and control" (CLOCHE-A223) keeps the host
executor's direct store and coordinator calls (17) working without a remote
store API, which running the whole host engine inside the environment, as
`cloche-agent` does for containers, would need.

The shim authenticates its session with a host-environment credential
minted by the daemon when it starts the environment, valid only while that
environment exists and only from its runner (23.4). Each `Exec` carries that
step's own `host` run credential (12.3) in `CLOCHE_RUN_TOKEN`, so the CLI
calls a host step makes are authenticated per run, as part 2 designed.

On a `single_user` daemon in process mode, the host shim runs as a process
of the daemon's user, in the daemon's own clones, so host steps behave as
they do today (W6, CLOCHE-A184).

## 20. Connection types

### 20.1 The types

All types run the same `cloche-runner` and speak the same protocol (23.1).
They differ only in how a runner comes to exist and who starts it.

| Type | What it is | Who starts runners | Grows and shrinks | Ships |
|---|---|---|---|---|
| `local` | A runner on the daemon's own machine, using its Docker engine (or process mode on `single_user`) | `cloched`, as a child process | No | v1 |
| `static` | Any machine where someone installed `cloche-runner` and enrolled it with a code (21.1). The baseline every other remote type builds on. | A person, by hand or with their own automation | No | v1 |
| `ssh` | Hosts listed in the pool by address, SSH user and host key. The daemon SSHes in, installs or upgrades `cloche-runner`, enrols it with a fresh code and starts it as a service. Docker must already be on the host. SSH is used only to bootstrap and repair: the runner still dials out to the daemon over TLS, as every remote runner does (12.5). | The daemon, over SSH | No: a fixed host list | v1 |
| `aws` | EC2 instances launched from a pool template (AMI or launch template, instance type, subnet, security group, instance profile). The user-data installs Docker if needed and `cloche-runner`, and enrols with a one-time code. | The daemon, through the EC2 API | Yes (22.4) | next |
| `gcp` | Compute Engine instances, the same shape as `aws` (image, machine type, network, service account, startup script). | The daemon, through the Compute API | Yes (22.4) | next |

Per CLOCHE-A222, `local`, `static` and `ssh` ship in the first version, and
`aws` and `gcp` follow. Both cloud types are designed here (20.1, 22.4) so
the provider interface, pool fields and leak sweep are fixed now and the
follow-up adds only the two providers.

The `ssh`, `aws` and `gcp` providers need credentials of their own: an SSH
private key, AWS or GCP API credentials. They are stored as credentials of
the pool's owner (4.6), encrypted under the master key (CLOCHE-A198), and are
used only by the runner manager on the daemon host. They never reach a
runner, a host environment or a run container. For an operator pool they are
operator credentials, held by the daemon outside any tenant and encrypted
under the master key; for a tenant-owned pool (second phase, 20.2) they are
credentials of that tenant (4.6), managed by its admins (CLOCHE-A226).

### 20.2 Pools

A pool record holds:

| Field | Meaning |
|---|---|
| `id`, `name` | Identity |
| `type` | `local`, `static`, `ssh`, `aws`, `gcp` |
| `owner` | `operator`, or a tenant ID for a tenant-owned pool (see below) |
| `tenants` | Operator pools: `all`, or a list of tenants it serves (22.1). Tenant-owned pools: always the owner alone |
| `serves` | Which environment kinds it accepts: `run`, `host`, or both (default both) |
| `provider_config` | The type's own settings (host list, launch template, region, …). Secrets in it are credential references (4.6), never inline values |
| `min_runners`, `max_runners`, `idle_timeout` | Elastic types only (22.4) |
| `slots_per_runner` | Default capacity a runner of this pool offers, overridable by the runner's own report (22.2) |
| `priority` | Order in which eligible pools are tried (22.1) |

**Ownership (CLOCHE-A226).** Pools have two owner kinds, built in two
phases:

1. **Operator pools, first.** Operators create and manage them with operator
   provider credentials (20.1). Each serves all tenants or a listed set, so
   one pool can be shared by several tenants or dedicated to one. The
   `local` pool is always an operator pool. This phase is built and
   validated before the second begins, as CLOCHE-A226 asks.
2. **Tenant-owned pools, second.** A tenant's admins enrol their own
   machines (`static`, `ssh`; later their own cloud accounts) with the
   tenant's own provider credentials. A tenant-owned pool serves only its
   owner, so it is always dedicated (26.2). The model is the same: the
   `owner` field, the permission rows added to 9.2, and tenant RLS on the
   pool tables (27) are designed now, so the second phase adds UI, CLI and
   checks but no new schema.

Who may do what follows the two rows part 3 adds to the matrix of 9.2:
operators manage operator pools and any runner; tenant `admin`s manage their
own tenant's pools. Members and viewers of a tenant see the pools and
runners that serve it by name and state only (22.5).

A `single_user` daemon has exactly one pool, `local`, and offers no runner
commands unless the user adds a pool. Nothing about a laptop install
changes (W6, CLOCHE-A184).

### 20.3 Adding a connection type

A connection type is a **provider**: a `ports.RunnerProvider` implementation,
registered with the runner manager under its type name.

```go
type RunnerProvider interface {
    // Validate checks a pool's provider_config before it is saved.
    Validate(ctx context.Context, cfg ProviderConfig) error
    // Provision brings up n new runners for the pool. Each must enrol with
    // the one-time code it is given; Provision returns the machine handles.
    Provision(ctx context.Context, pool Pool, codes []EnrolCode) ([]MachineRef, error)
    // Deprovision tears a machine down (terminate the instance, stop the
    // service). Called after the runner has drained (24.3).
    Deprovision(ctx context.Context, pool Pool, m MachineRef) error
    // List reports the machines the provider believes exist, so the daemon
    // can find and remove leaked ones.
    List(ctx context.Context, pool Pool) ([]MachineRef, error)
}
```

The protocol, placement, data flow and isolation are the same for every
type, so a new type (Kubernetes, Nomad, Proxmox, Azure) is only a provider:
how to start a machine that runs `cloche-runner` with an enrolment code, and
how to stop it. `static` is the provider whose `Provision` does nothing,
because a person enrols the runner. `local` is the provider whose
`Provision` starts the child process. A provider whose machines cannot run
Docker is not a runner type: the runner contract is "a Docker engine plus
`cloche-runner`" (process mode aside, 19.4).

## 21. Enrolment and authentication

### 21.1 Enrolment

Part 2 (12.5) fixed the mechanism: a one-time **enrolment code** (valid 1
hour) is exchanged for a **runner key** `clo_r_<key_id>_<secret>`, stored
hashed like API keys (10.1), rotatable, revocable, with `last_used` tracked.
This part adds:

- An enrolment code is created **for a pool**. The runner it enrols belongs
  to that pool and cannot move to another; moving means re-enrolling.
- **Who may create codes** follows the pool's owner (CLOCHE-A226):
  operators for operator pools; a tenant's `admin`s (and operators) for that
  tenant's own pools, in the second phase. Part 3 adds the two matching
  rows to the permission matrix of 9.2 and marks them there; that is its
  only change to part 2.
- `cloche-runner enrol <daemon-url> --code <code> [--ca <file>]` exchanges
  the code over TLS (11.3) and writes the runner key to
  `/etc/cloche-runner/key` (`0600`, owned by the runner's user). The `ssh`
  provider (and later `aws` and `gcp`) passes a code it minted itself, valid
  for that one machine.
- The local runner does not enrol. It is authenticated by being the child
  `cloched` started, on a Unix socket in `data_root` that only the daemon's
  user can open (CLOCHE-A225).
- The runner key carries `runner_id` and `pool_id`. The daemon's runner
  table records them with hostname, OS/architecture, version, enrolled at,
  last seen and state (22.5).

### 21.2 What a runner may do

A runner principal (12) can call only `RunnerService` (23.1). It cannot call
any user, operator or run method. Within `RunnerService` it acts only on
environments the daemon placed on it: a report or stream for an environment
the daemon did not place on that runner is refused and logged.

As part 2 says, the daemon never trusts a runner's claims about tenants. The
daemon tells the runner which tenant an environment belongs to (for labels
and networks, 26), and sends the credentials the shim needs (run credential
for a run container, 12.2; host-environment credential, 19.5), which the
runner passes into the environment unchanged. Every call a shim makes is
authenticated by its credential at the daemon. A runner cannot mint one, and
a credential is honoured only while its run or environment is active, and
only from the runner it is placed on (23.4).

### 21.3 Revocation and rotation

- Revoking a runner key closes its stream at once. The daemon treats its
  placed runs as lost (24.2), and the provider, if it has one, deprovisions
  the machine.
- `cloche-runner rotate` (or the daemon, for provider-managed runners every
  30 days) swaps the key over the open stream, as `cloche auth rotate` does
  for users (10.3).
- Runner keys do not expire on a calendar. Elastic runners are short-lived
  anyway, and a static runner that silently stops on day 90 would fail runs
  with no human at hand. Unused keys are visible through `last_seen`, and
  a runner not seen for 30 days is marked `stale` and listed for removal.

## 22. Scheduling, capacity and placement

### 22.1 Eligibility

When a run needs its first container, or a tenant needs its host environment
started (25.2), the runner manager builds the list of **eligible pools**:

1. Pools that serve the tenant: operator pools whose `tenants` is `all` or
   lists it, plus the tenant's own pools (second phase, CLOCHE-A226).
2. Pools whose `serves` includes the environment kind (`run` or `host`).
3. Pools whose runners can run the image: OS and architecture match. Image
   architecture comes from the image's build (23.3).
4. The `local` pool serves tenant environments by default, on shared
   daemons too, so a one-machine deployment works with no runner
   (CLOCHE-A231). An operator sets `[runners] local_pool = false` to send
   all tenant work to remote runners, and must do so before hosting
   unrelated customers (26.2).

A tenant's own pools are tried first, then operator pools, each group in
`priority` order, so a tenant that brings machines uses them before shared
capacity. An operator pool serves a tenant only if it lists the tenant or
`all`, so an operator who wants a tenant to use only its own machines
leaves it off the operator pools' lists. Within a pool, the runner with the most
free slots wins, ties broken by the runner that already holds the image
(saving a build).

A project or tenant setting may **pin** environments to named pools, per
kind (for example `[runner] run_pools = ["gpu"]` and `host_pools =
["tenant-a"]` in tenant settings, or a pool name in project `config.toml`).
A pinned environment waits for those pools and never falls back. Labels on
runners and per-workflow selection are left for later: they touch the DSL,
which this part does not change (18).

### 22.2 Capacity

Capacity is counted in **slots**. One slot is one concurrently running agent
container. The egress sidecar of a locked container and the support services
of the multi-image design (`2026-12-03-multi-image-and-services-design.md`)
ride along with their run's slot and are not counted separately.

- A runner advertises `slots` at connect (default `slots_per_runner`, or
  derived from CPU count and memory if neither is set) and its free disk.
  The runner manager counts slots in use itself, from its own placements,
  and never trusts a runner's "free" figure for admission.
- A **host environment** takes one slot while it exists. Host steps are
  light (shell and CLI work), and the environment is stopped when idle
  (25.2), so it does not hold a slot for long.
- Below a free-disk floor (default 10 GB) a runner takes no new
  environments, and the daemon asks it to prune unused images (23.3) and to
  remove kept containers past their retention (22.6).
- Tenant concurrency (`[orchestration] concurrency`, now a tenant setting,
  4.4) still caps how many runs a tenant has at once. Runner slots cap what
  the hardware takes. A run starts only when both allow it.
- A run that finds no free slot waits in a **queue** ordered as the loop
  orders work today, with no tenant ahead of another except by its own
  concurrency limit. A queued run shows `waiting for runner` in the CLI and
  UI, with the pools it waits for.

### 22.3 Placement and affinity

For run containers the placement unit is the **run**. Every container of a
run, including its egress sidecar, its support services and the containers
of its other images (whose workspace sync is a local copy in that design),
runs on one runner. This keeps today's guarantees about how containers of a
run talk to each other, and keeps per-run network traffic on one machine.

A **host environment** is placed when it starts and stays on that runner
until it stops. Its working copies live in a volume on that runner
(CLOCHE-A228), so a restart prefers the same runner and falls back to any
eligible one, where it clones again (25.3).

Some state stays on a runner after a run, so later work must go back to the
same runner:

| Follow-up | Bound to |
|---|---|
| Resume of a failed or kept run (container `Commit` to an image) | The runner holding the container |
| `DeleteContainer`, container size, console `Attach` | The runner holding the container |
| DRA wake-ups reusing a named session volume (`ContainerConfig.Volumes`) | The runner holding the volume. The first wake-up of a DRA fixes it |
| Per-step workspace snapshots | None: they are streamed to the daemon (23.2) |

A `containers` table records, per kept container, its runner, run, tenant
and image. If that runner is gone, the follow-up fails with a clear message
("container was on runner X, which is no longer enrolled"). A DRA whose
volume is lost starts a new session on another runner, which is how a
missing volume behaves today.

### 22.4 Elastic pools (`aws`, `gcp`; next release, CLOCHE-A222)

- **Scale up** when environments eligible for the pool have waited longer
  than `scale_up_after` (default 30 s) and the pool is below `max_runners`.
  One new machine per `slots_per_runner` waiting runs, launched in a batch.
- **Scale down** when a runner has had no placed environment for
  `idle_timeout` (default 10 min) and the pool is above `min_runners`. The
  runner is drained (24.3), then deprovisioned.
- Kept containers and DRA volumes hold a runner up until their retention
  expires (22.6). The pool's view shows which runner is held and by what.
- **Leak sweep.** Every few minutes the runner manager compares the
  provider's `List` with its runner table, and terminates machines that are
  tagged with this daemon's ID but never enrolled (older than the code's 1
  hour) or are no longer known. Cloud machines are tagged with the daemon
  ID, pool ID and, for single-tenant pools, the tenant ID.
- `max_runners` is the cost ceiling. Cloche does not price instances. Budget
  caps stay per agent credential (4.7, CLOCHE-A189).

### 22.5 Runner states

```
enrolling ─▶ ready ⇄ busy ─▶ draining ─▶ gone
                │                ▲
                └──▶ lost ───────┘ (reconnect within grace: back to ready/busy)
```

`stale` (21.3) and `revoked` are flags on top. Pool owners (operators for
operator pools, the tenant's admins for its own pools, CLOCHE-A226) see
runners, slots in use, the environments on each and the held
containers, through `cloche runner list|drain|revoke` and the web UI
(part 4).

### 22.6 Retention on runners

Kept containers (failed runs, `--keep-container`) and DRA volumes stay on
the runner until removed, as they do on the daemon host today. On remote
runners they also have a default retention (7 days for containers, 30 days
of inactivity for DRA volumes, both daemon settings), because they hold up
machines and disk. Removal follows the same rules as `DeleteContainer`. A
host environment's working-copy volume is removed after 30 days without the
environment starting on that runner.

## 23. Protocol and data flow

### 23.1 RunnerService

One gRPC service, served on the daemon's TLS listener (11.3) for remote
runners and on the local runner's Unix socket:

```proto
service RunnerService {
  // Exchange a one-time code for a runner key (unauthenticated except by the code).
  rpc Enrol(EnrolRequest) returns (EnrolResponse);
  // The runner's single long-lived session. Authenticated with the runner key
  // (remote) or by the socket (local).
  rpc Connect(stream RunnerMessage) returns (stream DaemonCommand);
}
```

`Connect` carries everything else, multiplexed by a stream ID:

| Daemon → runner | Runner → daemon |
|---|---|
| `Hello` reply (accepted, protocol version, settings) | `Hello` (runner ID, version, OS/arch, Docker version, slots, free disk, images held, environments held) |
| `EnsureImage` (image tag, content hash, build context stream) | build output lines, result |
| `StartContainer` (a `ContainerConfig` with paths replaced by stream IDs, tenant, run credential, secret bundle) | container ID, or error |
| `StartHostEnv` (tenant, image, host-environment credential, host credentials (25.3), volume) | environment ID, or error |
| `Stop`, `Wait`, `Inspect`, `Remove`, `Commit`, `Size`, `Resize` | results |
| `CopyTo` (tar stream) / `CopyFrom` (path) | `CopyFrom` tar stream |
| `AttachOutput` / `Attach` (console) | output chunks with byte offsets; console input flows the other way |
| `TunnelData` (daemon side of a relayed connection, 23.4) | `TunnelOpen`, `TunnelData`, `TunnelClose` |
| `Ack` (log offsets received) | `Heartbeat` (every 10 s: slots, disk, running environments) |
| `Drain`, `Prune`, `RotateKey` | progress |

The runner-backed adapter (19.3) maps each `ports.ContainerRuntime` call to
one of these. Host steps do not use these commands: `HostEnvironment.Exec`
travels on the host shim's own `HostSession` (19.5), which reaches the daemon
through the relay like any shim traffic. Bulk data (tars, build contexts,
logs) is sent in chunks of at most 1 MiB with flow control, so a large
`CopyFrom` cannot stall the heartbeat or another run's traffic. The daemon
caps concurrent bulk transfers per runner.

### 23.2 Data flow, item by item

| Data | Today | With runners |
|---|---|---|
| **Source for run containers** (project and code repos) | Daemon makes a clean snapshot clone pinned at the commit (`snapshot_input.go`), tars it with `.clocheignore` applied into `/workspace` | Unchanged on the daemon side: the daemon makes the snapshot from its own clones (4.3) and **streams the same filtered tar** to the runner, which pipes it into `docker cp -`. A run container never clones and holds no git credential. Local-path remotes on a `single_user` daemon (CLOCHE-A206) work because the daemon, not the runner, reads them |
| **Source for host environments** | Host steps run in the daemon's clones | The host environment keeps its own working copies, fetched to the commit the daemon names with `Sync` (25.3, CLOCHE-A228). In process mode on `single_user`, the shim works in the daemon's clones, as today |
| **Overrides, `ExtraDirs`, prompt** | `docker cp` from daemon paths | Streamed as tars in `StartContainer` |
| **Run files** (`.cloche/runs/<run-id>/`) | Bind-mounted from the daemon's project dir, so host steps and containers share it live | **Local runner, run containers:** unchanged, bind-mounted from the daemon's project dir (`runtime.go`, `runsMountRoot`), since it shares the filesystem. **Remote runners, and host environments in containers:** the daemon's copy is authoritative. It is **copied in** to a run container at start and **copied back** when the container stops. For a host step, the daemon sends the run directory with `PutFiles` before the step and takes it back with `GetFiles` after it. Host steps that write files there do so before the container workflow starts (e.g. `prepare-prompt.sh`), so they are seen. A host step that writes into it *while* a container runs is not seen by that container. Such a workflow uses `clo get`/`clo set` (KV) instead, which works across machines. This is the one behaviour difference of a remote environment, and `docs/workflows.md` must say so. The DRA message file (`internal/dra/wake.go`) is copied in with the wake-up |
| **Images** | Built on the daemon host from `.cloche/Dockerfile` (or the named images of the multi-image design), cached by hash | **Built on the runner.** The daemon sends the build context, as a tar from its project clone, with the content hash the hash cache already computes. The runner builds only when it lacks that hash, and reports the image's architecture. Base images are pulled by the runner. Unused images are pruned on disk pressure (22.2). No registry is needed (18). Host environment images are built the same way (25.4) |
| **Secrets** (agent credential, git credential, run credential) | From the daemon's environment and `~/.claude` today; per tenant after part 1 (4.6) | **Run containers:** sent **per container** in `StartContainer`, as a secret bundle: the filtered auth directory, the API key and `CLOCHE_RUN_TOKEN`. A run container never gets a git credential. The runner writes them only into the container (env, and a `tmpfs` directory for files) and they go when it stops. **Host environments:** the tenant's **host credentials** (git key, and any other credential the tenant attaches to its host environment, 25.3) are sent in `StartHostEnv` and live in the environment's own environment for its lifetime, as CLOCHE-A228 allows; each `Exec` adds only that step's `CLOCHE_RUN_TOKEN` and agent credential. Neither kind is written to the runner's logs or heartbeat. Provider credentials (20.1) and the master key never leave the daemon |
| **Output** (stdout, step logs) | `docker logs -f`, or the host step's pipe, read by the daemon | Runner (containers) or shim (host steps) streams chunks with byte offsets. The daemon writes them to the run's log files under the project's `logs/` (4.5) and the log broadcaster, exactly as today, and acks offsets. Unacked bytes are spooled on the runner (24.1) |
| **Shim → daemon calls** (`AgentSession`, `HostSession`, KV, `GetStepInputs`, `AskHelp`, `Complete`, CLI calls from host steps, `/mcp`, `/api/dra/*`) | Container dials `host.docker.internal:50051` and the HTTP port; host steps call the local daemon | Every environment dials the **runner's relay**, which tunnels the connection to the daemon (23.4) |
| **Outputs** (`.cloche/output`) | `CopyFrom` into a daemon directory | `CopyFrom` streamed as a tar, unpacked on the daemon |
| **Per-step snapshots** (`snapshot.go`) | `CopyTarFrom` of `/workspace` to a tarball | Same call, streamed. Stored on the daemon, so a resume that rebuilds from a snapshot can run on any runner |
| **Results** (extraction to a branch) | `docker cp` into a daemon worktree, then git commit (`extract.go`) | `CopyFrom` streamed and unpacked into the same daemon worktree, then the same git commit and push. Extraction pushes stay on the daemon with the linked git credential (4.3) |
| **Host steps' own git work** (main/finalize merges, pushes) | In the daemon's clones and worktrees, with the host's git config | In the host environment's working copies, with the git key in the host environment's environment (25.3, CLOCHE-A228) |

**Files written by an environment, on the daemon.** Everything copied back
from a runner or shim was written by tenant code. The daemon unpacks each
tar into a staging directory itself (no `docker cp` on the daemon side),
refuses absolute paths, `..` entries, device files and hard links, and never
follows a symlink while unpacking. Before any host script or the daemon
copies or publishes a file from there (outputs, logs served by the web UI,
run files copied back, migration copies), it checks that the file is regular
and not a symlink (`-f` and `! -L`), per standing requirement **req-a308**.
Symlinks inside an extracted repository are committed as git symlinks, as
today, and never dereferenced on the daemon.

### 23.3 Images

Images are tenant data: a tenant's Dockerfile can bake in private code or
dependencies. On a runner that serves several tenants, image tags are
prefixed with the tenant ID (`cloche-<tenant_id>-<hash>`), and the daemon
only ever asks for a tenant's own tags in that tenant's environments. Shared
base images (`cloche-agent`, and the `cloche-host` base of 25.4) are shared,
as today. A runner prunes images of a tenant it no longer serves.

### 23.4 Shim-to-daemon traffic: the relay

Environments on a runner do not dial the daemon directly. The runner runs a
**relay**: for each tenant network on the runner it listens on that
network's gateway address, on the same port numbers as the daemon's gRPC
and HTTP ports, and starts containers with
`--add-host host.docker.internal:<that gateway>`. Locked containers get the
relay as their egress sidecar's `ForwardAddrs` target. Code inside a
container therefore sees the same `CLOCHE_ADDR` and HTTP address it sees
today, and needs no change. The host shim and the CLI calls made by host
steps use the same address.

Each accepted connection becomes a `TunnelOpen` on the runner's stream,
tagged with the environment it came from (by source address on the tenant
network), and the daemon joins it to its own gRPC or HTTP listener in
process. The relay forwards bytes: TLS runs end to end between the
environment and the daemon (11.3), so the runner cannot read or alter the
traffic. The daemon then:

- authenticates every call with the run credential (12.2), `host` run
  credential (12.3) or host-environment credential (19.5), as for a local
  container;
- additionally checks that the credential's run or environment is placed on
  the runner whose tunnel carried it, and that the tunnel's environment is
  that run's or that environment. A credential copied off one runner is
  useless on another;
- drops all of an environment's tunnels when it stops.

Why a relay rather than a direct route: a runner needs only outbound TLS to
the daemon, so runners can sit behind NAT or in another cloud account; the
daemon's ports need not be reachable from any container network; and locked
containers, which have no general network, already reach the daemon through
a forward, which the relay serves unchanged. The local runner runs the same
relay, so the daemon host's containers stop needing `host-gateway` access to
the daemon's ports as well.

## 24. Failure handling

### 24.1 Disconnects

- The runner sends a heartbeat every 10 s. After 30 s of silence the daemon
  marks the runner `lost` and starts a **grace period** (default 2 min).
- During the grace period nothing is killed. Environments keep running, the
  runner spools their output to disk (up to a cap, default 1 GB per
  runner), and relayed connections fail and are retried by the clients (the
  in-container agent already reconnects its session; the host shim does the
  same).
- When the runner reconnects, its `Hello` lists the environments it holds.
  The daemon re-attaches output from the last acked offset, so no log bytes
  are lost or doubled, and resumes `Wait` on each container and each running
  host step.
- If the grace period ends first, the runner's runs are lost (24.2).

### 24.2 Lost runs

Per CLOCHE-A224, a run whose runner stays lost is **failed** with reason
`runner lost: <runner>`, and its attempt follows the normal failure path, so
the loop retries it, if at all, as it retries any failed attempt. If the
runner comes back later, the daemon tells it to stop and remove those
containers. There is never a second copy of a run at once, which matters
because steps push branches and spend budget. This is how a daemon restart
already treats running runs (`FailStaleRuns`).

The same rule covers host environments: when the runner holding a tenant's
host environment is lost, every host run with a step executing there fails
with `runner lost: <runner>`. Host runs between steps are not affected: the
next step starts a fresh host environment on an eligible runner (22.3). The
orchestration loop itself runs in the daemon (19.5), so it survives the loss
and retries failed attempts as usual.

### 24.3 Draining, upgrades and machine loss

- `cloche runner drain <id>`: the runner takes no new environments,
  finishes the ones it has, stops its idle host environments, then (for
  provider types) is deprovisioned. Used by scale-down, upgrades and
  maintenance.
- Upgrading `ssh` runners: the provider drains each runner, installs the new
  binary, restarts it, one runner at a time. Elastic runners are replaced
  with new machines instead. The local runner is restarted with the daemon.
- A machine that disappears (spot reclaim, termination) behaves as a lost
  runner (24.2). Its kept containers and volumes are gone, which the
  `containers` table reports (22.3).

### 24.4 Daemon restart

A daemon restart fails running runs today, because run credentials are HMACs
under a per-start secret (12.2) and `FailStaleRuns` runs at start. That stays
true with runners: when runners reconnect after a restart, the daemon tells
them to stop and remove containers of runs that are no longer active, keeping
`--keep-container` runs and failed runs' containers for inspection as today,
and to stop host environments, whose credentials are no longer valid. The
local runner is a child of the daemon and restarts with it; its containers
are treated the same way. Remote runners reconnect with backoff and need no
action.

### 24.5 Errors a user sees

| Situation | User-visible result |
|---|---|
| No eligible pool for the tenant, kind or image architecture | Run fails at start: `no runner pool can run this run (tenant <t>, linux/arm64)` |
| All eligible runners busy | Run waits, status `waiting for runner` (22.2) |
| Provider cannot start a runner (SSH failure; later quota, bad template) | Run keeps waiting. The pool is marked `degraded`, with the provider's error, in `cloche runner list` and the UI. The pool's owner (operators, or the owning tenant's admins) is told through the attention view |
| Image build fails on the runner | The run fails as a build failure does today, with the runner's build output in the log |
| Host environment cannot start or sync | The host run fails at that step with the runner's or shim's error, as a failing host step does today |
| Runner lost | 24.1 and 24.2 |
| Follow-up needs a runner that is gone | Clear error naming the runner (22.3) |

## 25. Host workflows in a deployed system

### 25.1 What changes

Host steps (`host { }` workflows: main/finalize, judges, the DRA loop) stay
a separate kind of workflow from container workflows (CLOCHE-A223). What
changes is where their processes run. Part 1 put them on the daemon host for
`single_user` daemons and in a per-tenant tenant host container on shared
daemons (4.5, CLOCHE-A195). Following CLOCHE-A223, that container becomes a
**host environment**:

- a container image with the host shim (`cloche-agent host`, 19.5) for
  command and control, the same model as run containers;
- started by a runner, like any environment, so it may run on the daemon's
  machine (the `local` pool) or on a `static` or `ssh` runner, and later on a
  cloud runner;
- reached by the daemon only through its shim session, never through
  `docker exec` on the daemon host;
- the trusted side of a tenant's work: it holds the tenant's keys to
  external services and, through scripts (and rarely, carefully prompted
  agents), fetches data and pushes and pulls git on behalf of the
  less-trusted run containers, which hold no such keys (CLOCHE-A228).

*(This supersedes the "tenant host container" mechanics of 4.5: the same
boundary, mounted state aside, now produced by the runner model. 4.5 is left
as written, and this section is the reference for how host steps run.)*

Remote host environments ship in the first version (CLOCHE-A230): a host
environment may be placed on a `static` or `ssh` runner from the first
release, alongside run containers, so tenant host code can leave the machine
that holds the database and master key at once. Repository sync (25.3) and
run-file sync (23.2) over the network are therefore v1 work.

### 25.2 Scope and life-cycle

One host environment serves **one tenant** (CLOCHE-A227), as part 1's
tenant host container did (CLOCHE-A195). All the tenant's projects share it,
its image (25.4) and its working-copy volume, and its placement is chosen
per tenant (22.1, pinned with the tenant's `host_pools`). It:

- starts on demand, when a host step of the tenant needs to run and none is
  running, on a runner chosen by 22.1 (kind `host`);
- runs the tenant's host steps concurrently, each as its own process under
  the shim, each with its own run credential (12.3);
- stops after an idle timeout (default 15 min) with no step running;
- runs on the tenant's Docker network on its runner, with no Docker socket,
  no database DSN and no master key (26.1), but with the tenant's host
  credentials in its environment (25.3).

On a `single_user` daemon in process mode, the host environment is the host
shim as a process of the daemon's user, working in the daemon's clones.
Host steps behave exactly as today (W6, CLOCHE-A184).

### 25.3 Repositories and credentials in a host environment

Host steps read the project's files, run git in worktrees, merge and push.
Today they do this in the daemon's clones, which a host environment on
another machine cannot see. Per CLOCHE-A228:

- The host environment keeps its **own working copies** of the tenant's
  project and code repos, in a named volume on its runner, labelled with the
  tenant. They persist across environment restarts on that runner (22.6).
- Before a host run's first step, the daemon sends `Sync`: clone or fetch
  each repo the run uses from its remote, to the commit the daemon pinned
  for the run. Worktrees for the run are made there, as `internal/host` makes
  them today in the daemon's clones.
- The host environment holds the tenant's **git credential** (4.6) in its
  environment for as long as it runs (an SSH key file or a token in the
  environment's env), and uses it for every fetch, pull and push. No tmpfs or
  per-step delivery: CLOCHE-A228 rules it unnecessary.
- **Host credentials.** Beyond git, a tenant may attach further credentials
  to its host environment (API tokens for issue trackers, cloud CLIs, chat),
  stored and encrypted like any tenant credential (4.6, CLOCHE-A198) and
  managed by the tenant's admins under the existing credentials row of 9.2.
  The daemon decrypts them and sends them in `StartHostEnv`; the shim puts
  them in the environment's env, or as files under a directory the shim
  owns, named in the env. This is how "credentials injected" into host
  environments (CLOCHE-A229's note) is done: at start, from the credential
  store, never baked into an image layer, because images are cached on
  runners and outlive the credential (23.3). Replacing a credential restarts
  the tenant's host environment when it is next idle.
- Run containers never receive these credentials. Host scripts make the
  external requests and pass the results to containers in limited ways (KV,
  run files, the run's source snapshot), which is the point of the host
  environment (CLOCHE-A228). *(This relaxes 4.6, whose injection is per
  container, for host environments only; 4.6 is left as written.)*
- Local-path remotes (CLOCHE-A206) exist only on `single_user` daemons,
  whose host environment is local and reads them directly.

The daemon's own clones stay where they are: they feed run-container
snapshots and extraction (23.2), and the daemon remains the only place that
pushes run results.

### 25.4 The host image

Host scripts that assume the daemon's machine (absolute paths, tools
installed only on the host, direct `docker` calls) must already be ported
for part 1's tenant host container (4.5). The host environment needs an
image that holds `sh`, `git`, the `cloche` and `clo` CLIs, the host shim,
and the agent CLIs that host agent steps call. Cloche ships that base image
as `cloche-host`.

The image is **extensible** (CLOCHE-A229), because tenant-specific tooling
and scripts must be added to it. Since one host environment serves a whole
tenant (CLOCHE-A227), the extension is a tenant-level host Dockerfile,
`FROM cloche-host`, kept in the tenant's config repo (4.3) and set in tenant
settings. It is built on the runner like a run image (23.3), from a build
context the daemon sends, and tagged per tenant. After the build the runner
checks that the image still has the host shim at its expected path, and
that `cloche-agent host --version` matches the daemon's protocol, and
refuses the image otherwise. Credentials are not part of the image: they
are injected at start (25.3). A tenant with no host Dockerfile uses
`cloche-host` as shipped.

### 25.5 What runs on the daemon's machine

With this model, the daemon's machine runs the daemon, PostgreSQL and the
local runner. The local runner runs whatever the pools allow it: run
containers and host environments of tenants it serves. The master key file
is never mounted into any environment (4.6). By default the `local` pool
accepts tenant environments on shared daemons too, so a one-machine
deployment needs no runner (CLOCHE-A231); `[runners] local_pool = false`
moves all tenant work off the daemon's machine (22.1, 26.2).

## 26. Tenant isolation on runners

### 26.1 On every runner

The isolation part 1 gives containers on the daemon host (4.5) holds on
every runner, local or remote, because every runner uses the same Docker
adapter:

- every environment and image is labelled with tenant, project, run and
  attempt (host environments: tenant), and image tags carry the
  tenant ID (23.3);
- each tenant gets its **own Docker network** on the runner, created on
  demand and removed when the tenant has no environment there. The relay
  listens per network, so an environment can reach the daemon only through
  its own tenant's relay endpoint, and the daemon checks the credential
  against the tunnel (23.4);
- locked (DRA) containers keep their egress sidecar and allow-list;
- run containers' secrets arrive per container and go with it; a host
  environment holds its tenant's host credentials for its lifetime and
  nothing of other tenants (23.2, 25.3, CLOCHE-A228);
- `CLOCHE_EXTRA_MOUNTS` and `CLOCHE_EXTRA_ENV`, which today let the daemon's
  environment add mounts and env to unlocked containers (`runtime.go`), are
  **not honoured on runners other than a `single_user` local runner**. They
  are how host credentials reach runs today, which part 1 replaces with
  per-tenant credentials (4.6);
- the runner never mounts its Docker socket, its key file or any host path
  into an environment. Named volumes (DRA sessions, host-environment working
  copies) are created per tenant and carry the tenant label.

### 26.2 Shared runners and dedicated runners

A runner that serves several tenants is a **shared runtime**: one Docker
engine, so a container escape reaches every tenant's environments on that
machine and the secrets they hold at that moment. That is exactly the gap
part 1 accepts for now on the daemon host (CLOCHE-A186, 4.5), so shared
runners are allowed on the same terms, and must be documented in
`docs/SAFETY.md` the same way. A host environment holds its tenant's git and
host credentials while it runs (25.3, CLOCHE-A228), so an escape on a shared
runner that hosts a tenant's host environment can take that tenant's keys.
`docs/SAFETY.md` must say this, and say that a tenant whose keys matter
should have its host environment pinned to a dedicated pool.

A pool that serves **one tenant** is a separate runtime for that tenant: its
machines run nothing else. That is the long-term target of CLOCHE-A186,
reached through the runner model rather than as a separate project. Placing
a tenant's run containers and its host environment on its own pool (22.1)
takes both off the machine that holds the database and master key, which is
the separation CLOCHE-A223 asks to make possible. Before Cloche is offered to
unrelated customers (CLOCHE-A182), every tenant must be on dedicated pools,
and the `local` pool must not serve tenant environments
(`local_pool = false`, CLOCHE-A231). A dedicated pool is either an operator
pool that lists one tenant, or, in the second phase, the tenant's own pool
of its own machines and cloud account (CLOCHE-A226).

A tenant on a shared runner can see neither which other tenants share it nor
their environments. Full runner and pool records are visible to the pool's
owner (operators, or the owning tenant's admins); a tenant served by an
operator pool sees only its name and state (20.2).

## 27. Migration and laptop installs

- A laptop install (`single_user`) has the `local` pool only, whose runner
  `cloched` starts itself. Its daemon config needs no new setting, and the
  user never sees a runner. Nothing in sections 19 to 26 changes what a
  laptop user sees (W6, CLOCHE-A184).
- `[daemon] runtime = "docker"` becomes the local runner's Docker mode.
  `runtime = "local"` (the process runtime) becomes its process mode, kept
  only on `single_user` daemons (19.4).
- A shared daemon that exists before this part ships also has only the
  `local` pool, which serves tenants by default (CLOCHE-A231), so it behaves
  as before until an operator adds a pool, with host environments on the
  daemon's machine where part 1 put tenant host containers.
- New tables: `runner_pools`, `runners`, `runner_enrol_codes`, `containers`
  (22.3), `host_environments` (tenant, runner, volume, image, state), and
  `runs.runner_id` for placement. `runners` and `runner_enrol_codes` hold
  hashed secrets, like `api_keys` (10.1). Tenant RLS applies to
  `containers` and `host_environments`, and to tenant-owned pools and their
  runners and codes (`owner` = the tenant). Operator pools have no tenant
  and are visible in full only to operators (CLOCHE-A226).
- `runner_pools.owner` exists from the first phase, with only `operator`
  values; the second phase allows tenant IDs without a schema change.
- Container IDs in existing rows refer to the daemon host's Docker and are
  migrated with `runner_id` set to the local runner.

## 28. Open questions for part 3

None. The first batch (CLOCHE-B53, R1 to R4) and the follow-up batch
(CLOCHE-B54, R5 to R11) are answered; see section 29.

Settled here without a question, because existing code, docs or rulings
already decide them:

- **Remote runners dial out, over TLS, with a runner key** (12.5). The SSH
  type uses SSH only to install and start the runner, not as the transport.
- **One runtime abstraction, at the level of `ports.ContainerRuntime` plus a
  `ports.HostEnvironment` for host steps**, so the engine, executors and DSL
  stay unchanged (W1, CLOCHE-A221, part 1's `RuntimeFor` seam, 4.5).
- **The host engine stays in the daemon; the host shim only executes**
  (19.5). The host executor writes to the store and the poll coordinator
  directly (`internal/host/executor.go`, `poll_coordinator.go`); moving the
  engine would need a remote store API for no gain in isolation.
- **The daemon streams source to run containers, and pushes run results
  itself.** This keeps extraction where the daemon's clones are (4.3) and
  reuses today's tar path (`copyProjectToContainer`).
- **Runners build images; no registry.** The build cache is already keyed by
  content hash, and a registry would add a service and a credential to every
  install.
- **Shim-to-daemon traffic goes through a relay with end-to-end TLS**, so
  containers need no change and the daemon can tie every credential to its
  runner (23.4).
- **Run containers' secrets travel per container and never rest on a
  runner** (23.2), following CLOCHE-A188 and 4.6. Host environments are the
  exception CLOCHE-A228 makes (25.3).
- **Host credentials are injected at environment start, not built into the
  host image** (25.3, 25.4). CLOCHE-A228 places them in the environment, and
  CLOCHE-A229's note asks that they be injected; images are cached on
  runners and would keep a replaced credential.
- **A tenant's own pools are tried before operator pools** (22.1). An
  operator still decides, through each operator pool's tenant list, whether
  a tenant may fall back to shared capacity.
- **The local runner keeps the live run-directory bind mount** (19.3, 23.2),
  so laptops see no change (CLOCHE-A184) while the code path stays the one
  remote runners use (CLOCHE-A225, CLOCHE-A231).
- **Process mode stays `single_user` only** (19.4), following CLOCHE-A195
  and 4.4.
- **Lost-runner grace and log replay** (24.1) are mechanics, not policy;
  their defaults are daemon settings.

## 29. Rulings applied (part 3)

| Question | Ruling | Applied in |
|---|---|---|
| CLOCHE-Q216: who owns runners and pools | **CLOCHE-A221**: no choice made; the note asks for runners managed by a process local to the Cloche host, executing locally or remotely (e.g. EC2), with one daemon abstraction for both | Runner manager and the four layers (19.1 to 19.4), `local` as a provider (20.3). Ownership asked again as CLOCHE-Q221 |
| CLOCHE-Q217: v1 connection types | **CLOCHE-A222**: `local`, `static`, `ssh` now; `aws` and `gcp` next | 20.1, 22.4 |
| CLOCHE-Q218: what runs on the daemon's machine | **CLOCHE-A223**: keep host and container workflows separate; a tenant's host environment becomes a container image with a command-and-control shim, like container environments, and may live on a machine other than the daemon's (SSH host, EC2) | Host shim (19.5), host environments (25), placement by kind (20.2, 22.1), isolation (26.2). Follow-ups CLOCHE-Q222 to CLOCHE-Q226 |
| CLOCHE-Q219: runs whose runner stays lost | **CLOCHE-A224**: fail the run; normal retry decides | 24.1, 24.2 (and host environments, 24.2) |
| CLOCHE-Q220 (R5): is the daemon's machine reached through a runner process | **CLOCHE-A225**: local runner process; `cloched` starts a `cloche-runner` child over a Unix socket | 19.2, 19.3, 19.4, 21.1, 23.1, 24.4 |
| CLOCHE-Q221 (R6): who owns pools | **CLOCHE-A226**: both operator and tenant-owned pools; operator pools first, tenant-owned pools once that works | 20.1, 20.2, 21.1, 22.1, 22.5, 24.5, 26.2, 27, two rows in 9.2 |
| CLOCHE-Q222 (R7): what one host environment serves | **CLOCHE-A227**: one per tenant | 25.2, 25.4 |
| CLOCHE-Q223 (R8): repositories for host environments | **CLOCHE-A228**: hosts keep their own working copies and hold the git key (and other keys to external services) in their environment, no tmpfs; containers get none and receive data through the host | 19.2, 19.4, 22.3, 23.2, 25.1, 25.3, 26.1, 26.2 |
| CLOCHE-Q224 (R9): may the host image be extended | **CLOCHE-A229**: base, extendable; tenant tooling, scripts and credentials must be injectable | 25.3, 25.4 |
| CLOCHE-Q225 (R10): remote host environments in v1 | **CLOCHE-A230**: yes, in v1 | 25.1 |
| CLOCHE-Q226 (R11): `local` pool serves tenants by default | **CLOCHE-A231**: on by default, can turn off; keep local and remote as alike as possible | 19.3, 22.1, 25.5, 26.2, 27 |

The rulings of parts 1 and 2 that this part relies on are cited where they
are used: CLOCHE-A182, CLOCHE-A184, CLOCHE-A186, CLOCHE-A188, CLOCHE-A189,
CLOCHE-A195, CLOCHE-A198, CLOCHE-A206.
