Feature: Attempts tables name their status column "Status"
  The Task page attempts table headed its status column "Outcome" and the Run
  page attempts table headed it "Stopped at". Both headings become "Status".
  Only the heading changes; the cell content stays.

  Scenario: The Task page attempts table has a Status column heading
    Given a task with one attempt that has finished
    When the user opens the Task page
    Then the attempts table headings are Attempt, Run, Started, Status, Duration, Tokens

  Scenario: The Task page attempts table no longer has an Outcome heading
    Given a task with one attempt that has finished
    When the user opens the Task page
    Then the attempts table has no "Outcome" heading

  Scenario: The Task page status cells keep their content
    Given a task with one attempt that has finished
    When the user opens the Task page
    Then the Status cell of the attempt shows the same pill and note as the Outcome cell did

  Scenario: The Run page attempts table has a Status column heading
    Given a run that belongs to an attempt with a failed step
    When the user opens the Run page
    Then the attempts table headings are Attempt, Status, First error, Duration, Tokens, Prompt used

  Scenario: The Run page attempts table no longer has a Stopped at heading
    Given a run that belongs to an attempt with a failed step
    When the user opens the Run page
    Then the attempts table has no "Stopped at" heading

  Scenario: The Run page status cells keep their content
    Given a run that belongs to an attempt with a failed step
    When the user opens the Run page
    Then the Status cell of the attempt shows the same pill and failed step as the Stopped at cell did

  Scenario: Tracked docs and tests no longer name the old attempts table headings
    When the tracked docs are searched for the old attempts table headings
    Then web-dashboard.md and the web redesign design doc name "Status" for both attempts tables
    And no tracked test asserts the "Outcome" heading of the Task attempts table or the "Stopped at" heading of the Run attempts table
