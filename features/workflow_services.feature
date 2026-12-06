Feature: Workflow support services
  A workflow can declare `service <name> { image, env.X, ready, ready_timeout }`
  blocks. Each attempt gets a Docker network `cloche-<attempt>`; every agent
  container of the attempt joins it and each service joins with its name as a
  network alias, so steps reach a service by name (e.g. `psql -h db`). Services
  start once per attempt before the first container, are polled for readiness,
  and are torn down when the attempt ends unless the run was kept with
  --keep-container. DRA workflows may not declare services.

  # ── L1: DSL parsing, cloche validate, pool wiring ─────────────────────────

  Scenario: a workflow with a postgres service passes validate
    Given a services project with workflow "develop":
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
    When the services user runs "cloche validate"
    Then the services validation succeeds
    And workflow "develop" declares service "db" with image "postgres:16" and ready_timeout "60s"

  Scenario: a DRA workflow that declares a service fails validate
    Given a services project with workflow "agent":
      """
      workflow agent {
        profile = "dra"
        service db {
          image = "postgres:16"
        }
      }
      """
    When the services user runs "cloche validate"
    Then the services validation fails with an error naming workflow "agent" and service "db"
    And the services error says DRA workflows may not declare services

  Scenario: a service block with no image and a bad ready_timeout fails validate
    Given a services project with workflow "develop":
      """
      workflow develop {
        service db {
          ready_timeout = "soon"
        }
        step seed { run = "true" }
      }
      """
    When the services user runs "cloche validate"
    Then the services validation fails with an error naming workflow "develop" and service "db"
    And the services error mentions "image"
    And the services error mentions "ready_timeout"

  Scenario: services are started once per attempt before the first step
    Given a services project whose workflow "develop" declares service "db" and steps "seed" and "test"
    When the services user runs workflow "develop"
    Then the run log mentions service "db" exactly once, before step "seed" starts

  Scenario: a workflow without services runs unchanged
    Given a services project whose workflow "plain" declares no services
    When the services user runs workflow "plain"
    Then the services run succeeds
    And the run log says nothing about services
    And no cloche attempt network is created

  # ── L2: real network, service start, readiness, teardown ─────────────────

  Scenario: a step reaches the service by its name on the attempt network
    Given Docker is available for a services project
    And workflow "develop" declares service "db" with image "postgres:16" and env "POSTGRES_PASSWORD=dev"
    When the services user runs workflow "develop"
    Then network "cloche-<attempt>" is created labelled "cloche.attempt=<attempt>"
    And service "db" is started on that network with alias "db", env "POSTGRES_PASSWORD=dev" and label "cloche.attempt=<attempt>"
    And service "db" publishes no host ports and mounts no project files, auth files or volumes
    And the agent container joins network "cloche-<attempt>"
    And service "db" is ready before the agent container starts

  Scenario: services and the network are gone after a successful attempt
    Given Docker is available for a services project
    And workflow "develop" declares service "db" with image "postgres:16" and env "POSTGRES_PASSWORD=dev"
    When the services user runs workflow "develop" and it succeeds
    Then no container labelled "cloche.attempt=<attempt>" remains
    And network "cloche-<attempt>" no longer exists

  Scenario: after a failed attempt services are removed and the network goes with the last agent container
    Given Docker is available for a services project
    And workflow "develop" declares service "db" and a step that fails
    When the services user runs workflow "develop" and it fails
    Then service "db" is removed
    And the stopped agent container is kept for debugging
    And network "cloche-<attempt>" still exists
    When the attempt's last agent container is removed
    Then network "cloche-<attempt>" no longer exists

  Scenario: a service that never becomes ready fails the step with its log tail
    Given Docker is available for a services project
    And workflow "develop" declares service "db" whose ready command never succeeds, with ready_timeout "3s"
    When the services user runs workflow "develop"
    Then the first step fails within about 3 seconds of service "db" starting
    And the run log contains the last 50 lines of service "db"'s docker logs
    And service "db" is removed

  Scenario: a service that fails to start fails the step with its logs
    Given Docker is available for a services project
    And workflow "develop" declares service "db" whose container fails to start
    When the services user runs workflow "develop"
    Then the first step fails naming service "db"
    And the run log contains service "db"'s docker logs
    And no service container labelled "cloche.attempt=<attempt>" remains

  Scenario: --keep-container leaves services running and labelled for keep
    Given Docker is available for a services project
    And workflow "develop" declares service "db" with image "postgres:16" and env "POSTGRES_PASSWORD=dev"
    When the services user runs workflow "develop" with --keep-container and it succeeds
    Then service "db" is still running
    And service "db" is labelled "cloche.keep=true" and "cloche.attempt=<attempt>"
