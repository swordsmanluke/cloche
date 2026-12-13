Feature: Step-level images with workspace sync
  A step's `container { image = "..." }` overrides its workflow's image for that
  step. Each (container id, image) pair gets its own container per attempt.
  Before a step runs in a different container of the same id, Cloche copies
  /workspace from the container that ran the previous step (the owner) into the
  target container, so edits and deletions carry over in step order. Results
  are extracted from the final owner.

  Background:
    Given a simg project declaring images "web" and "cli"

  # ── L1: step-level override, per-image containers, sync hook ──────────────

  Scenario: steps alternating between two images run in one container per image
    Given a simg workflow on image "web" with steps "a" on "web", "b" on "cli", "c" on "web", "d" on "cli"
    When the simg user runs the workflow to completion
    Then the simg attempt started exactly 2 containers
    And simg steps "a, c" ran in the "web" container
    And simg steps "b, d" ran in the "cli" container

  Scenario: workflows sharing a container id and image still share a container
    Given two simg workflows with container id "shared" on image "web"
    When the simg user runs both workflows in one attempt
    Then the simg attempt started exactly 1 container

  Scenario: the workspace is synced only when consecutive steps switch images
    Given a simg workflow on image "web" with steps "a" on "web", "b" on "web", "c" on "cli", "d" on "cli", "e" on "web"
    When the simg user runs the workflow to completion
    Then simg workspace syncs happened exactly before steps "c, e"
    And the simg sync before step "c" went from the "web" container to the "cli" container

  Scenario: a prompt step in a new container starts a fresh agent session
    Given a simg workflow with prompt step "plan" on "web" followed by prompt step "build" on "cli"
    When the simg user runs the workflow to completion
    Then simg prompt step "build" did not continue the agent session of step "plan"

  Scenario: a resumed run reuses the pre-started container for the step's image
    Given a simg run that parked at step "b" on image "cli"
    When the simg user resumes the run
    Then simg step "b" ran in the pre-started "cli" container
    And no extra simg container was started for image "cli"

  # ── L2: real /workspace sync, owner-based extraction, cleanup ─────────────

  Scenario: the extracted branch contains the final owner's workspace
    Given a simg workflow whose last step "b" runs on "cli" and writes "final.txt"
    When the simg user runs the workflow to completion
    Then the simg extracted branch contains "final.txt"
    And the simg extracted branch matches the "cli" container's workspace

  Scenario: a workspace sync between real Docker containers carries edits, deletions and owners
    Given simg docker containers running images "web" and "cli" for one container id
    And the simg docker "web" container's workspace has a new file and a deleted file
    When the simg docker workspace is synced from "web" to "cli"
    Then the simg docker "cli" container's workspace matches the "web" container's
    And the simg docker "cli" container's workspace files belong to the agent user
