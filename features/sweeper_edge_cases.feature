Feature: The container sweeper handles edge cases safely
  The daily sweep must not clobber runs changed while it works, must not delete
  containers whose age is unknown, and must say so when stored cleanup settings
  are unusable.

  Scenario: Releasing a kept container does not overwrite a concurrent run change
    Given the edge sweeper has a kept container whose run is being sweeped
    And the run is marked failed by the daemon after the sweep started
    When the edge sweep releases the kept flag
    Then the run no longer has its kept flag
    And the run is still marked failed

  Scenario: A container whose runs have no timestamps is skipped and logged
    Given the edge disk is full and a stopped container's runs have no start or completion time
    When the edge sweep runs
    Then that container is not deleted
    And the sweep log says the container was skipped for having no known age

  Scenario: Unusable stored settings fall back to defaults and are logged
    Given the stored cleanup settings contain an unparseable value and a non-positive value
    When the edge settings are loaded
    Then the default values are used
    And the log names each setting that fell back to its default

  Scenario: A failing inspect does not stop the sweep
    Given the edge sweeper has two stopped old containers and inspecting the first fails
    When the edge sweep runs
    Then the inspect error is logged
    And the second container is still deleted

  Scenario: A failing remove keeps the run record and carries on
    Given the edge sweeper has two stopped old containers and removing the first fails
    When the edge sweep runs
    Then the remove failure is logged
    And the first container's runs are left untouched
    And the second container is deleted

  Scenario: A container that no longer exists is treated as already gone
    Given the edge sweeper has a stopped old container that Docker reports as not found
    When the edge sweep runs
    Then no error is reported for it
    And its kept flag is cleared

  Scenario: Several runs sharing one container are handled together
    Given three runs share one old stopped container and one of them is recent
    When the edge sweep runs
    Then the container is judged by its newest run and kept
    And no run of that container is modified
