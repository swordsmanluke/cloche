Feature: Named image blocks, per-image builds and image selection
  A project can declare `image <name> { dockerfile, context, args.X, prewarm }`
  blocks. Each declared image builds from its own Dockerfile, context and args,
  under its own tag (<project-image>-<name>) and cache. A workflow's
  container { image } that names a declared image (or `default`) builds it if
  stale; anything else is a raw Docker reference, pulled if missing and never
  built. `default` is reserved for .cloche/Dockerfile and keeps today's tag.

  # ── L1: image blocks in the DSL and cloche validate ───────────────────────

  Scenario: a project with two image blocks validates
    Given a mimg project declaring image "web" with dockerfile "services/web/Dockerfile" and arg PYTHON_VERSION "3.12"
    And the mimg project declares image "cli" with dockerfile ".cloche/cli.Dockerfile"
    When the mimg user runs "cloche validate"
    Then the mimg validation succeeds

  Scenario Outline: invalid image blocks fail validate naming the file and image
    Given a mimg project whose project.cloche contains <block>
    When the mimg user runs "cloche validate"
    Then the mimg validation fails with an error naming "project.cloche" and image "<image>"
    And the mimg error message mentions "<reason>"

    Examples:
      | block                                                                     | image   | reason     |
      | 'image default { dockerfile = "x.Dockerfile" }'                           | default | reserved   |
      | two 'image web { dockerfile = "web.Dockerfile" }' blocks                  | web     | duplicate  |
      | 'image web { dockerfile = "web.Dockerfile" prewarm = -1 }'                | web     | prewarm    |
      | 'image web { context = "services/web" }'                                  | web     | dockerfile |

  Scenario: prewarm validates but is reported as having no effect yet
    Given a mimg project whose project.cloche contains 'image web { dockerfile = "web.Dockerfile" prewarm = 2 }'
    When the mimg user runs "cloche validate"
    Then the mimg validation succeeds
    And the mimg validate output notes that prewarm has no effect yet

  Scenario: validate warns when a workflow names an undeclared image that Cloche built locally
    Given a mimg project with no image blocks
    And a mimg Cloche-built image tagged "legacy-tools" exists locally
    And a mimg workflow with container image "legacy-tools"
    When the mimg user runs "cloche validate"
    Then the mimg validation succeeds with a warning telling the user to declare "legacy-tools"

  Scenario: a project with only .cloche/Dockerfile validates unchanged
    Given a mimg project with no image blocks
    When the mimg user runs "cloche validate"
    Then the mimg validation succeeds with no image warnings

  # ── L2: per-image builds, tags and container image resolution ─────────────

  Scenario: two declared images are built on first use, each under its own tag
    Given a mimg project declaring images "web" and "cli"
    And a mimg workflow using image "web" and a mimg workflow using image "cli"
    When the mimg user runs both workflows
    Then the mimg images "web" and "cli" are each built once
    And the mimg runs use tags "<project-image>-web" and "<project-image>-cli"

  Scenario: a second run reuses both cached images
    Given a mimg project declaring images "web" and "cli"
    And the mimg user has already run workflows using "web" and "cli"
    When the mimg user runs both workflows again
    Then no mimg image is rebuilt

  Scenario: changing a build arg rebuilds only that image
    Given a mimg project declaring images "web" and "cli"
    And the mimg user has already run workflows using "web" and "cli"
    When the mimg user changes arg PYTHON_VERSION on image "web" to "3.13"
    And the mimg user runs both workflows again
    Then only mimg image "web" is rebuilt, with PYTHON_VERSION "3.13" passed as a build arg

  Scenario: reordering build args does not trigger a rebuild
    Given a mimg project declaring image "web" with args A "1" and B "2"
    And the mimg user has already run a workflow using "web"
    When the mimg user rewrites image "web" with args B "2" and A "1"
    And the mimg user runs the workflow using "web" again
    Then no mimg image is rebuilt

  Scenario: an undeclared image reference runs as-is, pulled and never built
    Given a mimg project with no image blocks
    And mimg image "alpine:3.20" is not present locally
    And a mimg workflow with container image "alpine:3.20"
    When the mimg user runs the workflow
    Then mimg image "alpine:3.20" is pulled
    And nothing is built from .cloche/Dockerfile for the mimg run
    And the mimg run uses image "alpine:3.20"

  Scenario: a project with only .cloche/Dockerfile keeps today's tag
    Given a mimg project with no image blocks
    And a mimg workflow with no container image set
    When the mimg user runs the workflow
    Then the mimg run uses the project's existing image tag built from .cloche/Dockerfile
