Feature: Project Tasks tab layout is responsive
  The project Tasks tab must stay usable on phones and desktops in every state,
  and is covered by an automated browser layout test.

  Scenario: Layout test file exists alongside the other web layout tests
    Given the web adapter layout tests
    Then a project Tasks layout test exists next to the redesign layout test

  Scenario Outline: Tasks tab has no horizontal page overflow
    Given the project Tasks tab is shown in the "<state>" state
    When the viewport is <width> pixels wide
    Then the page does not scroll horizontally

    Examples:
      | state         | width |
      | ready         | 375   |
      | ready         | 1440  |
      | loading       | 375   |
      | loading       | 1440  |
      | empty         | 375   |
      | empty         | 1440  |
      | running-empty | 375   |
      | running-empty | 1440  |
      | error         | 375   |
      | error         | 1440  |

  Scenario: Interactive controls on the Tasks tab are at least 44px tall
    Given the project Tasks tab is shown in the "ready" state
    When the viewport is 375 pixels wide
    Then every interactive control is at least 44 pixels tall and wide

  Scenario: Layout test runs in a real browser when one is available
    Given the layout test is run without a browser installed
    Then it skips cleanly instead of failing
