Feature: make install INSTALL_LAUNCHER=1 registers cloched to start on boot
  `make install` installs the binaries and starts the daemon; on its own it
  never touches the boot-time service or asks for sudo. With INSTALL_LAUNCHER=1
  it also registers cloched as a boot-time service: a systemd unit where
  systemd is the init system, otherwise an init.d script. It only asks for
  sudo for that step, never overwrites an existing unit or script, and never
  makes the install fail. The service runs cloched as the installing user.

  # Layer map: L1 = make install surface with a dry-run service backend;
  #            L2 = real unit/script install + enable, restart via the service manager.

  Scenario: On a systemd host with no unit, make install INSTALL_LAUNCHER=1 installs and enables cloched.service
    Given a systemd host with no cloched service installed
    And the installing user can sudo
    When the installing user runs "make install INSTALL_LAUNCHER=1"
    Then make install exits 0 with the cloche binaries installed
    And sudo is first requested after the binaries are installed
    And "/etc/systemd/system/cloched.service" is installed and enabled to start on boot

  Scenario: The installer reports the chosen mechanism and runs cloched as the installing user
    Given a systemd host with no cloched service installed
    And the installing user can sudo
    When the installing user runs "make install INSTALL_LAUNCHER=1"
    Then the make install output names "systemd" as the boot mechanism
    And the cloched service runs as the installing user, not root
    And the cloched service uses the installing user's HOME and PATH

  Scenario: On a non-systemd host, make install INSTALL_LAUNCHER=1 installs and enables an init.d script
    Given a non-systemd host with no cloched service installed
    And the installing user can sudo
    When the installing user runs "make install INSTALL_LAUNCHER=1"
    Then make install exits 0 with the cloche binaries installed
    And the make install output names "init.d" as the boot mechanism
    And "/etc/init.d/cloched" is installed, executable and enabled to start on boot
    And the cloched service runs as the installing user, not root

  Scenario: An existing cloched unit is left byte-for-byte untouched
    Given a systemd host with an existing "/etc/systemd/system/cloched.service"
    When the installing user runs "make install INSTALL_LAUNCHER=1"
    Then make install exits 0 with the cloche binaries installed
    And the make install output says the cloched service is already installed and left untouched
    And "/etc/systemd/system/cloched.service" is byte-for-byte unchanged

  Scenario Outline: Without INSTALL_LAUNCHER=1 the step is skipped without prompting for sudo
    Given a systemd host <unit state>
    When the installing user runs "make install"
    Then make install exits 0 with the cloche binaries installed
    And sudo is never requested
    And the make install output has one line saying the init script step was skipped
    And no cloched service file is written or changed

    Examples:
      | unit state                                                  |
      | with no cloched service installed                           |
      | with an existing "/etc/systemd/system/cloched.service"      |

  Scenario Outline: When sudo is unusable, make install warns and still succeeds
    Given a systemd host with no cloched service installed
    And sudo <sudo state>
    When the installing user runs "make install INSTALL_LAUNCHER=1"
    Then make install exits 0 with the cloche binaries installed
    And the make install output has a WARNING naming "/etc/systemd/system/cloched.service" as not installed
    And no cloched service file is written or changed
    And the cloched daemon is running as it was started before this feature

    Examples:
      | sudo state                                       |
      | is denied at the password prompt                 |
      | is not on the PATH                               |

  Scenario: A failure while enabling the service is a warning, not an install failure
    Given a systemd host with no cloched service installed
    And the installing user can sudo
    And enabling the cloched service fails
    When the installing user runs "make install INSTALL_LAUNCHER=1"
    Then make install exits 0 with the cloche binaries installed
    And the make install output has a WARNING naming "/etc/systemd/system/cloched.service" as not installed
    And the cloched daemon is running as it was started before this feature

  Scenario: With a unit installed, make install INSTALL_LAUNCHER=1 restarts cloched through the service manager
    Given a systemd host with cloched.service installed and cloched running under it
    When the installing user runs "make install INSTALL_LAUNCHER=1"
    Then make install exits 0 with the cloche binaries installed
    And cloched was stopped and started through the service manager
    And exactly one cloched process is running afterwards

  Scenario: docs/INSTALL.md documents the boot step and the opt-in
    When the reader opens docs/INSTALL.md
    Then it describes registering cloched to start on boot during make install
    And it documents the INSTALL_LAUNCHER=1 opt-in
