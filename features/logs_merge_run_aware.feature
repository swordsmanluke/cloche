Feature: Logs API merge keeps child live lines that collide with host archived lines
  The logs API merges archived lines from the shared full.log with live
  broadcaster lines of the host run and child runs. Matching a child's live
  lines must not be confused by identical text archived by the host.

  Scenario: A new child live line equal to an archived host line is kept
    Given an attempt whose full.log archive holds the host line "build finished" of type "status"
    And the host run has live lines and a child run has a new live line "build finished" of type "status"
    When a client fetches the attempt logs
    Then the child's "build finished" line appears in the response
    And the host's archived "build finished" line also appears in the response

  Scenario: Child lines archived while host live lines remain keep from-index consistent
    Given a child run whose lines are archived in full.log while the host run still has live lines
    When a client fetches the attempt logs and then again with from set to the returned next index
    Then the second response contains only lines after the first response
    And no line is duplicated or skipped across the two responses

  Scenario: Content collisions across runs do not shift the from index
    Given a child live line whose text equals a later archived host line
    When a client fetches the attempt logs with from set to an earlier index
    Then the child live line is present exactly once
    And the line count matches the number of distinct lines emitted

  Scenario: Dashboard docs describe the from stability guarantee accurately
    Given the web dashboard documentation
    When a reader looks up the from parameter of the logs API
    Then the documented guarantee holds for runs whose live lines collide with archived host lines
