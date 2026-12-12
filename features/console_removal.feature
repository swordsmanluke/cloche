Feature: The old console UI is gone and every page still works
  As an operator I no longer have the old console's Requirements, Ledger and
  per-project Containers views behind the dashboard, and nothing I still use
  has changed.

  # Design: docs/design/web-redesign.md. Rulings: CLOCHE-Q362, CLOCHE-Q363.
  # The Tasks tab at /{project} becomes the Status sections for the project (L2 of the Tasks tab states).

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
      | signal      |
      | task create |
      | task update |
      | trigger     |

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

  # The old Tasks tab (task stack, detail pane, activity overlay, shortcuts, density
  # toggle and repo sub-tabs on the console) is replaced by the Status sections; its
  # scenarios live in tasks_tab_states.feature and project_task_sections.feature.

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
