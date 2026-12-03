# Faster container start-up without weakening host isolation

Status: **design, round 2** (all round-1 questions answered). Task `wrapped_cloche-5ap`,
saga feature `container-speed`. Design only: nothing here changes code.

Rulings applied (batch CLOCHE-B39):

| Ruling | Decision | Where it is used |
|---|---|---|
| CLOCHE-A168 | Docker-side timings are measured in build step 0; this doc ships host-side measurements and estimates | §2.2, §5 step 0 |
| CLOCHE-A169 | Faster options, mounts included, may be explored as long as they cannot cause host data loss, theft or corruption; a copy-on-write view that copies only modified files is welcome if the correct final state can still be produced in the host worktree | §3, §4.2, §4.3 |
| CLOCHE-A170 | Git history is configurable per step; default is a shallow clone | §4.4-4, §6.1 |
| CLOCHE-A171 | Pre-warmed idle containers: yes, opt-in per project, a config key sets N | §4.4-6, §6.2 |
| CLOCHE-A172 | Add an optional gVisor/Kata spike as the last build step; states the critical guarantees (no project destruction, no unprovided host secrets, allowlistable network) | §3, §4.1, §5 step 7 |
| CLOCHE-A173 | Prefer speed-ups that work on any Docker host; Linux-specific speed-ups are also available when Cloche detects it can use them | §4.2, §5, §6.3 |

## 1. Goal and scope

Shorten the time from "the daemon decides to run a container workflow" to "the
in-container `cloche-agent` has sent `AgentReady`", without weakening any guarantee
in §3. In scope: the normal workflow container path
(`ContainerPool.SessionFor` → `Runtime.Start` → `AgentReady`) and the locked DRA path
(egress sidecar). Out of scope: model/agent latency after `AgentReady`, extraction
time, and image build time when the Dockerfile really changed (it is already cached
by hash, see §2.1).

## 2. Where the time goes today

### 2.1 The start path, step by step

From `internal/adapters/docker/pool.go` (`SessionFor`) and `runtime.go` (`start`).
Each `docker …` is a separate fork/exec of the Docker CLI, which opens its own API
connection to `dockerd`. One container serves every step of a workflow attempt (the
pool is keyed by attempt), so this cost is paid once per attempt, not per step.

| # | Phase | Code | Docker CLI calls | Notes |
|---|---|---|---|---|
| 0 | Clean snapshot | `grpc/snapshot_input.go` `materializeCleanSnapshot` | 0 (git) | `git clone --no-checkout` (objects hardlinked) + `git checkout` at `baseSHA`, plus each `[[repositories]]` child. Falls back to the live tree on error. |
| 1 | Image freshness | `build.go` `EnsureImageWithOutput` | 4 `docker inspect` | Dockerfile hash label, source-dir label, base image ID, base digest label. Rebuild only if stale. |
| 2 | Egress (DRA only) | `locked.go` `startEgress` | 5 | `network create --internal`, sidecar `create`, `network connect`, `start`, `inspect`. |
| 3 | Create | `runtime.go` `docker create` | 1 | Per-run env is fixed here: `CLOCHE_RUN_ID/TASK_ID/ATTEMPT_ID`, `CLOCHE_MCP_TOKEN`, `ANTHROPIC_API_KEY`, `cfg.Env`. |
| 4 | Project copy | `copyProjectToContainer` | 2 | `docker cp` of an empty dir (to create `/workspace`), then a filtered tar (repo selection: `ExcludePaths`/`CopyOnly`) streamed into `docker cp -`. The tar includes the full `.git` object store. |
| 5 | Overrides + manifest | `stageOverrides`, `writeOverridesManifest` | 1–2 | |
| 6 | Extra dirs, prompt | `cfg.ExtraDirs` (external modules), `prompt.txt` | 0–n, 0–1 | |
| 7 | Auth files | `~/.claude` subset | 1 (2 interactive) | |
| 8 | Start | `docker start` | 1 | |
| 9 | Running check | `waitForRunning` | ≥1 `inspect` | Polls every 300 ms; locked containers observe the full 5-poll window (≈1.2 s minimum) on purpose, to catch a failed lock-down. |
| 10 | In-container wrapper | `sh -c 'chown -R agent:agent /workspace …; exec gosu agent cloche-agent …'` | – | On overlay2 the copied files are already in the container's upper layer, so the `chown` is metadata-only today. |
| 11 | Agent ready | `cloche-agent` dials `CLOCHE_ADDR`, sends `AgentReady` | – | |

