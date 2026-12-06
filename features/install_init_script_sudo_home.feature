Feature: install-init-script.sh run under sudo points cloched at the installing user's home
  `sudo bash scripts/install-init-script.sh` runs with HOME=/root, but the
  binaries live under the invoking user's home. The generated service must
  reference that user's home, never /root, so cloched starts on boot.

  # Layer map: L1 = shell test of the generated unit (fails on current code);
  #            L2 = PREFIX defaults to the installing user's home under sudo.

  Scenario: Under sudo the unit's ExecStart is under the installing user's home
    Given the install script is run via sudo by user "alice" whose home is a temporary directory
    When the unit generator runs without PREFIX set
    Then the generated unit has ExecStart pointing at alice's home ".local/bin/cloched"
    And the generated unit mentions no path under "/root"

  Scenario: Under sudo the unit's PATH starts with the installing user's bin directory
    Given the install script is run via sudo by user "alice" whose home is a temporary directory
    When the unit generator runs without PREFIX set
    Then the generated unit PATH starts with alice's home ".local/bin"

  Scenario: Without sudo the unit still uses the current user's HOME
    Given the install script is run directly by user "alice" with no SUDO_USER
    When the unit generator runs without PREFIX set
    Then the generated unit has ExecStart pointing at alice's home ".local/bin/cloched"

  Scenario: An explicit PREFIX still wins under sudo
    Given the install script is run via sudo by user "alice" whose home is a temporary directory
    When the unit generator runs with PREFIX set to a custom directory
    Then the generated unit has ExecStart pointing at the custom directory's "bin/cloched"

  Scenario: The sudo check runs without real root and touches nothing under /etc
    Given the install script is run via sudo by user "alice" whose home is a temporary directory
    When the unit generator runs without PREFIX set
    Then nothing was written under "/etc" and the real systemctl was not invoked
