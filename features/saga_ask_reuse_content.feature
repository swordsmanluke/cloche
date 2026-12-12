Feature: Saga "ask --reuse" notices changed doc and attach content
  The reuse record of a restarted ask is keyed on the question file and on the
  content of every doc and attachment it names, so an edited document is posted
  again instead of Saga showing the old one. Saga is stubbed.

  Scenario: a changed doc with an identical question file is posted again by a later attempt
    Given a reusecontent task whose first attempt asked with --reuse a question file naming a doc
    When the reusecontent doc is edited and a later attempt asks --reuse with the identical question file
    Then the reusecontent ask posts the questions again and returns new ids
    And the reusecontent posted batch carries the edited doc

  Scenario: a changed attachment with an identical question file is posted again
    Given a reusecontent task whose first attempt asked with --reuse a question file naming an attachment
    When the reusecontent attachment is edited and a later attempt asks --reuse with the identical question file
    Then the reusecontent ask posts the questions again and returns new ids

  Scenario: unchanged docs and attachments still reuse the posted questions (guard)
    Given a reusecontent task whose first attempt asked with --reuse a question file naming a doc and an attachment
    When a later attempt asks --reuse with the identical question file and untouched files
    Then the reusecontent ask returns the first attempt's ids
    And the reusecontent saga stub received no second post

  Scenario: a doc that is not a valid path is still refused when a record exists
    Given a reusecontent task whose first attempt asked with --reuse a question file naming a doc
    When the reusecontent doc is deleted and a later attempt asks --reuse with the identical question file
    Then the reusecontent ask fails with an error naming the missing file
    And the reusecontent saga stub received no second post
