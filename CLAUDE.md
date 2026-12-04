# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

## Project Overview

Cloche is a system for grow-coding high quality applications. It provides containerized
environments for coding agents, a workflow DSL for linking agentic and script-driven
tasks, and validated code pipelines.

**Language:** Go

**Full design:** `docs/plans/2026-02-20-cloche-system-design.md`

## Architecture

Four binaries from one Go module:

- **`cloche`** (CLI) — Short-lived client. Talks to daemon over gRPC. Subcommands: `run`, `resume`, `status`, `list`, `logs`, `stop`, `delete`, `poll`, `loop`, `shutdown`, `console`, `project`, `init`, `health`, `get`, `set`, `tasks`, `activity`, `workflow`, `validate`, `doctor`, `debug`, `threads`, `dra`, `extract`, `complete`, `intent`, `module`, `signals`, `version`.
- **`cloched`** (Daemon) — Long-running. Manages container lifecycle, collects status, persists state. Executes host workflows (any workflow with a `host { }` block) step by step on the host machine, dispatching container workflow runs as needed.
- **`cloche-agent`** (In-Container) — Long-lived step executor. Connects to daemon at `CLOCHE_ADDR`, opens a bidirectional `AgentSession` gRPC stream, sends `AgentReady`, then receives `ExecuteStep` commands. Dispatches to generic/prompt adapters, streams `StepLog` lines, and sends `StepResult` back over the stream. Exits on `Shutdown` or context cancellation.
- **`clo`** (In-Container CLI) — Lightweight gRPC client baked into container images. Provides `get`/`set`/`keys` commands for reading and writing the daemon's KV store from within a container step.

Hexagonal architecture: domain logic is independent of infrastructure. Ports define
interfaces (ContainerRuntime, RunStore, CaptureStore, AgentAdapter). Adapters implement
them (Docker, SQLite, gRPC, Claude Code).

```
cmd/
  cloche/           # CLI client
  cloched/          # Daemon
  cloche-agent/     # In-container entrypoint
  clo/              # In-container KV CLI
internal/
  domain/           # Core types (Workflow, Step, Result, Run)
  ports/            # Interfaces (store, container, agent, notifier)
  adapters/         # Implementations (docker, sqlite, grpc, agents)
  host/             # Host workflow executor (runs steps on host machine)
```

## Workflow DSL

Steps report named results; wiring maps results to next steps. `done` and `abort` are
built-in terminals. See `docs/workflows.md` for syntax and semantics.

## Project Layout

Cloche-specific files live in `.cloche/` at the project root:

```
my-project/
├── .cloche/
│   ├── develop.cloche      # Container workflow definition
│   ├── host.cloche          # Host orchestration workflows (contain host { } blocks)
│   ├── project.cloche       # Project-root binds (e.g. which module fills list-tasks)
│   ├── modules/             # Vendored modules (beads-tasks, github-tasks); see docs/modules.md
│   ├── Dockerfile           # Container image
│   ├── prompts/             # Prompt templates for agent steps
│   ├── scripts/             # Host-side scripts (e.g. prepare-prompt.sh)
│   ├── overrides/           # Files copied (*.merge.json/yaml/toml merged) on top of /workspace/ in container
│   ├── dras/<name>/         # Optional DRAs: charter.md (required) + notes.md; Cloche never commits notes.md (see docs/dras.md)
│   ├── intent/               # Standing project requirements (optional; see docs/intent.md)
│   └── runs/                # Runtime state (gitignored)
│       └── <run-id>/
├── src/                     # Existing project source (untouched)
└── CLAUDE.md
```

## Modules

`.cloche/modules/<name>/` holds shareable workflow packages. `.cloche/project.cloche`
binds the daemon's task-tracker phases (`list-tasks`, `claim-task`, `close-task`,
`release-task`) to a module; this repo uses `beads-tasks`, and `github-tasks` implements
the same contract. Swap trackers by editing `project.cloche` only. See `docs/modules.md`.

## Container Model

