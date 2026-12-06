Feature: Git transport 4 - push-seeded container workspace
  A run's container workspace is seeded by pushing the base commit from the
  host into a git repository initialised inside the container, instead of
  copying a host checkout or tarball. Uncommitted and untracked host files no
  longer reach containers unless named in .clocheinclude.

  Scenario: A single-repo run is seeded from the base commit by push
    Given a push-seed project with a committed file "src/main.go" and an untracked file "scratch.txt"
    When a push-seed run starts its container
    Then the push-seed workspace contains "src/main.go" exactly as committed at the base commit
    And the push-seed workspace does not contain "scratch.txt"
    And every push-seed workspace file is owned by the agent user
    And the push-seed start timings show no host-side checkout or tar phase

  Scenario: Files named in .clocheinclude are copied in alongside the pushed base
    Given a push-seed project with a committed file "src/main.go" and an untracked file "local.env" named in .clocheinclude
    When a push-seed run starts its container
    Then the push-seed workspace contains "src/main.go" exactly as committed at the base commit
    And the push-seed workspace contains "local.env" with its host contents

  Scenario: The container cannot read older history or other runs' objects
    Given a push-seed project with three commits and a second run that has created its own commits
    When a push-seed run starts its container
    Then the push-seed container history holds only the base commit
    And objects created by the other run are not readable in the push-seed container

  Scenario: Tracked paths excluded by .clocheignore, ExcludePaths or CopyOnly are absent
    Given a push-seed project whose tracked paths "secrets/key.pem" and "vendor/lib.go" are excluded
    When a push-seed run starts its container
    Then the push-seed workspace equals the base commit minus the excluded paths
    And the push-seed container history keeps the base commit's parents but not the excluded content

  Scenario: Nested repositories are each seeded in their own place
    Given a push-seed project with a nested "[[repositories]]" entry at "libs/core"
    When a push-seed run starts its container
    Then the push-seed workspace contains the outer repository at its base commit
    And the push-seed workspace contains the nested repository at "libs/core" at its own base commit

  Scenario: A failed seed push fails the run with a clear error
    Given a push-seed project with a committed file "src/main.go"
    And the push into the container will fail
    When a push-seed run starts its container
    Then the push-seed run fails before its first step
    And the push-seed failure message names the seed push and the underlying cause

  Scenario: The agent does not touch the workspace before its first step
    Given a push-seed project with a committed file "src/main.go" and an untracked file "local.env" named in .clocheinclude
    When a push-seed run starts its container
    Then the seed, overrides, manifest, prompt, external-module dirs, .clocheinclude files and auth are in place before the first step
    And cloche-agent made no change to the push-seed workspace before its first step

  Scenario: Resume from a committed image still starts
    Given a push-seed run that was committed to an image after its first step
    When the push-seed run is resumed from that image
    Then the push-seed resumed container starts with its workspace intact

  Scenario: A read-only project container (DRA) still starts
    Given a push-seed project mounted read-only for a DRA container
    When a push-seed DRA container starts
    Then the push-seed DRA container is running and the project on the host is unchanged

  Scenario: The removed snapshot and live-tree fallback no longer exist
    Given the repository's tracked source files
    Then no tracked Go file references materializeCleanSnapshot, cloneAt, shallowFetch or the seed-dir memo
    And the container wrapper no longer runs a recursive chown of the workspace
