# Git as the transport between host and container

Status: **design, round 3** (all questions answered: batches CLOCHE-B58 and
CLOCHE-B59; saga feature `git-transport`).

Rulings applied:

| Ruling | Decision | Where it is used |
|---|---|---|
| chat, 2026-12-06 | A run lands on the base branch as one squashed commit | §2.5 |
| CLOCHE-Q238 | The daemon creates no worktree. Merging results and handling conflicts move to a `merge` module shipped with cloche and used by the standard main workflow; it may create a worktree when it needs one. Backward compatibility of client scripts is not required, provided the changes and the updates scripts need are documented | §2.4, §2.5, §6, §7 |
| CLOCHE-A236 | A run requires a committed base; if the base cannot be pushed the run fails. No live-tree fallback | §2.2, §5, §6 |
| CLOCHE-A237 | Full history is needed for some work (for example `git bisect`). It is opt-in per workflow and added on demand: a shallow `dev` workflow followed by a full-history workflow does not make `dev` pull everything, and the full-history workflow sees the changes `dev` made | §2.6 |
| CLOCHE-A238 | Replace the copy paths outright; no switch back to the old behaviour | §5, §7 |
| CLOCHE-A240 | `.clocheinclude` is in only. Generated untracked files leave a container by being written to the run directory, and a host-side step copies them; changing untracked host files always takes a host-side action | §2.7 |
| CLOCHE-A241 | Included files are copied in on every run | §2.7 |
| CLOCHE-A239 | The shared `/workspace` volume for image-switch sync is a separate follow-up | §8 |
Design only: nothing here changes code. Follows
`2026-11-30-container-startup-speed-design.md` and keeps its guarantees (C1–C4, G1–G8).

## 1. Problem

Four paths move the whole of `/workspace` as a tar stream, `.git` and build output
included, so their cost grows with repository size:

| Path | Code | What moves |
|---|---|---|
| Copy in | `docker/runtime.go` `copyProjectToContainer` | host snapshot → container |
| Extraction | `docker/extract.go` `extractGit` | wipe the worktree, then container → worktree; the copied `.git` is deleted afterwards |
| Image-switch sync | `grpc/workspace_sync.go` | container → temp tar on host → next container |
| Per-step snapshot | `grpc/snapshot.go` | container → tarball on host |

On top of that the daemon makes two host checkouts per run: the temporary clean
snapshot and the extraction worktree.

Evidence:

- This machine's `cloched.log`: 458 of 1,103 project copies took over 20 s, the
  worst 213 s, with four concurrent copies at about 80 s each.
- Reported from another machine (not measured here): a repository with 11 GB of
  `.git` where concurrent runs spend hours copying out.

A run needs only two things to cross the boundary: the base tree going in and the
diff coming out. This design moves exactly those, as git objects.

Scope: copy in and extraction. Image-switch sync and per-step snapshots carry
untracked build output that git does not, so they are not changed here (§8).

## 2. Design

### 2.1 The per-run scoped repository

One bare repository per run and per extracted repo, owned by the daemon, outside the
project (`<run dir>/git/<repo>.git`). It is both the source the container is seeded
from and the quarantine its results land in.

- `objects/info/alternates` points at the live repository's object store, so it
  holds no copy of history. In the prototype it was 132 KB.
- One ref at the base commit, and a `shallow` file naming that commit, so a push
  from it sends the tip only.
- The daemon writes its config; the container can add objects and refs to it
  through the git protocol and nothing else.

### 2.2 In: the host pushes the base commit

```
docker exec <c> git init /workspace              (as the agent user)
git -C <scoped> push "ext::docker exec -i -u agent <c> git %s /workspace" <base>:refs/heads/<branch>
docker exec <c> git -C /workspace checkout <branch>
```

- Only the tip's commit, trees and blobs cross. The host writes nothing; the
  container writes one pack and one checkout.
- The container cannot read older history or other runs' objects: it holds only
  what was pushed (G8, stricter than today).
- Files arrive owned by the agent user, so the wrapper's `chown -R` goes.
- The transport is `docker exec` stdio: no new port, no auth, no change to the
  `cloche-agent` binary baked into images.

**Tracked files excluded by `.clocheignore`, `ExcludePaths` or `CopyOnly`.** A push
cannot filter paths, so when any tracked path is excluded the daemon builds a *seed
commit* in the scoped repo: the base tree with those paths removed (temp index,
`read-tree`, `rm --cached`, `write-tree`, `commit-tree`), with the base commit's own
parents, and pushes that with the `shallow` mark on it. The excluded blobs never
reach the container. The container's `HEAD` is then a synthetic commit, not the base
SHA. When nothing is excluded, the real base commit is pushed and the SHAs match.

