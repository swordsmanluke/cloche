Feature: Real-Docker tests are green on a machine with Docker
  A developer with Docker runs the Go tests and gets a trustworthy result:
  the real-Docker tests seed their containers from a committed project and
  pass, and a test that could not run is reported as skipped, never as passed.

  # L1 (wrapped_cloche-z3j.1): the four TestDockerRuntime_ tests

  Scenario: The container runtime tests pass with Docker and the base image
    Given a Docker daemon is available
    And the image "cloche-base:latest" is built
    When the developer runs the container runtime tests
    Then each of these tests is reported as passed:
      | TestDockerRuntime_StartAndStop  |
      | TestDockerRuntime_Wait          |
      | TestDockerRuntime_ContainerSize |
      | TestDockerRuntime_FilesPresent  |

  Scenario: A seeded container holds the project's committed file
    Given a Docker daemon is available
    And the image "cloche-base:latest" is built
    When the developer runs the test "TestDockerRuntime_FilesPresent"
    Then the test passes after finding the committed file in "/workspace"

  Scenario: The container runtime tests are skipped when the base image is not built
    Given a Docker daemon is available
    And the image "cloche-base:latest" is not built
    When the developer runs the container runtime tests
    Then each container runtime test is reported as skipped
    And each skip message names "cloche-base"

  Scenario: The container runtime tests are skipped without a Docker daemon
    Given no Docker daemon is available
    When the developer runs the container runtime tests
    Then each container runtime test is reported as skipped

  # L2 (wrapped_cloche-z3j.2): DRA tests on a rebuilt image, then the whole suite

  Scenario: The DRA tests pass on a rebuilt DRA image
    Given a Docker daemon is available
    And the image "cloche-dra:latest" has been rebuilt from the current source
    When the developer runs the DRA container tests
    Then each of these tests is reported as passed:
      | TestDRAImage_HasNoBuildTools             |
      | TestLockedContainer_ProjectWriteFails    |
      | TestDRAWake_ReachesHTTPAPIThroughSidecar |
      | TestDRAWake_LeavesNoNetworkBehind        |

  Scenario: The whole test suite is green with Docker
    Given a Docker daemon is available
    And the image "cloche-base:latest" is built
    And the image "cloche-dra:latest" has been rebuilt from the current source
    When the developer runs the whole test suite
    Then the test run succeeds
    And none of the container runtime or DRA container tests is skipped
