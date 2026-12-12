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

  Scenario: Each parallel call gets its own container
    Given a host workflow whose step fans out to six steps that each call container workflow "dream"
    When the host run is started and the six calls run at the same time
    Then six distinct containers were started, one per call

  Scenario: Each parallel call gets a distinct child run id
    Given a host workflow whose step fans out to six steps that each call container workflow "dream"
    When the host run is started and the six calls run at the same time
    Then the six child runs have six distinct run ids

  Scenario: Each parallel call extracts to its own branch
    Given a host workflow whose step fans out to six steps that each call container workflow "dream"
    When the host run is started and the six calls run at the same time
    Then the log has no "reference already exists" error
    And six distinct extract branches exist

  Scenario: A single call to a container workflow keeps its usual child run id
    Given a host workflow with one step calling container workflow "dream"
    When the host run is started
    Then the child run id is the usual one without any added suffix

  Scenario: Concurrent container steps in one run do not race on pool tracking
    Given a daemon executor running several container steps of one run concurrently
    When the steps register their pool keys at the same time under the race detector
    Then no data race is reported and every pool key is tracked
