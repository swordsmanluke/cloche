Feature: DRAs ask through an ask step inside the wake-up run
  A DRA that needs a ruling writes a question file and ends its step "asked".
  The wake-up runs the project's "ask" workflow, stays awake until it returns,
  and resumes the same session to act on the answers.
  Design: docs/plans/2026-12-06-module-workflows-design.md §5-§6.

  # Layer map: L1 = the wake-up's ask and answered steps (stub project "ask"
  # workflow). L2 = `cloche validate` and the wait with the saga module bound
  # (only the Saga backend is stubbed).

  # ── L1: asking inside the wake-up ─────────────────────────────────────────

  Scenario Outline: a DRA that ends asked gets the answers back in the same session
    Given an asking DRA "performance" in a project with a stub "ask" workflow that answers "Ship it"
    And the asking DRA's wake-up <starts>
    When the asking DRA writes a question file and ends "asked"
    Then the stub "ask" workflow receives that question file
    And the asking DRA continues in the same agent session
    And the continued session can read the answer "Ship it" from the answers file
    And the asking wake-up succeeds when the continued session ends "success"

    Examples:
      | starts                     |
      | resumes an earlier session |
      | starts a fresh session     |

  Scenario: a failed ask is reported to the DRA without restarting the wake-up
    Given an asking DRA "performance" in a project with a stub "ask" workflow that fails
    And the asking DRA's wake-up resumes an earlier session
    When the asking DRA writes a question file and ends "asked"
    Then the asking DRA continues in the same agent session
    And the continued session is told that no answer came
    And the asking wake-up succeeds when the continued session ends "success"
    And no fresh wake-up is started
    And the question is asked exactly once

  Scenario: the DRA can ask a follow-up question after reading the answers
    Given an asking DRA "performance" in a project with a stub "ask" workflow that answers "Ship it"
    When the asking DRA writes a question file and ends "asked"
    And the continued session writes a second question file and ends "asked"
    Then the stub "ask" workflow receives the second question file
    And the asking DRA continues in the same agent session

  Scenario: a DRA that never stops asking is cut off without a fresh wake-up
    Given an asking DRA "performance" in a project with a stub "ask" workflow that answers "Ship it"
    And the asking DRA's wake-up resumes an earlier session
    When the asking DRA ends "asked" every time it runs
    Then the asking wake-up ends after a bounded number of questions
    And no fresh wake-up is started

  Scenario: a wake-up that never asks behaves as before
    Given an asking DRA "performance" in a project with a stub "ask" workflow that answers "Ship it"
    When the asking DRA ends "success" without asking
    Then the asking wake-up succeeds
    And the stub "ask" workflow is never run

  Scenario: stopping a wake-up that waits on its question starts no further agent
    Given an asking DRA "performance" in a project with a stub "ask" workflow that never returns
    And the asking DRA's wake-up resumes an earlier session
    When the asking DRA writes a question file and ends "asked"
    And the asking wake-up is stopped while its question is open
    Then no further agent step runs for the asking DRA

  Scenario: the DRA is told to ask with a question file
    Given an asking DRA "performance" in a project with a stub "ask" workflow that answers "Ship it"
    When the asking DRA is woken
    Then its instructions say to write a question file, set "questions_file" and end "asked"
    And its instructions do not mention "cloche questions"

  # ── L2: validate ──────────────────────────────────────────────────────────

  Scenario Outline: validate refuses a project with a DRA but no usable ask
    Given an asking project with a DRA "performance" and <ask setup>
    When the asking project owner runs "cloche validate"
    Then the asking validation fails with an error mentioning "<mention>"

    Examples:
      | ask setup                                                 | mention                                                                                                                                  |
      | no "ask" workflow                                         | DRAs are defined (.cloche/dras/performance) but no "ask" workflow is: add `bind qa = <module>` to .cloche/project.cloche                 |
      | a qa module that is loaded but not bound                  | DRAs are defined (.cloche/dras/performance) but no "ask" workflow is: add `bind qa = <module>` to .cloche/project.cloche                 |
      | a project "ask" workflow that also needs the kv "channel" | channel                                                                                                                                  |
      | a project "ask" workflow that does not write answers_path | answers_path                                                                                                                             |

  Scenario Outline: validate accepts a usable ask, and projects without DRAs need none
    Given an asking project with <dras> and <ask setup>
    When the asking project owner runs "cloche validate"
    Then the asking validation succeeds

    Examples:
      | dras                | ask setup                                                       |
      | a DRA "performance" | the saga module bound with "bind qa = saga"                     |
      | a DRA "performance" | a project "ask" workflow taking questions_file, writing answers |
      | no DRAs             | no "ask" workflow                                               |

  # ── L2: the wait, with the saga module bound ──────────────────────────────

  Scenario: the DRA stays awake while its question is open and later events queue
    Given an asking DRA "performance" in a project that binds qa to saga with a stubbed Saga backend
    When the asking DRA writes a question file and ends "asked"
    Then the asking wake-up's run is shown as "waiting"
    And a cloche command made with the wake-up's credential still succeeds
    When a new event arrives for the asking DRA
    Then the event is queued in its inbox and no second wake-up starts
    When the stubbed Saga backend answers the question with "Ship it"
    Then the asking DRA continues in the same agent session
    And the continued session can read the answer "Ship it" from the answers file
    When the continued session ends "success"
    Then the asking DRA's next wake-up delivers the queued event

  Scenario: an answer that takes days still reaches the DRA
    Given an asking DRA "performance" in a project that binds qa to saga with a stubbed Saga backend
    When the asking DRA writes a question file and ends "asked"
    And the stubbed Saga backend answers the question with "Ship it" after 71 hours
    Then the asking DRA continues in the same agent session
    And the continued session can read the answer "Ship it" from the answers file
    And the asking wake-up succeeds when the continued session ends "success"
