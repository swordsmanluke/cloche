Feature: History on demand: git_history = full deepens a shallow workspace in place
  Every workspace starts shallow. When a workflow with git_history = "full" is
  about to run its first step in a workspace that is still shallow, the
  workspace is deepened in place: the base commit's real history is pushed in
  and the shallow marker is removed. Work already done in the container is
  untouched, shallow workflows pay nothing, and deepening happens at most once
  per workspace.

  Scenario: A full-history workflow after a shallow one sees the full log and the earlier work
    Given a project with several commits and a workspace where a shallow workflow committed a change and left an uncommitted file
    When a workflow with git_history = "full" starts in that workspace
    Then the workflow's first step sees the full commit log down to the root commit
    And it sees the shallow workflow's commit on top of the base commit
    And it sees the shallow workflow's uncommitted file with its contents unchanged

  Scenario: The deepened workspace is a healthy repository
    Given a project with several commits and a workspace that a shallow workflow then a full workflow have run in
    When the full workflow's step runs git fsck and a git bisect between the root commit and the tip
    Then git fsck reports no errors
    And git bisect runs end to end and names the culprit commit

  Scenario: A workflow that is full-history from the start is deepened right after the seed push
    Given a project with several commits and a workflow with git_history = "full"
    When the workflow starts in a fresh workspace
    Then the workspace is deepened once, after the seed push and before the first step
    And the first step sees the full commit log

  Scenario: A shallow-only workflow never deepens and starts as before
    Given a project with several commits and a workflow with git_history = "shallow"
    When the workflow starts in a fresh workspace
    Then the workspace is not deepened
    And the workspace stays shallow with only the base commit
    And the start phases and their timings are the same as before this feature

  Scenario: A second full-history workflow does not deepen again
    Given a project with several commits and a workspace that a full workflow has already deepened
    When another workflow with git_history = "full" starts in that workspace
    Then the workspace is not deepened again
    And deepening ran once in total for the workspace

  Scenario: A shallow workflow after a deepened one does not trigger a deepen
    Given a project with several commits and a workspace that a full workflow has already deepened
    When a workflow with git_history = "shallow" starts in that workspace
    Then the workspace is not deepened again
    And the earlier workflow's history is still present

  Scenario: The next attempt starts shallow again
    Given a project with several commits and a workspace that a full workflow has deepened
    When the user starts a new attempt of the same workflow with git_history = "shallow"
    Then the new attempt's workspace is shallow
    And the workspace is not deepened

  Scenario: Deepening works when the workspace was seeded with a seed commit
    Given a project whose base is delivered as a seed commit carrying the base's parents
    When a workflow with git_history = "full" starts in a shallow workspace seeded that way
    Then the workflow's first step sees the full commit log through the seed commit's parents
    And git fsck reports no errors

  Scenario: A failed deepen fails the run with a clear error
    Given a project with several commits and a workflow with git_history = "full"
    And pushing history into the container will fail
    When the workflow starts in a fresh workspace
    Then the run fails before its first step
    And the error says that deepening the workspace history failed

  Scenario: Deepening does not expose other runs' objects to the container
    Given a project with several commits and another run's commit in the same host object store
    When a workflow with git_history = "full" starts in a shallow workspace
    Then the container can read the base commit's history
    And the container cannot read the other run's commit

  Scenario: The workflow docs say that full history is deepened on demand
    Given the project's tracked workflow documentation
    Then it explains that git_history = "full" deepens a shallow workspace in place
    And it states that earlier shallow workflows pay nothing
