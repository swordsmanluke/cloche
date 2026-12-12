Feature: Include copy verifies file identity by handle on Windows
  The include copy checks that the file it opened is the file it inspected.
  On Windows os.SameFile on an Lstat result re-opens the path lazily, so a
  swap between the check and the open goes unnoticed. The check must use
  handle-based identity captured at Lstat time.

  Scenario: The docker adapter vets cleanly for Windows
    When the docker adapter package is vetted with GOOS=windows
    Then the vet completes with no errors

  Scenario: A Windows-specific identity helper uses handle-based file information
    Given the docker adapter's Windows-specific source files
    Then they obtain the volume serial number and file index from the opened handle
    And the include copy does not rely on os.SameFile of an Lstat result on Windows

  Scenario: A file swapped for another file after the check is not copied
    Given an include directory containing a regular file "a.txt"
    And the file is replaced by a different file after it is inspected but before it is opened
    When the include files are copied into the container archive
    Then the archive does not contain the swapped-in content

  Scenario: A file swapped for a symlink after the check is not copied
    Given an include directory containing a regular file "a.txt"
    And the file is replaced by a symlink to a secret outside the directory before it is opened
    When the include files are copied into the container archive
    Then the archive does not contain the secret

  Scenario: Guard: unchanged regular files keep being copied
    Given an include directory containing a regular file "a.txt"
    When the include files are copied into the container archive
    Then the archive contains "a.txt" with its original content

  Scenario: Guard: the existing docker adapter tests keep passing
    When the docker adapter package tests are run
    Then they pass
