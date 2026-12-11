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

  Scenario: Deleting one retained container confirms by name and removes only that one
    Given these containers are retained:
      | container    | project | task        | run          | kept because | size  |
      | cl-usjb-a3   | cloche  | cloche-usjb | usjb-develop | failed       | 30 GB |
      | cl-hecd-a1   | cloche  | user-hecd   | hecd-main    | cancelled    | 20 GB |
      | weave-pd2-a2 | weave   | weaver-pd2  | pd2-develop  | failed       | 12 GB |
    When the operator asks to delete retained container "cl-hecd-a1"
    Then the delete confirmation names "cl-hecd-a1"
    When the operator dismisses the confirmation
    Then the retained containers are "cl-usjb-a3, cl-hecd-a1, weave-pd2-a2"
    When the operator asks to delete retained container "cl-hecd-a1"
    And the operator accepts the confirmation
    Then after a reload the retained containers are "cl-usjb-a3, weave-pd2-a2"
    And the retained containers header reads "Retained containers 2 · 42 GB"

  Scenario: Delete all confirms by project and removes only that project's containers
    Given these containers are retained:
      | container    | project | task        | run          | kept because | size  |
      | cl-usjb-a3   | cloche  | cloche-usjb | usjb-develop | failed       | 30 GB |
      | cl-hecd-a1   | cloche  | user-hecd   | hecd-main    | cancelled    | 20 GB |
      | weave-pd2-a2 | weave   | weaver-pd2  | pd2-develop  | failed       | 12 GB |
    Then there is a delete-all action for each of "cloche, weave"
    When the operator asks to delete all retained containers for "cloche"
    Then the delete confirmation names "cloche"
    When the operator dismisses the confirmation
    Then the retained containers are "cl-usjb-a3, cl-hecd-a1, weave-pd2-a2"
    When the operator asks to delete all retained containers for "cloche"
    And the operator accepts the confirmation
    Then after a reload the retained containers are "weave-pd2-a2"
    And there is a delete-all action for each of "weave"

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

  Scenario: Disk under the configured threshold carries no warning
    Given the host has 466 of 512 GB of disk used and a disk alert threshold of 95 percent
    When the operator looks over the System page
    Then the Host panel disk reads "466 of 512 GB · 91%" with no warning
    And the disk meter's text alternative does not say it is above the alert threshold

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

  Scenario: The table matches the containers the daemon has kept
    Given the daemon has runs in two projects with these containers:
      | container | project | run ended                 | writable layer |
      | kept-fail | cloche  | failed                    | 30 GB          |
      | kept-flag | weave   | succeeded, keep-container | 20 GB          |
      | kept-stop | cloche  | cancelled                 | 12 GB          |
      | parked    | cloche  | parked                    | 15 GB          |
      | removed   | weave   | succeeded, not kept       | 11 GB          |
    When the operator looks over the System page
    Then the retained containers are "kept-fail, kept-flag, kept-stop"
    And their "Kept because" values are "failed, --keep-container, cancelled"
    And the retained containers header reads "Retained containers 3 · 62 GB"

  Scenario: Deleting removes real containers and never a parked run's
    Given the daemon has kept containers "cl-one" and "cl-two" for "cloche" and "wv-one" for "weave"
    And "cloche" also has a parked run with container "cl-parked"
    When the operator deletes retained container "cl-one"
    Then only container "cl-one" has been removed from Docker
    When the operator deletes all retained containers for "cloche"
    Then containers "cl-one, cl-two" have been removed from Docker
    And containers "cl-parked, wv-one" still exist
    And after a reload the retained containers are "wv-one"

  Scenario: A failed delete keeps the row and says what to do next
    Given the daemon has a kept container "stuck" that Docker refuses to remove
    When the operator deletes retained container "stuck"
    Then an error about "stuck" offers a next action
    And after a reload the retained containers are "stuck"

  Scenario: A container that is already gone is cleared from the list
    Given the daemon has a kept container "vanished" that was removed outside Cloche
    When the operator deletes retained container "vanished"
    Then no delete error is shown
    And after a reload no containers are listed as retained

  Scenario: A failed size lookup does not take down the page
    Given the daemon has kept containers "sized" and "unsized", and Docker cannot report the size of "unsized"
    When the operator looks over the System page
    Then the page loads with its Projects and Host sections
    And the retained containers "sized, unsized" are both listed
