# Multitenant Cloche: Design

Status: **parts 1 and 2 of 5 (tenancy model; identity and access),
complete.** No question for either part is open.

Part 1: five Saga batches are answered: CLOCHE-B37 (CLOCHE-Q163 to
CLOCHE-Q170), CLOCHE-B42 (CLOCHE-Q188 to CLOCHE-Q192), CLOCHE-B48
(CLOCHE-Q201, CLOCHE-Q202), CLOCHE-B50 (CLOCHE-Q204 to CLOCHE-Q206) and
CLOCHE-B51 (CLOCHE-Q207). Their rulings are applied below and cited by answer
id (`CLOCHE-Ann`). No question for part 1 is open.

Part 2: one Saga batch is answered: CLOCHE-B52 (CLOCHE-Q208 to CLOCHE-Q215).
Its rulings are applied in sections 9 to 14 and listed in section 16.

Parts of the design:

1. **Tenancy model: tenants, project ownership, users** (sections 1 to 6)
2. **User roles, authentication and API keys for the remote CLI** (sections 7
   to 16)
3. to 5. To be written by later tasks

(The part 2 task edited this status block and the parts list above, and the
two forward references to part 2 in 4.5 and 4.1. Nothing else in part 1 was
changed.)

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
