Feature: Live refresh keeps in-flight buttons disabled and rows distinct
  The Status page and the project Tasks tab refresh themselves every 3 seconds
  by morphing the page to the server's HTML. The morph must not undo a button
  the page disabled while a request is in flight, and must not confuse rows
  that look alike.

  Scenario: A Cancel button stays disabled across a live refresh while its request is in flight
    Given a Running row with a Cancel button the user has just clicked
    When the live refresh applies server HTML in which the button has no disabled attribute
    Then the Cancel button is still disabled

  Scenario: A Needs-attention action button stays disabled across a live refresh while its request is in flight
    Given a Needs-attention row whose action button the user has just clicked
    When the live refresh applies server HTML in which the button has no disabled attribute
    Then the action button is still disabled

  Scenario: Buttons the page did not disable still follow the server HTML
    Given a Running row with a Cancel button that was not clicked
    When the live refresh applies server HTML in which the button is disabled
    Then the Cancel button is disabled

  Scenario: Running rows without a task id keep their own data across a refresh
    Given two Running rows without a task id that have different run ids
    When the live refresh applies server HTML with new step text for each row
    Then each row shows its own new step text
    And no row is duplicated or lost

  Scenario: Rows sharing a task link or attention kind and title are not mixed up
    Given two rows that link to the same task and two attention items with the same kind and title
    When the live refresh applies server HTML that changes each row separately
    Then every row is updated with its own data and none is orphaned

  Scenario: Rows with an empty or duplicated key are matched by position
    Given several rows whose keys are empty or identical
    When the live refresh applies server HTML with the same rows in the same order
    Then each row is matched to the row at the same position

  Scenario: Rows that share a task link in the task list are keyed uniquely
    Given the task list has two rows with the same task link
    When the live refresh applies server HTML that changes only the second row
    Then only the second row changes
