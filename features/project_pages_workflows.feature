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

  Scenario: Each project tab has its own URL, count and current marker
    When the visitor loads the project page URL "/cloche"
    Then the project page tabs are "Tasks, Workflows, Modules", each with a count
    And the project page tab "Tasks" is current and counts the tasks it lists
    When the visitor loads the project page URL "/cloche/workflows"
    Then the project page tab "Workflows" is current and its count equals System's Workflows count for "cloche"
    When the visitor reloads the project page
    Then the project page tab "Workflows" is still current
    When the visitor loads the project page URL "/cloche/modules"
    Then the project page tab "Modules" is current

  Scenario: The loop can be stopped and started from the project header
    Given the project page loop for "cloche" is Running
    When the visitor activates "Stop loop" in the project page header
    Then the project page Loop pill reads "Stopped" and the loop button reads "Start loop"
    When the visitor activates "Start loop" in the project page header
    Then the project page Loop pill reads "Running" and the loop button reads "Stop loop"

  Scenario: Removing a project asks for confirmation first
    When the visitor activates "Remove project" on the project page for "cloche"
    Then a project page confirmation names "cloche"
    When the visitor cancels the project page confirmation
    Then the project "cloche" is still registered
    When the visitor activates "Remove project" on the project page for "cloche"
    And the visitor confirms the project page removal
    Then the project "cloche" is no longer registered

  Scenario: The Tasks tab keeps its content and drops the retired console controls
    When the visitor loads the project page URL "/cloche"
    Then the project page Tasks tab lists the project's tasks with its footer
    And each project page task still opens at "/cloche/{task id}"
    And the project page offers no project switcher, Tools menu, Requirements, Containers or Ledger view
    And the project page shows no slots, queue or burn readout
    And pressing "w", "i" or "l" on the project page opens no other view

  Scenario: Browsing workflows by kind and opening a workflow's source
    When the visitor loads the project page URL "/cloche/workflows"
    Then the project page workflow toggle offers "Container, Host, Modules"
    And the project page workflow tabs are "develop, vertical, document, check-main-suite"
    And the project page shows the path ".cloche/develop.cloche" followed by "@" and a revision
    When the visitor activates "View source" on the project page
    Then the project page source viewer shows the develop workflow file with line numbers
    When the visitor chooses "Host" on the project page workflow toggle
    Then the project page workflow tabs are "main"
    When the visitor chooses "Modules" on the project page workflow toggle
    Then the project page workflow tabs include "ask"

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

  Scenario: The Workflows tab reflects the project's files and git history
    Given the "implement" prompt of "cloche" was changed and committed
    When the visitor loads the project page URL "/cloche/workflows"
    Then the project page is not marked "Sample data"
    And the project page graph matches the steps and wires in "cloche"'s develop workflow file
    And the project page shows the commit that last changed the develop workflow file
    And the project page step "implement" shows the committed prompt text, its new revision and the date of that commit
    And the project page "Results by revision" link opens Trends for project "cloche" and workflow "develop"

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

  Scenario: The source viewer never shows files from outside the project
    Given the "implement" prompt file of "cloche" is a symlink to a file outside the project
    When the visitor views the "develop" workflow graph on the project page
    And the visitor clicks the project page step "implement"
    Then the project page step panel refuses to show the file
    And the outside file's contents appear nowhere on the project page
