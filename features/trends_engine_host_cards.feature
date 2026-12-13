Feature: Trends overview shows engine capacity and host health as cards
  Under the Engine and Host headings the Trends overview has one card each for
  engine capacity, disk, CPU, memory and load, each with a chart and a text
  label. The detail pages that break them down come with later tasks.

  # L1: sample data and empty states. L2: the cards drawn from a stand-in
  # history. L3: the daemon records that history and the thresholds become
  # configurable.

  Scenario: Engine capacity and host cards are shown with sample data
    Given the web dashboard has no run history
    When the user opens the Trends page
    Then these cards each show their sample reading, a chart with a dotted threshold line and a text label stating the fact:
      | card            | reading        |
      | Engine capacity | 4.2 of 5 slots |
      | Disk used       | 91%            |
      | CPU             | 34%            |
      | Memory used     | 61%            |
      | Load average    | 2.4            |

  Scenario: Real runs never sit beside example numbers
    Given the project has finished runs that recorded no steps
    When the user opens the Trends page
    Then the page does not show the "Sample data" pill
    And the engine capacity and host cards each say their history is still being collected and offer a next action
    And none of those cards shows a sample number

  Scenario: The cards fit a phone screen
    Given the web dashboard has no run history
    When the user opens the Trends page at 375 pixels wide
    Then the page does not scroll horizontally

  Scenario: Capacity and host cards draw recorded history
    Given the dashboard's history holds these readings for the last 30 days:
      | project | slots busy of 5 | disk used |
      | alpha   | 2               | 70%       |
      | beta    | 4               | 70%       |
    When the user opens the Trends page
    And the user picks the project "alpha"
    Then the "Engine capacity" card shows "2.0 of 5"
    And the "Disk used" card shows "70%"
    When the user picks the project "beta"
    Then the "Engine capacity" card shows "4.0 of 5"
    And the "Disk used" card shows "70%"

  Scenario: The daemon records capacity and host history
    Given the daemon has just started collecting history and has no readings yet
    And a run has finished
    When the user opens the Trends page
    Then the engine capacity and host cards say since when history has been collected
    When the daemon has been running for a few minutes
    And the user opens the Trends page
    Then the engine capacity and host cards show readings from this machine

  Scenario: Configured thresholds move the dotted lines
    Given the daemon is configured with these alert thresholds:
      | card        | threshold |
      | Disk used   | 85%       |
      | CPU         | 75%       |
      | Memory used | 80%       |
    And the dashboard has recorded capacity and host history
    When the user opens the Trends page
    Then each of those cards draws its dotted line at the configured threshold
