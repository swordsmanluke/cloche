Feature: Trends page shows step performance, tokens by agent, engine capacity and host health
  Below the KPI cards and the pass rate chart, the Trends page answers "which
  step got slower, what does each agent cost, is the engine or the work the
  bottleneck, and is the machine healthy?".

  # L1: sample data and empty states. L2: real step and agent numbers, and the
  # capacity and host cards drawn from a stand-in history. L3: the daemon
  # records that history and the thresholds become configurable.

  Scenario: Step performance and tokens by agent are shown with sample data
    Given the web dashboard has no run history
    When the user opens the Trends page
    Then the page shows a "Sample data" pill
    And the step performance table has columns for step, median time, sparkline, change, failure rate and tokens
    And the step performance table lists the steps "implement", "test", "fix", "review" and "finalize"
    And a step is marked as a warning with "+38% slower"
    And the tokens by agent legend shows "claude · 86k now" drawn in "#338ced"
    And the tokens by agent legend shows "codex · 73k now" drawn in "#e76624"
    And every sparkline and the tokens by agent chart is an image with a text label stating the fact

  Scenario: Engine capacity and host cards are shown with sample data
    Given the web dashboard has no run history
    When the user opens the Trends page
    Then these cards each show their sample reading, a chart with a dotted threshold line and a text label stating the fact:
      | card            | reading                                |
      | Slots busy      | 4.2 of 5, at the limit 61% of the time |
      | Queue depth     | 3, average 0.8                         |
      | Wait for a slot | 2m 10s, longest 14m                    |
      | Disk used       | 91%                                    |
      | CPU             | 34%                                    |
      | Memory used     | 61%                                    |
      | Load            | 2.4                                    |
    And each engine capacity card carries a one-line note explaining what it measures

  Scenario: The lower sections follow the picked period
    Given the web dashboard has no run history
    When the user opens the Trends page
    And the user picks the workflow "develop"
    And the user picks the "7 days" period
    Then the step performance section says "develop workflow, last 7 days against the 7 before"
    And no lower section still mentions 30 days

  Scenario: Real runs never sit beside example numbers
    Given the project has finished runs that recorded no steps
    When the user opens the Trends page
    Then the page does not show the "Sample data" pill
    And the step performance, tokens by agent, engine capacity and host sections each say their history is still being collected and offer a next action
    And none of those sections shows a sample number

  Scenario: The lower sections fit a phone screen
    Given the web dashboard has no run history
    When the user opens the Trends page at 375 pixels wide
    Then the page does not scroll horizontally
    And the step performance table scrolls inside its own panel

  Scenario: Step performance compares real step times with the period before
    Given the "develop" workflow has stored step runs with these median times:
      | step      | 30 days before | last 30 days |
      | implement | 10m 00s        | 13m 00s      |
      | fix       | 10m 00s        | 11m 00s      |
      | test      | 5m 00s         | 4m 00s       |
      | review    | 2m 00s         | 2m 06s       |
    And 1 in 4 "implement" runs in the last 30 days failed
    And the "release" workflow has stored step runs in the last 30 days
    When the user opens the Trends page
    Then the step performance rows are grouped under "develop" and "release"
    And the step rows read:
      | step      | median time | change          | tone |
      | implement | 13m 00s     | +30% slower     | warn |
      | fix       | 11m 00s     | +10% slower     | warn |
      | test      | 4m 00s      | 20% faster      | ok   |
      | review    | 2m 06s      | no clear change | mute |
    And the "implement" row shows a failure rate of "25%" and the tokens its stored runs used

  Scenario: Pickers narrow the real step and agent numbers
    Given project "alpha" ran the "develop" workflow with agent "claude" 3 days ago
    And project "beta" ran the "release" workflow with agent "codex" 20 days ago
    When the user opens the Trends page
    Then the step performance table and the tokens by agent legend include both projects' work
    When the user picks the "7 days" period
    Then only the work of project "alpha" is in the step performance table and the tokens by agent legend
    When the user picks the "30 days" period
    And the user picks the project "beta"
    Then only the work of project "beta" is in the step performance table and the tokens by agent legend
    When the user picks all projects and the workflow "develop"
    Then only the work of project "alpha" is in the step performance table and the tokens by agent legend

  Scenario: Every agent gets its own line, including unrecorded ones
    Given 2 tasks passed yesterday, each using these tokens per agent:
      | agent        | tokens |
      | claude       | 40000  |
      | codex        | 20000  |
      | gemini       | 10000  |
      | not recorded | 5000   |
    When the user opens the Trends page
    Then the tokens by agent legend reads "claude · 40k now", "codex · 20k now", "gemini · 10k now" and "unknown · 5k now"
    And each agent's line differs from the others in colour
    And the "gemini" and "unknown" lines also differ in line style

  Scenario: Capacity and host cards draw recorded history
    Given the dashboard's history holds these readings for the last 30 days:
      | project | slots busy of 5 | disk used |
      | alpha   | 2               | 70%       |
      | beta    | 4               | 70%       |
    When the user opens the Trends page
    And the user picks the project "alpha"
    Then the "Slots busy" card shows "2.0 of 5"
    And the "Disk used" card shows "70%"
    When the user picks the project "beta"
    Then the "Slots busy" card shows "4.0 of 5"
    And the "Disk used" card shows "70%"

  Scenario: The daemon records capacity and host history
    Given the daemon has just started collecting history and has no readings yet
    And a run has finished
    When the user opens the Trends page
    Then the engine capacity and host sections say since when history has been collected
    When the daemon has been running for a few minutes
    And the user opens the Trends page
    Then the engine capacity and host cards show readings from this machine

  Scenario: Configured thresholds move the dotted lines
    Given the daemon is configured with these alert thresholds:
      | card            | threshold |
      | Disk used       | 85%       |
      | CPU             | 75%       |
      | Memory used     | 80%       |
      | Wait for a slot | 10m       |
    And the dashboard has recorded capacity and host history
    When the user opens the Trends page
    Then each of those cards draws its dotted line at the configured threshold
