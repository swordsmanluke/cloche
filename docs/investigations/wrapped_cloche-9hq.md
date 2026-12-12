# Report: which DRA-mentioning intent requirements are now false, and should the `dras` domain go? (wrapped_cloche-9hq)

## Question
Of req-72ff, 32fa, 7eee, 998a, 5565, 4188, 7b6d, 7869, 2501, 1e25, 4658, ae63, e32c: which are now false? Should the `dras` domain in `.cloche/intent/domains.yaml` be removed? Nothing was edited.

## What I could not determine
- `rulings.md` does not exist for this run, so there were no prior rulings. `.cloche/runs/uk6t-main/report.md` does not exist here. I used the sibling report `docs/investigations/wrapped_cloche-i75.md` in the repo for the removal facts.
- `bd` is unavailable, so I did not read the issue that removed DRAs. I inferred what was removed from the tree (`ls .cloche/dras internal/dra docs/dras.md` all fail; `internal/` has no `dra` or `draauth`), from `cmd/cloche/validate.go:799` (`removedContainerKeys = profile, notes, dra`), from `features/dra_removal_test.go` (a scan that forbids DRA mentions in tracked files), and from `CHANGELOG.md`.
- I did not find a changelog entry that announces the removal. The CHANGELOG still has the "Added" entry for DRAs (line 85) and no "Removed" entry that I found. I did not check whether one is pending.
- I did not trace how the "dashboard and gRPC are unauthenticated" claims (req-72ff, req-32fa) stand today. `docs/SAFETY.md:214` says the dashboard listener has no authentication of its own. I did not verify gRPC or the `/mcp` token.
- I ran no tests.

## What I checked (in /workspace/repos/cloche)
- `cat` of all 13 requirement files in `.cloche/intent/requirements/`.
- `.cloche/intent/domains.yaml`: the `dras` domain is the last entry. Its paths `internal/dra/**`, `docs/dras.md`, `.cloche/dras/**` and `internal/draauth/**` all no longer exist.
- `.cloche/intent/scan-state.yaml:631` still records a hash for `docs/dras.md`.
- `grep -rIil` for DRA terms across the tree: besides the changelogs, old plans and `validate.go`, only `.cloche/intent/` still mentions DRAs. `features/dra_removal_test.go` exempts `.cloche/intent/` ("curating them is the intent scan's job").
- Budget and tracker code: `internal/budget/budget.go` (`DefaultGrace`, `EmergencyOverflow`), `internal/host/loop.go:249` (`SetEmergencyOverflow`), `internal/module/trackers_test.go:15` (six tracker slots including `create-task` and `update-task`), `internal/adapters/web/handler.go:129,369` (signal tokens, `tasks/create`).
- `docs/intent.md` (via the i75 report): requirements are never deleted, and the statuses are `active`, `disabled` and `superseded`. Edits go through `cloche intent edit`, which sets `user_edited: true`.

## Findings per requirement

Method: a requirement is "false" if it describes a thing that no longer exists.

### Entirely false (DRAs are the subject) — retire
| req | Claim | Why false |
|---|---|---|
| 72ff | A DRA's gRPC access is unauthenticated; stop/delete/shutdown not blocked | No DRA, no DRA credential |
| 998a | DRA wake-up messages go to `wake-message.md` | Wake-ups are gone |
| 5565 | A task labelled with a DRA's name belongs to that DRA; heartbeat uses the poll-step timer | No DRAs, no heartbeat |
| 4188 | Events for an awake DRA are batched into its next wake-up | No wake-ups |
| 7b6d | A DRA is `.cloche/dras/<name>/` with `charter.md`; `cloche validate` checks it | `.cloche/dras` is gone. `validate` now rejects the `dra` container key instead |
| 7869 | What a DRA may and may not do via the API | No DRA role |
| 2501 | A second wake-up of a running DRA is refused | No wake-ups |
| 1e25 | A DRA is a Domain Responsible Agent in a locked-down container; notes.md is its memory | No DRAs. Its provenance is the design plan, which stays as history |
| ae63 | Tasks created by a DRA carry its domain label; it cannot set `ready` | No DRA |
| e32c | A DRA's daemon credential is issued per wake-up | No DRA credential |

