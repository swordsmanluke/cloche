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
