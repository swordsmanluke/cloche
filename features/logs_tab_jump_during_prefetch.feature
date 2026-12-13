Feature: Logs tab step jump while a scroll prefetch is in flight
  A click on a step in the sidebar must land on that step's own divider even
  when the Logs tab is already fetching an earlier page. The jump waits for the
  page in flight and then runs again.

  Scenario: Jumping to a step older than the loaded lines during a prefetch waits and lands on its divider
    Given a finished attempt with 450 log lines whose step "implement" starts at line 40 for the jump feature
    And the viewer has the Logs tab open on lines 350 to 449 for the jump feature
    And the page request for the lines before line 350 is held in flight
    When the viewer clicks the "implement" step in the sidebar during the prefetch
    Then the viewer sees no "is not in the loaded lines" message
    When the held page request is answered
    Then the log pages from line 40 up to line 350 are loaded
    And the jump lands the viewport on the divider row for "implement"
    And the "implement" sidebar item is marked current after the jump

  Scenario: A jump during a prefetch does not land on a wrong divider on the first loaded line
    Given a finished attempt with 450 log lines whose step "implement" starts at line 40 and step "test" starts at line 200 for the jump feature
    And the viewer has the Logs tab open on lines 350 to 449 for the jump feature
    And the page request for the lines before line 350 is held in flight
    When the viewer clicks the "implement" step in the sidebar during the prefetch
    And the held page request is answered
    Then no divider for "implement" sits above line 250
    And the divider row for "implement" sits directly above line 40

  Scenario: Jumping to a step inside the loaded lines during a prefetch still lands on its divider
    Given a finished attempt with 450 log lines whose step "test" starts at line 400 for the jump feature
    And the viewer has the Logs tab open on lines 350 to 449 for the jump feature
    And the page request for the lines before line 350 is held in flight
    When the viewer clicks the "test" step in the sidebar during the prefetch
    Then the jump lands the viewport on the divider row for "test"
    And the viewer sees no "is not in the loaded lines" message

  Scenario: A failed prefetch that a jump was waiting on shows the page error with Retry
    Given a finished attempt with 450 log lines whose step "implement" starts at line 40 for the jump feature
    And the viewer has the Logs tab open on lines 350 to 449 for the jump feature
    And the page request for the lines before line 350 is held in flight
    When the viewer clicks the "implement" step in the sidebar during the prefetch
    And the held page request fails
    Then an inline row with a "Retry" button is shown
    And the viewer sees no "is not in the loaded lines" message

  Scenario: The web dashboard docs describe the jump during a prefetch
    Then docs/web-dashboard.md says a step jump during a prefetch waits for the page in flight
