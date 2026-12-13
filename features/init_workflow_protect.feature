Feature: cloche init-workflow protects existing files and confines the agent to .cloche/
  Running "cloche init-workflow --agent" in a customised project must never
  overwrite an existing .cloche/ file, and must report or undo agent edits
  made outside .cloche/.

  Background:
    Given a project with a customised ".cloche/develop.cloche", ".cloche/Dockerfile" and ".cloche/prompts/implement.md"

  Scenario: Existing workflow, Dockerfile and prompts are kept when the agent rewrites them
    Given a stub agent that rewrites those three files with valid content
    When the user runs init-workflow with the stub agent
    Then each of those three files has its original customised content
    And the output says the existing files were left untouched

  Scenario: Agent edits outside .cloche/ are reported on success
    Given a stub agent that adds a valid workflow and also edits "src/main.go"
    When the user runs init-workflow with the stub agent
    Then the output warns that "src/main.go" was changed outside ".cloche/"
