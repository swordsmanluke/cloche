# Monorepo support: copy only a subset of a repo into a task's container

Status: design complete. The answers of round 1 (Saga batch CLOCHE-B38, CLOCHE-A176 to
CLOCHE-A181), round 2 (batch CLOCHE-B41, CLOCHE-A190 to CLOCHE-A192), round 3 (batch
CLOCHE-B43, CLOCHE-A193 and CLOCHE-A194) and round 4 (batch CLOCHE-B44, CLOCHE-A202) are
applied, and each is cited by its id. No questions are open. Everything else is settled
by the current code and docs, with references.

Revised 2026-12-09 for the git push seed (rounds 5 and 6, batches CLOCHE-B86 and
CLOCHE-B87, CLOCHE-A328 to CLOCHE-A335). Containers are no longer seeded by `docker cp`
of a host clone: the host pushes the base commit into a repository created in the
container (`docker.SeedWorkspace`, `internal/adapters/docker/seed_push.go`), and
`.clocheignore` is gone. "Delivery mechanism" and "The object store" below are rewritten
for that. Where another section still names the copy path (`writeTarFromProject`,
`materializeCleanSnapshot`, `cloneAt`, `copyOnlyPatterns` as a tar filter,
`guardStagedDeletions`, `.clocheignore`), read it as the matching step of the push seed
and of fetch-based extraction (`extract_fetch.go`, `extract_tree.go`); the rules it
states are unchanged. The work is built in two rounds (CLOCHE-A333): the core first,
"Checking the rest of the monorepo (wider scope)" as a follow-up.

## Problem

Every container a run starts gets a full copy of each repository it selects. The copy is
a tar stream built by walking the seed directory (`writeTarFromProject`,
`internal/adapters/docker/runtime.go`) and piped into `docker cp`; it includes each
repo's `.git` object store. The seed is a clean local clone at `baseSHA`
(`materializeCleanSnapshot`, `internal/adapters/grpc/snapshot_input.go`). The clone is
cheap because git hardlinks the object store, but the copy into the container is not:
every byte of the working tree and of `.git` crosses `docker cp`, for every container of
every attempt.

For a monorepo this is the dominant cost of starting a container, and almost all of it is
wasted: a task that changes one service needs that service, the libraries it builds
against and the root build files, not the other hundred services. Today the only unit of
selection is a whole `[[repositories]]` entry (task `repos` field, `cloche run --repos`,
`config.RepoSelection`), so a monorepo is all or nothing.

## Goals

1. A task can get a declared subset of one repository's tree instead of all of it.
2. The subset is chosen the same way repositories are chosen today, so a project does not
   learn a second selection mechanism.
3. Code and build files the subset needs but does not own (shared libraries, root
   `go.mod`/`package.json`/workspace files, toolchain config) are present in the
   container.
4. The container's git works normally for the paths it holds: `git status` is clean
   at start, the agent can commit, and nothing outside the subset shows up as deleted.
5. The result branch is a normal full-tree commit on `baseSHA`: outside the subset it
   is identical to the base, so publish, finalize and sync-forward
   (`docs/run-isolation/architecture.md` §5–§6) work unchanged.
6. A run that needs a path it was not given fails in a clear, actionable way rather than
   silently working around it.
7. Works on the current copy-based container start. It does not wait for the
   container-speed design (CLOCHE-A181).
8. Edits to shared code and dependencies can land, so a change to a library flows to the
   rest of the monorepo (CLOCHE-A177). A workflow can opt in to testing and fixing that
   change against more of the repo than the subset it was made in, in a wider-scope
   container (CLOCHE-A190, CLOCHE-A191, CLOCHE-A192), from a host or a container
   workflow (CLOCHE-A193), by giving the dispatching step its own `repos` list
   (CLOCHE-A194).

## Non-goals

- Shrinking the host-side clone. The local clone already hardlinks objects. Host
  workflows and host steps still see the full tree.
- Auto-detecting the subset from the build graph (Bazel/Nx/Go package analysis). A
  project can generate its declarations with such a tool. Cloche does not.
- Splitting a monorepo into separately extracted branches. A subset is part of one
  repository and produces one result branch for it.
- Shrinking the container's `.git` object store. v1 copies full history (CLOCHE-A178).
  Revisit once the separate shallow-clone work lands in cloche.
- Fetching extra paths into a running container on request (CLOCHE-A179).
- Requiring a global check. Cloche does not force a workflow to include one, even when a
  run changes shared or dependency paths (CLOCHE-A192).
- A computed scope. There is no `scope` key and no keyword such as "the components the run
  changed plus their reverse dependents". A step lists the repos and components it needs,
  as a task does (CLOCHE-A194).
