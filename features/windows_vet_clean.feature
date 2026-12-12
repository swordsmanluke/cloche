Feature: Packages vet cleanly when targeting Windows
  The docker and web adapters keep their unix-only system calls in unix-specific
  files, so GOOS=windows go vet succeeds for the features suite and everything it
  depends on, without the "vet succeeds" step having to ignore dependency errors.

  Scenario: The features suite vets cleanly for Windows with no errors at all
    Given the windows vet target "./features/"
    When go vet runs with GOOS=windows
    Then vet exits successfully with no output

  Scenario: The docker adapter vets cleanly for Windows
    Given the windows vet target "./internal/adapters/docker/"
    When go vet runs with GOOS=windows
    Then vet exits successfully with no output

  Scenario: The web adapter vets cleanly for Windows
    Given the windows vet target "./internal/adapters/web/"
    When go vet runs with GOOS=windows
    Then vet exits successfully with no output

  Scenario: The vet check fails on any error, including errors in dependencies
    Given a vet run that failed with an error in a dependency package
    When the "vet succeeds" check evaluates the result
    Then the check fails and shows the vet output

  Scenario: Linux builds and vets are unaffected
    Given the windows vet target "./features/"
    When go vet runs for the host platform
    Then vet exits successfully with no output

  Scenario: Include copying still refuses symlinks on unix
    Given an include source that is a symlink to a file outside the project
    When the include is copied into a container workspace
    Then the symlink is refused and its target is not copied

  Scenario: Include copying still copies regular files on unix
    Given an include source that is a regular file
    When the include is copied into a container workspace
    Then the file is copied with its contents intact

  Scenario: The engine status page still reports disk space on unix
    Given a running web handler on a unix host
    When the engine status is requested
    Then the response includes the free disk space for the data directory

  Scenario: Engine status degrades gracefully on Windows
    Given a web handler built for Windows
    When the engine status is requested
    Then the response is served without disk space figures rather than failing
