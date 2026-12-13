Feature: Workflows tab cache notices module changes
  The Workflows tab caches its built view keyed by the project's workflow
  files. Module workflows (vendored under .cloche/modules/, pinned in
  .cloche/modules.lock, or local-path modules) are part of that view, so
  changing them must refresh it.

  Scenario: Editing a vendored module workflow refreshes the Workflows tab
    Given a project with a vendored module "shared" that has a workflow "deploy"
    And the user has opened the Workflows tab
    When the module's "deploy" workflow file is edited to add a new step
    And the user reloads the Workflows tab
    Then the Workflows tab shows the new step in the module's "deploy" workflow

  Scenario: Editing the module manifest refreshes the Workflows tab
    Given a project with a vendored module "shared" that has a workflow "deploy"
    And the user has opened the Workflows tab
    When the module's module.toml is edited
    And the user reloads the Workflows tab
    Then the Workflows tab reflects the edited module manifest

  Scenario: Adding a module refreshes the Workflows tab
    Given a project with no modules
    And the user has opened the Workflows tab
    When the user adds a module "shared" with a workflow "deploy"
    And the user reloads the Workflows tab
    Then the Workflows tab lists the "deploy" workflow from module "shared"

  Scenario: Removing a module refreshes the Workflows tab
    Given a project with a vendored module "shared" that has a workflow "deploy"
    And the user has opened the Workflows tab
    When the user removes the module "shared"
    And the user reloads the Workflows tab
    Then the Workflows tab no longer lists module "shared"

  Scenario: Changing modules.lock alone refreshes the Workflows tab
    Given a project with a vendored module "shared" that has a workflow "deploy"
    And the user has opened the Workflows tab
    When only .cloche/modules.lock is changed
    And the user reloads the Workflows tab
    Then the Workflows tab is rebuilt rather than served from the cache

  Scenario: Editing a local-path module outside .cloche refreshes the Workflows tab
    Given a project with a local-path module "shared" located outside .cloche
    And the user has opened the Workflows tab
    When a workflow file in the local module directory is edited
    And the user reloads the Workflows tab
    Then the Workflows tab shows the edited workflow from module "shared"

  Scenario: Unchanged module files keep the cached view (guard)
    Given a project with a vendored module "shared" that has a workflow "deploy"
    And the user has opened the Workflows tab
    When a module workflow file is rewritten with identical content
    And the user reloads the Workflows tab
    Then the Workflows tab is served from the cache

  Scenario: The dashboard docs list module files in the cache key
    When the user reads the Workflows tab cache paragraph in docs/web-dashboard.md
    Then it names .cloche/modules.lock, the files under .cloche/modules/ and local-path module directories
