Feature: The Windows vet check is strict and the features suite compiles for Windows
  Vetting for Windows must fail on any problem, and the web and docker adapters
  must compile there, so ./features vets cleanly.

  Scenario: The features suite and generic adapter vet with exit status 0 for Windows
    When "go vet ./features/ ./internal/adapters/agents/generic/" runs with GOOS=windows
    Then the vet command exits with status 0
    And the vet command prints no diagnostics

  Scenario: The web adapter compiles for Windows
    When "go build ./internal/adapters/web/" runs with GOOS=windows
    Then the build command exits with status 0

  Scenario: The docker adapter compiles for Windows
    When "go build ./internal/adapters/docker/" runs with GOOS=windows
    Then the build command exits with status 0

  Scenario: The windows vet step in the coverage test fails on any non-zero vet exit
    Given the coverage test's windows vet step
    When vet output has a package header line or "undefined: syscall" but the exit status is non-zero
    Then the vet step reports a failure
    And the step no longer accepts output only because it contains "# github.com/" or "undefined: syscall"

  Scenario: Unix behaviour of the adapters is kept (guard)
    When the web and docker adapter package tests run on this platform
    Then the adapter package tests report ok