**If the push fails, the run fails** (CLOCHE-A236). There is no fallback to copying
the live tree, so uncommitted and untracked host files never reach the container.

**History** is shallow by default and deepened on demand; see §2.6.

**Small per-run files** (overrides, manifest, prompt, external-module dirs, auth)
stay on `docker cp`, applied after the checkout.

**Start order.** `docker exec` needs a running container, so the sequence becomes
create → start → init, push, checkout → overrides and the other small copies → first
step. Today the copies happen between create and start.

### 2.3 Out: the host fetches the result

```
docker exec <c> git -C /workspace add -A && git commit --no-verify --allow-empty
git -C <scoped> -c fetch.fsckObjects=true fetch --no-tags \
    "ext::docker exec -i <c> git %s /workspace" HEAD:refs/cloche/result
```

Then, on the host, with no files checked out:

1. **Validate the tree** with `ls-tree -r`. Symlinks (mode 120000) whose target is
   absolute or escapes the tree are dropped unless identical at the base; submodule
   entries (160000) not present at the base are dropped. Pipes, sockets and devices
   cannot exist in a git tree. Dropped paths are reported as `Refused`, as today.
2. **Restore what the agent never saw**: excluded tracked paths are put back from
   the base with `update-index --index-info`; untouched override files are reset to
   the base using the existing overrides manifest.
3. **Re-author**: `commit-tree <tree> -p <branch tip>` with the cloche identity and
   the existing commit message (container commit subjects included). The agent's own
   history and authorship are not used.
4. **Publish**: the live repo fetches that one commit from the scoped repo and
   moves `cloche/<attempt>-<id>` with a compare-and-swap `update-ref`.

Host-side git never reads config, hooks, attributes-driven filters or working files
the agent wrote; it parses pack data and tree entries (G3).

**If the container's `.git` is unusable** (deleted, re-initialised, corrupted): the
daemon builds the tree with a throwaway git directory outside `/workspace`
(`git --git-dir=/tmp/… --work-tree=/workspace add -A`, `write-tree`) and fetches
that. It transfers the whole tree, but only in this case.

**The deletion guard.** With `git add -A` run in the container, a file removed with
plain `rm` is a staged deletion, and a push either completes or fails, so "the
container copy was incomplete" can no longer produce a mass deletion. The
`extractMaxDeletions` heuristic and its `CLOCHE_EXTRACT_ALLOW_MASS_DELETE` override
can go.

### 2.4 The branch; no daemon worktree

- **Start of run:** the branch `cloche/<attempt>-<id>` is created at the base commit
  as a ref only. It pins the base against `git gc` and keeps the `child_branch`,
  `child_branch:<repo>`, `child_repo_path:<repo>` and `child_repos` keys as they are.
- **Extraction** moves that branch to the result commit (§2.3).
- **The daemon creates no worktree**, before or after extraction (CLOCHE-Q238).
  `.gitworktrees/cloche/<suffix>` no longer exists. A host step that wants files
  creates its own checkout from the branch; the `merge` module does so only on a
  conflict.

### 2.5 The `merge` module

Merging a run's result into the base branch, and handling conflicts, is today a set
of scripts copied into every project by `cloche init` (`merge.py`, `cleanup.py`, the
fix-merge prompt). It becomes a module shipped with cloche and vendored by
`cloche init` like `beads-tasks`, called from the standard main workflow.

```
.cloche/modules/merge/
├── module.toml        exports = ["merge-result", "discard-result"]; requires = ["git"]
├── README.md
├── merge.cloche
├── scripts/
└── prompts/fix-merge.md
```

| Slot | Contract | What it does |
|---|---|---|
| `merge-result` | `kv: child_branch` (and the per-repo keys); `out: merged_sha` | Lands the run branch on the base branch as one squashed commit, in every repo the run extracted into. Deletes the run branch on success. |
| `discard-result` | `kv: child_branch` | Deletes the run branch and any worktree the module made. Used on the failure path in place of `cleanup.py`. |

`merge-result`, per repo:

```
tree=$(git merge-tree --write-tree --merge-base=<run base> <base tip> <run branch>)
new=$(git commit-tree $tree -p <base tip>)
git merge --ff-only $new        # in the project directory, as today
```

