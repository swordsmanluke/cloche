Feature: Unit tests for the web handler's run helpers
  The helpers left in handler_task_stack.go are covered by direct,
  behaviour-level tests in internal/adapters/web.

  Scenario: Second attempt of a task is numbered 2
    Given a task with two attempts and a run belonging to the second
    When the helper tests for attempt numbering run
    Then the run is reported as attempt 2 and the first attempt's run as attempt 1

  Scenario: Run without a task record is attempt 1
    Given an ad-hoc run with no task record
    When the helper tests for attempt numbering run
    Then the attempt number is 1, also when the run's attempt is not in the task

  Scenario: Task title wins over the run's own title
    Given a task with a title and a run carrying a different task title
    When the helper tests for display titles run
    Then the displayed title is the task's title

  Scenario: Ad-hoc run shows the title stored on the run
    Given a run with no task record and a stored task title
    When the helper tests for display titles run
    Then the displayed title is the run's stored title, and empty when none is stored

  Scenario: Multi-repo run is attributed to all its repositories
    Given a run attributed to several repositories
    When the helper tests for repository attribution run
    Then all the repositories are listed in order, ahead of the single repository field

  Scenario: Legacy run with only a single repository is attributed to it
    Given a legacy run that has only the single repository field set
    When the helper tests for repository attribution run
    Then exactly that repository is listed

  Scenario: Unattributed run belongs to no repository
    Given a run with no repository attribution
    When the helper tests for repository attribution run
    Then no repositories are listed, and looking up an unknown or empty run ID also gives none and is cached

  Scenario: Run start time is the run's own start, else its attempt's start
    Given runs with and without their own start time and a task whose attempt has one
    When the helper tests for start time selection run
    Then the run's own start time wins, then the attempt's, otherwise the zero time

  Scenario: Current step start is the latest step that has not completed
    Given a run whose captures include completed and still-running steps
    When the helper tests for the current step start run
    Then the latest start of a still-running step is returned, and zero when none is running or captures fail
