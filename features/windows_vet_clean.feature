Feature: Packages vet cleanly when targeting Windows
  The docker and web adapters keep their unix-only system calls in unix-specific
  files, so GOOS=windows go vet succeeds for the features suite and everything it
  depends on, without the "vet succeeds" step having to ignore dependency errors.

  Scenario: The features suite vets cleanly for Windows with no errors at all
    Given the windows vet target "./features/"
    When go vet runs with GOOS=windows
    Then vet exits successfully with no output