- **Clean merge:** nothing is checked out anywhere except the fast-forward of the
  project's own checkout.
- **Base moved in between:** `merge --ff-only` fails; the module recomputes and
  retries.
- **Conflict** (`merge-tree` exits 1): the module creates a worktree at the base
  tip, runs `git merge --squash <run branch>` there to leave the conflicts in files,
  publishes `worktree_path` and `base_branch`, and runs its fix-merge agent step.
  When the agent has committed the resolution, the module lands that commit and
  removes the worktree. This is the only case in which a worktree exists.
- Needs git 2.38 or newer on the host (`cloche doctor` checks module `requires`; the
  version check is added there).

Projects swap or wrap the behaviour with a bind, like any slot: a project that opens
pull requests instead binds `merge-result` to its own workflow.

### 2.6 History on demand (CLOCHE-A237)

Every workspace starts shallow. A workflow that needs history says so with the
existing `git_history = full` setting; nothing else changes for workflows that do
not.

When a workflow with `git_history = full` is about to run its first step in a
workspace that is still shallow, the daemon **deepens that workspace in place**:

```
git -C <scoped, without its shallow file> push \
    "ext::docker exec -i -u agent <c> git %s /workspace" <base>^@:refs/cloche/history
docker exec <c> rm /workspace/.git/shallow
```

- The push sends only the ancestors the container lacks. The working tree, the
  index and every commit already made in the container are untouched, so a
  full-history workflow that follows `dev` sees `dev`'s changes on top of the real
  history.
- It is not viral: `dev` ran shallow and paid nothing. Deepening happens once per
  workspace, on entry to the first workflow that asks for it, and the next attempt
  starts shallow again.
- A workflow that is full-history from the start gets the same two steps straight
  after the seed push.
- With a seed commit (excluded paths), history attaches to it because it carries the
  base's parents. Older commits contain the excluded files, so their blobs are sent
  with the history; they still never appear in the tip checkout.
- Cost: the history is written once inside the container (11 GB on the large
  repository), read from the host's packs without copying them on the host. If that
  write becomes the problem, a read-only mount of a per-base object store as git
  alternates removes it (§8).
- Until the follow-up in §8 lands, an image switch after deepening still tars the
  deepened `.git` between containers.

### 2.7 Files outside git: `.clocheinclude`

Until now the copy carried whatever was in the project directory, so files the build
needs but git does not hold (game assets, caches keyed on inputs) reached the
container whenever the live tree was copied. `games/manager` relies on this today:
its `.clocheignore` re-includes an untracked 45 MB pack cache. Git transport carries
tracked files only, so those files need their own route.

- **`.clocheinclude`** at the project root, gitignore-style patterns with `!`
  negation, read from the live project directory. It names files that git does not
  track (untracked or ignored). A pattern that matches a tracked file does nothing.
- **In:** after the checkout, the daemon streams a tar of the matching files from the
  live project directory into `/workspace` and gives them to the agent user. This
  reuses the existing tar writer and its symlink handling, cut down to the include
  set. In the container the files are untracked or ignored, exactly as on the host.
- **Not pinned to the base.** These files have no history, so the container gets
  them as they are when it starts.
- **Kept out of results.** Included files that are ignored by git never enter the
  result. Included files that are merely untracked would be picked up by
  `git add -A`, so they are recorded in the same manifest as overrides and dropped
  from the result when unchanged.
- **In only** (CLOCHE-A240). Nothing matching `.clocheinclude` is copied back.
  Results reach the host only as a reviewed branch (G2), and untracked files cannot
  travel on a branch.
- **Getting generated untracked files out** (documented in `docs/workflows.md` and
  the migration notes): the container step writes them to its run directory,
  `/workspace/.cloche/runs/<run-id>/`, which is mounted from the host; a host-side
  step then copies them where they belong. Changing untracked files on the host
  always takes a host-side action.
- **Cost:** one copy per run, proportional to the included files (CLOCHE-A241). A
  read-only mount for very large sets is not built; it is listed in §8.
- **`.clocheignore`** keeps one job: excluding *tracked* paths from the seed commit
  (§2.2). Its lines about untracked directories (`node_modules/`, caches) become
  no-ops and can be deleted; its negations that re-include untracked paths move to
  `.clocheinclude`.
- **Secrets:** a file named in `.clocheinclude` is readable by the agent. It must not
  name credentials.

This amends CLOCHE-A236: a run still starts from a committed base and uncommitted
changes to tracked files still do not travel, but untracked files named in
`.clocheinclude` do.

