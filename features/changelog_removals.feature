Feature: Changelog documents the 3.49.0 removals
  As an operator upgrading cloche
  I want the CHANGELOG to describe what 3.49.0 removed and how to migrate
  So that I can update my projects without reading commit history

  Scenario: The changelog has a 3.49.0 section above 3.48.0
    Given the repository CHANGELOG
    Then it has a "3.49.0" section listed before the "3.48.0" section
    And the 3.49.0 section is marked as containing breaking changes

  Scenario: DRA removal is listed in full
    Given the 3.49.0 changelog section
    Then it mentions the removal of "cloche dra"
    And it mentions the removal of "/api/dra"
    And it mentions the removal of "CLOCHE_DRA_"
    And it mentions the removal of "cloche-dra"
    And it mentions the removal of "make docker-dra"
    And it mentions the removal of ".cloche/dras"

  Scenario: Ledger and signal domain removals are listed
    Given the 3.49.0 changelog section
    Then it mentions the removal of the Ledger endpoint
    And it mentions the removal of the Ledger backfill
    And it mentions the removal of the signal "domain" field

  Scenario: Removed container keys are listed with their replacement
    Given the 3.49.0 changelog section
    Then it names the removed container keys "profile", "notes" and "dra"
    And it says "cloche validate" now rejects them
    And it shows the replacement "container { locked = true, network_allow = [...] }"

  Scenario: Shim and built-in contract removals are listed
    Given the 3.49.0 changelog section
    Then it mentions the removal of the judge migration shim
    And it mentions the removal of the question migration shim
    And it mentions the removal of the engine's built-in qa contract
    And it says modules now declare their own interface

  Scenario: The entry includes migration notes
    Given the 3.49.0 changelog section
    Then it has migration notes covering DRA, container keys and the qa contract

  Scenario: The changelog agrees with what is left in the repository
    Given the tracked files matching "git grep -i dra"
    Then every remaining DRA mention is either historical or explained by the 3.49.0 section
