Feature: Unused JSON APIs are documented as future deprecation candidates
  The web dashboard docs list the JSON endpoints with no in-repo caller,
  say they remain supported but may be deprecated, and nothing is removed.

  Scenario: The JSON API section has a subsection for endpoints with no in-repo caller
    Given the web dashboard documentation
    When a reader opens the "JSON API" section
    Then it contains a subsection titled "Endpoints with no in-repo caller"

  Scenario: The subsection lists every unused endpoint from the design table
    Given the web dashboard documentation
    When a reader opens the "Endpoints with no in-repo caller" subsection
    Then it lists the step output and step input endpoints
    And it lists the project workflows and workflow step content endpoints
    And it lists the run logs endpoint
    And it lists the attempt stream and attempt logs endpoints
    And it lists the project attention endpoint

  Scenario: The run stream endpoint is listed as used only by the regression harness
    Given the web dashboard documentation
    When a reader opens the "Endpoints with no in-repo caller" subsection
    Then it lists the run stream endpoint
    And it says the run stream endpoint is used only by test/regression/testenv.go

  Scenario: Every listed path matches a route registered in the web handler
    Given the web dashboard documentation
    When the endpoints in the subsection are compared with the routes in the web handler
    Then every listed method and path is a registered route

  Scenario: The subsection states the endpoints remain supported but may be deprecated
    Given the web dashboard documentation
    When a reader opens the "Endpoints with no in-repo caller" subsection
    Then it says the endpoints remain supported for now
    And it says they are candidates for deprecation in a future release

  Scenario: The "remain stable" sentence points to the subsection
    Given the web dashboard documentation
    When a reader reads the sentence saying the JSON endpoints remain stable
    Then the sentence refers the reader to the "Endpoints with no in-repo caller" subsection

  Scenario: Nothing is removed (guard, routes keep working)
    Given the web handler routes and tests as they were at the task base
    When they are compared with the current branch
    Then no route, handler or test has been removed