A normal run makes about **12–14 Docker CLI calls** before the agent can start; a DRA
run makes about **17–19**.

### 2.2 Measured breakdown and estimates

Per CLOCHE-A168 the Docker-side phases are measured in build step 0 (§5), not in this
doc. What is measured below is everything that can be measured without a Docker
daemon; the Docker-side rows are estimates, marked as such, and step 0 replaces them.

**Measured (host side, this repo, 2026-12-03).** Repo `repos/cloche` at `eb6e32f4`:
102 MB on disk, of which `.git` is 82 MB (60 MB packs + 20 MB loose objects); 1,387
tracked-tree files, 5,255 paths including `.git`. Linux overlay filesystem, 16 cores,
32 GB RAM. Three runs each:

| Step | Time |
|---|---|
| `git clone --no-checkout` (local, hardlinked objects) | 0.14–0.17 s |
| `git checkout -B main <sha>` | 0.145 s |
| Building the tar stream of the snapshot (94.5 MB, to `/dev/null`) | 0.05 s |
| tar → untar of the snapshot into a fresh directory (stand-in for `docker cp -`'s unpack) | 0.32 s |
| `chown -R` over the unpacked copy | 0.045 s |
| `cp -a --reflink=auto` of the snapshot (no reflink support here, so a real copy) | 0.45 s |
| `git worktree add` | 0.15 s |
| `git clone --depth 1` (for comparison) | 0.43 s; 27 MB total, `.git` 6.2 MB |

**Breakdown per phase** (normal run, image already fresh):

| Phase | Time | Basis |
|---|---|---|
| 0 Clean snapshot | ≈0.3 s | measured |
| 1 Image freshness (4 inspects) | est. 0.1–0.3 s | est. 30–80 ms per CLI call |
| 2 Egress sidecar (DRA only) | est. 1–2 s | 5 calls incl. a container `create`+`start` |
| 3 `docker create` | est. 0.2–0.5 s | |
| 4 Project copy | est. 0.5–1.5 s | ≥0.32 s measured unpack + tar transfer through `dockerd` + 2 CLI calls |
| 5–7 Overrides, prompt, auth | est. 0.1–0.4 s | 2–5 CLI calls, small payloads |
| 8–9 Start + running check | est. 0.5–0.9 s (DRA ≥1.5 s) | `start` + ≥1 300 ms poll; DRA fixed 1.2 s window |
| 10–11 Wrapper + `AgentReady` | est. 0.1–0.3 s | process start + gRPC dial |
| **Total** | **est. 1.8–4.2 s** (DRA est. 3.5–6.5 s) | |

Two conclusions hold whatever step 0 finds, because they follow from the measured
part: the host-side work is small (≈0.3 s), and the project copy is dominated by
`.git` (80 % of bytes; a shallow clone ships about 3.5× less). The ranking of options
in §5 rests on these estimates, as CLOCHE-A168 accepted; step 0 checks it before any
later step is built.

## 3. Isolation guarantees that must hold

### 3.1 The critical properties (CLOCHE-A172, CLOCHE-A169)

Docker is the means, not the goal. Its job is to keep an agent from completing the
"lethal trifecta" against the host. Every option must keep all of these:

- **C1 — No project destruction or corruption.** A rogue agent cannot destroy or
  corrupt a project by deleting or rewriting the files it has access to. Assume the
  project has no remote and exists only on the host. (CLOCHE-A172, CLOCHE-A169)
- **C2 — No secret theft.** An agent cannot read host secrets (such as environment
  variables or files) beyond what is explicitly provided to it: Docker env entries the
  daemon sets and the credential files it copies in. It also cannot read host data
  beyond the clean project snapshot. (CLOCHE-A172, CLOCHE-A169)
- **C3 — Network can be allowlisted.** Egress can be restricted to an allowlist of
  domains. Today this is enforced only for locked DRAs (`--internal` network + egress
  sidecar); `network_allow` for normal workflows is parsed but not enforced
  (`docs/SAFETY.md`). No option may make enforcement impossible or weaker later.
  (CLOCHE-A172)
- **C4 — The correct final state reaches the host worktree.** Whatever the container
  holds at the end, extraction must reproduce it exactly in the host's worktree for
  that run. (CLOCHE-A169)

### 3.2 How Cloche implements them today

From `docs/SAFETY.md`, `docs/run-isolation/`, and the standing requirements. These are
the concrete checks each option in §4 is judged against.

- **G1 — No host writes outside the run's own directory.** The agent cannot modify
  any host file except under its run directory `.cloche/runs/<runID>` (the one
  existing bind mount). Today enforced by copying the project in (SAFETY.md
  "Filesystem Isolation"). Serves C1. Per CLOCHE-A169 a mount is acceptable if C1, C2
  and C4 still hold; the copy is a means, not the rule.
- **G2 — Results only via extraction and review.** Changes reach the host only by
  extraction to a branch, reviewed before merge. Serves C1, C4.
- **G3 — Container output is untrusted on the host.** Host scripts refuse symlinks
  and non-regular files written by a container before copying or publishing them
  ([req-a308]). Host-side git never runs hooks, config or filters the agent wrote.
  Serves C1, C2.
- **G4 — Unprivileged agent.** The agent runs as `agent` via `gosu`; root only for
  Cloche's own setup; no `--privileged`, no added capabilities.
- **G5 — Credentials are per-container copies, never mounts, never baked into
  images.** Autonomous runs get only the reduced `settings.json`. Serves C2.
- **G6 — Locked DRA profile stays locked.** Own image, read-only project, enforced
  egress via an `--internal` network and sidecar, no `CLOCHE_EXTRA_MOUNTS/ENV`,
  fails closed. Serves C1–C3.
- **G7 — Clean seed.** `/workspace` is seeded from a clean snapshot at `baseSHA`,
  never from the live shared tree (run-isolation §3). Serves C2 (untracked host files
  such as `.env` never enter the container).
- **G8 — Runs are isolated from each other.** One run cannot read or change another
  run's workspace or run directory. Serves C1, C2.

## 4. Options

Speed-ups are per container start, relative to the §2.2 estimates.

### 4.1 Q1 — Proxmox (VMs or LXC)

**Proxmox VMs.** A full VM gives a separate kernel, a stronger boundary than Docker's
shared-kernel namespaces. It is *slower* to start: even linked clones from a template
need a guest boot (est. 5–20 s), and getting the project in still needs a copy or a
shared filesystem (virtiofs/9p, which is a mount, see §4.3). The daemon would need a
Proxmox API adapter in place of `ports.ContainerRuntime`'s Docker implementation, and
C3 would need its own network design.

**Proxmox LXC.** Same kernel-namespace isolation class as Docker; unprivileged LXC is
comparable to Docker, privileged LXC is weaker. Start time is similar to Docker (est.
1–2 s). No speed gain to pay for the port.

| | Speed | Guarantees | Host requirements | Effort |
|---|---|---|---|---|
| Proxmox VM | slower (est. +5–20 s) | C1–C4 can hold; stronger kernel boundary | dedicated bare-metal Proxmox VE host, root, KVM | high: new runtime adapter, image pipeline, networking for C3 |
| Proxmox LXC | ≈ same | same as Docker, weaker if privileged | Proxmox VE host, root | high |

**Answer: no.** Proxmox does not make start-up faster and violates the any-host
preference (CLOCHE-A173).

**Equivalent or stronger isolation that plugs into Docker** (CLOCHE-A172 asks for
these if they could be as fast or faster). All keep Cloche on Docker, so C3 (Docker
networks) and the rest of this design carry over:

| Runtime | Boundary | Start-up cost (est.) | Host requirements |
|---|---|---|---|
| gVisor `runsc` | user-space kernel; syscalls never reach the host kernel directly | +0.1–0.5 s; slower syscall- and file-heavy work (builds, tests), partly offset by its in-memory rootfs overlay | Linux, install `runsc` and register it with `dockerd` (root once) |
| Kata Containers (QEMU or Cloud Hypervisor) | lightweight VM per container | +0.5–1.5 s | Linux with KVM, root once |
| Kata with Firecracker | microVM | +0.15–0.5 s | Linux with KVM, devmapper snapshotter, root once |
| Docker `userns-remap` / rootless Docker | same kernel; container root maps to an unprivileged host uid | ≈ 0 | Linux; daemon config change (root once) |

None of these is likely to be *faster* than plain Docker; they trade some speed for a
stronger boundary. `userns-remap` costs nothing at start-up and is the one that also
makes the Linux mount option (§4.2c) safer, because files created by container root
are not host-root files. These are measured in the optional spike, step 7 of §5
(CLOCHE-A172), and every runtime is opt-in, selected per workflow.

### 4.2 Q2 — Copy-on-write

CLOCHE-A169 asks specifically for a copy-on-write view that copies only the files the
agent modifies, without copying the whole repo per run, while still producing the
correct final state in the host worktree. Docker already has one; the host-filesystem
variants are Linux-only extras.

**(a) Seed image per base commit — any Docker host (recommended).** Docker's
`overlay2` storage is copy-on-write: a container's files live in read-only image
layers, and a write copies only that file up into the container's own layer. Cloche
can use that directly:

- Build, once per *seed key*, a **seed image** = project image + one layer holding the
  clean snapshot at `/workspace`, owned by `agent` (tar headers set to the agent
  uid/gid). Seed key: project image ID, `baseSHA`, every `[[repositories]]` child SHA,
  the repo selection (`ExcludePaths`/`CopyOnly`), and the git history mode (§4.4-4).
  Built with `docker create` from the project image, one `docker cp -` of the
  snapshot tar, `docker commit`. The seed container is never started and receives no
  auth files, so no credentials enter the image (G5).
- Each run does `docker create` from the seed image and copies in only the small
  per-run files (overrides, manifest, prompt, external-module dirs, auth) in one tar.
  The repo is not copied; files the agent writes are copied up into the container's
  layer, nothing else — the behaviour CLOCHE-A169 describes, with no host mount.
- `docker diff <container>` lists exactly the added/changed/deleted paths, so a later
  extraction change could use it to touch only modified files; extraction keeps its
  current path in this design (out of scope), so C4 is unchanged.

- Speed: removes phase 4 from every run after the first at a given seed key (est.
  0.5–1.5 s). The first run at a key pays copy + `docker commit` (est. +1–2 s over
  today). Runs at the same base, the common case in the vertical workflow, share the
  layer.
- Guarantees: C1–C4 and G1, G2, G3, G8 unchanged — the workspace is inside the
  container's own writable layer; nothing on the host is mounted. G7 holds because the
  key includes every SHA and the live-tree fallback of `materializeCleanSnapshot` is
  never cached as a seed. G5 holds because auth is copied per run, after the seed.
  G4: the wrapper's `chown -R agent:agent /workspace` must be dropped (the seed is
  already agent-owned), because on overlay2 chowning a lower-layer file copies its data
  up and would cancel the gain. G6: DRA containers use their own image, so they get
  their own seeds, built root-owned with only `notes.md` writable, so the lock-down
  `chown` has nothing to copy up.
