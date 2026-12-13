Feature: Running table Elapsed counts from the attempt start, not the run start
  An attempt can contain several runs. Elapsed in the Running table is the
  total time of the task's current attempt, so it must use the attempt's start
  time and fall back to the run's start only when the attempt is unknown.

  Scenario: Elapsed uses the attempt that the running run belongs to
    Given a project with a task with an older attempt from 1 hour ago and a current attempt from 10 minutes ago
    And the running run belongs to the current attempt and started 1 minute ago
    When the user opens the project Tasks tab
    Then the task's Elapsed cell shows about 10 minutes
