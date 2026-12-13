Feature: System page shows progress while deleting a retained container
  Deleting a retained container used to give no feedback until it finished.
  While the delete is in flight the row shows a busy state, the controls are
  disabled, and a failure is shown on the page.

  Scenario: The Delete button shows a busy state while the delete is in flight
    Given the System page lists a retained container
    When the user confirms deleting that container and the delete has not finished
    Then the row shows a spinner and the Delete button says it is deleting

  Scenario: The controls are disabled while the delete is in flight
    Given the System page lists a retained container
    When the user confirms deleting that container and the delete has not finished
    Then the Delete button of that row is disabled
    And the button is marked busy for assistive technology

  Scenario: Other rows show no busy state while one delete is in flight
    Given the System page lists two retained containers
    When the user confirms deleting the first container and the delete has not finished
    Then the second container's row shows no spinner and no "Deleting" label

  Scenario: The busy state clears and the row goes when the delete succeeds
    Given the System page lists a retained container
    When the user confirms deleting that container and the delete succeeds
    Then no spinner is left on the page
    And the container is no longer listed

  Scenario: A failed delete shows the error and re-enables the button
    Given the System page lists a retained container
    When the user confirms deleting that container and the delete fails with "docker: removal in progress"
    Then the page shows the error "docker: removal in progress"
    And no spinner is left on the page
    And the Delete button of that row is enabled again
    And the container is still listed

  Scenario: Cancelling the confirmation starts no delete (guard)
    Given the System page lists a retained container
    When the user declines the delete confirmation
    Then no delete request is sent
    And the row shows no spinner

  Scenario: The dashboard documentation describes the delete progress
    Given the dashboard documentation docs/web-dashboard.md
    When the System page section is read
    Then it describes the busy state, the disabled control and the error shown on failure
