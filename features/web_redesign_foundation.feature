Feature: Web UI redesign foundation
  As someone watching Cloche from a browser
  I want Status, Trends and System pages with a shared look and a top nav
  So that the redesigned UI has one consistent place to grow

  # Design: docs/design/web-redesign.md (Tokens, Shared patterns).
  # Rulings: CLOCHE-Q308 (URLs /, /trends, /system) and CLOCHE-Q309
  # (header on the new pages only; the console only changes colours). The
  # project pages (wrapped_cloche-bjx) later put the header over the console.

  # ─── L1: tokens, shared look and top nav ─────────────────────────────────

  Scenario Outline: Each new page shows the header with its own nav item current
    Given the web dashboard is serving a project in directory "/work/acme/rocket"
    When the user opens the dashboard address "<address>"
    Then the page header shows the "cloche" wordmark
    And the header nav offers exactly "Status", "Trends" and "System" in that order
    And only the "<current>" nav item is marked as the current page, in bold with an accent underline

    Examples:
      | address | current |
      | /       | Status  |
      | /trends | Trends  |
      | /system | System  |

  Scenario: The user moves between the three pages from the header
    Given the web dashboard is serving a project in directory "/work/acme/rocket"
    And the user opens the dashboard address "/"
    When the user follows the "Trends" nav item
    Then the browser is at "/trends"
    When the user follows the "System" nav item
    Then the browser is at "/system"
    When the user follows the "Status" nav item
    Then the browser is at "/"

  Scenario: A project console keeps its layout and only picks up the new colours
    Given the web dashboard is serving a project in directory "/work/acme/rocket"
    When the user opens the dashboard address "/rocket"
    Then the project console for "rocket" is shown
    And the console sits under the shared header on its project page
    And the console is drawn in the redesign colours
    And the console controls keep the sizes they had before the redesign

  Scenario: The new pages fit narrow and wide screens
    Given the web dashboard is serving a project in directory "/work/acme/rocket"
    Then the pages "/", "/trends" and "/system" have no page-level horizontal scroll at 375 pixels wide
    And the pages "/", "/trends" and "/system" have no page-level horizontal scroll at 1440 pixels wide

  Scenario: The header nav is usable by keyboard and touch
    Given the web dashboard is serving a project in directory "/work/acme/rocket"
    And the user opens the dashboard address "/"
    When the user presses Tab through the header
    Then each nav item shows a visible focus ring when it has focus
    And each nav item is at least 44 pixels tall

  Scenario: The dashboard loads without reaching any other host
    Given the web dashboard is serving a project in directory "/work/acme/rocket"
    Then loading "/", "/trends", "/system" and "/rocket" requests nothing from any other host
    And the IBM Plex Sans and IBM Plex Mono fonts are served by the dashboard itself

  # ─── L2: free /trends and /system ────────────────────────────────────────

  Scenario: The System pseudo-project console lives at /_system
    Given the web dashboard has activity in the System pseudo-project
    When the user opens a task in the "/_system" console
    And the user switches to another console tab and reloads the page
    Then the System pseudo-project console is shown with the same tab and task
    And the address and the console's tab and task links all start with "/_system"

  Scenario Outline: A project named after a new page opens at a suffixed address
    Given the web dashboard is serving a project in directory "/work/acme/<name>"
    When the user opens the dashboard address "/acme--<name>"
    Then the project console for "<name>" is shown
    And the dashboard address "/<name>" still shows the new "<page>" page

    Examples:
      | name   | page   |
      | trends | Trends |
      | system | System |

  Scenario: A project in a directory named _system does not take over the System console
    Given the web dashboard is serving a project in directory "/work/acme/_system"
    And the web dashboard has activity in the System pseudo-project
    Then the dashboard address "/_system" shows the System pseudo-project console
    And the dashboard address "/acme--_system" shows the project console for "_system"
