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
