@wrapped_cloche-m3c @L2
Feature: A run's result never reverts work merged while it was running
  A run's result commit sits on the commit its container was actually seeded
  with, so merging it keeps whatever landed on main in the meantime.

  Scenario: Work merged during a run survives that run's result
    Given a run whose container was seeded from main
    And other work is merged to main while the run is in progress
    When the run's result is extracted and merged into main
    Then main contains both the run's changes and the other work
    And the result commit's parent is the commit the container was seeded with

  Scenario: Extraction fails loudly when the seeded commit cannot be established
    Given a finished run whose container's seeded commit cannot be established
    When the run's result is extracted
    Then the extraction fails with an error naming the seeded commit problem
    And nothing new is published on the run's result branch