- Copy-on-write seed images and other start-up speed-ups. That is the container-speed design's job (see
  [Dependency on container-speed](#dependency-on-the-container-speed-design)).
- Changing what `.clocheignore` or `.cloche/overrides/` do. Both still apply inside the
  subset.

## Current behaviour this builds on

| Piece | Where | Relevance |
|---|---|---|
| Repo selection | `config.SelectRepositories` (`internal/config/repo_selection.go`) | Resolves task `repos` / `--repos` into `Copy` (selected + transitive `depends_on`) and `Extract` (selected only). Unknown names fail before a container starts. |
| Path-limited copy | `RepoSelection.CopyOnly`, `copyOnlyPatterns` (`internal/adapters/docker/ignore.go`) | Already narrows the copy to a list of project-relative paths (plus `rootSubsetPaths`: `.claude`, `.cloche`, `.clocheignore`, `AGENTS.md`, `CLAUDE.md`) by turning everything else into anchored ignore patterns. The subset copy reuses this. |
| Excluded checkouts | `RepoSelection.ExcludePaths` | Leaves unselected nested repos out. |
| Agent notice | `CLOCHE_REPOS` / `{{ $repos }}`, prompt text in `internal/adapters/agents/prompt/prompt.go` | Agents are told to fail and name the repository they need instead of working around a missing one. |
| Sub-workflow dispatch | `executeWorkflowStep` (`internal/adapters/grpc/executor.go`) | A `workflow_name` step in a host or container workflow is run by the daemon. A container target gets the pool key `<attempt>:<container.id>`. A key seen before reuses that container, a new key starts a fresh one seeded at `baseSHA`. Each pool key gets an extraction worktree, and its branch is published as `child_branch` (`docs/workflows.md`, KV keys). |
| Extraction | `extractGit` (`internal/adapters/docker/extract.go`) | Wipes the extract worktree, copies the container's `/workspace/<sub>` back, `git add -A`, then `guardStagedDeletions` restores tracked files `.clocheignore` kept out ("incidental" deletions) from `baseSHA` and blocks mass "unattributed" deletions. |

## Declaring a subset

Named components, picked through the existing `repos` field (CLOCHE-A176).

A **component** is a named subset of one `[[repositories]]` entry, declared in
`.cloche/config.toml` next to the repositories:

```toml
[[repositories]]
name   = "mono"
path   = "./repos/mono"            # or "." when the project is the monorepo
shared = ["go.mod", "go.sum", "package.json", "pnpm-workspace.yaml", "tools/build"]

[[components]]
name       = "billing"
repo       = "mono"
paths      = ["services/billing"]
depends_on = ["money-lib", "proto"]   # other components, transitive

[[components]]
name  = "money-lib"
repo  = "mono"
paths = ["libs/money"]
```

- **Selection uses the existing vocabulary.** A task's `repos` field and
  `cloche run --repos` accept component names as well as repository names. Names share
  one namespace, and `cloche validate` rejects a component named like a repository. No
  new task field, no workflow field. The workflow-level `repos` field was deliberately
  removed (`docs/workflows.md`, "Repository Declarations") so that one workflow serves
  every repository, and that reasoning applies equally to subsets.
- **Per project:** components are project configuration. **Per task:** the task's
  `repos` list picks them. **Per workflow:** not supported, for the reason above.
- Selecting the repository itself (`repos: ["mono"]`) still means the whole tree.
  Selecting a repository and one of its components is the whole repository.
- Each component path must be relative, inside the repo, without `..`, and must exist
  at `baseSHA`. Paths are directories or files. Cone-mode sparse checkout (below) works on
  directories, so a file path includes its parent directory's top-level files. That is
  acceptable because `shared` is mostly root files anyway.
- `depends_on` between components resolves transitively like repository `depends_on`,
  with the same unknown-name and cycle errors (`ValidateRepositoryDeps`). A component may
  not depend on a component of a different repository. Cross-repo needs use repository
  `depends_on`.

### Shared code and build files

- `shared` on the repository lists paths every component of that repo gets: root build
  manifests, lockfiles, workspace files, lint/format config, CI tooling the tests call.
- A component's `depends_on` brings in the shared libraries it builds against.
- **Everything copied may land (CLOCHE-A177).** Edits to the selected components, to
  `shared` paths and to `depends_on` components all land on the repository's one result
  branch. A billing task may change `libs/money` and `go.mod`.
- This makes component `depends_on` deliberately different from repository
  `depends_on`. A repository pulled in by `depends_on` is still copied as context and
  gets no result branch (`docs/workflows.md`, "Repository Declarations"; unchanged). A
  component pulled in by `depends_on` is part of the one monorepo branch, and its edits
  land. Per CLOCHE-A177, flowing dependency edits to the rest of the system is the point
  of a monorepo. The docs must say this next to each other, so nobody expects the
  repository rule.
- A dependency edit can break components the container never had. How a workflow checks
  for that is in "Checking the rest of the monorepo" below.

## Delivery mechanism

Revised for the git push seed (CLOCHE-A332). The container gets the **real base commit**
of the repository, all of its trees, and only the blobs inside the path set and of the
[root-level files](#root-level-files). Its
repository is a partial clone with cone-mode sparse checkout. No synthetic commit is
made: `HEAD` in the container is a commit the host has.

1. **Resolve.** `SelectRepositories` expands component names into a per-repository path
   set: component paths + transitive component `depends_on` + the repo's `shared`. It is
   recorded on the attempt (as the repo list is today: fixed at attempt creation,
   inherited by resume).
2. **Send a filtered pack.** For a repository with a path set, `seedOneRepo` does not
   `git push`. From the scoped repo it writes the cone patterns for the path set as a
   blob and streams `git pack-objects --revs --filter=sparse:oid=<blob>` for the tip
   (parents excluded, as the shallow push does today) into `git index-pack --stdin` in
   the container, over the same `docker exec` transport. Then, as the `agent` user, it
   writes `.git/shallow`, points the branch at the tip, marks the repository a partial
   clone (`extensions.partialClone` and a promisor remote that names no reachable URL),
   runs `git sparse-checkout set --cone <paths>` and checks the branch out.
3. **Resulting state** (checked by hand with git 2.43 on 2026-12-09; the agent image has
   git 2.39.5): the working tree holds only the path set plus the repository's root
   files; `git status` is clean; `git ls-files` still lists paths outside the set
   (skip-worktree), so the agent can tell "excluded" from "does not exist"; their blobs
   are not in the object store; a commit made in the container is a child of the real
   base and its tree is unchanged outside the set. A git command that needs a blob
   outside the set fails with a missing-object error. Images need a git with cone-mode
   sparse checkout and `sparse:oid` filters; `cloche doctor` checks it.
4. **A repository without a path set** is pushed whole, as today.
5. **The trimmed wrapper root uses the same mechanism.** The seed commit that
   the former synthetic-commit builder made (the base tree minus the paths `ExcludePaths`/`CopyOnly` hide)
   is replaced by a filtered pack of the real base with the kept paths as the cone
   (CLOCHE-A330, CLOCHE-A332). That builder and the extraction code that puts the removed
   paths back go away.
6. **`git_history = "full"`.** Deepening sends the parents' history through the same
   filter, so older blobs of paths outside the set never arrive (the leak found in
   CLOCHE-Q327).
7. **Agent notice.** `CLOCHE_REPOS` lists the selected component names. A new
   `CLOCHE_SUBSET_PATHS` (and `{{ $subset_paths }}` in prompts) lists the paths present,
   so the agent knows what it has.

To verify while building, not yet checked: extraction fetches the container's commits
from this partial repository. The host already has the base, so only new objects should
cross; a scenario must cover it, and the fallback that commits `/workspace` with a
throwaway git dir (`commitWithThrowawayGitDir`) must not record paths outside the set as
deleted.

### The object store

The container holds the tip commit, its trees and the blobs of the path set and the
root-level files: shallow by default, full history per step through `git_history`, both
filtered. CLOCHE-A178
(copy full history) is superseded by the push seed and CLOCHE-A332.

### Root-level files

Cone-mode sparse checkout always holds the files directly in a repository's root, and
they are always delivered (CLOCHE-A365). A components run gets every root-level tracked
file of that repository, whatever `shared` lists. The trimmed wrapper root gets every
root-level tracked file besides `.cloche/`, `.claude/`, `AGENTS.md` and `CLAUDE.md`. In
both, the other directories, and their blobs, are left out.

What happens to an edit of a root file:

- **Components run.** Holding the file does not make it landable: editing or deleting a
  root file outside the landable set fails the run, naming the file. A root file listed
  in `shared` or in a selected component's `paths` lands, as do `CLAUDE.md` and
  `AGENTS.md` when the monorepo is the project root. The check happens at extraction, so
  a direct `cloche run` of a container workflow without a base branch, which extracts
  only the project root, checks and publishes nothing for a monorepo nested under it.
- **Trimmed wrapper root, host-dispatched run.** The unselected root is never extracted,
  so no branch can hold an edit to any of its files, including those under `.cloche/` and
  `.claude/`. The run fails instead of dropping it: at extraction the daemon lists the
  paths changed in the container, both uncommitted (`git status`) and committed since the
  seeded base (`git diff <base> HEAD`, the base being the shallow boundary the seed
  leaves, or `refs/cloche/base` once `git_history = "full"` deepened the workspace), and,
  for any outside the selected repos, fails the step naming them (CLOCHE-Q367). If the container's changes can't be listed, the step fails too instead
  of passing unchecked.
- **Trimmed wrapper root, direct run.** The project root's `cloche/<run-id>` branch is
  published whether or not the root is listed, so the edit lands there, with no
  landable-set check.

Agents aren't expected to edit the root unless it's selected (CLOCHE-Q367).

## Paths outside the subset

What the agent sees: the path does not exist in the working tree. `git ls-files` still
lists it (skip-worktree), so the agent can tell "excluded" from "does not exist".

The agent fails and names the path (CLOCHE-A179), the same as the existing missing-repo
rule (`prompt.go`: "report failure and name the repository you need"):

- The prompt preamble for a subset container states the paths present, and tells the
  agent that if it needs anything else it must end the step in `fail`, naming the path or
  component it needs. It must not recreate the file or vendor a copy.
- The step's `fail` wiring handles it as it handles a missing repo today. The human (or a
  task-update step) widens the task's `repos` list and the task is re-run.
- `git sparse-checkout add` inside the container is not a way out. With full history
  (CLOCHE-A178) it would materialize the files, but any change to them is outside the
  copied set, and [extraction fails](#landing-changes-on-the-full-repo) on it
  (CLOCHE-A180). The preamble says so.

Fetching extra paths into a running container on request is not in v1 (CLOCHE-A179). It
needs a new container-to-daemon API with its own authorization. The container-speed
design rejects mounted worktrees, so it does not make this cheaper (see the dependency
section).

## Landing changes on the full repo

Revised 2026-12-09: with the real base commit and skip-worktree entries (CLOCHE-A332), a
commit made in the container already carries the base's entries outside the path set, so
item 1 below needs no restore step. The landing check (items 2 and 3) is a diff of the
base tree against the result tree in `extract_tree.go`: any changed path outside the
landable set fails the extraction.

The result must be a full-tree commit on `baseSHA` whose only differences are inside the
subset. Extraction (`extractGit`) changes as follows:

1. **Excluded paths are incidental.** `guardStagedDeletions` already classifies tracked
   files that `.clocheignore` kept out of the container as incidental and restores them
   from `baseSHA`. Its `excludedFromCopy` check is extended to "outside the run's path
   set", so every file the container never had is restored from base, never deleted. This
   happens before the mass-delete heuristic, so a subset run cannot trip it or bypass it.
2. **The landable set is the copied set** (CLOCHE-A177): selected component paths,
   their transitive `depends_on` component paths, and the repository's `shared` paths.
   Root-subset files (`.cloche/`, `CLAUDE.md`, …) follow today's rules, unchanged.
3. **Changes outside it fail the extraction** (CLOCHE-A180). After staging and the
   incidental restore, any added, modified or deleted path outside the landable set (for
   example a new top-level directory, or a file the agent materialized with
   `git sparse-checkout add` and then edited) fails extraction. The step's error names
   every offending path. Nothing is dropped silently. The container is kept, so
   `cloche resume` or a human can recover the work. The fix is to widen the task's
   `repos` and re-run (CLOCHE-A179).
4. **Everything else is unchanged.** The extract worktree is branched at `baseSHA` and
   renamed to the stack branch (architecture.md §5). Publish is ref-only. Finalize
   rebases the stack onto the latest base in a throwaway worktree and fast-forwards
   (§6). Because the commit is full-tree, none of these steps know a subset was involved.
   Two subset runs on disjoint components of the same monorepo rebase cleanly onto each
   other. Overlapping ones conflict on the feature branch, as today.
5. **Per-step workspace snapshots and resume** (§4, §7) snapshot `/workspace`, which is
   now the subset. Re-applying one onto a rebuilt container gives the same subset, because
   the path set is fixed on the attempt.
6. **Attribution.** The run is attributed to the repository the component belongs to
   (`ResolveRunRepositories` rule (c)). Component names are not new console tabs.

## Checking the rest of the monorepo (wider scope)

Revised 2026-12-10 for the git push seed and staged in two (CLOCHE-A367). The rulings
below (CLOCHE-A190 to CLOCHE-A194, CLOCHE-A202) stand; only the mechanics changed:

- **Stage 1, host placement.** `repos` on a `workflow` step in a host workflow. Until
  stage 2 lands, `cloche validate` rejects `repos` on a `workflow` step inside a
  container workflow, and the run-time dispatch fails such a step the same way.
- **Stage 2, container placement.** Checkpoint, copy-back, widening the parent and the
  resume markers. Not started until Lucas says so.
- **Seeding.** There is no clean snapshot any more. The wider container is seeded like
  any other ("Delivery mechanism"): a `PushSeed` whose base is the seed commit (the
  `child_branch` tip, or the checkpoint), sent whole or as a filtered pack for the
  child's path set. The seed commit is a host commit, so nothing else is needed.
- **Widening a parent** (stage 2). The parent is a partial clone, so it does not hold
  the added unit's blobs. Before the sparse checkout grows, the host sends a filtered
  pack of the parent's base commit for the added unit's paths.

Because dependency and shared edits land (CLOCHE-A177), a subset run can break
components it never had. A billing task that changes `libs/money` passes its own tests
in the billing container and still breaks `services/ledger`. Today nothing handles
this. All containers in an attempt use the attempt's one repository list
(`docs/workflows.md`, "Repository Declarations"), and the step-level `repository` key
only chooses which workspace a step runs in. It does not widen the copy.

### Declaring it: `repos` on a `workflow` step (CLOCHE-A194)

There is no `scope` key (CLOCHE-A194). A `workflow` step (`workflow_name`, dispatched by
`executeWorkflowStep`) may carry a `repos` list, with the same meaning and the same names
as a task's `repos` field: repository names, component names, or both (CLOCHE-A176).

```
step global-check {
  workflow_name = "global-check"         // e.g. test → fix → test, written by the project
  repos         = ["mono"]               // whole repository
  results       = [success, fail]
}

step ledger-check {
  workflow_name = "global-check"
  repos         = ["billing", "ledger"]  // named components, with their depends_on
  results       = [success, fail]
}
```

- **Without `repos`** a step behaves exactly as today: the sub-workflow inherits the
  dispatching run's selection, which is the attempt's (CLOCHE-A194: "default was to keep
  the same scope as upstream requests"). Every existing workflow is unchanged.
- **With `repos`** the sub-workflow's containers get exactly that selection, resolved
  by `SelectRepositories` as a task's list is: copy set = listed names plus transitive
  `depends_on`, plus the repository's `shared` paths for components. Naming a
  repository means its whole tree. This is how a workflow chooses between the whole
  repository and a set of components (CLOCHE-A191), and the default a workflow gets for
  "the whole repo" is to name it (CLOCHE-A191 note, CLOCHE-A194).
- The list is exact, like a task's. It is not merged with the dispatching run's
  selection, so a step can widen, change or narrow its scope. Parent changes in paths the
  child does not hold stay where they are and still land through the parent (see
  below).
- Names are checked like a task's: `cloche validate` rejects a name that is not a
  repository or component in `config.toml`, and at run time an unknown name fails the
  dispatching step through its `fail` wiring, recording `repo_error` as today.
- A step with `repos` always gets its **own container**. Its pool key includes the
  resolved selection, so it never shares a container with a `container.id` that holds a
  different tree.
- Only a step that has `repos` pays a second copy, and only when it runs.
- Consequence for workflow authors: naming repositories or components ties that
  workflow to one project's `config.toml`. That is accepted by CLOCHE-A194. The workflow
  docs say so next to the reason the workflow-level `repos` field was removed.

### Seeding: the wider container starts from the work so far (CLOCHE-A190, CLOCHE-A193)

A step with `repos` may sit in a host workflow or in a container workflow (CLOCHE-A193).
Either way its container is seeded with the changes the run has made so far, not with
bare `baseSHA`. The seed is always a **commit**, so the push seed delivers it as it
delivers a run's base, with the child's path set.

```d2
direction: right
parent: "dispatching run's changes"
seed: "seed commit"
child: "wider container (test, fix)"
land: "fixes land"
parent -> seed: "host: child_branch tip\ncontainer: checkpoint"
seed -> child: "push seed, child's paths"
child -> land: "host: repoint child_branch\ncontainer: copy back into parent"
```

**In a host workflow** (`develop → global-check → merge`):

- The seed is the tip of the current result branch: `child_branch` (or
  `child_branch:<repo>` per repository) from the KV store, as published by the last
  container sub-workflow. If no container sub-workflow has run yet, the seed is
  `baseSHA`.
- The child's extraction worktree branches from the seed commit instead of `baseSHA`
  (`prepareExtractWorktrees`), so its result branch is the earlier result plus the
  child's fixes.
- On success the daemon points `child_branch` (and `child_branch:<repo>`) at that
  branch, so `merge` lands both without changes to `merge.py` or `merge-to-base.sh`.
  On failure `child_branch` keeps the earlier result. The step's `fail` wiring decides
  what happens next. Nothing lands on its own.

**In a container workflow** (`implement → test → global-check → finish`):

1. **Checkpoint.** When the step starts, the daemon captures the dispatching (parent)
   container's work as a checkpoint commit: the same copy-out, incidental restore and
   landing check as a final extraction, into a temporary worktree branched at the
   parent's base, committed but not published. The parent container is idle while the
   step runs, because the step blocks, so the checkpoint is consistent. If the landing
   check fails (a change outside the parent's set), the step fails and names the paths,
   as extraction would (CLOCHE-A180). The parent container is kept.
2. **Seed.** The child container is seeded by a push of the checkpoint commit, with
   the child's path set.
3. **Run and extract.** The child's sub-workflow runs. Its extraction worktree branches
   from the checkpoint, so the child's own diff is "checkpoint → child result". This
   branch is internal to the step. It is not published as `child_branch`, because the
   child's work reaches the branch through the parent.
4. **Copy back.** On success the daemon applies the child's diff to the parent
   container: changed and added files are copied in from the child's result commit,
   and deleted files are removed. The files come from the host-side commit made by
   extraction, never from the child container's raw tree, so the extraction guards
   (and [req-a308] for any host script that touches container output) have already run.
   Fixes inside the parent's path set are applied as they are. Fixes outside it widen
   the parent first, as described in "Fixes outside the parent's subset" below
   (CLOCHE-A202).
5. **Continue.** The parent workflow continues with the fixes in its tree. Its final
   extraction is unchanged and lands its own work and the copied-back fixes on its one
   result branch.

On failure nothing is copied back, symmetrically with the host case, and the step's
`fail` wiring decides. The checkpoint and the child's branch are deleted when the step
ends. The child container follows today's pool cleanup.

For both placements:

- **Landing checks in the child use the child's set and the seed.** "Changes outside
  the set fail extraction" (CLOCHE-A180) is checked against the child's path set, and the
  incidental restore of files the child never had comes from the **seed commit**, not
  from `baseSHA`. Otherwise a parent change to a path the child does not hold would be
  reverted by the child's extraction.
- **Resume.** The resolved selection and the seed SHA are recorded on the child run, so
  `cloche resume` rebuilds the same container. For a container placement, the parent's
  run also records which step's copy-back has been applied, so a resumed parent does not
  apply it twice.
- **Agent notice.** `CLOCHE_REPOS` and `CLOCHE_SUBSET_PATHS` in the child describe the
  child's selection. A child that names only whole repositories has no
  `CLOCHE_SUBSET_PATHS`, as for a whole-repository run.

### Fixes outside the parent's subset: widen the parent (CLOCHE-A202)

This applies only to a container placement. Example: a billing container (paths
`services/billing`, `libs/money`, shared) dispatches `global-check` with
`repos = ["mono"]`. The fixer agent changes `services/ledger`, which the parent never
had. Copied in as it is, the change would fail the parent's later extraction
(CLOCHE-A180). Dropped, the fix would be lost. Per CLOCHE-A202 the parent is widened:

1. **Pick the unit.** For each changed path (added, modified or deleted) outside the
   parent's path set, the daemon picks the smallest declared unit that holds it: the
   component whose `paths` contain it, else the repository's `shared` path that contains
   it, else the path's top-level directory (or the file itself, for a root-level file).
   Only that unit is added, not the component's `depends_on`: the parent needs the unit
   to land the fix, and the child has already checked the build against the wider tree.
2. **Copy the unit in.** The whole unit is copied into the parent container from the
   child's result commit (the host-side commit made by extraction, as for in-set
   fixes), so the parent holds a consistent tree for it, fix included. Files the child
   deleted inside the unit are not copied.
3. **Widen the sparse checkout.** Inside the parent, as the `agent` user, the daemon runs
   `git sparse-checkout add <unit paths>` without re-checking out files it has just
   copied (write `info/sparse-checkout`, then `git sparse-checkout reapply`, as for the
   live-tree setup in "Delivery mechanism"). The parent is a partial clone, so the host
   first sends a filtered pack of the parent's base for the unit's paths; without it
   `git status` would hit missing objects. Afterwards `git status` in the parent shows exactly the
   child's fixes as changes. If this fails, the `workflow` step fails with the error and
   the parent is kept.
4. **Grow the sets and record them.** The parent's path set and landable set grow by the
   added units. The widened set is recorded on the parent run together with the
   copy-back marker (see "Resume"), so a resumed or rebuilt parent gets the same tree and
   its extraction checks against the widened set.
5. **Tell later steps.** Processes already running in the parent are not re-exported a
   new `CLOCHE_SUBSET_PATHS`. Each later step gets the widened list in its environment
   and prompt (`{{ $subset_paths }}`).

Everything then lands through the parent's one extraction: one landing path, and the
parent's later steps see the fixes. The cost is a copy into the parent that can be as
large as a whole component (CLOCHE-A202 accepts it). Units are copied once per step; a
second step that touches the same unit copies only changed files, because the unit is
then inside the parent's set.

### Not required (CLOCHE-A192)

A global check is opt-in per workflow. Cloche does not detect or block a run that
changes `shared` or dependency paths without one. The workflows docs say this beside
the landing rule, so a project that relies on dependency edits knows to add the step.

### Note on CLOCHE-A191

CLOCHE-A191 chose "workflow chooses" between two scopes, the whole repository (default)
and "changed components plus reverse dependents". CLOCHE-A194 replaced the way the
choice is expressed: the workflow chooses by listing repos and components. The whole
repository is expressed by naming it. A reverse-dependents scope is expressed by listing
the components. There is no computed reverse-dependents scope in v1 (see Non-goals).

## Dependency on the container-speed design

Revised 2026-12-09: this section predates the git push seed and is kept for the record.
Its "v1, copy path" column no longer exists.

The container-speed design is now written:
`docs/plans/2026-11-30-container-startup-speed-design.md` (task `wrapped_cloche-5ap`,
saga feature `container-speed`). v1 of this design ships on today's `docker cp` path
without waiting for it (CLOCHE-A181). Declaration, selection, sparse seeding, the
outside-path rule, the wider-scope step and extraction all work there. The two designs
meet only at delivery, and at the git history the container holds.

What container-speed recommends, and what it means here:

- **No mounted worktrees.** Container-speed rejects mounting worktrees or writable
  per-run clones (its §4.3). It does not provide the "mounted sparse worktree" that the
  earlier rounds of this design assumed (the Q3, Q4 and Q6 text). The subset stays a
  filtered copy, or a copy-on-write layer.
- **Seed image per base commit** (its §4.2a, the main speed-up). Its seed key already
  includes the repository selection (`ExcludePaths`/`CopyOnly`). The subset path set is
  part of that selection, so subset runs at the same base and with the same components
  share one seed image. The wider container is seeded from a checkpoint or a
  result-branch tip, which is a new commit, so it pays a first-run copy and does not
  reuse a seed. The seed must be built from the sparse snapshot of this design, not the
  full tree.
- **Shallow by default, full history per step** (its §4.4-4, §6.1, CLOCHE-A170). This is
  the shallow-clone work CLOCHE-A178 refers to. When it lands, a subset container follows
  the attempt's `git_history` setting like any container. Sparse and shallow compose:
  `git clone --depth 1 --no-checkout` then `git sparse-checkout set --cone`. Extraction
  does not use the container's `.git`, so the landing rules do not change.
- **Overlay volume and read-only alternates** (its §4.2c and §4.3, Linux only). These
  work for subsets too: the lower layer is the sparse snapshot.
- **Dropped `chown -R` in the wrapper** (its §4.2a). The live-tree in-container sparse
  setup above already runs as `agent` and touches only `.git`, so it does not undo that
  saving.

| Part | v1, copy path | With container-speed |
|---|---|---|
| Declaration and selection | as above | same |
| Delivery | filtered copy of subset + `.git` | seed image (or overlay lower) built from the sparse snapshot; the subset joins the seed key |
| Object store | full history copied (CLOCHE-A178) | shallow by default, full history per step (CLOCHE-A170 of container-speed) |
| Extra paths on demand (not in v1, CLOCHE-A179) | new API + copy into a running container | same; no mounts, so no cheaper path |
| Wider-scope container (CLOCHE-A190) | a second copy, seeded from a new commit | same; a new commit does not reuse a seed image |
| Copy back into the parent (CLOCHE-A193) | copy into the running parent | same |
| Extraction | copy back + guard | same; `docker diff` could later narrow it (container-speed §4.2a) |

## Validation and errors

- `cloche validate`: unknown component `repo`, component/repository name clash, paths
  that are absolute, contain `..`, or are missing at HEAD, component `depends_on` unknown
  or cyclic or crossing repositories, a component of a repository outside the project
  root (never copied, as today).
- `cloche validate` also checks the names in a `workflow` step's `repos` against
  `config.toml` (CLOCHE-A194).
- Run start: an unknown name in `repos` (task or step) fails before a container starts, as today
  (`docs/workflows.md`). A component path missing at `baseSHA` fails the dispatching step
  with the path named.

## Implementation outline (for the follow-up tasks)

1. Config: `[[components]]`, `shared`, validation, and component resolution in
   `SelectRepositories`, which returns a per-repo path set.
2. Snapshot: sparse `cloneAt` (full history, CLOCHE-A178).
3. Copy: path set through `CopyOnly`. Live-tree in-container sparse setup.
4. Prompt and env: `CLOCHE_SUBSET_PATHS`, preamble text for outside paths.
5. Extraction: path-set-aware incidental restore, plus the landing check (copied set lands,
   anything else fails: CLOCHE-A177, CLOCHE-A180).
6. Wider scope (CLOCHE-A190 to CLOCHE-A194): `repos` on `workflow` steps (parser,
   validation, resolution, pool key), seeding from the `child_branch` tip (host) or a
   checkpoint commit (container), the seed-based incidental restore and landing check in
   the child, repointing `child_branch` (host), and copy-back into the parent
   (container), including widening the parent for fixes outside its subset
   (CLOCHE-A202): unit selection, copy-in, `git sparse-checkout add`, and the widened
   set recorded for resume.
7. Docs: `USAGE.md` `[[repositories]]`/`[[components]]`, `workflows.md` "Repository
   Declarations" (step-level `repos`, and that naming components ties a workflow to a
   project), `modules.md` `list-tasks` `repos` row.
8. BDD scenarios: subset copy contents, clean `git status`, outside-path deletion
   restored, dependency/shared edit lands, outside-path change fails extraction, disjoint
   subsets finalize back-to-back, a step without `repos` keeps the attempt's subset,
   a step with `repos` holds exactly its selection, a parent change outside the child's
   set survives the child's extraction, a host-placed fix lands on the branch that
   `merge` consumes, a container-placed fix is copied back and lands through the
   parent's extraction, and a container-placed fix outside the parent's subset widens
   the parent by the whole component and lands (including after `cloche resume`).

## Rulings and open questions

Round 1 (Saga batch CLOCHE-B38), answered:

| Question | Ruling |
|---|---|
| Q1 How is a subset declared? | CLOCHE-A176: named components in config, picked through `repos` |
| Q2 Which copied paths may changes land in? | CLOCHE-A177: everything copied lands. Workflows may need a global test/fix scope |
| Q3 What does the container's `.git` hold? | CLOCHE-A178: full history for now. Revisit when shallow-clone support lands |
| Q4 Agent needs a path outside its subset | CLOCHE-A179: fail and name the path |
| Q5 Changes outside the landable paths | CLOCHE-A180: fail the extraction |
| Q6 Ship on the copy path or wait for container-speed? | CLOCHE-A181: ship v1 on the copy path |

Round 2 (Saga batch CLOCHE-B41, raised by CLOCHE-A177), answered:

| Question | Ruling |
|---|---|
| G1 How does a workflow check and fix against more than the subset? | CLOCHE-A190: a `workflow` step requests a wider scope. The sub-workflow runs in a new, wider container seeded with the parent's changes |
| G2 What does the wider scope contain? | CLOCHE-A191: the workflow chooses between changed components plus reverse dependents, and the whole repository. The default is the whole repository. How the choice is written was replaced by CLOCHE-A194 |
| G3 Is a global check required? | CLOCHE-A192: opt-in per workflow |

Round 3 (Saga batch CLOCHE-B43), answered:

| Question | Ruling |
|---|---|
| G4 Where can a wider-scope step run, and where do its fixes land? | CLOCHE-A193: in host and container workflows. Host: stacked on `child_branch`. Container: seeded from the live parent's changes, fixes copied back into the parent |
| G5 How does a step ask for a wider scope? | CLOCHE-A194: no `scope` key. The step lists repos/components in `repos`, as a task does. Without it, the step keeps the upstream scope |

Round 4 (Saga batch CLOCHE-B44, raised by CLOCHE-A193), answered:

| Question | Ruling |
|---|---|
| H1 What happens to fixes a wider container makes outside the dispatching container's subset? | CLOCHE-A202: widen the parent. The fix is copied in with the rest of its component (or `shared` path, or top-level directory), and the parent's path and landable sets grow and are recorded for resume |

Round 5 (Saga batch CLOCHE-B86, from a check of the push seed on 3.41.0), answered:

| Question | Ruling |
|---|---|
| S1 Which commit does a `depends_on` repository get? | CLOCHE-A328: the same rule as a selected one, strict: the `--base` branch (missing fails the run), else local `main`, else HEAD. Implemented |
| S2 Which commit does an unlisted wrapper root get? | CLOCHE-A329: the checked-out HEAD, as today |
| S3 Excluded paths' history arrives with `git_history = "full"` | CLOCHE-A330: no falsified commits. Restated as S5 |
| S4 A `[[repositories]]` path that is a plain subdirectory fails every start | CLOCHE-A331: implement `[[components]]` now |

Round 6 (Saga batch CLOCHE-B87), answered:

| Question | Ruling |
|---|---|
| S5 How does a container receive a subset of tracked files? | CLOCHE-A332: the real base commit, a partial pack, sparse checkout. Also replaces the wrapper root's seed commit |
| S6 How much is built now? | CLOCHE-A333: the core first, wider scope as a follow-up |
| S7 Who implements it? | CLOCHE-A334: beads tasks through the cloche loop |

No questions are open.
