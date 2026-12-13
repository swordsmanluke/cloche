Feature: the system-run cloched loads an optional env file
  A host exports extra environment variables to the boot-time cloched by
  writing ~/.config/cloche/env in the home of the user cloched runs as. The
  file is optional and applies to systemd installs only.

  # Layer map: L1 = generated systemd unit and install script header;
  #            L2 = docs/INSTALL.md.

  Scenario: The generated unit loads the env file after the installer's HOME and PATH
    Given a systemd host with no cloched service installed
    And the installing user can sudo
    When the installing user runs "make install INSTALL_LAUNCHER=1"
    Then "/etc/systemd/system/cloched.service" is installed and enabled to start on boot
    And the generated unit loads the optional env file from the installing user's home
    And the env file line comes after the unit's PATH line

  Scenario: make install leaves an existing env file alone
    Given a systemd host with no cloched service installed
    And the installing user's cloched env file contains "PROJECT_REGION=eu"
    And the installing user can sudo
    When the installing user runs "make install INSTALL_LAUNCHER=1"
    Then make install exits 0 with the cloche binaries installed
    And the installing user's cloched env file still contains only "PROJECT_REGION=eu"

  Scenario: Under sudo the env file is in the installing user's home, not root's
    Given the install script is run via sudo by user "alice" whose home is a temporary directory
    When the unit generator runs without PREFIX set
    Then the generated unit loads the optional env file from alice's home
    And the generated unit mentions no path under "/root"

  Scenario: The init.d script does not read the env file
    Given a non-systemd host with no cloched service installed
    And the installing user can sudo
    When the installing user runs "make install INSTALL_LAUNCHER=1"
    Then "/etc/init.d/cloched" is installed, executable and enabled to start on boot
    And the init.d script does not reference the cloched env file
