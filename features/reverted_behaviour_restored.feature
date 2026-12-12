@wrapped_cloche-m3c @L1
Feature: Behaviour silently reverted by test-plan commits is back
  The locked-container symlink lock-down, the startup sweep of orphaned services and the
  container start-up speed-ups were merged and later removed by unrelated
  commits. Users get all of them again, on the current push-based start path.

  Scenario: A locked container starts although the project holds a dangling symlink
    Given a locked project with a dangling symlink in a nested folder
    When the user starts the locked container on that project
    Then the locked agent starts

  Scenario: Locking down the project never follows a symlink
    Given a locked project with a symlink pointing outside the workspace
    When the user starts the locked container on that project
    Then the outside target of that symlink keeps its owner and mode

  Scenario: A daemon restart removes orphaned services and networks
    Given a run with support services and a network died with the previous daemon
    When the daemon is restarted
    Then the orphaned run's services and network are removed

  Scenario: A daemon restart leaves the services of running runs alone
    Given a run with support services and a network is still running
    When the daemon is restarted
    Then the running run's services and network are still there

  Scenario: Starting again from an unchanged image skips the repeated freshness checks
    Given a run has already started from an up-to-date project image
    When another run starts from the same unchanged image
    Then the second start confirms freshness with only the base image lookup

  Scenario: A changed Dockerfile is still noticed after a fresh result was remembered
    Given a run has already started from an up-to-date project image
    And the user then changes the project's Dockerfile
    When another run starts for that project
    Then the image is rebuilt before the container starts

  Scenario: Normal runs are confirmed running quickly while locked runs keep their settle window
    Given a normal run and a locked run
    When both containers are started
    Then the normal start is confirmed running without waiting out a settle window
    And the locked start is still watched for the full settle window

  Scenario: A locked start sets up egress while it prepares the rest of the start
    Given a locked run whose egress setup is slow
    When the locked container is started
    Then the rest of the start preparation proceeds without waiting for egress
    And the agent does not start until egress is in place

  Scenario: A locked start whose egress setup fails starts nothing
    Given a locked run whose egress setup fails
    When the locked container is started
    Then the start fails and the agent never runs
    And no egress sidecar or network is left behind