- Host requirements: none beyond the `overlay2` storage driver (Docker's default on
  Linux and in Docker Desktop on macOS/Windows). No root, no special filesystem.
- Effort: medium. Seed cache and key, garbage collection of seed images that no
  longer match any live base, ownership in the tar writer, wrapper change.

**(b) Reflinks / btrfs / zfs snapshots on the host.** These make the host-side
snapshot (phase 0) nearly free, but phase 0 already costs ≈0.3 s, and the result
still has to be copied into the container unless it is mounted. On their own they
save little; they only matter combined with a mount (c, §4.3).

- Host requirements: btrfs, XFS with reflink, or zfs for the Cloche data dir; zfs or
  btrfs snapshots need root or delegated permissions. Not available on Docker Desktop.
- **Answer: not recommended** for the start path.

**(c) Overlay volume — Linux-only extra (CLOCHE-A169, CLOCHE-A173).** The host-side
equivalent of (a): a per-run overlay mount whose lower layer is a Cloche-owned clean
snapshot (shared, read-only, one per seed key) and whose upper layer is a per-run
directory, bind-mounted at `/workspace`. `dockerd` can create it itself as a
`local`-driver volume (`--opt type=overlay --opt device=overlay
--opt o=lowerdir=…,upperdir=…,workdir=…,nosuid,nodev`), so Cloche needs no root.

