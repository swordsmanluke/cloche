# Report: which statements in req-f3f4, req-4e9a, req-bea6 are now false (wrapped_cloche-i75)

## Question
wrapped_cloche-347 deleted `docker/cloche-dra` and the `docker-dra` Makefile target. Which statements in `.cloche/intent/requirements/req-f3f4.md`, `req-4e9a.md` and `req-bea6.md` are now false, and what should be retired or edited? Nothing was edited.

## What I could not determine
- `rulings.md` does not exist for this run, so I had no prior rulings.
- `bd` is unavailable, so I could not read the 347 issue itself. I inferred what it removed from the tree and from `docs/investigations/wrapped_cloche-grj.md`. The grj report named in the task is at that path in the repo. `.cloche/runs/zt8q-main/report.md` does not exist here.
- I did not run any tests or Docker.

## What I checked (in /workspace/repos/cloche)
- `ls docker` shows only `cloche-base`. `grep -n dra Makefile` finds nothing.
- `ls docs/dras.md .cloche/dras` finds neither. `docs/dras.md` is the provenance ref of req-4e9a, and the `dras` domain in `.cloche/intent/domains.yaml:119-125` still points at both paths and at `internal/dra/**` and `internal/draauth/**`.
- `cmd/cloche/validate.go:799` lists `profile`, `notes` and `dra` as removed container keys, which `cloche validate` rejects as "unknown container key (removed)".
- `features/dra_removal_test.go` has a `removalScan` that forbids DRA mentions in tracked files. It exempts `.cloche/intent/` with the comment "curating them is the intent scan's job (wrapped_cloche-1re)".
- `internal/adapters/docker/locked.go` implements `container { locked = true }`: a Docker `--internal` network, an egress sidecar, `--security-opt no-new-privileges`, `--read-only`, and `teardownEgress`, which is safe to call twice. `runtime.go:160,169` skips `CLOCHE_EXTRA_MOUNTS` and `CLOCHE_EXTRA_ENV` when `cfg.Locked != nil`. `runtime.go:660-775` (`RemoveEgressNetwork`, `Remove`) and `locked.go:211` (`teardownSidecarFor`) remove the sidecar for a kept container.
- `docs/intent.md:31,186`: requirements are never deleted. The statuses are `active`, `disabled` and `superseded`. Edits go through `cloche intent edit|disable`. A `user_edited` requirement's statement is never rewritten by the scan, and only `supersede` can change its status.

## Findings, per requirement

### req-f3f4 (saga copied into the cloche-dra image) — entirely false
It describes the `cloche-dra` image, `make docker-dra`, the `command -v saga`/`SAGA_BIN` copy into a build context, and the `saga --help` check in the Dockerfile. All of that is gone. There is no surviving part. Recommendation: retire it (`superseded` or `disabled`, with no successor). One thing I did not check: whether `cloche-base` or `.cloche/Dockerfile` has its own saga-install rule that deserves a new requirement. I saw no evidence of one in `docker/`.

### req-4e9a (DRA container profile) — mostly false, one part carried over
- False: "DRA containers (`container { profile = "dra" }`)", "their own cloche-dra image", "read-only project except notes.md", and "an unknown profile name fails the step". The `profile`, `notes` and `dra` keys are now rejected by `validate`, and the profile concept and notes.md exception are gone. Its provenance, `docs/dras.md`, no longer exists.
- Still true, but under a different name: the `--internal` network with an egress sidecar, no-new-privileges, and ignoring `CLOCHE_EXTRA_MOUNTS`/`CLOCHE_EXTRA_ENV` now belong to `container { locked = true }` (locked.go, runtime.go:160,169). The read-only project holds without the notes exception.
- Not confirmed: the "never falls back to an unrestricted container" guarantee for an unknown key. `validate` rejects removed keys, but I did not trace whether the runtime also fails closed.
- Recommendation: supersede it with a new requirement worded for locked containers, for example: "A `container { locked = true }` step runs with a read-only project, a Docker `--internal` network whose only exit is an egress sidecar allowing `network_allow` hosts (default: the model API), no-new-privileges, and ignores `CLOCHE_EXTRA_MOUNTS` and `CLOCHE_EXTRA_ENV`." This is the one place the old intent should survive, because it is the security-relevant part. The `dras` domain tag should be dropped from it.

### req-bea6 (egress sidecar teardown) — the rule holds; only the framing is stale
"A locked container's egress sidecar must be stopped and removed when the run ends, even if the main container is kept; the network is removed only with the main container; teardownEgress must be safe to call twice" matches `locked.go:197-222` and `runtime.go:660-775`. The sidecar-removal and double-call parts still hold. `RemoveEgressNetwork` does disconnect and remove the network of a kept container, which differs from "network is removed only with the main container". The Why clause ("Kept or failed DRA runs") and the `dras` domain and "cloche-dra" hint are stale. Recommendation: keep it active and edit it by hand to drop the DRA wording, change the domain to `container-runtime` and `security-safety`, and reconcile the network sentence with `RemoveEgressNetwork`. The edit should be made with `cloche intent edit`, which sets `user_edited: true`.

## Related stale items (not in scope, noted)
- Domain `dras` in `.cloche/intent/domains.yaml:119-125` maps to paths that no longer exist. Other requirements also mention DRAs: `grep -rniE "dra\b|cloche-dra" .cloche/intent/requirements -l` lists req-72ff, 32fa, 7eee, 998a, 5565, 4188, 7b6d, 7869, 2501, 1e25, 4658, ae63 and e32c. I did not read them, so some of them may be stale in the same way.
- `CHANGELOG.md` lines 13, 28, 85 still say `make docker-dra`. They are historical release entries, so I would leave them.

## Recommendation and trade-offs
1. Supersede req-f3f4 (no successor). Low risk.
2. Add one new locked-container requirement and supersede req-4e9a to it. Not an in-place rewrite, because the old text names things that no longer exist and `docs/intent.md` bars the scan from rewriting a `user_edited` statement. The cost is a short human wording decision, but not a UI one.
3. Edit req-bea6 in place with `cloche intent edit`.
4. Audit the 13 other requirements that mention DRAs, then fix or drop the `dras` domain.
Trade-off: retiring everything is simpler, but it would drop the lock-down guarantees (read-only project, network allowlist, no-new-privileges) that `locked` containers still provide.
