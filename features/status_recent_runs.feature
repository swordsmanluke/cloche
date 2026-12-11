Feature: Status page Recent runs table
  The Status page's Recent panel lists finished runs newest first, tells the
  user what finished since their last visit, and lets them narrow to failures
  and page back through history.

  Background:
    Given the console is open on the Status page
    And this browser last visited at 08:14

  Scenario: Recent table shows one row per finished run with all columns
    Given runs have finished, including one that passed on its first attempt
    When the user views the Recent panel
    Then each row shows Task, Workflow, Outcome, Attempts, Duration, Tokens and Finished
    And the Outcome cell has a pill with a note such as "on the retry" or "at develop > test"
    And the Recent panel scrolls sideways inside itself on a 375px screen without the page overflowing

  Scenario: Header counts runs finished and failed since the last visit
    Given 5 runs finished since 08:14 and 2 of them failed
    When the user views the Recent panel
    Then the header reads "5 finished since your last visit at 08:14 · 2 failed"

  Scenario: A divider separates new runs from earlier ones
    Given 5 runs finished since 08:14 and 4 finished before it
    When the user views the Recent panel
    Then a "Before your last visit" row sits after the 5 newer runs and before the 4 older ones
    And the older runs' titles are shown in the secondary text colour

  Scenario: No divider is shown when every run is new
    Given every listed run finished after 08:14
    When the user views the Recent panel
    Then the header counts all listed runs
    And there is no "Before your last visit" row

  Scenario: Viewing the page moves the last-visit time forward
    Given 5 runs finished since 08:14
    When the user views the Recent panel
    And the user reloads the Status page later
    Then the header counts only runs that finished after the previous view

  Scenario: Failed only toggle narrows the table to failed runs
    Given the Recent panel lists passed and failed runs
    When the user presses "Failed only"
    Then only failed runs are listed
    And "Failed only" reports aria-pressed true and "All" reports aria-pressed false

  Scenario: Switching back to All restores every run
    Given the user has pressed "Failed only"
    When the user presses "All"
    Then passed and failed runs are listed again
    And "All" reports aria-pressed true

  Scenario: Load earlier appends older runs and then goes away
    Given there are more finished runs than fit on the first page
    When the user presses "Load earlier"
    Then older runs are appended below the existing rows without duplicates
    And once no older runs remain the "Load earlier" button is hidden

  Scenario: Failed only still pages back through failed runs
    Given there are more failed runs than fit on the first page
    When the user presses "Failed only" and then "Load earlier"
    Then the older failed runs are appended and no passed runs appear

  Scenario: Empty state offers a next action
    Given no runs have finished yet
    When the user views the Recent panel
    Then the panel explains there are no finished runs
    And it offers a next action to start a run

  Scenario: Server error offers a retry
    Given the recent runs cannot be loaded
    When the user views the Recent panel
    Then the panel shows an error message
    And it offers a "Try again" action
