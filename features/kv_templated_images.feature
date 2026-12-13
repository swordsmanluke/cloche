Feature: KV-templated image names
  A workflow or step `container { image }` may contain `{{ $key }}`. The key is
  read from the run's KV store (the same store `cloche set` writes and host
  prompt templates read) when the container is about to start. The resolved
  value then follows the normal image rules: a declared image name is built if
  stale, anything else is a raw Docker reference pulled as-is. An unset key
  fails the step before any container starts. `cloche validate` skips the
  image-name check for templated values.

  # ── Happy path (L2: real KV via hostKVReader) ──────────────────────────────

  Scenario: a step-level templated image applies only to that step
    Given a templated-image project with Docker available and image "web" declared
    And the run's KV key "step_image" is set to "web"
    And a templated-image workflow "mixed" whose step "serve" has container image "{{ $step_image }}"
    When the templated-image user runs workflow "mixed"
    Then step "serve" runs in the image built for "web"
    And the other steps of "mixed" run in the workflow's default image

  Scenario: resuming a run reuses the pre-started container for a templated image
    Given a templated-image project with Docker available and image "web" declared
    And the run's KV key "image" is set to "web"
    And a templated-image workflow "develop" with container image "{{ $image }}" that stopped partway
    When the templated-image user resumes the run
    Then the resumed steps run in the pre-started "web" container
    And no second container is created for "develop"

  # ── L1: validate accepts templates; unset keys fail closed ─────────────────
