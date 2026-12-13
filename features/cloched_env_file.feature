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

  Scenario: Installing without an env file works as before
    Given a systemd host with no cloched service installed
    And the installing user has no cloched env file
    And the installing user can sudo
    When the installing user runs "make install INSTALL_LAUNCHER=1"
    Then make install exits 0 with the cloche binaries installed
    And "/etc/systemd/system/cloched.service" is installed and enabled to start on boot
    And the generated unit loads the optional env file from the installing user's home
    And the installing user still has no cloched env file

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

  Scenario: The install script header explains the env file
    When the reader opens the install script header
    Then the header says the env file is optional and takes KEY=value lines, not shell
    And the header says the env file overrides the installer's HOME and PATH
    And the header says init.d installs do not read the env file

  Scenario: The install docs say where the env file goes and who reads it
    When the reader opens docs/INSTALL.md
    Then it says "~/.config/cloche/env" is optional, in the home of the user cloched runs as
    And it says only systemd installs read the env file, not init.d installs

  Scenario: The install docs explain the env file syntax
    When the reader opens docs/INSTALL.md
    Then it shows an example env file of KEY=value lines
    And it warns that the env file is not shell, with no export and no variable expansion

  Scenario: The install docs explain how env file changes take effect
    When the reader opens docs/INSTALL.md
    Then it says env file values override the installer's HOME and PATH
    And it says to restart cloched after editing the env file

  Scenario: The install docs tell existing installs how to start using the env file
    When the reader opens docs/INSTALL.md
    Then it says make install leaves an existing unit untouched
    And it says to add the EnvironmentFile line by hand or reinstall the unit, then daemon-reload
