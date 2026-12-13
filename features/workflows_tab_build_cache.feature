Feature: Workflows tab caches the built view and shows a building state
  Opening a project's Workflows tab is slow every time. Only the first load
  of a given set of workflow files should pay for the build; the page itself
  appears at once with a "Building workflows..." spinner while that build runs.

  Scenario: First load shows a Building workflows spinner at once
    Given a project whose workflow view has never been built
    When the user opens the project's Workflows tab
    Then the page responds before the build finishes
    And the page shows a spinner with the message "Building workflows..."

  Scenario: The built workflows replace the spinner when the build finishes
    Given a project whose workflow view has never been built
    And the user has opened the project's Workflows tab
    When the build finishes
    Then the "Building workflows..." spinner is gone
    And the tab shows the project's workflows and their graphs

  Scenario: Second load with unchanged files reuses the cache
    Given a project whose workflow view has been built once
    When the user opens the project's Workflows tab again
    Then the workflows are shown without the "Building workflows..." spinner
    And the workflow files are not built a second time

  Scenario: A failed build shows an error rather than a stuck spinner
    Given a project whose workflow view build fails
    When the user opens the project's Workflows tab and the build finishes
    Then the "Building workflows..." spinner is gone
    And the tab names the problem instead of the workflows
