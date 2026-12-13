Feature: Repository configuration and DSL
  As a developer using Cloche
  I want to declare repositories in the project config and reference them from workflows
  So that workflows can access the correct git repositories

  # ─── Project config.toml parsing ─────────────────────────────────────────────

  Scenario: Parse a step with a repository field
    Given a .cloche file containing:
      """
      workflow deploy {
        repos = ["backend"]
        step build {
          run        = "make build"
          repository = "backend"
          results    = [success, fail]
        }
        build:success -> done
        build:fail    -> abort
      }
      """
    When the DSL parser processes the file
    Then no parse error is returned
    And step "build" in workflow "deploy" has repository "backend"
