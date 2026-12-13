Feature: Run page: Stop the attempt
  The Run page (/{project}/tasks/{task}/runs/{run}) has a Stop control for an
  attempt that is running or waiting. It does the same as the Task page's Stop,
  asks for confirmation the same way, and updates the page in place.

  Scenario: A running attempt's Run page offers Stop
    Given a task whose attempt is running
    When the user opens the Run page of that attempt
    Then the page header has a "Stop" button

  Scenario: A waiting attempt's Run page offers Stop
    Given a task whose attempt is waiting
    When the user opens the Run page of that attempt
    Then the page header has a "Stop" button

  Scenario: A finished or cancelled attempt's Run page has no Stop
    Given a task whose attempt has finished
    And a task whose attempt was cancelled
    When the user opens the Run page of each of those attempts
    Then neither page has a "Stop" button

  Scenario: Declining the confirmation stops nothing
    Given a task whose attempt is running
    And the user is on the Run page of that attempt
    When the user clicks "Stop" and declines the confirmation
    Then the confirmation text is the one the Task page's Stop asks
    And no stop request is sent
    And the attempt is still running

  Scenario: Confirming stops the attempt with the same request as the Task page
    Given a task whose attempt is running
    And the user is on the Run page of that attempt
    When the user clicks "Stop" and accepts the confirmation
    Then a stop request is sent to the same endpoint the Task page's Stop uses for that run
    And the daemon marks the attempt cancelled

  Scenario: The Run page updates in place after Stop
    Given a task whose attempt is running
    And the user is on the Run page of that attempt
    When the user clicks "Stop" and accepts the confirmation
    Then the page shows the attempt as cancelled without a reload
    And the "Stop" button is gone

  Scenario: A failed stop is shown in the banner and leaves the attempt as it was
    Given a task whose attempt is running
    And the stop request will fail with an error
    And the user is on the Run page of that attempt
    When the user clicks "Stop" and accepts the confirmation
    Then the error is shown in the banner under the header
    And the attempt is still running
    And the "Stop" button is still shown

  Scenario: The web dashboard docs describe the Run page Stop
    When the tracked docs are searched for the Run page Stop
    Then web-dashboard.md describes the Run page Stop, when it is shown and how it relates to the Task page Stop
