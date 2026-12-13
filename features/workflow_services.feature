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
