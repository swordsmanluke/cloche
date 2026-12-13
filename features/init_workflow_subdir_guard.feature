Feature: init-workflow's outside-.cloche guard works when the project is a subdirectory of a git repo
  When "cloche init-workflow" runs in a project that lives in a subdirectory of a
  larger git repository, the guard that watches for agent edits outside .cloche/
  must judge paths relative to the project, not to the repository root.

  Background:
    Given a git repository whose project "mono/service" has a tracked file "src/main.go"

  Scenario: An agent that stays inside the project's .cloche/ produces no warning
    Given a subdir stub agent that only adds a valid workflow inside ".cloche/"
    When the user runs init-workflow in the project subdirectory
    Then the subdir run succeeds
    And the subdir output has no warning about changes outside ".cloche/"

  Scenario: An edit outside .cloche/ is reported on success by its project-relative path
    Given a subdir stub agent that adds a valid workflow and edits "src/main.go"
    When the user runs init-workflow in the project subdirectory
    Then the subdir output warns that "src/main.go" was changed outside ".cloche/"
    And the subdir output does not mention ".cloche/" files as changed

  Scenario: Tracked and new files outside .cloche/ are really reverted when generation fails
    Given a subdir stub agent that edits "src/main.go", creates "stray.txt" and writes an invalid workflow
    When the user runs init-workflow in the project subdirectory
    Then the subdir run fails
    And the subdir file "src/main.go" has its original content
    And the subdir file "stray.txt" does not exist
    And the subdir output warns that "src/main.go" and "stray.txt" were changed outside ".cloche/"

  Scenario: Existing .cloche/ files in the subdirectory project are still protected
    Given the project has a customised ".cloche/develop.cloche"
    And a subdir stub agent that rewrites ".cloche/develop.cloche" with valid content
    When the user runs init-workflow in the project subdirectory
    Then the subdir file ".cloche/develop.cloche" has its original customised content
    And the subdir output has no warning about changes outside ".cloche/"
