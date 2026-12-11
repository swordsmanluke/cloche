Feature: module interfaces declared in module.toml
  `interface = "<name>"` in module.toml names what a module implements.
  `bind <name> = <module>` binds every export of a module declaring it; the
  engine has no built-in qa or tasks list. `cloche validate` compares the
  loaded providers of an interface with its definition: the first bound
  implementation (project.cloche first, else file-name order).
  Design: docs/plans/2026-12-06-module-workflows-design.md §3.

  # Layer map: L1 = declare, bind, name clashes; L2 = provider compatibility.

  # ── L1: declare and bind ──────────────────────────────────────────────────

  Scenario Outline: binding an interface binds every export of the module
    Given an mif module "<module>" declaring interface "<interface>" and exporting "<exports>"
    And an mif workflow that binds "<interface> = <module>" and calls "<exports>"
    When the mif user runs "cloche run dev"
    Then the mif run succeeds with "<exports>" served by module "<module>"

    Examples:
      | module | interface | exports                             |
      | saga   | qa        | ask, await-answer, read-answer      |
      | pager  | notify    | page, resolve-page                  |
      | slack  | qa        | ask, await-answer, read-answer, ping |

  Scenario: the daemon loop still runs its task phases through "bind tasks"
    Given an mif module "beads-tasks" declaring interface "tasks" with the task phases and one ready task
    And the mif project.cloche binds "tasks = beads-tasks"
    When the mif daemon loop runs
    Then the mif loop lists and claims the task through module "beads-tasks"

  Scenario: an out-of-date tracker stops the loop instead of running main without a task
    Given an mif vendored tracker "beads-tasks" with no interface line and one ready task
    And the mif project.cloche binds "tasks = beads-tasks"
    When the mif daemon loop runs
    Then the mif loop runs nothing and says to update module "beads-tasks"

  Scenario Outline: binding an interface to a module that does not declare it is an error
    Given an mif module "other" <declaration>
    And an mif workflow that binds "qa = other" and calls "ask"
    When the mif user runs "cloche validate"
    Then the mif command fails with an error mentioning "<mentions>"

    Examples:
      | declaration                                          | mentions      |
      | declaring interface "tasks" and exporting "ask"      | other, qa     |
      | with no interface line and exporting "ask"           | other, update |

  Scenario Outline: a workflow may not be named like a declared interface
    Given an mif module "pager" declaring interface "<interface>" and exporting "page"
    And the mif project.cloche contains "module pager { }"
    And an mif project workflow named "<interface>"
    When the mif user runs "cloche validate"
    Then the mif command fails with an error mentioning "<interface>, interface"

    Examples:
      | interface |
      | qa        |
      | notify    |

  Scenario: an interface declared only by an ignored module reserves no name
    Given an mif module "saga" declaring interface "qa" and exporting "ask"
    And an mif project workflow named "qa"
    When the mif user runs "cloche validate"
    Then the mif command succeeds

  Scenario Outline: the modules shipped with cloche declare their interface
    Given an mif project with the repository's "<module>" module installed
    And the mif project.cloche binds "<interface> = <module>"
    When the mif user runs "cloche validate"
    Then the mif output has no interface error for module "<module>"

    Examples:
      | module       | interface |
      | saga         | qa        |
      | beads-tasks  | tasks     |
      | github-tasks | tasks     |
      | merge        | merge     |

  Scenario: cloche init vendors a merge module that declares its interface
    Given an mif new project
    When the mif user runs "cloche init"
    Then the mif vendored module "merge" declares interface "merge"
    And the mif project accepts "bind merge = merge"

  # ── L2: provider compatibility ────────────────────────────────────────────
  # In each scenario "saga" is the definition: its "ask" takes kv
  # "questions_file" and writes out "answers_path"; it also has "read-answer".

  Scenario Outline: an incompatible provider that is only loaded draws a warning
    Given the mif definition module "saga" bound for "qa"
    And an mif qa provider "slack" that <difference>
    And the mif project.cloche contains "module slack { }"
    When the mif user runs "cloche validate"
    Then the mif command succeeds with a warning mentioning "slack, <subject>"

    Examples:
      | difference                                      | subject      |
      | does not export "read-answer"                   | read-answer  |
      | requires the extra kv "channel" in "ask"        | channel      |
      | does not write the out "answers_path" in "ask"  | answers_path |

  Scenario Outline: a provider that cannot satisfy the calls reaching it is an error
    Given the mif definition module "saga" bound for "qa"
    And an mif qa provider "slack" that <difference>
    And an mif later workflow bound to "slack" that <call>
    When the mif user runs "cloche validate"
    Then the mif command fails with an error mentioning "<subject>"

    Examples:
      | difference                                      | call                              | subject      |
      | does not export "read-answer"                   | calls "read-answer"               | read-answer  |
      | requires the extra kv "channel" in "ask"        | calls "ask" without kv "channel"  | channel      |
      | does not write the out "answers_path" in "ask"  | reads "answers_path" after "ask"  | answers_path |

  Scenario Outline: satisfied calls leave only a warning against the definition
    Given the mif definition module "saga" bound for "qa"
    And an mif qa provider "slack" that does not export "read-answer"
    And an mif later workflow that <use> and calls only what "slack" provides
    When the mif user runs "cloche validate"
    Then the mif command succeeds with a warning mentioning "slack, read-answer"

    Examples:
      | use                          |
      | binds "qa = slack"           |
      | references "slack::ask"      |

  Scenario: providers that differ only in env, or are not loaded, draw nothing
    Given the mif definition module "saga" bound for "qa"
    And an mif qa provider "slack" that requires a different env in "ask"
    And the mif project.cloche contains "module slack { }"
    And an mif qa provider "stale" that does not export "read-answer"
    When the mif user runs "cloche validate"
    Then the mif command succeeds with no finding about "slack"
    And the mif command succeeds with no finding about "stale"

  Scenario Outline: the definition is the project.cloche bind, else the first by file name
    Given an mif qa provider "alpha" whose "ask" writes only the out "alpha_key"
    And an mif qa provider "zeta" whose "ask" writes only the out "zeta_key"
    And the mif file "<first file>" binds "qa = <definition>"
    And the mif file "<second file>" binds "qa = <other>"
    When the mif user runs "cloche validate"
    Then the mif command succeeds with a warning mentioning "<other>, <missing>"
    And the mif command succeeds with no warning that "<definition>" lacks anything

    Examples:
      | first file    | definition | second file | other | missing   |
      | project.cloche | alpha     | a.cloche    | zeta  | alpha_key |
      | a.cloche      | zeta       | b.cloche    | alpha | zeta_key  |
