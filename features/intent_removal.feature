Feature: Intent scanner and requirement injection are removed
  The Intent Continuity feature (requirements extraction, the intent scanner and
  prompt injection) is removed outright, with no deprecation shims.

  Scenario: The cloche intent command no longer exists
    When the intent-removal user runs "cloche intent scan"
    Then the intent-removal command fails as an unknown command
    And the intent-removal help does not mention "intent"

  Scenario: No intent subcommand is available
    When the intent-removal user runs "cloche intent list"
    Then the intent-removal command fails as an unknown command

  Scenario: Built-in workflows no longer include the intent scanner
    Given an intent-removal freshly initialised project
    When the intent-removal user lists the built-in workflows
    Then intent-removal "intent-scan" is not listed
    And intent-removal "handle-notification" is still listed

  Scenario: Agent prompts carry no requirements block
    Given an intent-removal project that still has an ".cloche/intent/" directory with requirements
    When an intent-removal agent step runs
    Then the intent-removal prompt sent to the agent contains no requirements block

  Scenario: A project with an [intent] config table runs normally
    Given an intent-removal project whose config contains an "[intent]" table
    When the intent-removal user runs "cloche validate"
    Then intent-removal validation succeeds without any intent warning

  Scenario: A workflow with an intent_tracking key runs normally
    Given an intent-removal workflow that sets "intent_tracking"
    When the intent-removal user runs "cloche validate"
    Then intent-removal validation does not fail because of the key

  Scenario: Finishing tasks does not trigger a scan
    Given the intent-removal daemon is running with a project that previously set "scan_after_tasks"
    When an intent-removal task completes
    Then intent-removal shows no intent scan workflow run is started

  Scenario: Doctor no longer checks the intent store
    Given an intent-removal project with a leftover ".cloche/intent/" directory
    When the intent-removal user runs "cloche doctor"
    Then the intent-removal output has no intent-store check

  Scenario: Daemon no longer exposes intent or requirements endpoints
    Given the intent-removal daemon is running
    When an intent-removal client requests the intent or requirements API routes
    Then the intent-removal daemon reports them as not found

  Scenario: Tracked sources contain no intent code or onnx dependency
    When the intent-removal tracked source files are searched
    Then intent-removal finds no intent package, intent command or onnxruntime dependency remains
    And intent-removal finds no docs/intent.md

  Scenario: Existing project workflows still run
    Given an intent-removal project with a simple workflow
    When the intent-removal user runs the workflow
    Then the intent-removal run completes successfully
