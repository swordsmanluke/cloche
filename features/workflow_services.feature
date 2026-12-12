Feature: Workflow support services
  A workflow body can declare `service <name> { image, env.X, ready, ready_timeout }`.
  Services start once per attempt, before the first container of a declaring
  workflow, on a per-attempt network `cloche-<attempt>` that every agent
  container joins; each service is reachable by its name. Services publish no
  host ports and get no project files, auth files, KV or volumes. They are torn
  down when the attempt ends; `--keep-container` keeps them. A service that
  fails to start or never becomes ready fails the step with its log tail.
  Workflows with locked = true may not declare services.

  # Layer map: L1 = parse, validate, docs and pool wiring behind a stub starter;
  #            L2 = real Docker network, service start, readiness and teardown.

  # ── L1: parsing, cloche validate, run wiring ──────────────────────────────

  Scenario: a workflow with a postgres service block passes validate (ready_timeout defaults to 60s)
    Given a services project whose workflow "develop" declares:
      """
      workflow develop {
        service db {
          image = "postgres:16"
          env.POSTGRES_PASSWORD = "dev"
          ready = "pg_isready -U postgres"
        }
        step seed { run = "psql -h db -U postgres -f db/fixtures.sql" }
      }
      """
    When the services user runs "cloche validate"
    Then the services validation succeeds
    And workflow "develop" declares service "db" with image "postgres:16" and ready_timeout "60s"

  Scenario Outline: an invalid service block fails validate
    Given a services project whose workflow "develop" declares a service "db" with <body>
    When the services user runs "cloche validate"
    Then the services validation fails with an error naming service "db" and mentioning "<mention>"

    Examples:
      | body                                              | mention       |
      | no image key                                      | image         |
      | image "postgres:16" and ready_timeout "soonish"   | ready_timeout |

  Scenario: a locked workflow may not declare services
    Given a services project whose workflow "watcher" declares:
      """
      workflow watcher {
        container { locked = true }
        service db {
          image = "postgres:16"
        }
        step watch { run = "true" }
      }
      """
    When the services user runs "cloche validate"
    Then the services validation fails with an error naming workflow "watcher" and mentioning "locked"

  Scenario: services are started once per attempt, before the first step
    Given a services project with a workflow "develop" declaring service "db" and steps "seed" and "test"
    When the services user runs workflow "develop"
    Then the services run log mentions service "db" exactly once for the attempt
    And the service "db" line comes before step "seed" starts

  Scenario: a workflow without services runs unchanged
    Given a services project with a workflow "plain" that declares no services
    When the services user runs workflow "plain"
    Then the run succeeds with no service lines in the services run log
    And no cloche-<attempt> network is created for the run

  # ── L2: real Docker network, start, readiness, teardown ───────────────────

  Scenario: a step reaches a ready postgres service by its name
    Given a services project with Docker available and a workflow "develop" declaring:
      """
      workflow develop {
        service db {
          image = "postgres:16"
          env.POSTGRES_PASSWORD = "dev"
          ready = "pg_isready -U postgres"
        }
        step seed { run = "psql -h db -U postgres -c 'select 1'" }
      }
      """
    When the services user runs workflow "develop"
    Then service "db" is started on network "cloche-<attempt>" with network alias "db" and label "cloche.attempt=<attempt>"
    And service "db" is ready before the agent container starts
    And the agent container joins network "cloche-<attempt>"
    And service "db" publishes no host ports and mounts no project files, auth files or volumes
    And step "seed" succeeds

  Scenario: services and the network are gone after a successful attempt
    Given a services project with Docker available and a workflow "develop" declaring service "db"
    When the services user runs workflow "develop" and it succeeds
    Then no service container of the attempt remains
    And network "cloche-<attempt>" no longer exists

  Scenario: a failed attempt removes its services; the network goes with the last agent container
    Given a services project with Docker available and a workflow "develop" declaring service "db"
    And step "test" of workflow "develop" fails
    When the services user runs workflow "develop"
    Then the run fails
    And no service container of the attempt remains
    And network "cloche-<attempt>" still exists while the stopped agent container is kept
    When the attempt's last agent container is removed
    Then network "cloche-<attempt>" no longer exists

  Scenario: a service that never becomes ready fails the step with its logs
    Given a services project with Docker available and a workflow "develop" declaring service "db" whose ready command never succeeds
    And service "db" has ready_timeout "3s"
    When the services user runs workflow "develop"
    Then the first step fails within the ready_timeout of service "db"
    And the services run log contains the last 50 lines of service "db" docker logs
    And no service container of the attempt remains

  Scenario: a service that fails to start fails the step with its logs
    Given a services project with Docker available and a workflow "develop" declaring service "db" whose container exits on start
    When the services user runs workflow "develop"
    Then the first step fails naming service "db"
    And the services run log contains the last 50 lines of service "db" docker logs
    And no service container of the attempt remains

  Scenario: --keep-container leaves services running and labelled
    Given a services project with Docker available and a workflow "develop" declaring service "db"
    When the services user runs workflow "develop" with --keep-container
    Then service "db" is still running after the attempt ends
    And service "db" carries labels "cloche.attempt=<attempt>" and "cloche.keep=true"