## 3. Parallel runs

- **During a run** each worker reads only its pinned base commit and writes only its
  own scoped repo and branch. Git updates refs atomically one at a time, and object
  writes are append-only and content-addressed, so concurrent fetches into the live
  repo are safe.
- **At landing** the fast-forward check is the only shared step, as today.
- Host disk per run: the scoped repo plus the run's new objects. Nothing on the host
  scales with the size of the tree.

## 4. How worktrees are used today (survey, 2026-12-06)

77 `.cloche` directories on this machine; 165 script and workflow files mention
worktrees.

| Use | Where | Needs a directory? |
|---|---|---|
| Rebase the run branch onto the base, then remove the worktree | scaffolded `merge.py` (44 copies), `merge-to-base.sh` (3) | No, with §2.5 |
| Remove leftover worktree and branch | `cleanup.py` (44), `cleanup-run.sh` (3), others | – |
| Agent resolves rebase conflicts in the worktree (`worktree_path`) | scaffolded fix-merge step (39 `host.cloche`) | Yes, on conflict only |
| Run tests or a review gate in the worktree on the host | Bailiwick `worktree-gate.py`, `review-prepare.py` | Yes |
| Open a pull request from the worktree | candy `create-pr.sh` | Yes |
| Read files from the result | shandalar `summarize-commit.sh` | Could use `git show` |
| Create their own worktree on demand | job_huntr `prepare-merge.py`, shandalar `setup-worktree.sh` and `verify-merge.sh`, manager `run-tests.py` | Already independent of the daemon's |
| Delete the daemon's worktrees early because they are large | manager `unclaim.py` | – |

Findings:

- Every use is **after** extraction. No script reads the worktree while the
  container runs.
- A directory is needed for conflict fixes and host-side gates, so "a checkout of the
  result, when a host step wants one" is a real requirement; "a checkout before the
  run" is not.
- `whitepaper/result_branch.py` already handles daemons that create no worktree.

## 5. What is removed

- The whole-project copy in `copyProjectToContainer` and the `/workspace` pre-copy. The
  tar writer stays, cut down to the `.clocheinclude` set (§2.7).
- `materializeCleanSnapshot`, `cloneAt`, `shallowFetch`, the seed-dir memo and the
  fallback to copying the live tree.
- The wrapper's `chown -R agent:agent /workspace`.
- In `extract.go`: the wipe, the `docker cp` out, the `.git` pointer save and
  restore, the filesystem walk in `refuseUnsafeEntries`, the mass-deletion heuristic.
- `PrepareExtractWorktree`, the worktree rollback and removal paths, and the
  scaffolded `merge.py`, `cleanup.py` and fix-merge prompt (moved into the module).

## 6. Behaviour changes

- **A run always starts from a commit.** Uncommitted or untracked host files no
  longer reach the container; a failed seed push fails the run (CLOCHE-A236).
- **Images need git** recent enough to receive a shallow push (1.9 or newer); 2.27 or newer for a run that hides paths (cone sparse checkout, `sparse:oid` filters), checked by `cloche doctor`.
- **Container `HEAD` may be a synthetic commit** when tracked paths are excluded.
- **`git_history = full` deepens in place** when the workflow starts, instead of
  shipping history in the initial copy (§2.6).
- **No daemon worktree.** Host scripts that read `.gitworktrees/cloche/<suffix>`
  must change (§6.1).
- **A run lands as one commit**, not one per extraction.
- Version: a minor bump (backward-incompatible for host scripts).

### 6.1 Migration notes for existing projects

These notes ship in the changelog and in `docs/modules.md`, written so that an agent
maintaining a project's scripts can apply them.

What changed:

| Before | After |
|---|---|
| The daemon creates `.gitworktrees/cloche/<suffix>` at the start of a run and extracts into it | No worktree. The result is the branch named by `child_branch` |
| `child_branch`, `child_branch:<repo>`, `child_repo_path:<repo>`, `child_repos` | Unchanged |
| The branch has one commit per extraction | Unchanged on the branch; the `merge` module squashes on landing |
| `merge.py` / `merge-to-base.sh` rebase in the worktree; `cleanup.py` removes it | `merge-result` and `discard-result` slots of the `merge` module |
| `worktree_path` is set by `merge.py` before the rebase | Set by the `merge` module, and only on a conflict |

What a project's scripts need:

