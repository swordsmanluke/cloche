# Report: update wrapped_cloche-691 to cover only the alpine test image (wrapped_cloche-grj)

## Question
347 deleted `docker/cloche-dra` and the `docker-dra` Makefile target, so the "DRA image lacks git" half of 691 is moot. Update 691 so it covers only the alpine test image.

## What I could not determine
- **The text of wrapped_cloche-691.** `bd` is not available here and no copy of the issue is in the repo (`grep -rn 691` finds only unrelated hashes and timestamps). I cannot quote its description, so I cannot write a precise rewrite or say what the alpine half claims.
- `rulings.md` does not exist for this run, so there were no prior rulings.
- **I did not update 691.** That needs `bd`, which only the host has.

## What I checked (in /workspace/repos/cloche)
- `ls docker` shows only `cloche-base`. `grep -n dra Makefile` finds nothing. The DRA image and Make target are gone, which matches the task. `features/dra_removal_test.go` asserts the Makefile has no `docker-dra` target.
- `docker/cloche-base/Dockerfile` is `debian:12-slim` and installs git, so the base image has git.
- The alpine image is the test base `alpine:3.20` in `features/step_level_images_docker_test.go:49`. It is the second, "sync target" container, with `adduser -D -u 1000 agent`. The scenario is gated by `CLOCHE_DOCKER_TESTS`. The test comments say it relies on busybox `stat`, `chown` and `rm`. I saw no git installed or used there. I did not run the scenario, so I have not confirmed that it lacks git or that this is a problem.
- `internal/adapters/docker/runtime.go:242` has "Custom command on a non-cloche image (e.g. tests with alpine)", so alpine is used as a deliberately non-cloche image.
- Stale references still exist:
  - `CHANGELOG.md` lines 13, 28 and 85 tell users to run `make docker-dra`. These are historical release entries, but that target no longer exists.
  - `docs/CHANGELOG-DETAILED.md:207` and `docs/plans/2026-11-13-qa-backends-design.md:330` mention the image. The plan doc is historical.
  - `.cloche/intent/requirements/req-f3f4.md`, `req-4e9a.md` and `req-bea6.md` still describe the `cloche-dra` image and egress containers. They may be outdated now that 347 landed.

## Recommendation
1. A human, or the host with `bd`, should edit 691. Drop the DRA-image-lacks-git half, keep the alpine half, and add a note that 347 removed the DRA image. Suggested title: "alpine test image: <the original alpine problem>".
2. Before the host narrows 691, someone with the original text should confirm that the alpine half is still valid. The Dockerfile and test code give no evidence that alpine needs git.
3. Separate cleanup, not part of 691: the three `.cloche/intent/requirements` files above still describe the removed DRA image. Check whether they should be retired. This is spawned as a follow-up.

Trade-off: narrowing 691 without reading it risks dropping something that was not about the DRA image. The text is needed first.
