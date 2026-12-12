Feature: Saga module question file accepts docs and attach
  A workflow can link documents to a whole batch or to one question, and attach
  a file to a question, in the question file it hands to the saga module's "ask"
  and "ask-async". Saga is stubbed; the real saga binary is never used.
  Ruled in Saga CLOCHE-A404. Design: docs/plans/2026-12-12-dream-workflow.md.

  Scenario: "ask" passes batch docs, question docs and an attachment to saga ask
    Given a docsq question file with "docs" on the batch and on a question and "attach" on a question
    And the files they name exist in the project
    When a docsq step calls "ask"
    Then the docsq saga stub received the batch docs, the question docs and the attachment in the batch it was asked to post
    And the docsq call posts the questions

  Scenario: "ask-async" passes docs and attach through too
    Given a docsq question file with "docs" on the batch and "attach" on a question
    And the files they name exist in the project
    When a docsq step calls "ask-async"
    Then the docsq saga stub received the docs and the attachment in the batch it was asked to post
    And the docsq call succeeds with "question_ids"

  Scenario: a question file without docs or attach is posted as before (guard)
    Given a docsq question file with only title, context and questions
    When a docsq step calls "ask-async"
    Then the docsq call succeeds with "question_ids"
    And the docsq saga stub received no docs and no attachments

  Scenario: "docs" that is not a list of strings is refused before anything is posted
    Given a docsq question file whose batch "docs" holds a number
    When a docsq step calls "ask"
    Then the docsq call fails with an error naming "docs"
    And nothing is posted to saga

  Scenario: "attach" that is not a string is refused before anything is posted
    Given a docsq question file whose question "attach" is a list
    When a docsq step calls "ask"
    Then the docsq call fails with an error naming "attach"
    And nothing is posted to saga

  Scenario: a doc or attachment that does not exist is refused before anything is posted
    Given a docsq question file naming a doc and an attachment that are not in the project
    When a docsq step calls "ask"
    Then the docsq call fails with an error naming the missing file
    And nothing is posted to saga

  Scenario: an absolute path or a path leaving the project is refused
    Given a docsq question file whose "attach" is an absolute path to an existing file
    When a docsq step calls "ask"
    Then the docsq call fails with an error saying paths must be relative to the project
    And nothing is posted to saga
    When the same docsq file names "../outside.md" as a doc
    Then the docsq call fails with an error saying paths must be relative to the project

  Scenario: a symlink named as a doc or attachment is refused
    Given a docsq question file whose "docs" names a symlink to a file outside the project
    When a docsq step calls "ask"
    Then the docsq call fails with an error saying the file must be a regular file
    And nothing is posted to saga

  Scenario: the README's "The question file" section describes docs and attach
    When a person reads the saga module README section "The question file"
    Then it lists "docs" on the batch and on a question and "attach" on a question
    And it says they are strings, paths relative to the project, and the files must exist