One container per container id and image per attempt (not per step); when steps switch
images, `/workspace` is synced into the next image's container. The entire project root is copied into the
container at `/workspace/`, then override files from `.cloche/overrides/` are applied on
top. Results are extracted to git branches. Network is allowlisted.

## Agent Support

Agent-agnostic. The `AgentAdapter` interface wraps any coding agent. Initial adapters:
Generic (arbitrary commands) and Claude Code.

## Intent Continuity

`.cloche/intent/` holds standing project requirements — durable constraints and
decisions extracted from docs, run history, and commits — auto-injected into
agent-step prompts as a `## Standing project requirements` block. Dormant until a
scan runs; by default a scan is triggered automatically after the first completed
`main` orchestration task (`intent.scan_after_tasks = true`), or run `cloche intent
scan` by hand. See `docs/intent.md` for the user guide.

## Versioning

All four binaries share a single version string from `internal/version/VERSION`.
Format: `major.minor.build` (semver).

- **Build**: bugfixes, new dashboards, refactors, and everything that isn't a new major
  feature.
- **Minor**: new major features, and any change that would traditionally be a major
  version bump (backward-incompatible API changes, removing commands, etc.).
- **Major**: bumped only manually at the maintainer's direction. Multiple
  backward-incompatible changes may be batched into a single major release.

### Version commands

- `cloche version` / `cloche -v` / `cloche --version` — prints CLI, daemon, and agent versions.
- `cloched version` / `cloched -v` / `cloched --version` — prints daemon version.
- `cloche-agent version` / `cloche-agent -v` / `cloche-agent --version` — prints agent version.
- `clo version` / `clo -v` / `clo --version` — prints clo version.
- The daemon exposes a `GetVersion` gRPC endpoint.

### Versioning policy for bead tickets

When creating bead tickets, assess whether the change requires a minor version bump (new
major feature or backward-incompatible change). If so, tag the ticket so the version bump
is handled during the _finalize_ workflow while merging. All other changes only bump the
build number. Never bump the major version unless explicitly told to.

## Cutting a release

Releases are tagged commits on `main` (`v<MAJOR>.<MINOR>.<BUILD>`) with an attached
CHANGELOG entry and GitHub Release. The process is two host workflows run on demand —
`changelog` drafts and commits the release notes, `release` tags and publishes.

### Workflow

1. (Optional) Bump minor or major if the release warrants a clean number:

   ```bash
   bumpver minor && git add internal/version/VERSION && git commit -m "Version $(cat internal/version/VERSION)"
   ```

2. Generate and commit the changelog:

   ```bash
   cloche run changelog
   ```

   This walks `<last-release-tag>..HEAD`, filters out per-task `Version X.Y.Z` and
   `cloche run ...` log commits, runs an agent to draft summary + detailed changelogs
   (flagging breaking changes to the DSL / CLI / protocol), then prepends the drafts
   to `CHANGELOG.md` and `docs/CHANGELOG-DETAILED.md` and commits them.

   Inspect the committed file (`git show HEAD -- CHANGELOG.md`). If the draft is
   wrong, either amend manually (`$EDITOR CHANGELOG.md && git commit --amend`) or
   re-run the workflow — re-running replaces the top entry for the same version
   rather than stacking.

3. Tag and publish:

   ```bash
   cloche run release
   ```

   Creates an annotated `v<VERSION>` tag with the CHANGELOG entry as its message,
   pushes `main` and the tag to origin, and creates a GitHub Release via `gh`.

### Dry run

Rehearse the release without touching the remote:

```bash
CLOCHE_RELEASE_DRY_RUN=1 cloche run release
```

The local tag is still created; `publish` emits `skipped`. Clean up with
`git tag -d v<VERSION>` before the real run.

### Recovery

If `release-tag` succeeds but `release-publish` fails partway (e.g. network error), the
local tag and commits remain. Finish by hand:

```bash
VERSION=$(cat internal/version/VERSION)
git push origin main
git push origin "v$VERSION"
gh release create "v$VERSION" --title "v$VERSION" \
  --notes-file "$(cloche get release_notes_path)"
```