Recommendation: `supersede` or `disable` each, with no successor. Mark the status via the intent CLI, not by deleting the file.

### Mostly false, with a part worth keeping
- **req-7eee** (DRA directory, notes.md, "locked-down image: no compilers, no push credentials, no tracker CLI, read-only project except notes.md, narrow network allowlist"). The DRA, notes.md and image parts are false. The locked-container guarantees (read-only project, narrow allowlist) now live in `container { locked = true }`. They are already the subject of the successor requirement proposed in `docs/investigations/wrapped_cloche-i75.md` for req-4e9a. Retire req-7eee and let that successor carry the guarantee. Do not write a second one.
- **req-32fa** (credentials remaining after dashboard token removal: signal token, `/mcp` token, DRA credential). The signal token exists (`handler.go:129`). Two clauses are false: the "per-wake-up DRA credential" and the "DRA limits" Why. Not verified: whether the per-run `/mcp` token is still accepted as described. Hand-edit the statement to name only the signal token and the `/mcp` token, drop `dras` from its domains, and confirm the `/mcp` claim first.

### Not DRA-specific, only stale wording
- **req-4658** (budget cap). The rule matches the code: a daily percentage, a grace period, `EmergencyOverflow`. The only stale words are "DRA wake-ups" in the list of launches that stop. Keep it active. Edit it by hand to drop "DRA wake-ups". It is already scoped only to `daemon-host-orchestration`. I did not confirm the "manual `cloche run` still works with a warning" clause in code, so that is untested here.

### Related, outside the 13
- **req-2797** (tracker phases): the rule is true (`create-task` and `update-task` exist in `trackers_test.go:15`). Only the Why, "Signals and DRAs must work with any tracker", is stale. A light edit, or leave it.
- **req-bea6, req-4e9a, req-f3f4**: already covered by `docs/investigations/wrapped_cloche-i75.md`.

## The `dras` domain
Remove it. All four of its paths are gone, so it matches no file. Its only purpose now is as a tag on requirements. The tag is on req-72ff, 32fa, 7eee, 998a, 5565, 4188, 7b6d, 7869, 2501, ae63, e32c, bea6, 4e9a, f3f4 (the first eleven are in this task's list; the last three are in the i75 report). Order matters. I could not tell what happens when a requirement names a domain that is not in `domains.yaml`. `internal/intent/inject.go:47` says the daemon degrades rather than disables when `domains.yaml` cannot be parsed, but I did not read how an unknown domain name is handled. So retire or edit every requirement that carries the `dras` tag first, and remove the domain last. Also remove the `docs/dras.md` hash entry from `scan-state.yaml:631` only if the intent tooling does not do this itself (not determined).

## Recommendation and trade-offs
1. Retire (supersede/disable, no successor): 72ff, 998a, 5565, 4188, 7b6d, 7869, 2501, 1e25, ae63, e32c, 7eee. This is 11 requirements. Low risk, since each describes a deleted feature. Cost: 7eee's lock-down intent must be carried by the locked-container successor from the i75 report, or it is lost.
2. Hand-edit with `cloche intent edit`: req-32fa and req-4658. Each is a short wording change. It sets `user_edited: true`, which stops the scan rewriting them.
3. Remove the `dras` domain last, after nothing refers to it.
4. Alternative: leave everything and let the scan retire them. I would not. The scan does not rewrite `user_edited` requirements, and the removal test explicitly leaves this curation to the intent step, so no one else will do it. Stale requirements are injected into prompts and would tell agents DRAs exist.
5. A human decision is not needed here, other than the wording of the locked-container successor, which the i75 report already proposed.

## Not covered
- Whether these requirements get injected into prompts when their domain is missing.
- A "Removed" changelog entry for DRAs.
