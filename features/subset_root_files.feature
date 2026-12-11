@wrapped_cloche-sfz
Feature: Subset containers always get the repository's root-level tracked files
  A container given part of a repository still holds every tracked file directly in
  the repository root (CLOCHE-A365). Directories outside the set, and their blobs,
  are left out. USAGE.md and the monorepo design doc say so, and say what happens
  when a run edits one of those root files (CLOCHE-Q367).

  @L1
  Scenario: A components run holds every root-level tracked file whatever shared lists
    Given a monorepo with root files "README.md" and ".gitignore" that no component or shared path lists
    When a components run starts for one component of that monorepo
    Then the run's container holds "README.md" and ".gitignore"
    And the other components' directories and file contents are not in the container

  @L1
  Scenario: A trimmed wrapper root holds every root-level tracked file
    Given a wrapper project whose root tracks "README.md", ".gitignore" and a "docs" directory
    When a run starts that does not select the wrapper root
    Then the run's wrapper root holds "README.md" and ".gitignore"
    And the wrapper root's "docs" directory and its file contents are not in the container

  @L1
  Scenario: A components run that edits an unlisted root file fails, naming it
    Given a monorepo with root files "README.md" and ".gitignore" that no component or shared path lists
    When a components run edits "README.md" and is extracted
    Then the root file extraction fails naming "README.md"

  @L1
  Scenario: USAGE.md says components runs receive all root-level tracked files
    When a reader opens the "[[components]]" section of USAGE.md
    Then it says every root-level tracked file is delivered whatever "shared" lists
    And it says directories outside the path set, and their blobs, are left out

  @L1
  Scenario: USAGE.md says whether a components run may land a root file
    When a reader opens the "[[components]]" section of USAGE.md
    Then it says an edit to a root file outside the landable set fails the run
    And it says a root file listed in "shared" lands

  @L1
  Scenario: USAGE.md says what a trimmed wrapper root contains
    When a reader looks up the trimmed wrapper root in USAGE.md
    Then it says the wrapper root gets every root-level tracked file besides ".cloche/", ".claude/", "AGENTS.md" and "CLAUDE.md"
    And it says the wrapper root's other directories, and their blobs, are left out

  @L1
  Scenario: USAGE.md warns that a host-dispatched run drops wrapper root edits silently
    When a reader looks up the trimmed wrapper root in USAGE.md
    Then it says a host-dispatched run silently drops an edit to a root file of an unselected wrapper root

  @L2
  Scenario: The design doc's delivery mechanism agrees with USAGE.md
    When a reader opens "Delivery mechanism" in the monorepo subset design doc
    Then it says components runs and the trimmed wrapper root receive every root-level tracked file, citing "CLOCHE-A365"
    And it says an edit to a root file outside a components run's landable set fails the run
    And it says a host-dispatched run silently drops an unselected wrapper root edit, citing "CLOCHE-Q367"
