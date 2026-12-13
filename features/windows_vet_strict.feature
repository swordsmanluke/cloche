Feature: The Windows vet check is strict and the features suite compiles for Windows
  Vetting for Windows must fail on any problem, and the web and docker adapters
  must compile there, so ./features vets cleanly.

  Scenario: The windows vet step in the coverage test fails on any non-zero vet exit
    Given the coverage test's windows vet step
    When vet output has a package header line or "undefined: syscall" but the exit status is non-zero
    Then the vet step reports a failure
    And the step no longer accepts output only because it contains "# github.com/" or "undefined: syscall"
