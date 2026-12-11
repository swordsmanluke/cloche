Feature: DRA containers can be seeded because the DRA image ships git (ruling CLOCHE-A366)
  Every container is seeded by a git push, so the DRA image carries git for
  that purpose only. It still has no push credentials, tracker CLI or
  compilers, cloche doctor catches a DRA image built before git was added, and
  the DRA lock-down holds with a .git in /workspace.

  Scenarios that need a real Docker daemon and an image rebuilt with
  `make docker-dra` are skipped without them. A skip is not a pass.

  # --- L1: the image ---

  Scenario: A DRA wake container is seeded with the committed project
    Given a rebuilt DRA image and a DRA project with committed files
    When a DRA wake container is started for that project
    Then the wake container starts without a seeding error
    And the committed files are present in the wake container's workspace

  Scenario: The DRA image has git but still no build tools or tracker CLIs
    Given a rebuilt DRA image
    When the tools in the DRA image are listed
    Then "git" is available in the DRA image
    And none of "go, gcc, cc, make, bd, gh, saga" is available in the DRA image

  Scenario: Adding git gives the DRA image no push credentials
    Given a rebuilt DRA image
    When the DRA image is searched for git push credentials
    Then no git credential helper, stored credential or SSH key is found

  Scenario: The documentation explains why the DRA image has git
    When the DRA image description is read in the docs and the Dockerfile header
    Then both say git is present for the workspace seed
    And both still say the image has no push credentials and no tracker CLI

  # --- L2: doctor and lock-down ---

  Scenario: cloche doctor passes a DRA project whose DRA image has a usable git
    Given a doctor project with a DRA and a DRA image with a usable git
    When doctor is run on the DRA image project
    Then doctor reports the DRA image's git as supported

  Scenario: cloche doctor fails a DRA project whose DRA image is stale
    Given a doctor project with a DRA and a DRA image with no git
    When doctor is run on the DRA image project
    Then doctor reports a failure for the DRA image's git
    And the suggested fix for the DRA image is "make docker-dra"

  Scenario: cloche doctor leaves projects without a DRA alone
    Given a doctor project without a DRA and a DRA image with no git
    When doctor is run on the DRA image project
    Then doctor reports nothing about the DRA image's git

  Scenario: A locked DRA wake cannot change the project or its git repository
    Given a locked DRA wake container seeded with a git repository
    When the agent user tries to write to a project file and into ".git"
    Then both writes are refused inside the wake container
    And the project on the host is unchanged after the wake

  Scenario: A locked DRA wake still keeps its notes
    Given a locked DRA wake container seeded with a git repository
    When the agent user writes to the DRA's notes.md and the wake finishes
    Then the wake finishes without a git ownership error
    And the new notes.md content is written back to the host project
