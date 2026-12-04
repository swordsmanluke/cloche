# Multitenant Cloche: Design

Status: **part 1 of 5 (tenancy model), complete.** Five Saga batches are
answered: CLOCHE-B37 (CLOCHE-Q163 to CLOCHE-Q170), CLOCHE-B42
(CLOCHE-Q188 to CLOCHE-Q192), CLOCHE-B48 (CLOCHE-Q201, CLOCHE-Q202),
CLOCHE-B50 (CLOCHE-Q204 to CLOCHE-Q206) and CLOCHE-B51 (CLOCHE-Q207). Their
rulings are applied below and cited by answer id (`CLOCHE-Ann`). No question
for this part is open.

Parts of the design:

1. **Tenancy model: tenants, project ownership, users** (this section)
2. User roles, authentication and API keys for the remote CLI
3. to 5. To be written by later tasks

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
| `memberships` | `(tenant_id, user_id)` | Many-to-many: a user may belong to several tenants (CLOCHE-A183). A role column is reserved for part 2. |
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
  scoped to the tenant (its form belongs to part 2), never through the
  database DSN or the Docker socket;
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
