Feature: Seed image per base commit
  The clean snapshot of a project is built once per base into a seed image
  (project image plus one layer holding /workspace, owned by the agent user).
  Later runs at the same base create their container from the seed and copy
  in only per-run files, so the repository is not copied again. Isolation
  guarantees C1-C4 and G1-G8 are unchanged.

  # L1: seed key, reuse, per-run tar, no chown -R, fallback (fake SeedStore).
  # L2: real docker create/cp/commit, ownership, credentials, DRA seeds, GC.

  Scenario: The second run at the same base starts without copying the repo
    Given a project whose base commit has no seed image yet
    When a first run starts and finishes
    And a second run starts at the same base commit
    Then the second run's start timings show the repository copy was skipped
    And no new seed image was built for the second run

  Scenario: Only per-run files are copied into a seeded container
    Given a project with a seed image for its base commit
    When a run starts
    Then the container is created from the seed image
    And the files copied in are only overrides, manifest, prompt, external-module dirs and auth
    And no repository files are copied in

  Scenario: Seeded containers are not recursively re-owned
    Given a project with a seed image for its base commit
    When a run starts
    Then the container start does not chown the whole /workspace tree

  Scenario: A new base commit gets its own seed
    Given a project with a seed image for its base commit
    When the base commit changes and a run starts
    Then a new seed image is built for the new base commit
    And the old base commit's seed is still available

  Scenario Outline: Changing any seed input produces a different seed
    Given a project with a seed image for its base commit
    When a run starts with a different <input>
    Then the run does not reuse the existing seed

    Examples:
      | input                           |
      | project image                   |
      | child repository commit         |
      | repository ExcludePaths         |
      | repository CopyOnly selection   |
      | git history mode                |

  Scenario: A snapshot taken from the live working tree is never seeded
    Given a project whose clean snapshot cannot be taken so the live tree is used
    When two runs start in a row
    Then both runs copy the repository as they do today
    And no seed image is stored

  Scenario: A failed seed build falls back to the normal start
    Given a project whose seed image build fails
    When a run starts
    Then the run starts and copies the repository as it does today
    And no stray seed image or container is left behind

  Scenario: A seeded workspace matches an unseeded one
    Given a project with a seed image for its base commit
    When a run starts and the workspace is inspected
    Then file contents, modes and agent ownership equal those of an unseeded start
    And extraction after the run edits, adds and deletes files yields the same result as before

  Scenario: No credentials are baked into a seed image
    Given a project with a seed image for its base commit
    When the seed image's history and metadata are inspected
    Then they contain no auth files or credentials

  Scenario: DRA containers use root-owned seeds with only notes.md writable
    Given a project with a seed image for a DRA container
    When a DRA container starts
    Then the workspace is root-owned
    And only notes.md is writable by the agent
    And the start does not copy up the workspace to lock it down

  Scenario: Stale seed images are garbage-collected
    Given seed images for a live base, a stale base, and a base whose seed is in use by a container
    When seed garbage collection runs
    Then the stale seed is removed
    And the live seed is kept
    And the in-use seed is kept
