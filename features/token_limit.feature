Feature: token-limit config on steps and workflows

  A workflow author can set token-limit on a step or workflow block to cap the
  maximum output tokens consumed. Exceeding the limit aborts execution.

  # ─── L1: DSL parsing & validation ───────────────────────────────────────────

  Scenario: step-level token-limit is parsed into step config
    Given a token-limit DSL file containing:
      """
      workflow build {
        step analyze {
          run = "echo analyze"
          results = [success]
          token-limit = 750000
        }
        analyze:success -> done
      }
      """
    When the token-limit DSL file is parsed
    Then no token-limit parse error is returned
    And step "analyze" in workflow "build" has a "token-limit" config value of "750000"

  Scenario: workflow-level token-limit is parsed into workflow config
    Given a token-limit DSL file containing:
      """
      workflow build {
        token-limit = 1000000
        step analyze {
          run = "echo analyze"
          results = [success]
        }
        analyze:success -> done
      }
      """
    When the token-limit DSL file is parsed
    Then no token-limit parse error is returned
    And workflow "build" has a "token-limit" config value of "1000000"

  Scenario: every step gets an implicit token-limit result wired to abort
    Given a token-limit DSL file containing:
      """
      workflow build {
        step analyze {
          run = "echo analyze"
          results = [success]
        }
        analyze:success -> done
      }
      """
    When the token-limit DSL file is parsed
    Then no token-limit parse error is returned
    And step "analyze" in workflow "build" has an implicit "token-limit" result wired to "abort"

  Scenario: an explicit token-limit wire in the workflow overrides the implicit one
    Given a token-limit DSL file containing:
      """
      workflow build {
        step analyze {
          run = "echo analyze"
          results = [success]
        }
        step next-step {
          run = "echo continue"
          results = [success]
        }
        analyze:success -> done
        next-step:success -> done
        token-limit -> next-step
      }
      """
    When the token-limit DSL file is parsed
    Then no token-limit parse error is returned
    And in workflow "build" the wire from any step on "token-limit" goes to "next-step"

  Scenario: non-numeric token-limit value fails validation
    Given a token-limit DSL file containing:
      """
      workflow build {
        step analyze {
          run = "echo analyze"
          results = [success]
          token-limit = abc
        }
        analyze:success -> done
      }
      """
    When the token-limit DSL file is parsed
    Then a token-limit parse error is returned
    And the token-limit error mentions "token-limit"

  Scenario: token-limit value less than -1 fails validation
    Given a token-limit DSL file containing:
      """
      workflow build {
        step analyze {
          run = "echo analyze"
          results = [success]
          token-limit = -2
        }
        analyze:success -> done
      }
      """
    When the token-limit DSL file is parsed
    Then a token-limit parse error is returned
    And the token-limit error mentions "token-limit"

  # ─── L2: Engine enforcement ──────────────────────────────────────────────────