| If a script… | Change it to… |
|---|---|
| Is an unmodified scaffold `merge.py`, `cleanup.py` or `fix-merge.md` | Delete it; run `cloche module add merge` and call `merge-result` / `discard-result` from the host workflow |
| Fails when the worktree directory is missing (`if not os.path.isdir(worktree_dir)`) | Remove the check; test for the branch instead (`git rev-parse --verify <branch>`) |
| Rebases or merges in the daemon's worktree | Use the `merge` module, or `git merge-tree --write-tree` as in §2.5 |
| Runs tests, a review or a PR command inside the worktree | Create one first: `git worktree add --detach <dir> <child_branch>`, and remove it afterwards |
| Reads a file from the result | `git show <child_branch>:<path>` |
| Removes the daemon's worktree to save space | Delete the step |
| Relies on untracked or ignored files being in the container (assets, caches) | List them in `.clocheinclude` (§2.7) |
| Expects untracked files a container generated to appear on the host | Have the container step write them to `.cloche/runs/<run-id>/` and add a host step that copies them into place |
| Lists `.gitworktrees/` in `.gitignore` or `.clocheignore` | Keep it if the project creates its own worktrees there; otherwise harmless |

On this machine about 165 files in about 40 projects mention worktrees; 88 of them
are copies of the scaffold `merge.py` and `cleanup.py` (§4).

## 7. Build order

Each step is one issue (label `git-transport`) and deletes the code it replaces in
the same change; there is no switch back to the copy paths (CLOCHE-A238).

1. **`merge` module** (`wrapped_cloche-yx7`). Works whether or not the daemon still
   creates a worktree, so step 2 never leaves a project without a merge step. The
   `cloche init` scaffold and this repo's own `.cloche` scripts move to it.
2. **Out** (`wrapped_cloche-2r2`, after 1). Fetch-based extraction, publishing the
   branch by ref; the daemon stops creating worktrees; migration notes (§6.1)
   published. This is the step that fixes the multi-hour copy out.
3. **`.clocheinclude`** (`wrapped_cloche-d84`). Built on the current copy path, so
   projects can list their untracked files before the live-tree copy goes.
4. **In** (`wrapped_cloche-1cp`, after 2 and 3). Scoped-repo push, start-order
   change; remove the snapshot and the live-tree fallback, and cut the tar writer
   down to the include set.
5. **History on demand** (`wrapped_cloche-19w`, after 4; §2.6).

## 8. Not in this design

- Image-switch sync and per-step snapshots stay on tar. A per-attempt named volume
  for `/workspace` would remove the sync copy; it is a separate follow-up
  (CLOCHE-A239).
- Read-only mounts for very large `.clocheinclude` sets.
- A read-only mount of a per-base object store as git alternates, to avoid writing
  full history into the container (§2.6).
- Seed images and overlay volumes from the earlier design: git transport removes the
  host-side copies they targeted. They remain an option if the single in-container
  checkout of a very large tree becomes the bottleneck.
- A daemon-served git endpoint the container can fetch from by itself (partial
  clone, blobs on demand).

## 9. Prototype results and what is unverified

Run with git 2.43, a local process standing in for `docker exec -i`:

- Scoped repo with alternates and `shallow`: push of the tip only; receiver has one
  commit and cannot read older objects.
- Fetch of the result into the scoped repo with `fsckObjects`: 5 new objects.
- Tree inspection, `commit-tree` on the base, fetch into the live repo: `fsck` clean.
- Seed commit with an excluded directory: the excluded blob stayed out of the
  container (188 KB against 500 KB); restored from the base in the result.
- `merge-tree` landing after another worker moved the base: clean merge and
  fast-forward; conflict case exits 1.
- Deepening: a seed commit with the base's parents, pushed shallow; commits and
  uncommitted files added on top; ancestors pushed and the shallow mark removed.
  The container then had the full log, its own work intact, and `fsck` clean.

Not verified:

- A real container, the agent user's permissions, and exec latency.
- That `cloche-agent` leaves `/workspace` alone before its first step (start order).
- Multi-repo projects and nested `[[repositories]]` checkouts.
- The conflict path of the `merge` module (`merge --squash` in an on-demand worktree,
  agent resolves, land).
- The throwaway-git-directory fallback.
- Resume from a committed image, and DRA containers with a read-only project.
- Timing on a large repository, for the seed push and for deepening.
- `git bisect` end to end in a deepened workspace.

## 10. Open questions

None. Batches CLOCHE-B58 and CLOCHE-B59 are fully answered; the rulings are listed
at the top.
