Feature: Monorepo components delivered as a subset of a repository
  A project declares [[components]] (named path subsets of one repository) and
  `shared` paths. A task selects them through the usual `repos` field, and its
  container receives the real base commit with only those paths checked out.

  Background:
    Given a monorepo project "mono" with components "billing", "money-lib" and "ledger"
    And "billing" owns "services/billing" and depends on "money-lib"
    And "money-lib" owns "libs/money"
    And "ledger" owns "services/ledger"
    And the repository shares "go.mod"

  # L1 (selection, recorded path set) + L2 (delivery)
  Scenario: A component task's container holds only the component, its dependencies and shared paths
    When a task with repos "billing" starts a container
    Then the container working tree holds "services/billing", "libs/money" and "go.mod"
    And the container working tree does not hold "services/ledger"
    And "git status" in the container is clean
    And the container HEAD is the host's base commit

  # L2
  Scenario: Paths outside the subset are listed by git but absent from tree and object store
    When a task with repos "billing" starts a container
    Then "git ls-files" in the container lists "services/ledger"
    And "services/ledger" is absent from the container working tree
    And the blobs under "services/ledger" are absent from the container object store

  # L2
  Scenario: The agent is told which paths it has and what to do when it needs more
    When a task with repos "billing" starts a container
    Then CLOCHE_REPOS lists "billing"
    And CLOCHE_SUBSET_PATHS lists "services/billing", "libs/money" and "go.mod"
    And a prompt using "{{ $subset_paths }}" renders those same paths
    And the prompt preamble tells the agent to end the step in fail naming the path or component it needs
    And the prompt preamble forbids "git sparse-checkout add"

  # L1 (whole tree recorded) + L2 (delivery unchanged)
  Scenario: Selecting the repository, or the repository and a component, is the whole tree
    When a task with repos "mono" and "billing" starts a container
    Then no path set is recorded on the attempt
    And the container working tree holds "services/ledger"

  # L1
  Scenario: The path set is recorded on the attempt and inherited by resume
    Given a task with repos "billing" has an attempt
    Then the attempt records the path set "services/billing", "libs/money" and "go.mod"
    When the attempt is resumed after the config adds "libs/extra" to "billing"
    Then the resumed attempt still has the original path set

  # L1
  Scenario: An unknown name in repos fails before any container starts
    When a task with repos "billng" is dispatched
    Then the run fails naming "billng" as unknown
    And no container was started

  # L1
  Scenario: A component path missing at the base fails the step naming the path
    Given the base commit has no "services/billing"
    When a task with repos "billing" is dispatched
    Then the dispatching step fails naming "services/billing"
    And no container was started

  # L1
  Scenario Outline: cloche validate rejects an invalid component declaration
    Given a config with <defect>
    When the user runs "cloche validate" on the monorepo project
    Then validation fails with an error mentioning "<message>"

    Examples:
      | defect                                          | message                  |
      | a component naming an unknown repository        | unknown repository       |
      | a component named like a repository             | name clash               |
      | a component path "../outside"                   | outside the repository   |
      | components that depend on each other in a cycle | cycle                    |
      | a component path "/etc/passwd"                  | outside the repository   |
      | a component path "services/missing"             | does not exist at HEAD   |
      | a component depending on an unknown component   | unknown component        |
      | a component depending on a component of another repository | own repository |
      | a component of a repository outside the project root | outside the project root |

  # L1
  Scenario: A repository entry that is a plain subdirectory of another git repo points at components
    Given a [[repositories]] entry whose path is a plain subdirectory of another git repository
    When the user runs "cloche validate" on the monorepo project
    Then validation fails with an error that points at "[[components]]"
    And it does not mention "not a git checkout"
