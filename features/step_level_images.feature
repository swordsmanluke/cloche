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

  Scenario: a workspace sync between real Docker containers carries edits, deletions and owners
    Given simg docker containers running images "web" and "cli" for one container id
    And the simg docker "web" container's workspace has a new file and a deleted file
    When the simg docker workspace is synced from "web" to "cli"
    Then the simg docker "cli" container's workspace matches the "web" container's
    And the simg docker "cli" container's workspace files belong to the agent user
