Feature: One host run can call the same container workflow in parallel (wrapped_cloche-of0i)
  A host workflow step may fan out to several workflow_name steps that each
  call the same container workflow with different env. The daemon must not
  crash, and every call must get its own container, child run id and extract
  branch.

  Scenario: Six parallel calls of one container workflow all complete
    Given a host workflow whose step fans out to six steps that each call container workflow "dream"
    When the host run is started and the six calls run at the same time
    Then the daemon is still running
    And the host run finishes with all six steps succeeded
