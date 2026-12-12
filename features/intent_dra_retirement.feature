Feature: DRA requirements are retired from the intent list
  The project's intent requirements must no longer describe the removed
  cloche-dra image/saga, and the surviving container lock-down behaviour is
  recorded as its own requirement.

  Scenario: The cloche-dra requirement is superseded
    Given a project whose intent store holds the original DRA requirements
    When the maintainer lists the intent requirements
    Then requirement "req-f3f4" is shown as superseded

  Scenario: A locked-container requirement replaces the DRA one
    Given a project whose intent store holds the original DRA requirements
    When the maintainer lists the intent requirements
    Then an active requirement describes "container { locked = true }"
    And that requirement mentions a read-only project, an internal network with an egress sidecar honouring network_allow, and no-new-privileges

  Scenario: The locked-container requirement states what lock-down ignores
    Given a project whose intent store holds the original DRA requirements
    When the maintainer shows the locked-container requirement
    Then it states that CLOCHE_EXTRA_MOUNTS and CLOCHE_EXTRA_ENV are ignored

  Scenario: The old mounts requirement points at the locked-container requirement
    Given a project whose intent store holds the original DRA requirements
    When the maintainer shows requirement "req-4e9a"
    Then it is superseded by the locked-container requirement

  Scenario: The egress requirement is edited, not retired
    Given a project whose intent store holds the original DRA requirements
    When the maintainer shows requirement "req-bea6"
    Then it is still active
    And its text does not mention DRA
    And its text is consistent with removing the egress network

  Scenario: No active requirement mentions DRA
    Given a project whose intent store holds the original DRA requirements
    When the maintainer lists the intent requirements
    Then no active requirement mentions "cloche-dra"

  Scenario: Superseded requirements keep their history
    Given a project whose intent store holds the original DRA requirements
    When the maintainer shows requirement "req-f3f4"
    Then its original text is still visible
    And it names the requirement that supersedes it

  Scenario: Unrelated requirements are untouched
    Given a project whose intent store holds the original DRA requirements
    When the maintainer lists the intent requirements
    Then every other requirement keeps its status and text
