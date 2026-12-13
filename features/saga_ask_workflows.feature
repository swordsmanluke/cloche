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
