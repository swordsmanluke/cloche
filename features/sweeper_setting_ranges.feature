Feature: The sweeper replaces out-of-range stored settings with defaults
  The System page only saves keep days 1 to 3650, a disk threshold of 1 to 100
  percent and a full-disk age of 1 to 87600 hours. A stored value outside those
  ranges (for example edited in the database) must not be honoured: the sweep
  uses the default for that setting and the daemon log names the setting.

  Scenario: A stored disk threshold above 100 percent does not disable the full-disk rule
    Given the stored disk threshold setting is 200
    And the disk is 95 percent full
    And cloche has a stopped container 5 hours old
    When the sweep runs
    Then the 5 hour old stopped container is deleted
    And the daemon log says the disk threshold setting was out of range and the default 90 was used

  Scenario: A huge stored keep-days value is replaced by the default
    Given the stored keep failed days setting is 9999999999
    And cloche has a stopped failed container 8 days old
    When the sweep runs
    Then the 8 day old failed container is deleted
    And the daemon log says the keep days setting was out of range and the default 7 was used

  Scenario: A stored full-disk age above 87600 hours is replaced by the default
    Given the stored full-disk age setting is 87601
    And the disk is 95 percent full
    And cloche has a stopped container 5 hours old
    When the sweep runs
    Then the 5 hour old stopped container is deleted
    And the daemon log says the full-disk age setting was out of range and the default 4 was used

  Scenario Outline: Values at the edges of the saved range are still honoured
    Given the stored <setting> setting is <value>
    When the sweep settings are loaded
    Then the <setting> setting in use is <value>
    And the daemon log has no out-of-range message

    Examples:
      | setting             | value |
      | keep failed days    | 3650  |
      | disk threshold      | 100   |
      | full-disk age       | 87600 |
      | keep failed days    | 1     |

  Scenario: A stored value below the range is replaced by the default
    Given the stored disk threshold setting is 0
    When the sweep settings are loaded
    Then the disk threshold setting in use is 90
    And the daemon log says the disk threshold setting was out of range and the default 90 was used

  Scenario: The web dashboard docs describe the valid ranges for stored values
    When a person reads the sweeper section of docs/web-dashboard.md
    Then it says a stored value outside the saved range is replaced by the default
    And it no longer says only a non-positive value is replaced
