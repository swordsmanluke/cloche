Feature: KV-templated image names
  A workflow or step `container { image }` may contain `{{ $key }}`. The key is
  read from the run's KV store (the same store `cloche set` writes and host
  prompt templates read) when the container is about to start. The resolved
  value then follows the normal image rules: a declared image name is built if
  stale, anything else is a raw Docker reference pulled as-is. An unset key
  fails the step before any container starts. `cloche validate` skips the
  image-name check for templated values.

  # ── Happy path (L2: real KV via hostKVReader) ──────────────────────────────

  Scenario: a host step choosing the image makes a later workflow run in it
    Given a templated-image project with Docker available and image "web" declared
    And a host workflow whose step runs "cloche set image web"
    And a templated-image workflow "develop" with container image "{{ $image }}"
    When the templated-image user runs the host workflow and then "develop" in the same run
    Then workflow "develop" runs in the image built for "web"
    And no templated-image step failed

  Scenario: a KV value that is not a declared image is used as a raw reference
    Given a templated-image project with Docker available and only a .cloche/Dockerfile
    And the run's KV key "image" is set to "alpine:3.20"
    And a templated-image workflow "lint" with container image "{{ $image }}"
    When the templated-image user runs workflow "lint"
    Then "alpine:3.20" is pulled for the templated image
    And workflow "lint" runs in templated image "alpine:3.20"

  Scenario: a step-level templated image applies only to that step
    Given a templated-image project with Docker available and image "web" declared
    And the run's KV key "step_image" is set to "web"
    And a templated-image workflow "mixed" whose step "serve" has container image "{{ $step_image }}"
    When the templated-image user runs workflow "mixed"
    Then step "serve" runs in the image built for "web"
    And the other steps of "mixed" run in the workflow's default image

  Scenario: two runs with different KV values run in different images
    Given a templated-image project with Docker available and images "web" and "cli" declared
    And a templated-image workflow "develop" with container image "{{ $image }}"
    When the templated-image user runs "develop" in a run whose KV key "image" is "web"
    And the templated-image user runs "develop" in a run whose KV key "image" is "cli"
    Then the first templated-image run used the image built for "web"
    And the second templated-image run used the image built for "cli"

  Scenario: resuming a run reuses the pre-started container for a templated image
    Given a templated-image project with Docker available and image "web" declared
    And the run's KV key "image" is set to "web"
    And a templated-image workflow "develop" with container image "{{ $image }}" that stopped partway
    When the templated-image user resumes the run
    Then the resumed steps run in the pre-started "web" container
    And no second container is created for "develop"

  # ── L1: validate accepts templates; unset keys fail closed ─────────────────

  Scenario: validate accepts a workflow-level templated image without a warning
    Given a templated-image project whose workflow "develop" has container image "{{ $image }}"
    When the templated-image user runs "cloche validate"
    Then the templated-image validation succeeds
    And the templated-image validate output has no image-name warning

  Scenario: validate accepts a step-level templated image without a warning
    Given a templated-image project whose workflow "develop" step "build" has container image "{{ $image }}"
    When the templated-image user runs "cloche validate"
    Then the templated-image validation succeeds
    And the templated-image validate output has no image-name warning

  Scenario: an unset KV key fails the step before any container starts
    Given a templated-image project with Docker available and only a .cloche/Dockerfile
    And the run's KV key "image" is not set
    And a templated-image workflow "develop" with container image "{{ $image }}"
    When the templated-image user runs workflow "develop"
    Then the templated-image step fails with message:
      """
      image "{{ $image }}": KV key "image" is not set
      """
    And no container was created for the templated-image run

  Scenario: an unset key in a step-level image fails only when that step starts
    Given a templated-image project with Docker available and only a .cloche/Dockerfile
    And the run's KV key "step_image" is not set
    And a templated-image workflow "mixed" whose step "serve" has container image "{{ $step_image }}"
    When the templated-image user runs workflow "mixed"
    Then step "serve" fails with message:
      """
      image "{{ $step_image }}": KV key "step_image" is not set
      """
    And no container was created for step "serve"
