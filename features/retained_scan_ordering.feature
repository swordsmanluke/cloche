Feature: Retained container scans never bring back deleted containers
  As an operator
  I want the System page's Retained containers list to stay correct around deletes and scan failures
  So that a deleted container does not reappear and a failed scan does not blank the list

  Scenario: The daemon stops the retained scanner on shutdown
    Given the daemon is running with the web dashboard and a scan in progress
    When the daemon shuts down
    Then the web handler has been closed and no scan is left running
