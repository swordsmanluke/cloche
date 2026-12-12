Feature: Include copy resists symlink swaps and the Windows status page shows unknown disk
  On platforms without O_NOFOLLOW (Windows) the include copy re-checks the file it
  actually opened, and the Windows status page no longer claims "Disk 0%".

  Scenario: An include swapped for a symlink after the check is refused
    Given an include source that is a regular file when first checked
    And the source is replaced by a symlink to a file outside the project before it is opened
    When the include is copied into a container workspace on a platform without no-follow opens
    Then nothing is copied for that include
    And the outside file's contents do not appear in the container workspace

  Scenario: An include that is not the same file once opened is refused
    Given an include source that is a regular file when first checked
    And a different file is in its place by the time it is opened
    When the include is copied into a container workspace on a platform without no-follow opens
    Then nothing is copied for that include

  Scenario: An include that is not a regular file once opened is refused
    Given an include source that is a regular file when first checked
    And a directory or device is in its place by the time it is opened
    When the include is copied into a container workspace on a platform without no-follow opens
    Then nothing is copied for that include

  Scenario: Unchanged regular includes are still copied without no-follow opens
    Given an include source that is a regular file when first checked
    When the include is copied into a container workspace on a platform without no-follow opens
    Then the file is copied to the container workspace with its contents intact

  Scenario: The Windows status page does not show a 0% disk figure
    Given a status page handler configured as on Windows
    When the engine status page is requested
    Then the page is served successfully
    And the page does not contain "Disk 0%"
    And the page shows the disk usage as unknown or omits it

  Scenario: The unix status page still shows a real disk percentage (guard)
    Given a web handler on a unix host
    When the engine status page is requested
    Then the page shows a disk usage percentage for the data directory

  Scenario: The Windows status scenario checks the unknown-disk behaviour
    Given the feature file "windows_vet_clean.feature"
    When its Windows engine status scenario is read
    Then its steps assert that disk usage is unknown or omitted, not merely that the page is served

  Scenario: The unix engine status step fails when go test runs no tests
    Given a go test run whose output says "no tests to run"
    When the unix "engine status is requested" step evaluates the result
    Then the step fails and reports that no tests ran
