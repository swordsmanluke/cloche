Feature: Task page
  The Task page shows one task's status, history and related work, and lets
  the operator act on it (Run once, Release claim, Close in tracker).

  # L1 renders the page from fixture data; L2 replaces the fixtures with real
  # data and makes the actions work.

  Scenario: Task page shows every section
    Given the task page for task "demo-1" in project "cloche" is open
    Then the breadcrumb reads "Status / cloche / demo-1"
    And the page shows the task title
    And the page shows the actions "Run once", "Release claim" and "Close in tracker"
    And the page shows the sections "Description", "Attempts", "Related tasks" and "History"

  Scenario: Facts row summarises the task
    Given the task page for task "demo-1" in project "cloche" is open
    Then the facts row shows task id, project, tracker state with a link, workflow, first picked up and totals

  Scenario: Banner explains a task that needs the operator
    Given task "demo-1" failed 3 times at "develop > test" and cloche still holds the claim
    When the operator opens the task page
    Then the banner shows the "Needs you" pill
    And the banner says it failed 3 times at "develop > test" and cloche still holds the claim

  Scenario Outline: Banner reflects the task's current state
    Given task "demo-1" is <state>
    When the operator opens the task page
    Then the banner shows the "<pill>" pill

    Examples:
      | state                   | pill      |
      | currently running       | Running   |
      | queued behind others    | Waiting   |
      | closed after a pass     | Done      |

  Scenario: Attempts link to their Run pages
    Given task "demo-1" has 3 attempts
    When the operator opens the task page
    Then the Attempts table has 3 rows each showing outcome, duration and tokens
    And each attempt row links to its Run page
    And a "Compare attempts" link is shown

  Scenario: Related tasks are grouped with state pills
    Given task "demo-1" has a parent, blocks another task and has sibling tasks
    When the operator opens the task page
    Then Related tasks are grouped under "Parent", "Blocks" and "Same parent"
    And each related task shows its id, title and a state pill

  Scenario: Failures stand out in History
    Given task "demo-1" has a failed attempt in its history
    When the operator opens the task page
    Then History lists events newest first with timestamps
    And failure events are shown in the failure colour

  Scenario: Task with no relatives and no history
    Given task "demo-2" has no related tasks and no history events
    When the operator opens the task page
    Then Related tasks and History each show an empty-state message
    And the page still renders every other section

  Scenario: Page fits a phone screen
    Given the task page for task "demo-1" in project "cloche" is open
    When the viewport is 375 pixels wide
    Then the page does not scroll horizontally
    And every action is at least 44 pixels tall

  Scenario: Release claim asks for confirmation
    Given task "demo-1" is held by cloche
    When the operator chooses "Release claim" and confirms
    Then the claim is released and the page shows the updated state

  Scenario: Unknown task gives a not-found page
    When the operator opens the task page for task "no-such-task"
    Then the response is a 404 page that links back to Status
