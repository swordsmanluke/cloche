Feature: Run page: Stop the attempt
  The Run page (/{project}/tasks/{task}/runs/{run}) has a Stop control for an
  attempt that is running or waiting. It does the same as the Task page's Stop,
  asks for confirmation the same way, and updates the page in place.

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
