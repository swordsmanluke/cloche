Feature: Deflaked background-child cancel test
  The test TestGenericAdapter_CancelKillsBackgroundChild must not depend on a
  fixed delay before it reads the child's pid file.

  Scenario: The test passes on twenty consecutive runs
    When the maintainer runs the CancelKillsBackgroundChild test 20 times
    Then every run passes

  Scenario: The test waits for the pid file before cancelling
    Given the shell is slow to write the pid file
    When the maintainer runs the CancelKillsBackgroundChild test
    Then the test still passes because it waited for the pid file before cancelling

  Scenario: The test source waits with require.Eventually instead of a fixed sleep
    When the maintainer reads the CancelKillsBackgroundChild test source
    Then it polls for the pid file with require.Eventually before cancelling
    And it no longer cancels after a fixed 500ms delay

  Scenario: Cancelling still kills the background child
    Given the pid file has been written
    When the step is cancelled
    Then the background child process is no longer running
