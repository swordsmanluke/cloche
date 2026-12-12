Feature: Saga module ask resolves a relative SAGA_BIN
  The saga module's "ask" resolves a SAGA_BIN given as a relative path (such as
  ./bin/saga) against the directory the step was started from, and runs saga
  from the project directory only when the batch has docs or attachments.
  In every scenario the start directory and the project directory are two
  different directories, and the saga stub is found only via the start directory.
  Saga is stubbed; the real saga binary is never used.

  Scenario: a relative SAGA_BIN is found and saga keeps the start directory when there are no docs
    Given a relsaga start directory holding the saga stub at "./bin/saga", distinct from the project directory
    And a relsaga question file with title, context and questions only
    When the relsaga step runs "ask" with SAGA_BIN set to "./bin/saga" from a directory other than the project
    Then the relsaga call succeeds and sets "question_ids"
    And the relsaga stub was run once
    And the relsaga stub ran in the directory the step was started from

  Scenario: a relative SAGA_BIN is found when the batch has docs and an attachment
    Given a relsaga start directory holding the saga stub at "./bin/saga", distinct from the project directory
    And a relsaga question file with a doc and an attachment that exist in the project
    When the relsaga step runs "ask" with SAGA_BIN set to "./bin/saga" from a directory other than the project
    Then the relsaga call succeeds and sets "question_ids"
    And the relsaga stub received the doc and the attachment

  Scenario: an ask with docs still runs saga from the project directory (guard)
    Given a relsaga start directory holding the saga stub at "./bin/saga", distinct from the project directory
    And a relsaga question file with a doc and an attachment that exist in the project
    When the relsaga step runs "ask" with SAGA_BIN set to "./bin/saga" from a directory other than the project
    Then the relsaga stub ran in the project directory

  Scenario: a bare SAGA_BIN name is still looked up on PATH (guard)
    Given a relsaga stub on PATH as "saga", with the project directory distinct from the start directory
    And a relsaga question file with title, context and questions only
    When the relsaga step runs "ask" with SAGA_BIN set to "saga" from a directory other than the project
    Then the relsaga call succeeds and sets "question_ids"
