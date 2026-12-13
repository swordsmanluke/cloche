Feature: Status page "Needs attention" panel
  As an operator I want the Status page to list everything that needs me,
  with the actions that fit each item, so I can act without hunting.

  Scenario Outline: Each kind offers the actions that fit it
    Given the Status page has a "<kind>" attention item
    When the operator opens the Status page
    Then that row shows the pill "<pill>"
    And that row offers exactly the actions "<actions>"

    Examples:
      | kind           | pill             | actions                                   |
      | system         | System           | Review containers                         |
      | failed-repeat  | Failed 3 times   | Compare attempts, Run once, Release claim |
      | waiting        | Waiting for you  | Cancel run                                |
      | repeat-failure | Repeat failure   | Open latest, Mute                         |

  Scenario: The panel is usable from 375px to 1440px
    Given the Status page has attention items of every kind
    When the operator views the Status page at 375px and at 1440px wide
    Then the page does not scroll horizontally
    And every action control is at least 44px tall and shows a focus ring when focused