- Speed: removes the copy on *every* run, including the first at a base (the snapshot
  is a hardlinked clone, ≈0.3 s, or a shallow one, 0.43 s). Over (a) it saves only the
  first-run `docker cp` + `docker commit` (est. 1–2 s per new base); repeat runs are
  equal.
- C1: overlayfs never writes the lower layer; the agent's deletions are whiteouts in
  the upper dir. The lower is a Cloche-owned snapshot, never the user's worktree or
  repository, and is never changed while mounted (changing a lower layer under a live
  overlay is undefined). Hardlinked git objects in the lower are safe because a write
  copies the file up first.
- C2: the agent sees only the snapshot, as today. G8: each run has its own upper dir.
- C4 / G3: extraction keeps reading through the container (`docker cp` from
  `/workspace`), which never follows links out of the container. The host touches the
  upper dir only to delete it, with a removal that does not follow symlinks. If a later
  task reads the upper dir directly (to extract only changed files), it must apply
  [req-a308] and interpret whiteouts and opaque directories correctly.
- G4 / host safety: the upper dir is agent-writable host storage. It must live in a
  Cloche-owned `0700` directory, the overlay is mounted `nosuid,nodev`, and the
  wrapper's root phase must not touch `/workspace` (no `chown -R`; the snapshot is
  created agent-owned). With `userns-remap` (§4.1) container root is not host root at
  all.
