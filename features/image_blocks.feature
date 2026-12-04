Feature: Named image blocks, per-image builds and image selection
  A project can declare named images with `image <name> { ... }`, each built
  from its own Dockerfile, context and build args, tagged
  `<project-image>-<name>` and cached separately. `.cloche/Dockerfile` stays the
  implicit image `default`. A workflow's `container { image }` that names a
  declared image builds it if stale; anything else is a raw Docker reference,
  pulled if missing and never built.

  # ── L1: DSL parsing and cloche validate ───────────────────────────────────

  Scenario: a project with two image blocks passes validate
    Given an image project whose project.cloche declares:
      """
      image web {
        dockerfile = "services/web/Dockerfile"
        context    = "services/web"
        args.PYTHON_VERSION = "3.12"
      }

      image cli {
        dockerfile = ".cloche/cli.Dockerfile"
      }
      """
    When the image user runs "cloche validate"
    Then the image validation succeeds
    And the project declares images "web, cli"

  Scenario: a project with only .cloche/Dockerfile validates as before
    Given an image project with only a .cloche/Dockerfile and no image blocks
    When the image user runs "cloche validate"
    Then the image validation succeeds
    And the image validate output says nothing about image blocks

  Scenario: redeclaring the reserved default image fails validate
    Given an image project whose project.cloche declares:
      """
      image default {
        dockerfile = "other/Dockerfile"
      }
      """
    When the image user runs "cloche validate"
    Then the image validation fails with an error naming "project.cloche" and image "default"
    And the image error says "default" is reserved for .cloche/Dockerfile

  Scenario: the same image name declared in two files fails validate
    Given an image project whose project.cloche declares:
      """
      image web {
        dockerfile = "services/web/Dockerfile"
      }
      """
    And the image project file "extra.cloche" declares:
      """
      image web {
        dockerfile = "other/Dockerfile"
      }
      """
    When the image user runs "cloche validate"
    Then the image validation fails with an error naming "extra.cloche" and image "web"

  Scenario: an image block without a dockerfile fails validate
    Given an image project whose project.cloche declares:
      """
      image web {
        context = "services/web"
      }
      """
    When the image user runs "cloche validate"
    Then the image validation fails with an error naming "project.cloche" and image "web"
    And the image error mentions "dockerfile"

  Scenario: a negative prewarm fails validate
    Given an image project whose project.cloche declares:
      """
      image web {
        dockerfile = "services/web/Dockerfile"
        prewarm    = -1
      }
      """
    When the image user runs "cloche validate"
    Then the image validation fails with an error naming "project.cloche" and image "web"
    And the image error mentions "prewarm"

  Scenario: a valid prewarm is accepted but noted as having no effect yet
    Given an image project whose project.cloche declares:
      """
      image web {
        dockerfile = "services/web/Dockerfile"
        prewarm    = 2
      }
      """
    When the image user runs "cloche validate"
    Then the image validation succeeds
    And the image validate output notes that prewarm has no effect yet

  # ── L2: per-image builds, tags and container image resolution ─────────────

  Scenario: two declared images build once each with their own tags
    Given an image project with Docker available and images "web" and "cli" declared
    And an image workflow "build-web" using container image "web"
    And an image workflow "build-cli" using container image "cli"
    When the image user runs workflows "build-web" and "build-cli"
    Then image "web" is built and tagged "<project-image>-web"
    And image "cli" is built and tagged "<project-image>-cli"
    When the image user runs workflows "build-web" and "build-cli" again
    Then neither image is rebuilt

  Scenario: changing one image's build arg rebuilds only that image
    Given an image project with Docker available and images "web" and "cli" declared
    And both declared images have already been built
    When the image user changes build arg "PYTHON_VERSION" of image "web" to "3.13"
    And the image user runs workflows that use images "web" and "cli"
    Then image "web" is rebuilt with build arg "PYTHON_VERSION=3.13"
    And image "cli" is not rebuilt

  Scenario: an undeclared image is pulled as-is and never built
    Given an image project with Docker available and only a .cloche/Dockerfile
    And an image workflow "lint" using container image "alpine:3.20"
    And "alpine:3.20" is not present locally
    When the image user runs workflow "lint"
    Then "alpine:3.20" is pulled
    And no image is built from .cloche/Dockerfile for "alpine:3.20"
    And workflow "lint" runs in "alpine:3.20"

  Scenario: a default-only project keeps today's tag and does not rebuild
    Given an image project with Docker available and only a .cloche/Dockerfile
    And the default image was built and tagged "<project-image>" before the upgrade
    When the image user runs a workflow with no container image set
    Then the run uses the image tagged "<project-image>"
    And the default image is not rebuilt

  Scenario: validate warns when an undeclared name matches a local Cloche-built tag
    Given an image project with Docker available and only a .cloche/Dockerfile
    And Docker has a local Cloche-built image tagged "legacy-tools"
    And an image workflow "old" using container image "legacy-tools"
    When the image user runs "cloche validate"
    Then the image validation succeeds
    And the image validate output warns that "legacy-tools" should be declared as an image block
