#!/usr/bin/env bash
# install-init-script.sh — the "register cloched to start on boot" step of
# `make install`. The Makefile runs it after the binaries are installed.
#
# What it does:
#   1. Without INSTALL_LAUNCHER=1 (any value except empty/0/false/no) the
#      step is skipped: nothing is detected and sudo is never asked for.
#   2. Detects the boot mechanism: systemd if /run/systemd/system exists or
#      PID 1 is systemd, otherwise init.d.
#   3. If a cloched unit/script already exists, leaves it untouched.
#   4. Asks for sudo (only now, after the binaries are installed). If sudo is
#      missing, denied, or interrupted, prints a WARNING and carries on.
#   5. Writes and enables the service, which runs cloched as the installing
#      user with that user's HOME and PATH.
#
# It never fails: every path exits 0, so `make install` is never broken by
# this step. If enabling fails after the file was written, the file is removed
# again so a half-installed service is never left behind.
#
# Subcommands (used by the Makefile to restart cloched):
#   install-init-script.sh           install + enable the service (above)
#   install-init-script.sh managed   exit 0 if a cloched unit/script is
#                                    installed and INSTALL_LAUNCHER is set,
#                                    i.e. the daemon should be stopped and
#                                    started through the service manager
#   install-init-script.sh stop      stop cloched through the service manager
#   install-init-script.sh start     start cloched through the service manager
# stop/start use sudo when not root and exit non-zero on failure.
#
# Extra environment for cloched (systemd only):
#   The generated unit loads ~/.config/cloche/env from the home of the user
#   cloched runs as. The file is optional: this script never creates or changes
#   it, and cloched starts without it. It uses systemd EnvironmentFile= syntax:
#   KEY=value lines, not shell (no "export", no $VAR expansion). Its values
#   OVERRIDE the installer's HOME and PATH: systemd applies EnvironmentFile=
#   over Environment= whatever the line order. The init.d script has no
#   equivalent and does not read the file.
#
# Environment:
#   PREFIX            install prefix; cloched is $PREFIX/bin/cloched
#   INSTALL_LAUNCHER  opt-in (see above)
#   CLOCHE_INIT_ROOT  filesystem root to inspect and install under (default "",
#                     the real root). Used by tests to point at a fake host.

set -u

ROOT="${CLOCHE_INIT_ROOT:-}"

SYSTEMD_UNIT=/etc/systemd/system/cloched.service
INITD_SCRIPT=/etc/init.d/cloched

say() { printf '==> %s\n' "$*"; }

warn_not_installed() {
	# $1 = path that was not installed, $2 = reason
	say "WARNING: boot-time init script $1 was NOT installed ($2)." >&2
	say "WARNING: cloched will not start on boot. Re-run 'make install INSTALL_LAUNCHER=1' to retry." >&2
}

opted_in() {
	case "${INSTALL_LAUNCHER:-}" in
		"" | 0 | false | FALSE | no | NO) return 1 ;;
		*) return 0 ;;
	esac
}

detect_mechanism() {
	if [ -d "$ROOT/run/systemd/system" ]; then
		echo systemd
		return
	fi
	if [ -r "$ROOT/proc/1/comm" ] && [ "$(cat "$ROOT/proc/1/comm" 2>/dev/null)" = systemd ]; then
		echo systemd
		return
	fi
	echo init.d
}

# The user cloched runs as: the person running `make install`, even if they
# ran it under sudo.
installing_user() {
	if [ "$(id -u)" = 0 ] && [ -n "${SUDO_USER:-}" ]; then
		echo "$SUDO_USER"
	else
		id -un
	fi
}

user_home() {
	local home=""
	if command -v getent >/dev/null 2>&1; then
		home="$(getent passwd "$1" 2>/dev/null | cut -d: -f6)"
	fi
	if [ -z "$home" ]; then
		home="$HOME"
	fi
	echo "$home"
}

# Default PREFIX to the installing user's home (not $HOME, which is /root under
# sudo). An explicit PREFIX still wins.
PREFIX="${PREFIX:-$(user_home "$(installing_user)")/.local}"
CLOCHED_BIN="$PREFIX/bin/cloched"

# PATH for the service: the installing user's PATH, with $PREFIX/bin first so
# cloched finds its sibling binaries.
service_path() {
	case ":$PATH:" in
		*":$PREFIX/bin:"*) echo "$PATH" ;;
		*) echo "$PREFIX/bin:$PATH" ;;
	esac
}

# The daemon log; must match config.DefaultLogPath() (~/.config/cloche/cloched.log).
default_log_path() {
	# $1 = home
	echo "$1/.config/cloche/cloched.log"
}

