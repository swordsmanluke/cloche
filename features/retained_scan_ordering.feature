Feature: Retained container scans never bring back deleted containers
  As an operator
  I want the System page's Retained containers list to stay correct around deletes and scan failures
  So that a deleted container does not reappear and a failed scan does not blank the list

  Scenario: A slow scan that started before a delete does not restore the deleted container
    Given the System page lists retained containers "alpha" and "beta"
    And a background scan that still lists "alpha" and "beta" is running slowly
    When the user deletes the retained container "alpha"
    And the slow scan finishes after the delete's rescan
    And the user loads the System page
    Then the Retained containers section lists "beta" but not "alpha"

  Scenario: The redrawn section reflects the delete even if the request ends early
    Given the System page lists retained containers "alpha" and "beta"
    When the user deletes the retained container "alpha" and the browser disconnects before the rescan finishes
    And the user loads the System page
    Then the Retained containers section lists "beta" but not "alpha"

  Scenario: A scan that hangs is given up on after a timeout
    Given the System page lists retained containers "alpha" and "beta"
    And the next retained container scan never finishes
    When the scan timeout passes
    Then the Retained containers section shows a scan error
    And the Retained containers section still lists "alpha" and "beta"

  Scenario: A failed scan shows the error but keeps the last good list
    Given the System page lists retained containers "alpha" and "beta"
    And the next retained container scan fails with "docker unavailable"
    When the user loads the System page
    Then the Retained containers section shows the error "docker unavailable"
    And the Retained containers section still lists "alpha" and "beta"

  Scenario: The daemon stops the retained scanner on shutdown
    Given the daemon is running with the web dashboard and a scan in progress
    When the daemon shuts down
    Then the web handler has been closed and no scan is left running
