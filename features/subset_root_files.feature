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