- Not usable for: Docker Desktop (the daemon runs in a VM and cannot see host paths
  as overlay layers), resume (`docker commit` does not capture volumes; resume would
  fall back to the per-step snapshot tars), DRA (keep G6 simple: DRAs use (a)).
- Host requirements: Linux, `dockerd` running natively on the same host as `cloched`,
  `overlay` in the kernel, Cloche data dir on a filesystem that overlayfs accepts as
  upper (ext4, xfs, btrfs; not overlay-on-overlay without kernel ≥5.x support).
- Effort: medium-high: volume lifecycle, cleanup on crash, detection (§6.3), resume
  fallback.

**Answer: yes.** (a) is the copy-on-write design CLOCHE-A169 asks for, keeps every
guarantee and works on any Docker host. (c) is a Linux-only extra that only helps the
first run at each base; build it only if step 0 shows new bases are frequent enough
for that to matter. (b) is not worth it.

### 4.3 Q3 — Worktrees first, then mount them

Speed: would remove the project copy (phase 4) for every run, the same saving as
§4.2(c). It does not help Docker Desktop, where bind mounts are slower than the
container's own filesystem for build-heavy steps.

What an agent can reach or damage through a writable mount:

- **`.git` of a worktree.** A worktree's `.git` is a file pointing at the host
  repository's `.git/worktrees/<name>`, by absolute host path. Git inside the
  container either fails, or the main `.git` must also be mounted — and then the agent
  can write `.git/config` (`core.hooksPath`, `core.fsmonitor`, filters, aliases) and
  `.git/hooks/*`, which run **on the host** the next time any host step runs git in
  that repo. It can also delete every branch ref and the shared object store — with no
  remote, that destroys the project. This breaks C1 and C2 outright. **Worktrees of the
  shared repo must not be mounted.**
- **A separate per-run clone instead of a worktree.** Removes the shared `.git`, but
  a local clone *hardlinks* the object files, so a write to a hardlinked pack file
  (the agent can `chmod` its own files) corrupts the host repository's objects (C1).
  Needs `--no-hardlinks` (a real copy again) or reflinks (§4.2b).
- **Symlinks.** The agent can plant symlinks to any host path; any host step that reads
  or copies from the directory without the [req-a308] checks follows them (C2). With a
  mount the host reads the files directly, so every host reader must apply G3.
- **Ownership and special files.** The wrapper runs as root in the container. Without
  user namespaces, root can create setuid-root binaries and (with the default
  `CAP_MKNOD`) device nodes on the host filesystem. The mount source must be
  `nosuid,nodev`, and the wrapper's root phase must not touch it.
- **Host disk.** Writes land on the host filesystem instead of Docker's storage; a
  runaway agent can fill it.
- **Timing.** The host can see files change while the agent runs; host steps must not
  read the directory until the container has stopped.

