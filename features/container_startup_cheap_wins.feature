Feature: Cheap container start-up wins that keep host isolation
  Starting a container sends its files in one archive, reuses a cached image
  freshness result, notices a running container sooner, and builds a DRA's
  egress sidecar and network alongside the file copy. Container contents and
  the isolation guarantees (C1-C4, G1-G8 in the container-startup-speed design)
  are unchanged.

  Scenario: A normal start delivers all start-up files in a single copy
    Given a project with overrides, a prompt, an external module directory and credentials
    When a normal workflow container is started
    Then exactly one copy into the container is issued
    And the container holds the overrides, manifest, prompt, module directories, credentials and project

  Scenario: Container files keep the same owners and credentials as before
    Given a project with overrides, a prompt, an external module directory and credentials
    When a normal workflow container is started
    Then every file in the container has the owner and mode it had before this change
    And the credentials are copies inside the container and not bind mounts

  Scenario: A container-written symlink is not published to the host
    Given a finished container that wrote a symlink where the host expects a regular file
    When the host copies or publishes that file
    Then the host refuses it and nothing outside the run directory is read

  Scenario: Image freshness is checked once per Dockerfile and base image
    Given a Dockerfile and base image that were already checked on this daemon
    When another container is started from them
    Then no image freshness inspect checks run

  Scenario: A changed Dockerfile or base image forces a fresh check
    Given a Dockerfile and base image that were already checked on this daemon
    When the Dockerfile changes or the base image is replaced
    And a container is started
    Then the image freshness checks run again

  Scenario: A normal run is noticed as running sooner than a locked one
    Given a normal workflow container that is running
    When the start-up waits for it to be running
    Then the wait ends well before the full settle window

  Scenario: A locked DRA keeps the full settle window
    Given a locked DRA container that is running
    When the start-up waits for it to be running
    Then the full settle window is observed before the start succeeds

  Scenario: A DRA's egress sidecar and network are created alongside the copy
    Given a locked DRA with an egress allowlist
    When the DRA container is started
    Then the egress sidecar and internal network are created while the files are being copied
    And the DRA starts with egress limited to the allowlist

  Scenario: Failure to create the egress sidecar fails the DRA start closed
    Given a locked DRA with an egress allowlist
    And the egress sidecar cannot be created
    When the DRA container is started
    Then the start fails and no agent runs
    And no container is left running without enforced egress

  Scenario: Failure to create the internal network fails the DRA start closed
    Given a locked DRA with an egress allowlist
    And the internal network cannot be created
    When the DRA container is started
    Then the start fails and no agent runs
    And no container is left running without enforced egress

  Scenario: Two DRAs never share an egress sidecar or network
    Given two locked DRAs starting at the same time
    When both containers are started
    Then each DRA has its own egress sidecar and its own internal network
