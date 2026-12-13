Feature: Project pages with a Workflows graph and step inspector
  As an operator I pick a project and see what it owns: its tasks, and its
  workflows with what each step runs.

  Background:
    Given a project page daemon with a project "cloche" that has a loop, tasks and these workflows:
      | kind      | workflow         |
      | Container | develop          |
      | Container | vertical         |
      | Container | document         |
      | Container | check-main-suite |
      | Host      | main             |
    And the project page daemon has an available module "saga" providing the workflow "ask"

  # --- L1: project pages and Workflows tab ---

  Scenario: A project opens from System, Status and a breadcrumb with its header
    When the visitor follows the project name "cloche" in the System page's Projects table
    Then the project page for "cloche" shows the breadcrumb "System / cloche" and the title "cloche"
    And the project page header shows the Loop pill, the loop button and the project directory
    And the project page has no project picker
    When the visitor follows the project name "cloche" on the Status page
    Then the project page for "cloche" is shown
    When the visitor follows the "cloche" breadcrumb from one of its task pages
    Then the project page for "cloche" is shown

  Scenario: The Tasks tab keeps its content and drops the retired console controls
    When the visitor loads the project page URL "/cloche"
    Then the project page Tasks tab lists the project's tasks with its footer
    And each project page task still opens at "/cloche/{task id}"
    And the project page offers no project switcher, Tools menu, Requirements, Containers or Ledger view
    And the project page shows no slots, queue or burn readout
    And pressing "w", "i" or "l" on the project page opens no other view

  Scenario: The workflow graph is readable without relying on colour or width
    When the visitor views the "develop" workflow graph on the project page
    Then the project page graph shows the steps "implement, verify-changes, test, review, update-docs, fix, done, abort"
    And prompt steps and script steps are coloured differently, with a legend naming "prompt step" and "script step"
    And the project page wire from "implement" to "verify-changes" is labelled "success"
    And every project page wire has a text alternative naming its source, result and target
    And at widths 375 and 1440 pixels the graph scrolls inside its panel and the project page does not overflow

  Scenario: Selecting a step by mouse or keyboard shows what it runs
    When the visitor views the "develop" workflow graph on the project page
    And the visitor clicks the project page step "implement"
    Then the project page step panel shows "implement" as a prompt step with results "success -> verify-changes, fail -> abort" and timeout "90m"
    And the project page step panel shows the prompt file ".cloche/prompts/implement.md" with its revision
    And the project page step panel shows the prompt source with line numbers
    And the project page step panel links "Results by revision" to Trends
    When the visitor selects the project page step "test" with the keyboard
    Then the project page step panel shows "test" as a script step with the script it runs

  # --- L2: real workflow data ---

  Scenario: A project without workflows says so and offers a next action
    Given a project page project "empty" with no .cloche directory
    When the visitor loads the project page URL "/empty/workflows"
    Then the project page says no workflows were found and offers a next action

  Scenario: A broken workflow file or missing prompt file is explained
    Given the "document" workflow file of "cloche" cannot be parsed
    And the "implement" prompt file of "cloche" is missing
    When the visitor views the "document" workflow graph on the project page
    Then the project page says the document workflow file could not be read and offers a next action
    When the visitor views the "develop" workflow graph on the project page
    And the visitor clicks the project page step "implement"
    Then the project page step panel says the prompt file is missing and offers a next action
