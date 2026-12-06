Feature: .clocheinclude copies files outside git into the container (in only)
  A project can list untracked or ignored files in .clocheinclude. They are
  present in the container at the same path, never copied back, and dropped
  from the result branch when unchanged.

  Scenario: An untracked file named in .clocheinclude is present in the container
    Given a project whose git does not track "local/seed.db"
    And ".clocheinclude" contains "local/seed.db"
    When a run starts
    Then "local/seed.db" exists in the container workspace with its host content
    And "local/seed.db" is owned by the agent user

  Scenario: A git-ignored file named in .clocheinclude is present in the container
    Given a project whose .gitignore ignores "build/cache.bin"
    And ".clocheinclude" contains "build/cache.bin"
    When a run starts
    Then "build/cache.bin" exists in the container workspace

  Scenario: A file not named in .clocheinclude is absent from a clean-snapshot run
    Given a project with an untracked file "scratch/notes.txt" that ".clocheinclude" does not name
    When a run starts from a clean snapshot
    Then "scratch/notes.txt" does not exist in the container workspace

  Scenario: Clean-snapshot runs still receive included files
    Given a project whose git does not track "local/seed.db"
    And ".clocheinclude" contains "local/seed.db"
    When a run starts from a clean snapshot
    Then "local/seed.db" exists in the container workspace

  Scenario: Negation excludes files from an otherwise broad pattern
    Given untracked files "data/a.csv" and "data/secret.csv"
    And ".clocheinclude" contains "data/*.csv" and "!data/secret.csv"
    When a run starts
    Then "data/a.csv" exists in the container workspace
    And "data/secret.csv" does not exist in the container workspace

  Scenario: Unchanged included files are absent from the result branch
    Given an untracked file "local/seed.db" named in ".clocheinclude"
    When a run finishes without modifying "local/seed.db"
    Then the result branch does not contain "local/seed.db"

  Scenario: Nothing is written back to the project directory
    Given an untracked file "local/seed.db" named in ".clocheinclude"
    When a run modifies "local/seed.db" and finishes
    Then the host copy of "local/seed.db" is byte-for-byte unchanged
    And the project directory has no new files from the run

  Scenario: A pattern matching a tracked file does nothing
    Given a tracked file "src/main.go" that ".clocheinclude" also names
    When a run starts
    Then "src/main.go" in the container is the committed version
    And the result branch shows no change to "src/main.go"

  Scenario: A symlink in an included path does not leak files from outside the project
    Given ".clocheinclude" names an untracked symlink "local/link" pointing outside the project
    When a run starts
    Then no file from outside the project directory is present in the container workspace

  Scenario: Included files in a nested repository keep their repo-relative path
    Given a multi-repo project with repository path "services/api"
    And "services/api/.env.local" is untracked in that repository
    And ".clocheinclude" contains "services/api/.env.local"
    When a run starts
    Then "services/api/.env.local" exists in the container workspace

  Scenario: Validate warns about a pattern that matches nothing or a tracked path
    Given a project whose ".clocheinclude" has one pattern matching no file and one naming a tracked path
    When the user runs "cloche validate"
    Then the output warns that the first pattern matches nothing
    And the output warns that the second pattern names a tracked path

  Scenario: Validate is silent for a good .clocheinclude
    Given a project whose ".clocheinclude" names only existing untracked files
    When the user runs "cloche validate"
    Then the output contains no ".clocheinclude" warnings
