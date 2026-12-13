Feature: The project Tasks tab shows titles for queued tasks
  Queued tasks on the project Tasks tab are listed with their task title, the
  same way the Running and Recent rows show it, and the title links to the Task page.

  Scenario: A queued task is listed with its title
    Given a project with a queued task titled "Add retry to the uploader" and nothing running
    When the user opens the project Tasks tab
    Then the queued row shows the text "Add retry to the uploader"

  Scenario: The queued title links to the Task page
    Given a project with a queued task "demo-42" titled "Add retry to the uploader"
    When the user opens the project Tasks tab
    Then the queued row's title links to "/demo/tasks/demo-42"

  Scenario: The queued row shows the title like the Running rows do
    Given a project with a running task "demo-7" titled "Fix flaky login test"
    And the project has a queued task "demo-42" titled "Add retry to the uploader"
    When the user opens the project Tasks tab
    Then the queued title uses the same title style as the running task's title
    And the queued row still shows the task id "demo-42" beside the title

  Scenario: Several queued tasks each show their own title
    Given a project with queued tasks titled "Add retry to the uploader" and "Rename the config flag"
    When the user opens the project Tasks tab
    Then each queued row shows its own title linking to its own Task page

  Scenario: A queued title is escaped
    Given a project with a queued task titled "Handle <b>bold</b> & quotes"
    When the user opens the project Tasks tab
    Then the page shows the title as text with no bold markup injected

  Scenario: Cancel and the tab count for queued tasks keep working
    Given a project with a queued task titled "Add retry to the uploader" and nothing running
    When the user opens the project Tasks tab
    Then the queued row still has a Cancel button for that task
    And the Tasks tab count includes the queued task

  Scenario: The dashboard documentation describes queued titles
    Given the tracked file "docs/web-dashboard.md"
    Then it says queued rows on the Tasks tab show the task title linking to the Task page
