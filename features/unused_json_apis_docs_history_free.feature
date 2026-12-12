Feature: Unused JSON APIs docs checks do not depend on git history
  The unused JSON APIs docs feature must pass on any checkout, including
  one where the "cloche-base" git ref does not exist.

  Scenario: The docs feature passes on a checkout with no cloche-base ref
    Given a checkout where "git rev-parse --verify cloche-base" fails
    When the unused JSON APIs docs feature is run
    Then every scenario in it passes

  Scenario: The docs feature no longer has a "Nothing is removed" scenario
    Given the unused JSON APIs docs feature file
    When its scenario names are listed
    Then none of them is "Nothing is removed"
    And none of its steps mention the task base or a comparison with a base ref

  Scenario: The docs feature step code makes no reference to the cloche-base ref
    Given the tracked source files of the unused JSON APIs docs feature
    When they are searched for "cloche-base"
    Then there are no matches

  Scenario: Removing an undocumented route or test does not fail the docs feature
    Given a branch that removes a route which is not listed in the docs subsection
    When the unused JSON APIs docs feature is run
    Then every scenario in it passes

  Scenario: Each documented route still exists in the web handler (history-free guard)
    Given the web dashboard documentation
    When the endpoints in the subsection are compared with the routes in internal/adapters/web/handler.go
    Then every listed method and path is a registered route