# The log the systemd unit appends to: CLOCHE_LOG at install time (empty counts
# as unset), else the default. systemd needs an absolute path, so a relative or
# unexpanded "~" value warns on stderr and falls back to the default.
resolve_log_path() {
	# $1 = home
	case "${CLOCHE_LOG:-}" in
		"") ;;
		*$'\n'* | *$'\r'*) echo "install-init-script: ignoring CLOCHE_LOG: it contains a newline or carriage return; using the default log" >&2 ;;
		/*) echo "$CLOCHE_LOG"; return 0 ;;
		*) echo "install-init-script: ignoring CLOCHE_LOG='$CLOCHE_LOG': it must be an absolute path (systemd requires it; sudo may also strip it); using the default log" >&2 ;;
	esac
	default_log_path "$1"
}

# systemd expands % specifiers in unit values; escape them.
escape_unit_percent() {
	printf '%s' "${1//%/%%}"
}

render_systemd_unit() {
	# $1 = user, $2 = home, $3 = path, $4 = group (may be empty), $5 = log path
	local group_line="" unit_log
	unit_log="$(escape_unit_percent "$5")"
	[ -n "${4:-}" ] && group_line="Group=$4
"
	cat <<EOF
[Unit]
Description=Cloche daemon (cloched)
After=network-online.target docker.service
Wants=network-online.target

[Service]
Type=simple
User=$1
${group_line}Environment="HOME=$2"
Environment="PATH=$3"
EnvironmentFile=-$2/.config/cloche/env
WorkingDirectory=$2
ExecStart=$CLOCHED_BIN
StandardOutput=append:$unit_log
StandardError=append:$unit_log
Restart=on-failure

[Install]
WantedBy=multi-user.target
EOF
}

render_initd_script() {
	# $1 = user, $2 = home, $3 = path
	cat <<EOF
#!/bin/sh
### BEGIN INIT INFO
# Provides:          cloched
# Required-Start:    \$remote_fs \$network
# Required-Stop:     \$remote_fs \$network
# Default-Start:     2 3 4 5
# Default-Stop:      0 1 6
# Short-Description: Cloche daemon (cloched)
### END INIT INFO
# Written by cloche's \`make install\`. Runs cloched as RUN_AS, never as root.

RUN_AS="$1"
RUN_HOME="$2"
RUN_PATH="$3"
DAEMON="$CLOCHED_BIN"
LOG="\${CLOCHE_LOG:-$(default_log_path "$2")}"

is_running() {
  pgrep -x -u "\$RUN_AS" cloched >/dev/null 2>&1
}

do_start() {
  if is_running; then
    echo "cloched is already running"
    return 0
  fi
  if command -v start-stop-daemon >/dev/null 2>&1; then
    start-stop-daemon --start --background --chuid "\$RUN_AS" --name cloched --chdir "\$RUN_HOME" \\
      --startas /usr/bin/env -- HOME="\$RUN_HOME" PATH="\$RUN_PATH" \\
      sh -c 'mkdir -p "\$(dirname "\$1")"; exec "\$0" >> "\$1" 2>&1' "\$DAEMON" "\$LOG"
  else
    su -s /bin/sh "\$RUN_AS" -c "mkdir -p \\"\\\$(dirname \\"\$LOG\\")\\" && cd \\"\$RUN_HOME\\" && HOME=\\"\$RUN_HOME\\" PATH=\\"\$RUN_PATH\\" nohup \\"\$DAEMON\\" >> \\"\$LOG\\" 2>&1 &"
  fi
}

do_stop() {
  pkill -x -u "\$RUN_AS" cloched 2>/dev/null || return 0
  i=0
  while is_running && [ \$i -lt 30 ]; do sleep 1; i=\$((i + 1)); done
  ! is_running
}

case "\$1" in
  start) do_start ;;
  stop) do_stop ;;
  restart) do_stop; do_start ;;
  status)
    if is_running; then echo "cloched is running"; else echo "cloched is not running"; exit 3; fi
    ;;
  *)
    echo "Usage: \$0 {start|stop|restart|status}" >&2
    exit 1
    ;;
esac
EOF
}

# acquire_sudo sets SUDO to the command prefix for privileged operations, or
# returns 1 with NO_SUDO_REASON set.
SUDO=""
NO_SUDO_REASON=""
acquire_sudo() {
	# $1 = path we need sudo for (for the prompt)
	if [ "$(id -u)" = 0 ]; then
		SUDO=""
		return 0
	fi
	if ! command -v sudo >/dev/null 2>&1; then
		NO_SUDO_REASON="sudo is not on the PATH"
		return 1
	fi
	SUDO="sudo"
	if sudo -n true 2>/dev/null; then
		return 0
	fi
	say "sudo is needed to install $1 (Ctrl-C to skip this step)"
	local rc
	if [ -t 0 ]; then
		# Run the prompt as its own foreground job so a Ctrl-C reaches only
		# sudo, not make: the step is skipped and make install carries on.
		trap ':' INT
		set -m
		sudo -v -p "[sudo] password for %u: "
		rc=$?
		set +m
		trap - INT
	else
		sudo -v -p "[sudo] password for %u: "
		rc=$?
	fi
	if [ "$rc" -ne 0 ]; then
		NO_SUDO_REASON="sudo was denied or interrupted"
		return 1
	fi
	return 0
}

# write_unit writes the rendered service to $ROOT$path via $SUDO. The shell's
# noclobber (set -C) makes the create fail if the file appeared since the
# existence check, so an existing unit/script is never overwritten.
write_unit() {
	# $1 = mechanism, $2 = path, $3 = content
	local mode=0644
	[ "$1" = init.d ] && mode=0755
	printf '%s\n' "$3" | $SUDO sh -c 'set -C; cat > "$1"' sh "$ROOT$2" || return 1
	$SUDO chmod "$mode" "$ROOT$2"
}

enable_unit() {
	# $1 = mechanism
	if [ "$1" = systemd ]; then
		$SUDO systemctl daemon-reload && $SUDO systemctl enable cloched.service
	elif command -v update-rc.d >/dev/null 2>&1; then
		$SUDO update-rc.d cloched defaults
	elif command -v chkconfig >/dev/null 2>&1; then
		$SUDO chkconfig --add cloched && $SUDO chkconfig cloched on
	else
		say "neither update-rc.d nor chkconfig is on the PATH" >&2
		return 1
	fi
}

# remove_unit undoes write_unit after a failed enable, so the host is left as
# it was (the existence check proved the file was ours).
remove_unit() {
	# $1 = mechanism, $2 = path
	if ! $SUDO rm -f "$ROOT$2"; then
		say "WARNING: could not remove $2 after the failed enable; remove it by hand" >&2
		return 0
	fi
	if [ "$1" = systemd ]; then
		# Best effort: the unit file is gone, so a failed reload only leaves
		# systemd with a stale, disabled entry until the next reload.
		$SUDO systemctl daemon-reload 2>/dev/null || true
	fi
}

service_file() {
	# $1 = mechanism
	if [ "$1" = systemd ]; then
		echo "$SYSTEMD_UNIT"
	else
		echo "$INITD_SCRIPT"
	fi
}

# --- subcommands used by the Makefile's restart -------------------------------

cmd_managed() {
	opted_in || return 1
	local path
	path="$(service_file "$(detect_mechanism)")"
	[ -e "$ROOT$path" ]
}

cmd_service() {
	# $1 = start | stop
	local mechanism
	mechanism="$(detect_mechanism)"
	SUDO=""
	[ "$(id -u)" = 0 ] || SUDO="sudo"
	if [ "$mechanism" = systemd ]; then
		say "${1^}ing cloched via systemd (systemctl $1 cloched.service)"
		$SUDO systemctl "$1" cloched.service
	elif command -v service >/dev/null 2>&1; then
		say "${1^}ing cloched via init.d (service cloched $1)"
		$SUDO service cloched "$1"
	else
		say "${1^}ing cloched via init.d ($INITD_SCRIPT $1)"
		$SUDO "$ROOT$INITD_SCRIPT" "$1"
	fi
}

main() {
	if ! opted_in; then
		say "Boot-time init script step skipped ('make install INSTALL_LAUNCHER=1' registers cloched to start on boot)"
		return 0
	fi

	local mechanism path
	mechanism="$(detect_mechanism)"
	path="$(service_file "$mechanism")"
	say "Boot mechanism: $mechanism"

	if [ -e "$ROOT$path" ] || [ -L "$ROOT$path" ]; then
		say "cloched service already installed at $path, leaving untouched"
		return 0
	fi

	if ! acquire_sudo "$path"; then
		warn_not_installed "$path" "$NO_SUDO_REASON"
		return 0
	fi

	local user home spath group content logp
	user="$(installing_user)"
	home="$(user_home "$user")"
	spath="$(service_path)"
	group="$(id -gn "$user" 2>/dev/null || true)"
	if [ "$mechanism" = systemd ]; then
		logp="$(resolve_log_path "$home")"
		content="$(render_systemd_unit "$user" "$home" "$spath" "$group" "$logp")"
	else
		# init.d reads CLOCHE_LOG at run time, so nothing is validated or warned
		# about here; this only picks a sensible directory to create.
		logp="$(resolve_log_path "$home" 2>/dev/null)"
		content="$(render_initd_script "$user" "$home" "$spath")"
	fi

	# systemd's StandardOutput=append: fails the unit start if the directory is
	# missing, so create it now (as the installing user, not via sudo).
	mkdir -p "$(dirname "$logp")" 2>/dev/null || true

	say "Registering cloched to start on boot as $user: $path"
	if ! write_unit "$mechanism" "$path" "$content"; then
		warn_not_installed "$path" "writing it failed"
		return 0
	fi
	if ! enable_unit "$mechanism"; then
		remove_unit "$mechanism" "$path"
		warn_not_installed "$path" "enabling it failed"
		return 0
	fi
	say "cloched will start on boot ($path installed and enabled)"
	return 0
}

case "${1:-}" in
	"") main; exit 0 ;;
	managed) cmd_managed; exit $? ;;
	start | stop) cmd_service "$1"; exit $? ;;
	*) echo "usage: $0 [managed|start|stop]" >&2; exit 2 ;;
esac
