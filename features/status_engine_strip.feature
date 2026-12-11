Feature: Status page engine strip
  The Status page opens with one line of link widgets summarising the engine:
  warnings, project loops, slots, token burn, today's runs, host load and the
  daemon version. Every widget states its whole fact in an accessible label.

  # L1 renders the strip from sample data; L2 feeds it from the real daemon.

  Scenario: The strip shows every widget in one line
    Given the engine strip sample state of 1 warning, 4 of 5 loops running, 5 of 5 slots busy with 1 queued, 118.8k tokens an hour, 6 of 8 runs passed today and Disk at 91%
    When the user opens the Status page
    Then the engine strip shows widgets for warnings, Loops, Slots, Burn, Today, Disk, CPU, Mem and the daemon version
    And every widget in the engine strip is a link

  Scenario: Each widget has a label that states the whole fact
    Given the engine strip sample state of 1 warning, 4 of 5 loops running, 5 of 5 slots busy with 1 queued, 118.8k tokens an hour, 6 of 8 runs passed today and Disk at 91%
    When the user opens the Status page
    Then the "Loops" widget label says "4 of 5 loops running"
    And the "Slots" widget label says "5 of 5 slots busy, 1 queued"
    And the "Today" widget label says "6 of 8 runs passed"
    And the "Disk" widget label says "Disk 91% used, above the alert threshold"

  Scenario: Burn and Today link to Trends
    Given the engine strip sample state of 1 warning, 4 of 5 loops running, 5 of 5 slots busy with 1 queued, 118.8k tokens an hour, 6 of 8 runs passed today and Disk at 91%
    When the user opens the Status page
    Then the "Burn" widget links to the Trends page
    And the "Today" widget links to the Trends page

  Scenario: Disk turns to the warning colour above its alert threshold
    Given the host Disk usage is 91% and the alert threshold is 90%
    When the user opens the Status page
    Then the Disk widget is shown in the warning colour
    But the CPU and Mem widgets are not

  Scenario: Disk at or below the threshold is not flagged
    Given the host Disk usage is 60% and the alert threshold is 90%
    When the user opens the Status page
    Then the Disk widget is not shown in the warning colour
    And the "Disk" widget label says "Disk 60% used"

  Scenario: The strip is reachable by keyboard
    Given the engine strip sample state of 1 warning, 4 of 5 loops running, 5 of 5 slots busy with 1 queued, 118.8k tokens an hour, 6 of 8 runs passed today and Disk at 91%
    When the user tabs through the Status page
    Then each engine strip widget takes focus in turn with a visible focus ring

  Scenario: The strip fits the page at phone and desktop widths
    Given the engine strip sample state of 1 warning, 4 of 5 loops running, 5 of 5 slots busy with 1 queued, 118.8k tokens an hour, 6 of 8 runs passed today and Disk at 91%
    When the user views the Status page at 375px and at 1440px wide
    Then the page has no horizontal overflow at either width

  Scenario: A live daemon's numbers match what cloche reports
    Given a running daemon with 3 project loops running, 1 stopped, and 2 of 5 slots busy
    And 2 runs passed and 1 failed today
    When the user opens the Status page
    Then the Loops widget reads "3/4" and the Slots widget reads "2/5"
    And the Today widget reads "2/3"
    And the counts agree with "cloche list"

  Scenario: A quiet engine renders a calm zero state
    Given a daemon with no runs today, no project loops and no warnings
    When the user opens the Status page
    Then the strip shows no warnings, 0 loops, 0 of 5 slots busy and 0 runs today
    And no widget shows sample values or broken markup

  Scenario: The Project picker narrows Loops, Slots and Today
    Given a daemon running projects "cloche" and "weave" with runs in each
    When the user picks the project "weave" in the Status page header
    Then the Loops, Slots and Today widgets count only "weave"

  Scenario: The Group-by picker regroups the page and is remembered in the URL
    Given a daemon running projects "cloche" and "weave" with runs in each
    When the user picks a Group-by option in the Status page header
    Then the Status page groups its lists by that option
    And the address contains the chosen Project and Group-by values
