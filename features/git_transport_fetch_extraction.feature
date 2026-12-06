Feature: Fetch-based result extraction without a daemon worktree
  Results leave the container through a git fetch into a daemon-owned scoped
  repo, are validated as a tree, re-authored as one cloche commit and published
  to the run's cloche/<attempt>-<id> branch. The daemon never creates a
  .gitworktrees/cloche directory and never copies the whole workspace out.

  Scenario: A run creates its result branch as a ref only
    Given a transport project repository with a base commit
    When a transport run starts for the project
    Then the branch "cloche/<attempt>-<id>" points at the base commit
    And no ".gitworktrees/cloche" directory exists in the project
    And the run's child_branch key names that branch

  Scenario: Edits, additions and deletions in the container land on the result branch
    Given a transport run whose container edits one file, adds one file and deletes one file
    When the transport results are extracted
    Then the result branch tip has the edited, added and removed content
    And the tip commit is authored by the cloche identity
    And no ".gitworktrees/cloche" directory exists in the project

  Scenario: A file removed with plain rm is removed from the result branch
    Given a transport run whose container deletes a tracked file with rm and not git rm
    When the transport results are extracted
    Then the tracked file is absent from the result branch tip

  Scenario: Extraction cost follows the size of the change
    Given a transport run on a large repository where the container changes one small file
    When the transport results are extracted
    Then the daemon log reports per-phase extraction timings
    And the workspace was neither copied out in full nor wiped

  Scenario: The agent's own git history and authorship are not used
    Given a transport run whose container makes several commits under another author
    When the transport results are extracted
    Then the result branch gains exactly one commit on top of the base
    And that commit uses the cloche identity and the run's existing commit message

  Scenario: An absolute or escaping symlink is refused
    Given a transport run whose container creates a symlink pointing outside the tree
    When the transport results are extracted
    Then the symlink is absent from the result branch
    And the extraction reports the symlink as Refused
    And the other changes from the container are still published

  Scenario: A new submodule entry is refused but an unchanged one is kept
    Given a transport run whose container adds a submodule entry and leaves an existing base submodule alone
    When the transport results are extracted
    Then the new submodule entry is absent from the result branch and reported as Refused
    And the base submodule entry is unchanged on the result branch

  Scenario: Ignored tracked paths are restored and untouched overrides are reset
    Given a transport project with a tracked path matched by .clocheignore and an override file the agent did not touch
    When the transport results are extracted
    Then the ignored path has its base content on the result branch
    And the untouched override file has its base content on the result branch

  Scenario: A damaged container .git still yields the container's files
    Given a transport run whose container .git directory is damaged or missing
    When the transport results are extracted
    Then the result branch contains the container's workspace changes
    And no files are written to the container's /workspace by the fallback

  Scenario: A multi-repo run extracts each repository to its own branch
    Given a transport run over two child repositories with changes in each
    When the transport results are extracted
    Then each repository's own branch contains only that repository's changes
    And the child_branch, child_repo_path and child_repos keys are unchanged

  Scenario: Two extractions onto one branch do not lose either result
    Given two transport extractions targeting the same result branch concurrently
    When both extractions finish
    Then the branch contains both extractions' commits
    And neither extraction overwrote the other
