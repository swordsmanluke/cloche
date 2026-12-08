Feature: .clocheignore is no longer read
  Tracked files always travel with the base commit; untracked files are governed
  by .gitignore and .clocheinclude. A leftover .clocheignore changes nothing
  about what a container sees, and the user is told to delete it.

  Scenario: A tracked file listed in a leftover .clocheignore reaches the container
    Given a leftover-ignore project whose .clocheignore lists the tracked file "config/settings.yaml"
    When a leftover-ignore run starts its container
    Then the leftover-ignore container has "config/settings.yaml" as committed

  Scenario: Agent edits and deletions of listed tracked files are extracted
    Given a leftover-ignore project whose .clocheignore lists the tracked files "docs/guide.md" and "docs/old.md"
    When a leftover-ignore run edits "docs/guide.md", deletes "docs/old.md" and is extracted
    Then the leftover-ignore result branch has the edited "docs/guide.md"
    And the leftover-ignore result branch does not have "docs/old.md"

  Scenario: A .clocheignore entry no longer blocks a file named in .clocheinclude
    Given a leftover-ignore project with an untracked file "local/seed.db" named in both .clocheinclude and .clocheignore
    When a leftover-ignore run starts its container
    Then the leftover-ignore container has "local/seed.db" with its host contents

  Scenario: A .clocheignore entry no longer blocks an override file
    Given a leftover-ignore project with an override for "app.conf" which .clocheignore also lists
    When a leftover-ignore run starts its container
    Then the leftover-ignore container has the override contents at "app.conf"
    And after extraction without agent changes the leftover-ignore result branch keeps the committed "app.conf"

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

  Scenario: Validate and doctor say nothing when there is no .clocheignore
    Given a valid leftover-ignore project without a .clocheignore file
    When the user checks the leftover-ignore project with "cloche validate"
    Then the leftover-ignore output does not mention .clocheignore
    When the user checks the leftover-ignore project with "cloche doctor"
    Then the leftover-ignore output does not mention .clocheignore

  Scenario: Init no longer scaffolds a .clocheignore
    Given an empty leftover-ignore directory
    When the user initializes it with "cloche init"
    Then the leftover-ignore directory has no .clocheignore file
    And the leftover-ignore output does not mention .clocheignore

  Scenario: The repository no longer documents or ships .clocheignore
    Given the Cloche repository's tracked files
    Then only the leftover-file warning, its tests and historical records mention clocheignore
    And the Cloche repository tracks no .clocheignore file
