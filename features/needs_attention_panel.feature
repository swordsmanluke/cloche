Feature: Status page "Needs attention" panel
  As an operator I want the Status page to list everything that needs me,
  with the actions that fit each item, so I can act without hunting.

  Scenario: Items render as rows with kind pill, title, reason and age
    Given the Status page has attention items of every kind
    When the operator opens the Status page
    Then the panel header reads "Needs attention" with the item count
    And each row shows a kind pill, a title, a one-line reason and an age

  Scenario Outline: Each kind offers the actions that fit it
    Given the Status page has a "<kind>" attention item
    When the operator opens the Status page
    Then that row shows the pill "<pill>"
    And that row offers exactly the actions "<actions>"

    Examples:
      | kind           | pill             | actions                                   |
      | system         | System           | Review containers                         |
      | failed-repeat  | Failed 3 times   | Compare attempts, Run once, Release claim |
      | waiting        | Waiting for you  | Reply, Cancel run                         |
      | repeat-failure | Repeat failure   | Open latest, Mute                         |

  Scenario: Row titles link to the Task or Run page
    Given the Status page has a task item and a run item
    When the operator opens the Status page
    Then the task item's title links to its Task page
    And the run item's title links to its Run page

  Scenario: Nothing needs attention
    Given there are no attention items
    When the operator opens the Status page
    Then the panel says nothing needs attention
    And no action buttons are shown in the panel

  Scenario: The panel is usable from 375px to 1440px
    Given the Status page has attention items of every kind
    When the operator views the Status page at 375px and at 1440px wide
    Then the page does not scroll horizontally
    And every action control is at least 44px tall and shows a focus ring when focused

  Scenario: Real attention data from all projects
    Given the daemon reports attention items from two different projects
    When the operator opens the Status page
    Then rows from both projects appear with the correct kinds and ages

  Scenario: Run once starts the task and reflects the result
    Given a "Failed 3 times" item is shown
    When the operator clicks "Run once"
    Then a single run of that task is requested

  Scenario: Release claim and Cancel run act on the item
    Given a "Failed 3 times" item and a "Waiting for you" item are shown
    When the operator clicks "Release claim" on the first and "Cancel run" on the second
    Then the task's claim is released and the run is cancelled

  Scenario: Reply and Mute work from the row
    Given a "Waiting for you" item and a "Repeat failure" item are shown
    When the operator replies to the first and mutes the second
    Then the reply is delivered to the waiting run
    And the muted item no longer appears in the panel

  Scenario: A failing action shows an inline message
    Given a "Failed 3 times" item is shown and the backend answers 501 not available
    When the operator clicks "Run once"
    Then an inline message on that row says the action is not available
    And the row and the rest of the page stay usable

  Scenario: An action with no backend endpoint is disabled with a note
    Given an action has no backend endpoint
    When the operator opens the Status page
    Then that action button is disabled and carries an explanatory note
