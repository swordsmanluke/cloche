Feature: Seed a subset of a repository as a filtered pack of the real base commit
  When a run's filter hides tracked paths, the container receives the host's
  real base commit with only the kept paths checked out and the hidden paths'
  contents never sent, instead of a synthetic seed commit.

  Scenario: The container's HEAD is the host's base commit
    Given a wrapper repository with a selected nested repo "app" and a hidden tracked directory "secrets"
    When a run is seeded into a container
    Then HEAD of the container workspace is the host's base commit

  Scenario: Only the kept paths are checked out and git status is clean
    Given a wrapper repository with a selected nested repo "app" and a hidden tracked directory "secrets"
    When a run is seeded into a container
    Then the container working tree holds only the kept paths
    And git status in the container workspace is clean

  Scenario: Hidden paths stay listed but their contents never arrive
    Given a wrapper repository with a selected nested repo "app" and a hidden tracked directory "secrets"
    When a run is seeded into a container
    Then git ls-files in the container lists the hidden paths
    And the blobs of the hidden paths are absent from the container's object store

  Scenario: A repository with nothing hidden is seeded as before
    Given a repository whose filter hides no tracked paths
    When a run is seeded into a container
    Then the container holds the full working tree at the host's base commit
    And no sparse checkout or partial clone is configured in the container

  Scenario: A commit made in the container keeps the hidden tree entries
    Given a wrapper repository with a selected nested repo "app" and a hidden tracked directory "secrets"
    And a run seeded into a container
    When the agent commits a change inside "app"
    Then the new commit's parent is the host's base commit
    And the new commit still contains the hidden paths unchanged

  Scenario: Full git history does not leak hidden blobs
    Given a wrapper repository with a selected nested repo "app" and a hidden tracked directory "secrets"
    And the run sets git_history to "full"
    When a run is seeded into a container
    Then the container has the parents' history
    And the blobs of the hidden paths in every commit are absent from the container's object store

  Scenario: A run's result lands unchanged outside the kept paths
    Given a wrapper repository with a selected nested repo "app" and a hidden tracked directory "secrets"
    And a run seeded into a container
    When the agent changes a file in "app" and the result is extracted to the host
    Then the host sees the change in "app"
    And no path outside the kept paths is recorded as changed or deleted

  Scenario: Extraction still works when the agent never committed
    Given a wrapper repository with a selected nested repo "app" and a hidden tracked directory "secrets"
    And a run seeded into a container
    When the agent leaves an uncommitted change in "app" and the result is extracted to the host
    Then the host sees the change in "app"
    And no path outside the kept paths is recorded as changed or deleted

  Scenario: Doctor flags an image whose git cannot do cone sparse checkout or sparse:oid filters
    Given an agent image whose git lacks cone sparse checkout or sparse:oid filter support
    When the user runs cloche doctor
    Then the doctor output reports the image's git as unsupported

  Scenario: No seed-commit code remains
    Given the tracked source files of the repository
    When they are searched for "seedTip"
    Then there are no matches
