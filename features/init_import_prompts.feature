Feature: cloche init builds an initial workflow from existing agent prompts and skills

  Scenario: The agent builds a workflow from used prompts and the result is left uncommitted
    Given a project directory with a git repository containing ".claude/commands/review.md" and ".claude/skills/lint/SKILL.md"
    And a stub agent that copies the review command and the lint skill and writes a valid workflow using them
    When the user runs "cloche init --new" in a terminal and picks the stub agent
    Then ".cloche/prompts/claude_commands/" contains "review.md"
    And ".cloche/prompts/claude_skills/lint/" contains "SKILL.md"
    And the generated workflow parses successfully
    And the scaffold files are left uncommitted
    And init makes no scaffold commit
    And the output tells the user to review with git and commit because containers only see committed files
