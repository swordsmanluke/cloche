Feature: Tasks tab queued rows link straight to the Task page
  On a project's Tasks tab, Queued rows link their title and id to
  /{project}/tasks/{task}, like Running rows and docs/web-dashboard.md say,
  not to /{project}/{task}, which only redirects. A Running row with no task
  id is not a link.

  Scenario: A queued row title links to its Task page
    Given tqlink: project "alpha" has a queued task "alpha-7" titled "Add export"
    When tqlink: the user opens the "alpha" Tasks tab
    Then tqlink: the Queued row titled "Add export" links to "/alpha/tasks/alpha-7"

  Scenario: A queued row id links to its Task page
    Given tqlink: project "alpha" has a queued task "alpha-7" titled "Add export"
    When tqlink: the user opens the "alpha" Tasks tab
    Then tqlink: the Queued row id "alpha-7" links to "/alpha/tasks/alpha-7"

  Scenario: A queued row without a title still links its id to the Task page
    Given tqlink: project "alpha" has a queued task "alpha-8" with no title
    When tqlink: the user opens the "alpha" Tasks tab
    Then tqlink: the Queued row id "alpha-8" links to "/alpha/tasks/alpha-8"

  Scenario: No Tasks tab link points at the redirect-only path
    Given tqlink: project "alpha" has a queued task "alpha-7" titled "Add export"
    When tqlink: the user opens the "alpha" Tasks tab
    Then tqlink: no Queued row link goes to "/alpha/alpha-7"

  Scenario: A Running row with a task keeps linking to its Task page
    Given tqlink: project "alpha" has a running task "alpha-1" titled "Fix login"
    When tqlink: the user opens the "alpha" Tasks tab
    Then tqlink: the Running row titled "Fix login" links to "/alpha/tasks/alpha-1"

  Scenario: A Running row with no task id is not a link
    Given tqlink: project "alpha" has a running run with no task id titled "Ad hoc run"
    When tqlink: the user opens the "alpha" Tasks tab
    Then tqlink: the Running row titled "Ad hoc run" is not a link
    And tqlink: the Running row titled "Ad hoc run" has no link to a "/tasks/" page
