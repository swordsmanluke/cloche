Feature: System page loads Retained containers in the background
  As an operator
  I want the System page to render without waiting for the Docker scan
  So that the page opens quickly even when listing retained containers is slow

  Scenario: The System page renders while the retained container scan is still running
    Given the retained container scan takes several seconds to finish
    When the user loads the System page
    Then the System page is served without waiting for the scan
    And the Retained containers section shows a "Loading..." spinner

  Scenario: Retained containers appear once the background scan has finished
    Given the background scan has found two retained containers
    When the user loads the System page
    Then the Retained containers section lists both containers
    And the Retained containers section shows no "Loading..." spinner

  Scenario: A finished scan with no containers shows the empty state instead of the spinner
    Given the background scan has finished and found no retained containers
    When the user loads the System page
    Then the Retained containers section shows its empty state
    And the Retained containers section shows no "Loading..." spinner

  Scenario: The page keeps showing the latest scan result while a new scan runs
    Given the background scan has found two retained containers
    And a new retained container scan is running slowly
    When the user loads the System page
    Then the Retained containers section lists both containers
    And the System page is served without waiting for the scan

  Scenario: Opening the System page does not start a Docker scan while rendering
    Given the background scan has not reported yet
    When the user loads the System page
    Then rendering the page made no Docker scan of its own

  Scenario: The web dashboard documentation describes the background loading
    When the user reads the System page section of docs/web-dashboard.md
    Then it says retained containers load in the background with a "Loading..." spinner
