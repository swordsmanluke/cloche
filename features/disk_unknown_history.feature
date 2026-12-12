Feature: Unknown disk readings stay out of host history and trends
  As an operator on a host where disk usage cannot be read (such as Windows)
  I want Trends and System to say the disk is unknown
  So that I never see a negative disk percentage

  Scenario: Trends shows disk as unknown when every sample has no disk reading
    Given the host history holds samples whose disk usage is unknown
    When the user opens the Trends page
    Then the Trends host section shows disk as "unknown"
    And the Trends page shows no negative disk figure

  Scenario: Unknown disk samples are not averaged into the disk trend
    Given the host history holds two samples with disk 40 and 60 percent and one with unknown disk
    When the user opens the Trends page
    Then the Trends average disk is 50 percent

  Scenario: Other host figures still appear when disk is unknown
    Given the host history holds samples whose disk usage is unknown but whose CPU is 30 percent
    When the user opens the Trends page
    Then the Trends host section shows CPU of 30 percent

  Scenario: The host sampler does not record an unknown disk reading as a number
    Given the host probe cannot read disk usage
    When the host sampler takes a sample
    Then the recorded sample marks disk as unknown rather than holding a negative value

  Scenario: System page shows disk as unknown when it cannot be read
    Given the host probe cannot read disk usage
    When the user opens the System page
    Then the System host Disk line says "unknown"
    And the System page shows no negative disk percentage

  Scenario: Known disk readings are still shown as percentages
    Given the host history holds samples with disk 40 and 60 percent
    When the user opens the Trends page
    Then the Trends average disk is 50 percent
