Feature: The dashboard stylesheet no longer carries the old console's styles
  As a maintainer I want the leftover console rules, density tokens and log-line
  styles gone from the dashboard stylesheet, while every page still looks the same.

  Scenario: No console rules remain in the stylesheet
    Given the dashboard stylesheet as tracked in the repository
    Then the stylesheet contains no rule whose selector starts with ".console-"

  Scenario: Density tokens used only by the console are gone
    Given the dashboard stylesheet as tracked in the repository
    Then the stylesheet defines no density tokens
    And the stylesheet has no rule for the density toggle, detail pane, ticker or footer

  Scenario: Log-line styles used by the Task and Run pages are kept
    Given the dashboard stylesheet as tracked in the repository
    When the log-line styles are looked up in the dashboard pages and scripts
    Then every log-line style still present in the stylesheet is used by the Task or Run page
    And no log-line style is left that no page uses

  Scenario: Task and Run pages still show their log lines styled
    Given a css-sweep dashboard with a project "cloche" with a run that has log output
    When the operator opens the css-sweep Task page and Run page
    Then the log lines are styled as they were before the sweep

  Scenario Outline: Every dashboard page keeps its look in both colour schemes
    Given a css-sweep dashboard with a project "cloche" with tasks, runs, workflows and modules
    When the operator views each css-sweep page in the <theme> colour scheme
    Then every visible element is styled as it was before the sweep

    Examples:
      | theme |
      | light |
      | dark  |

  Scenario: The removed-selectors list names every removed rule and nothing still present
    Given the dashboard stylesheet as tracked in the repository
    And the tracked removed-selectors list "features/testdata/console_removal_removed_selectors.txt"
    Then every selector in the list is absent from the stylesheet
    And the list includes the ".console-" selectors removed by this sweep

  Scenario: Every remaining stylesheet rule is used by some page
    Given the dashboard stylesheet as tracked in the repository
    Then no rule's class selector is unused by tracked dashboard pages and scripts
