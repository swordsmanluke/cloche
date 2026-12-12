Feature: The web task-stack helpers repo-structure feature is removed
  features/web_task_stack_helpers_removal.feature and its step definitions only
  checked tracked filenames and regex-matched test function names. They assert
  no product behaviour and break when unit tests are renamed. They are deleted;
  the unit tests in the web adapter stay.

  Scenario: The task-stack helpers removal feature file is no longer tracked
    Given the tracked files of the cloche repository for the stack-wrapper cleanup
    Then the stack-wrapper cleanup finds no tracked "features/web_task_stack_helpers_removal.feature"

  Scenario: The task-stack helpers removal step definitions are no longer tracked
    Given the tracked files of the cloche repository for the stack-wrapper cleanup
    Then the stack-wrapper cleanup finds no tracked "features/web_task_stack_helpers_removal_test.go"

  Scenario: Keeps working - the web helper unit tests remain tracked
    Given the tracked files of the cloche repository for the stack-wrapper cleanup
    Then the stack-wrapper cleanup finds a tracked "internal/adapters/web/handler_task_stack_helpers_test.go"

  Scenario: The web adapter unit tests pass without the wrapper
    When the stack-wrapper cleanup runs "go test ./internal/adapters/web/"
    Then the stack-wrapper cleanup command succeeds
