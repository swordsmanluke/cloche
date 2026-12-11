Feature: The old console UI is gone and every page still works
  As an operator I no longer have the old console's Requirements, Ledger and
  per-project Containers views behind the dashboard, and nothing I still use
  has changed.

  # Design: docs/design/web-redesign.md. Rulings: CLOCHE-Q362, CLOCHE-Q363.
  # The Tasks tab at /{project} is kept as it is.

  # --- L1: the dropped views' routes are removed ---

  Scenario: Every dashboard page works after the old views are removed
    Given a swept dashboard with a project "cloche" that has tasks, runs, workflows and modules
    When the operator visits each of these swept dashboard pages:
      | page      |
      | Status    |
      | Trends    |
      | System    |
      | Tasks     |
      | Workflows |
      | Modules   |
      | Task      |
      | Run       |
    Then each swept dashboard page shows its own content with no script errors
    And no swept dashboard page asks the daemon for anything that is not found

  Scenario: The addresses of the dropped views no longer answer
    Given a swept dashboard with a project "cloche" that has intent requirements, run history and a retained container
    When these requests are made to the swept dashboard:
      | method | address                                   |
      | GET    | /api/projects/cloche/ledger               |
      | GET    | /api/projects/cloche/intent/requirements  |
      | GET    | /api/projects/cloche/intent/domains       |
      | GET    | /api/projects/cloche/containers           |
      | DELETE | /api/projects/cloche/containers           |
      | DELETE | /api/containers                           |
    Then every swept dashboard request is answered as not found or not allowed, with no data
    And the swept dashboard's retained container still exists

  Scenario: Retained containers can still be deleted
    Given a swept dashboard with retained containers "cl-one" and "cl-two"
    When the operator deletes "cl-one" from the swept System page
    And a client deletes the container of the run that kept "cl-two" by its run address
    Then the swept dashboard has removed containers "cl-one, cl-two"
    And the swept System page lists no retained containers

  Scenario: Old bookmarks and machine clients keep working
    Given a swept dashboard with a project "cloche" that has tasks, runs, workflows and modules
    Then these old addresses on the swept dashboard still redirect to a page that loads:
      | address                |
      | /projects/cloche       |
      | /projects/cloche/runs  |
      | /runs                  |
      | /runs/{run}            |
      | /tasks/{task}          |
      | /failed-tasks          |
    And the swept dashboard still accepts these machine requests:
      | request     |
      | DRA         |
      | signal      |
      | question    |
      | task create |
      | task update |
      | trigger     |
      | MCP         |

  Scenario: The intent command line is unaffected
    Given a swept project with recorded intent requirements
    When the user runs "cloche intent list" in the swept project
    Then the swept command succeeds and lists the recorded requirements

  Scenario: The documentation no longer offers the dropped views
    Then these tracked documents mention no address of the dropped views:
      | document                 |
      | docs/web-dashboard.md    |
      | docs/intent.md           |
      | docs/design/ui-pages.md  |
    And no tracked document says the dropped views' addresses remain

  # --- L2: dead script, styles, handlers and references are swept ---

  Scenario: The Tasks tab still shows the task stack, task detail and live logs
    Given a swept dashboard with a task "cloche-run1" running and a task "cloche-done1" finished
    When the operator opens the swept Tasks tab and selects "cloche-run1"
    Then the swept task stack groups both tasks by state
    And the swept task detail shows the header, facts and step strip of "cloche-run1"
    When the swept run of "cloche-run1" writes a new log line
    Then the line appears in the swept task's log without a reload
    And the swept Tasks tab has no script errors

  Scenario: Repository sub-tabs still scope the task stack
    Given a swept dashboard project with repositories "api" and "web", each with its own task
    When the operator chooses the swept repository sub-tab "web"
    Then the swept task stack lists only the task of "web"
    When the operator chooses the swept repository sub-tab "all repos"
    Then the swept task stack lists the tasks of "api" and "web"

  Scenario: The activity overlay, help overlay and keyboard shortcuts still work
    Given a swept dashboard with a task "cloche-run1" running and a task "cloche-done1" finished
    When the operator presses "j" and then "Enter" on the swept Tasks tab
    Then a swept task is open in the detail pane
    When the operator presses "a" on the swept Tasks tab
    Then the swept activity overlay lists recent activity with its project and failure filters
    When the operator presses "Escape" on the swept Tasks tab
    And the operator presses "?" on the swept Tasks tab
    Then the swept help overlay lists the keyboard shortcuts
    And the swept help overlay offers no shortcut for a dropped view

  Scenario: The density toggle still works and is remembered
    Given a swept dashboard with a task "cloche-run1" running and a task "cloche-done1" finished
    When the operator switches the swept Tasks tab to "Compact" density
    And the operator reloads the swept Tasks tab
    Then the swept Tasks tab is in "Compact" density
    When the operator presses "d" on the swept Tasks tab
    Then the swept Tasks tab is in "Comfortable" density

  Scenario Outline: Pages keep their styling once unused styles are removed
    Given a swept dashboard with a project "cloche" that has tasks, runs, workflows and modules
    When the operator views every swept dashboard page in the <theme> colour scheme
    Then every visible element on those swept pages is styled as it was before the sweep

    Examples:
      | theme |
      | light |
      | dark  |

  Scenario: Every address the dashboard documentation lists is still served
    Given a swept dashboard with a project "cloche" that has tasks, runs, workflows and modules
    Then every address listed in the tracked document "docs/web-dashboard.md" is served by the swept dashboard
