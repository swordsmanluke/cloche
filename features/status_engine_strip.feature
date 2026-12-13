Feature: Status page engine strip
  The Status page opens with one line of link widgets summarising the engine:
  warnings, project loops, slots, token burn, today's runs, host load and the
  daemon version. Every widget states its whole fact in an accessible label.

  # L1 renders the strip from sample data; L2 feeds it from the real daemon.

  Scenario: Burn and Today link to Trends
    Given the engine strip sample state of 1 warning, 4 of 5 loops running, 5 of 5 slots busy with 1 queued, 118.8k tokens an hour, 6 of 8 runs passed today and Disk at 91%
    When the user opens the Status page
    Then the "Burn" widget links to the Trends page
    And the "Today" widget links to the Trends page
