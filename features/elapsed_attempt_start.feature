Feature: Running table Elapsed counts from the attempt start, not the run start
  An attempt can contain several runs. Elapsed in the Running table is the
  total time of the task's current attempt, so it must use the attempt's start
  time and fall back to the run's start only when the attempt is unknown.

  Scenario: Elapsed shows the attempt's age when the attempt started before its run
    Given a project with a task whose attempt started 10 minutes ago and whose run started 1 minute ago
    When the user opens the project Tasks tab
    Then the task's Elapsed cell shows about 10 minutes

  Scenario: The Status page also shows the attempt's age
    Given a project with a task whose attempt started 10 minutes ago and whose run started 1 minute ago
    When the user opens the Status page
    Then the task's Elapsed cell shows about 10 minutes

  Scenario: Elapsed uses the attempt that the running run belongs to
    Given a project with a task with an older attempt from 1 hour ago and a current attempt from 10 minutes ago
    And the running run belongs to the current attempt and started 1 minute ago
    When the user opens the project Tasks tab
    Then the task's Elapsed cell shows about 10 minutes

  Scenario: Elapsed falls back to the run start when the attempt is not found
    Given a project with a running run whose attempt matches no attempt of the task
    And the run started 4 minutes ago
    When the user opens the project Tasks tab
    Then the task's Elapsed cell shows about 4 minutes

  Scenario: Elapsed is unchanged when the attempt and run started together
    Given a project with a task whose attempt and run both started 3 minutes ago
    When the user opens the project Tasks tab
    Then the task's Elapsed cell shows about 3 minutes
