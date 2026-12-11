Feature: the help channel is removed
  Question asking lives in ask steps. clo ask, the ask_user MCP tool, cloche
  threads, the dashboard thread panel, Slack delivery and parking a run on a
  thread are gone. Daily-budget parking and cloche resume stay.

  Scenario: clo ask is an unknown command
    When the help removal user runs "clo ask"
    Then the help removal command fails with an unknown command error

  Scenario: cloche threads is an unknown command and is not listed
    When the help removal user runs "cloche threads"
    Then the help removal command fails with an unknown command error
    And the help removal usage output does not list "threads"

  Scenario: no container gets the ask_user MCP tool
    Given a project with an agent step
    When the step's container is started
    Then the container's MCP tools do not include "ask_user"

  Scenario: the dashboard has no thread panel
    Given the dashboard is serving a project with a run
    When a client opens the run page and requests the thread routes
    Then the page has no thread panel
    And the thread routes return 404

  Scenario: a leftover [help] section draws a warning and the daemon starts
    Given a config file with a [help] section
    When the daemon starts
    Then the daemon is running
    And the log contains a warning that [help] is no longer supported

  Scenario: a run parked on a thread at upgrade is failed with an ask-step message
    Given a store with a run parked on a thread
    When the daemon starts
    Then the run is failed
    And the failure message says to use an ask step

  Scenario: stored threads are left in the database unread
    Given a store with a run parked on a thread
    When the daemon starts
    Then the stored thread rows are unchanged
    And the thread rows are not offered by any command or page

  Scenario: daily-budget parking still works
    Given a project whose daily budget is exhausted
    When a help removal run starts
    Then the run parks for the daily budget

  Scenario: cloche resume still resumes a parked run
    Given a run parked for the daily budget
    When the user runs "cloche resume" for that run
    Then the run continues

  Scenario: tracked sources and docs no longer mention the removed commands
    When the tracked files are searched for the removed help channel
    Then no tracked file other than changelogs and design plans mentions "ask_user", "clo ask" or "cloche threads"
