Feature: System page retained containers and host resources
  As an operator I open the System page to see which containers are still
  taking up disk, delete the ones I no longer need, and check the host.

  Scenario: Retained containers are summarised, largest first, with the rest on request
    Given 14 containers are retained, using 38 GB of writable layer
    When the operator looks over the System page at 375 pixels wide
    Then the retained containers header reads "Retained containers 14 · 38 GB"
    And the retained containers columns are "Task, Run, Kept because, Size, Age" followed by a delete action
    And the 4 largest retained containers are listed, largest first
    And the page does not scroll sideways, only the retained containers table does
    When the operator chooses "Show 10 more" under retained containers
    Then all 14 retained containers are listed, largest first

  Scenario: Host panel shows disk, CPU, memory and load, with history on Trends
    Given the host has 466 of 512 GB of disk used and a disk alert threshold of 90 percent
    And the disk holds 61 GB of Docker images, 38 GB of retained containers, 9.2 GB of run logs and a 2.0 GB cloche.db
    And the host is at 34 percent CPU, 19.5 of 32 GB memory and load averages 2.4, 2.1 and 1.9
    When the operator looks over the System page
    Then the Host panel disk reads "466 of 512 GB · 91%" with the warning "above 90% alert"
    And the disk meter's text alternative is "Disk 91% used, above the alert threshold"
    And the Host panel breaks disk down as "Docker images 61 GB · retained containers 38 GB · run logs 9.2 GB · cloche.db 2.0 GB"
    And the Host panel shows CPU "34%", Memory "19.5 of 32 GB · 61%" and Load average "2.4 · 2.1 · 1.9"
    And the "30-day history" link opens the Host section of Trends

  Scenario: Nothing retained offers a next action
    Given no containers are retained
    When the operator looks over the System page
    Then the retained containers section says none are retained and offers a next action
    And there is no delete-all action

  Scenario: Unreadable host figures offer a next action without losing the page
    Given the host figures cannot be read
    When the operator looks over the System page
    Then the Host panel reports the problem and offers a next action
    And the Projects and retained containers sections are still shown

  Scenario: A container that is already gone is cleared from the list
    Given the daemon has a kept container "vanished" that was removed outside Cloche
    When the operator deletes retained container "vanished"
    Then no delete error is shown
    And after a reload no containers are listed as retained