| | Speed | Guarantees | Host requirements | Effort |
|---|---|---|---|---|
| Mount a worktree | removes copy | breaks C1, C2 (host code execution and ref deletion via `.git`) | none | – (rejected) |
| Mount a per-run clone, writable | removes copy | C1 needs `--no-hardlinks` or reflinks; every host reader must apply G3; needs `nosuid,nodev` | Linux; reflinks to stay fast | medium-high |
| Overlay volume (§4.2c) | removes copy | C1–C4 hold; lower never written | Linux, native `dockerd` | medium-high |
| Read-only bind of the snapshot's object store as git alternates | removes `.git` copy for full-history steps | C1 holds (read-only); C2: only objects of the snapshot, which a full clone already contains | any Docker host | low-medium |

**Answer:** mounting worktrees is unsafe and rejected. A writable per-run clone is
strictly worse than the overlay volume of §4.2(c), which gives the same saving with
the lower layer never written; that is the mount design to use, on Linux only. The
read-only alternates mount is a cheap way to give full history (§4.4-4); it must bind
the *per-base snapshot's* object directory, not the live host repository's, or the
agent could read objects that other runs created later (G8).

### 4.4 Q4 — Other ways to cut start-up time

1. **Talk to `dockerd` over its API instead of forking the CLI.** Use the Docker Go SDK
   (or one HTTP client on the socket) for create/copy/start/inspect. Removes 12–19
   process starts and API handshakes. Est. 0.3–1 s. No guarantee changes; works on any
   Docker host. Effort: medium (runtime.go rewrite behind the same port; tests that
   shell out need rework).
2. **One archive instead of five copies.** Merge overrides, manifest, prompt,
   external-module dirs and auth (and the project, until seeds land) into one tar
   stream; drop the empty-dir pre-copy. Est. 0.1–0.4 s. G5 holds (auth still copied,
   not mounted). Effort: low.
3. **Cache image freshness.** Run the 4 `inspect` checks once per Dockerfile hash and
   base image ID per daemon, not on every start. Est. 0.1–0.3 s. Effort: low.
