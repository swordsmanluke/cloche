Feature: Attempt logs API does not duplicate child-run lines already archived in the shared full.log
  All runs of an attempt share one full.log, so output from a child run is
  archived in the same file the host run's archive is read from. The logs
  endpoint must return each line once and keep from=<index> stable.

  Scenario: Child lines present in both the archive and the live stream appear once
    Given the shared full.log archives 2 host lines and 3 child-run lines of step "build"
    And the child run is still live and its broadcaster holds the same 3 lines
    When the dedupe client fetches the attempt logs
    Then the response has 5 lines in total
    And each child line appears exactly once

  Scenario: Repeated-content live lines are not dropped when the archive is partway through the live window
    Given a live step "test" emitted the lines "ok", "done", "ok", "done"
    And the shared full.log has archived only the first 2 of those lines
    When the dedupe client fetches the attempt logs
    Then the response contents are "ok", "done", "ok", "done"

  Scenario: A new live line equal to a later archived line is kept
    Given the child run's live lines are "start", "tick", "tick"
    And the shared full.log has archived "start" and "tick"
    When the dedupe client fetches the attempt logs
    Then the response contents are "start", "tick", "tick"

  Scenario: from=index stays consistent while child output moves from live to archive
    Given the dedupe client fetched 4 lines of a live child run
    And 2 of those lines are then archived into the shared full.log
    When the dedupe client refetches with from set to 4
    Then only lines not seen before are returned and none is repeated or missing
