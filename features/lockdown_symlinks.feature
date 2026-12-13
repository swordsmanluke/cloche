@wrapped_cloche-h4p
Feature: Locked-container lock-down tolerates symlinks in the project (ruling CLOCHE-A164)
  Before a locked container starts its agent, the lock-down makes the copied
  project tree root-owned and non-writable. Symlinks are locked as links: their
  owner changes, their targets are never followed or touched. A dangling symlink
  (for example in a gitignored data folder) must not stop the agent from
  starting. Any other lock-down failure still refuses to start the agent.

  # L1: the lock-down command, run against a temp project with stubbed
  # chown/gosu (real find/chmod), no Docker.

  Scenario: The agent user cannot write project files or replace the symlink
    Given Docker and the agent image are available
    And a locked project with a regular file, a dangling symlink in a nested data folder and a symlink pointing outside the workspace
    When a locked container is started on the project
    Then the regular file and the dangling symlink are owned by root
    And the agent user cannot write to the regular file
    And the agent user cannot replace the dangling symlink
