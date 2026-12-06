Feature: Shallow container clones with a per-step git_history key
  Containers clone the project at the base commit with --depth 1 by default.
  A step may set git_history = "full"; because a workflow's steps share one
  container, any "full" step gives the whole workflow's container full history.
  Extraction of results never depends on the container's .git history.

  Scenario: A workflow with no git_history key gets a shallow clone
    Given a git repository with several commits and a workflow whose steps set no git_history
    When a container is started for the workflow at the base commit
    Then the container's repository is shallow
    And the container's checked-out commit is the base commit

  Scenario: A workflow with one full step gets full history
    Given a git repository with several commits and a workflow where one step sets git_history = "full"
    When a container is started for the workflow at the base commit
    Then the container's repository is not shallow
    And the container's history contains every commit up to the base commit

  Scenario: One full step affects the other steps sharing the container
    Given a git repository with several commits and a workflow with a "shallow" step and a "full" step
    When a container is started for the workflow at the base commit
    Then the container's repository is not shallow for the "shallow" step as well

  Scenario: An explicit shallow value behaves like the default
    Given a git repository with several commits and a workflow where every step sets git_history = "shallow"
    When a container is started for the workflow at the base commit
    Then the container's repository is shallow

  Scenario: A commit made in a shallow clone is extracted correctly
    Given a git repository with several commits and a workflow whose steps set no git_history
    And a container has been started for the workflow at the base commit
    When a step commits a change inside the container
    And the run's results are extracted
    Then the extracted branch contains the new commit on top of the base commit
    And the extracted file contents match what the step committed

  Scenario: A commit made in a full-history clone is extracted correctly
    Given a git repository with several commits and a workflow where one step sets git_history = "full"
    And a container has been started for the workflow at the base commit
    When a step commits a change inside the container
    And the run's results are extracted
    Then the extracted branch contains the new commit on top of the base commit

  Scenario: Extraction ignores a symlink written by the container
    Given a git repository with several commits and a workflow whose steps set no git_history
    And a container has been started for the workflow at the base commit
    When a step writes a symlink to a host file in the container's output
    And the run's results are extracted
    Then the symlink target's contents are not published
    And the extraction reports the symlink was refused

  Scenario: validate accepts shallow and full
    Given a workflow file with steps setting git_history to "shallow" and "full"
    When the user runs validate on it
    Then validation succeeds

  Scenario: validate rejects any other git_history value
    Given a workflow file where step "build" sets git_history = "bogus"
    When the user runs validate on it
    Then validation fails
    And the error names the step "build" and the allowed values "shallow" and "full"

  Scenario: The workflow docs explain the shared-container effect
    Given the project's tracked workflow documentation
    Then it documents the git_history key with values "shallow" and "full"
    And it states that one step's "full" setting applies to the whole workflow's container
