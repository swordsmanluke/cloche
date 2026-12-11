Feature: Saga module offers a blocking ask beside ask-async, await-answer and read-answer
  A workflow asks a person by calling the saga module's "ask" with a question
  file, and gets the answers back as a JSON file. It can also post, end, and
  check later. Saga is stubbed; the real saga binary is never used.
  Design: docs/plans/2026-12-06-module-workflows-design.md §4.

  # ── L1: the four workflows and the answers file ───────────────────────────

  Scenario: a step calling "ask" waits for a person and returns the answers
    Given a sagaflow question file with two choice questions in the run's temp directory
    When a sagaflow step calls "ask"
    Then the sagaflow run is waiting and both questions are open in Saga
    When a person answers one sagaflow question by picking an option with a comment and the other under "Other"
    Then the sagaflow call succeeds with "question_ids" and "answers_path"
    And the sagaflow answers file is "answers-<first id>.json" in the run's temp directory
    And each sagaflow entry has "id", "prompt", "selected", "other", "text" and "author"
    And the sagaflow entries keep the picked label, the comment and the "Other" text, with empty values where unused

  Scenario: a person's answer is preferred over the judge's
    Given a sagaflow question answered by the judge and also by a person
    When the sagaflow "read-answer" workflow is called for that question
    Then the sagaflow entry holds the person's answer and the author Saga recorded for it

  Scenario: a workflow posts with "ask-async" and collects the answers later
    Given a sagaflow question file with two choice questions in the run's temp directory
    When a sagaflow step calls "ask-async"
    Then the sagaflow call succeeds with "question_ids" while the questions are still open
    And the sagaflow "await-answer" workflow reports both ids in "questions_open"
    When a person answers every sagaflow question
    Then the sagaflow "await-answer" workflow reports no open questions
    And the sagaflow "read-answer" workflow writes the same JSON answers file as "ask" to "answers_path"

  Scenario: "read-answer" fails while any question is unanswered
    Given two sagaflow questions of which only one is answered
    When the sagaflow "read-answer" workflow is called for both
    Then the sagaflow call fails and sets no "answers_path"

  Scenario Outline: "ask" fails and closes nothing when it cannot get an answer
    Given a sagaflow question file with two choice questions in the run's temp directory
    And the sagaflow Saga stub is set so that <problem>
    When a sagaflow step calls "ask"
    Then the sagaflow call fails
    And every sagaflow question that was posted is still open in Saga

    Examples:
      | problem                           |
      | posting fails                     |
      | checking for the answer fails     |
      | nobody answers before the timeout |

  Scenario Outline: a question file that is not a plain file in the temp directory is refused
    Given a sagaflow questions_file that is <location>
    When a sagaflow step calls "ask"
    Then the sagaflow call fails
    And nothing was posted to the sagaflow Saga stub

    Examples:
      | location                                       |
      | a symlink to a file elsewhere on the host      |
      | outside the run's temp directory               |
      | in a subdirectory of the run's temp directory  |

  Scenario: a symlink planted where the answers file goes is replaced, not written through
    Given a sagaflow question file with two choice questions in the run's temp directory
    And a sagaflow symlink to a host file planted at the answers file path
    When a sagaflow step calls "ask" and a person answers
    Then the sagaflow host file is unchanged
    And the sagaflow answers path is a regular file holding the answers

  Scenario: the saga module passes the qa conformance suite including the blocking ask
    When the sagaflow conformance suite runs the saga module against the stub
    Then every sagaflow conformance check passes, including a blocking "ask" answered while it waits

  # ── L2: validation, judge and restart ─────────────────────────────────────

  Scenario: a bad question file fails the ask and posts nothing
    Given a sagaflow question file that lists no questions
    When a sagaflow step calls "ask"
    Then the sagaflow call fails
    And nothing was posted to the sagaflow Saga stub

  Scenario Outline: the judge runs unless switched off and never fails the ask
    Given the sagaflow judge is <judge>
    When a sagaflow step calls "<workflow>" and any wait is answered by a person
    Then the sagaflow judge <ran>
    And the sagaflow call succeeds with "question_ids"

    Examples:
      | judge                        | workflow  | ran         |
      | left at its default          | ask       | was run     |
      | switched off with SAGA_JUDGE | ask       | was not run |
      | failing                      | ask       | was run     |
      | timing out                   | ask       | was run     |
      | hitting its token limit      | ask       | was run     |
      | failing                      | ask-async | was run     |

  Scenario: a later attempt asking the identical file reuses the posted questions
    Given a sagaflow task whose first attempt asked a question file and timed out
    When a later sagaflow attempt of that task asks the identical file and a person answers
    Then the sagaflow call returns the same "question_ids" as the first attempt
    And the sagaflow later attempt posted nothing

  Scenario Outline: a new question is posted when it is not a restart of the same ask
    Given a sagaflow task that has already asked a question file
    When <repeat>
    Then the sagaflow call returns new "question_ids"

    Examples:
      | repeat                                                   |
      | the same sagaflow attempt asks the identical file again  |
      | a later sagaflow attempt asks a reworded file            |
