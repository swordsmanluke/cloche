@wrapped_cloche-h4p
Feature: DRA lock-down tolerates symlinks in the project (ruling CLOCHE-A164)
  Before a locked DRA container starts its agent, the lock-down makes the copied
  project tree root-owned and non-writable. Symlinks are locked as links: their
  owner changes, their targets are never followed or touched. A dangling symlink
  (for example in a gitignored data folder) must not stop the agent from
  starting. Any other lock-down failure still refuses to start the agent.

  # L1: the lock-down command, run against a temp project with stubbed
  # chown/gosu (real find/chmod), no Docker.

  @L1
  Scenario: A project with a dangling symlink passes lock-down and the agent starts
    Given a DRA project containing a regular file
    And the DRA project contains a dangling symlink "data/audio/x.wav"
    When the locked-container lock-down runs
    Then the lock-down succeeds
    And the agent command is started

  @L1
  Scenario: Lock-down changes the owner of a symlink without following it
    Given a DRA project containing a regular file
    And the DRA project contains a dangling symlink "data/audio/x.wav"
    When the locked-container lock-down runs
    Then the ownership change is applied to the symlink "data/audio/x.wav" itself
    And no permission change is applied to any symlink

  @L1
  Scenario: Regular files and directories are still locked down
    Given a DRA project containing a regular file
    And the DRA project contains a dangling symlink "data/audio/x.wav"
    When the locked-container lock-down runs
    Then every regular file and directory in the project is made root-owned
    And every regular file and directory in the project is made non-writable

  @L1
  Scenario: A failing lock-down step still refuses to start the agent
    Given a DRA project containing a regular file
    And a lock-down step fails for a reason other than a symlink
    When the locked-container lock-down runs
    Then the lock-down exits with status 97
    And the agent command is not started

  # L2: a real locked DRA container (skipped when Docker or the cloche-dra
  # image is missing; build it with `make docker-dra`).

  @L2
  Scenario: A real DRA container starts with a dangling symlink in the project
    Given Docker and the cloche-dra image are available
    And a DRA project with a regular file, a dangling symlink in a nested data folder and a symlink pointing outside the workspace
    When a locked DRA container is started on the project
    Then the container command exits with status 0

  @L2
  Scenario: The agent user cannot write project files or replace the symlink
    Given Docker and the cloche-dra image are available
    And a DRA project with a regular file, a dangling symlink in a nested data folder and a symlink pointing outside the workspace
    When a locked DRA container is started on the project
    Then the regular file and the dangling symlink are owned by root
    And the agent user cannot write to the regular file
    And the agent user cannot replace the dangling symlink

  @L2
  Scenario: The target of a symlink pointing outside the workspace is not touched
    Given Docker and the cloche-dra image are available
    And a DRA project with a regular file, a dangling symlink in a nested data folder and a symlink pointing outside the workspace
    When a locked DRA container is started on the project
    Then the outward symlink's target keeps its original owner and mode