4. **Ship less `.git`: shallow by default, full history per step (CLOCHE-A170).**
   Default containers get a `--depth 1` clone at `baseSHA` (27 MB instead of 102 MB
   for this repo, measured). Extraction does not use the container's `.git`
   (`ExtractResults` restores the host worktree's `.git` pointer), and commits inside a
   shallow clone work, so the default only removes history. A step that needs history
   opts in (§6.1). Because one container serves every step of an attempt, history is
   decided when the container is created: if any step of the workflow asks for full
   history, the container gets it. Full history is a different seed key, so it is
   paid once per base, like any seed (§4.2a); on Linux a read-only alternates mount of
   the snapshot's objects is an equivalent that skips that copy (§4.3). Est. saving
   for shallow runs: 0.3–1 s on the first run at a base, less afterwards (seeds).
   Effort: low.
5. **Faster running check.** Poll `inspect` sooner than 300 ms (or use the events
   API) for normal runs. Est. up to 0.3 s. Locked containers keep the full settle
   window (G6, fail-closed). Effort: low.
6. **Pre-warmed containers (CLOCHE-A171, opt-in per project).** Keep N containers per
   project created from the current seed image, started, and waiting (agent has sent
   `AgentReady`), for normal (non-DRA) workflows. Hides nearly all of §2.2 (est. 2–4 s
   → under 0.3 s). Constraints that keep §3 intact:
   - Idle containers hold no secrets (C2, G5). Docker env is fixed at `docker create`,
     so everything per-run that today goes in as `-e` (`CLOCHE_RUN_ID/TASK_ID/
     ATTEMPT_ID`, `CLOCHE_MCP_TOKEN`, `ANTHROPIC_API_KEY`, `cfg.Env`) is instead sent
     in the claim message over the agent's gRPC stream, and `cloche-agent` sets it in
     the environment of the processes it starts. Auth files and the prompt are copied
     in at claim. The set of values provided is unchanged; only the channel differs.
   - A warm container is discarded, never reused, when the base commit, seed key,
     project image or workflow container config changes (G7), and after one use (G8).
   - It is created with the network the claiming workflow would get, so enforcing C3
     later only has to set the same network at warm-up.
   - Costs idle memory/CPU per project; paid only by projects that opt in.
   Effort: medium-high. Built last among the speed steps.
7. **DRA egress.** Create the sidecar and network in parallel with seed/copy work
   instead of before `docker create`. Est. 0.5–1 s for DRAs. A shared long-lived
   sidecar or network across DRAs would be faster still but lets DRAs reach each
   other, breaking G8; not proposed.

## 5. Recommendation and build order

Every step is independently shippable, keeps C1–C4 and G1–G8, and is re-checked
against step 0's numbers before the next is built.

0. **Measure (CLOCHE-A168).** Add per-phase timings (snapshot, freshness, egress,
   create, copy, overrides/auth, start, running check, `AgentReady`) to the run's
   metrics, and replace the estimates in §2.2 with real numbers. Effort: low.
1. **Cheap wins** (any host): cached image freshness (4.4-3), one archive (4.4-2),
   faster running check for normal runs (4.4-5), DRA egress in parallel (4.4-7).
   Est. 0.3–1 s; ≈1.5 s for DRAs.
2. **Shallow clone by default, full history per step** (4.4-4, CLOCHE-A170). Any host.
3. **Seed image per base commit** (§4.2a), agent-owned files, wrapper `chown -R`
   dropped. Any host. The main copy-on-write speed-up (CLOCHE-A169).
4. **Docker API instead of CLI** (4.4-1), if step 0 shows CLI overhead still matters
   after steps 1–3.
5. **Linux extras (CLOCHE-A173), only if step 0 shows the first run at a new base
   matters:** overlay volume (§4.2c) and read-only alternates for full-history steps
   (§4.3), used automatically when detection (§6.3) says they can be, otherwise the
   any-host path.
6. **Pre-warmed containers** (4.4-6, CLOCHE-A171), opt-in per project.
7. **Optional sandboxed-runtime spike (CLOCHE-A172):** measure gVisor, Kata (incl.
   Firecracker) and `userns-remap` start-up and build/test speed against plain Docker
   with the steps above in place; ship any that is acceptable as a per-workflow
   opt-in for high-risk workflows.

**Expected result** (est., to be checked by step 0): normal runs from est. 1.8–4.2 s
to under 1 s after steps 1–3 at a known base; under 0.3 s from a warm container.

**Not recommended:** Proxmox VMs or LXC (§4.1); mounting worktrees (§4.3); writable
per-run clone mounts (§4.3); host reflink/zfs/btrfs snapshots (§4.2b).

**Host requirements of the recommended path:** stock Docker with `overlay2` on Linux
or Docker Desktop; no root, no special filesystem. Step 5 adds native Linux `dockerd`
and an overlay-capable data dir; step 7 adds a runtime installed into `dockerd`.

## 6. Interfaces

Proposed names; the implementation tasks may refine them before they ship.

### 6.1 Git history per step (CLOCHE-A170)

A step key, in line with existing step keys such as `agent_command`:

```
step investigate {
  prompt      = file(".cloche/prompts/investigate.md")
  git_history = "full"      # "shallow" (default) | "full"
  results     = [success, fail]
}
```

The workflow's container gets full history if any of its steps sets `"full"` (§4.4-4).
The workflow docs must say so, since one step's setting affects the shared container.

### 6.2 Pre-warmed containers (CLOCHE-A171)

In the project's `.cloche/config.toml`, off by default:

```toml
[containers]
prewarm = 0   # N idle containers kept warm for normal workflows; 0 = off
```

### 6.3 Detecting the Linux extras (CLOCHE-A173)

Linux-only features are used only when all of these hold, checked once at daemon
start and logged: `cloched` runs on Linux; `docker info` reports `OSType=linux`, a
`Storage Driver` of `overlay2`, and an `OperatingSystem` that is not Docker Desktop;
and a probe overlay volume on the Cloche data dir mounts and unmounts cleanly.
Otherwise the any-host path is used, with no change in behaviour.

## Observation outside this task's scope

`Runtime.CommitContainer` (resume) commits a running container's filesystem, which by
then includes the copied `~/.claude/.credentials.json`, into a local image. That sits
uneasily with G5 ("never baked into images"). Not changed here; worth its own task.
