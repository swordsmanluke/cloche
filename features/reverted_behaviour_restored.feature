@wrapped_cloche-m3c @L1
Feature: Behaviour silently reverted by test-plan commits is back
  The locked-container symlink lock-down, the startup sweep of orphaned services and the
  container start-up speed-ups were merged and later removed by unrelated
  commits. Users get all of them again, on the current push-based start path.

  Scenario: A daemon restart removes orphaned services and networks
    Given a run with support services and a network died with the previous daemon
    When the daemon is restarted
    Then the orphaned run's services and network are removed
