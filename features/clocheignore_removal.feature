Feature: .clocheignore is no longer read
  Tracked files always travel with the base commit; untracked files are governed
  by .gitignore and .clocheinclude. A leftover .clocheignore changes nothing
  about what a container sees, and the user is told to delete it.

  Scenario: Agent edits and deletions of listed tracked files are extracted
    Given a leftover-ignore project whose .clocheignore lists the tracked files "docs/guide.md" and "docs/old.md"
    When a leftover-ignore run edits "docs/guide.md", deletes "docs/old.md" and is extracted
    Then the leftover-ignore result branch has the edited "docs/guide.md"
    And the leftover-ignore result branch does not have "docs/old.md"

  Scenario: Validate warns about a leftover .clocheignore without failing
    Given a valid leftover-ignore project that still has a .clocheignore file
    When the user checks the leftover-ignore project with "cloche validate"
    Then the leftover-ignore output warns that .clocheignore is no longer read and should be deleted
    And the leftover-ignore command succeeds

  Scenario: Doctor warns about a leftover .clocheignore without failing a check
    Given a valid leftover-ignore project that still has a .clocheignore file
    When the user checks the leftover-ignore project with "cloche doctor"
    Then the leftover-ignore output warns that .clocheignore is no longer read and should be deleted
    And the leftover .clocheignore is not counted as a doctor failure
