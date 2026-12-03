#!/usr/bin/env bash
# install-init-script.sh — the "register cloched to start on boot" step of
# `make install`. The Makefile runs it after the binaries are installed.
#
# What it does:
#   1. NO_INIT_SCRIPT=1 (any value except empty/0/false/no) skips the step
#      without detecting anything or asking for sudo.
#   2. Detects the boot mechanism: systemd if /run/systemd/system exists or
#      PID 1 is systemd, otherwise init.d.
#   3. If a cloched unit/script already exists, leaves it untouched.
#   4. Asks for sudo (only now, after the binaries are installed). If sudo is
#      missing, denied, or interrupted, prints a WARNING and carries on.
#   5. Writes and enables the service, which runs cloched as the installing
#      user with that user's HOME and PATH.
#
# It never fails: every path exits 0, so `make install` is never broken by
# this step.
#
# Environment:
#   PREFIX            install prefix; cloched is $PREFIX/bin/cloched
#   NO_INIT_SCRIPT    opt-out (see above)
#   CLOCHE_INIT_ROOT  filesystem root to inspect and install under (default "",
#                     the real root). Used by tests to point at a fake host.

set -u

PREFIX="${PREFIX:-$HOME/.local}"
ROOT="${CLOCHE_INIT_ROOT:-}"
CLOCHED_BIN="$PREFIX/bin/cloched"

SYSTEMD_UNIT=/etc/systemd/system/cloched.service
INITD_SCRIPT=/etc/init.d/cloched

say() { printf '==> %s\n' "$*"; }

warn_not_installed() {
	# $1 = path that was not installed, $2 = reason
	say "WARNING: boot-time init script $1 was NOT installed ($2)." >&2
	say "WARNING: cloched will not start on boot. Re-run 'make install' to retry, or use 'make install NO_INIT_SCRIPT=1' to skip this step." >&2
}

opted_out() {
	case "${NO_INIT_SCRIPT:-}" in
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

# PATH for the service: the installing user's PATH, with $PREFIX/bin first so
# cloched finds its sibling binaries.
service_path() {
	case ":$PATH:" in
		*":$PREFIX/bin:"*) echo "$PATH" ;;
		*) echo "$PREFIX/bin:$PATH" ;;
	esac
}

render_systemd_unit() {
	# $1 = user, $2 = home, $3 = path
	cat <<EOF
[Unit]
Description=Cloche daemon (cloched)
After=network-online.target docker.service
Wants=network-online.target

[Service]
Type=simple
User=$1
Environment=HOME=$2
Environment="PATH=$3"
WorkingDirectory=$2
ExecStart=$CLOCHED_BIN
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

RUN_AS="$1"
export HOME="$2"
export PATH="$3"
DAEMON="$CLOCHED_BIN"
LOG=/tmp/cloched.log

case "\$1" in
  start)
    su -s /bin/sh "\$RUN_AS" -c "nohup \$DAEMON >> \$LOG 2>&1 &"
    ;;
  stop)
    pkill -x -u "\$RUN_AS" cloched || true
    ;;
  restart)
    "\$0" stop; sleep 1; "\$0" start
    ;;
  *)
    echo "Usage: \$0 {start|stop|restart}" >&2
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

# --- fakeServiceInstall -----------------------------------------------------
# TODO(wrapped_cloche-0jz L2): replace this dry-run stub with the real install:
# write_unit must write the rendered content to $ROOT$path via $SUDO (mode 0644
# for the systemd unit, 0755 for the init.d script) and enable_unit must run
# `systemctl daemon-reload && systemctl enable cloched.service` or
# `update-rc.d cloched defaults`. Both must return non-zero on failure so the
# caller prints the WARNING. Until then nothing is written or enabled.

fakeServiceInstall_write_unit() {
	# $1 = mechanism, $2 = path, $3 = content
	local mode=0644
	[ "$1" = init.d ] && mode=0755
	say "[dry-run] would write $2 (mode $mode) with:"
	printf '%s\n' "$3" | sed 's/^/    /'
	return 0
}

fakeServiceInstall_enable_unit() {
	# $1 = mechanism
	if [ "$1" = systemd ]; then
		say "[dry-run] would run: ${SUDO:+$SUDO }systemctl daemon-reload && ${SUDO:+$SUDO }systemctl enable cloched.service"
	else
		say "[dry-run] would run: ${SUDO:+$SUDO }update-rc.d cloched defaults"
	fi
	return 0
}

write_unit() { fakeServiceInstall_write_unit "$@"; }
enable_unit() { fakeServiceInstall_enable_unit "$@"; }
# --- end fakeServiceInstall ---------------------------------------------------

main() {
	if opted_out; then
		say "Boot-time init script step skipped (NO_INIT_SCRIPT=${NO_INIT_SCRIPT})"
		return 0
	fi

	local mechanism path
	mechanism="$(detect_mechanism)"
	if [ "$mechanism" = systemd ]; then
		path="$SYSTEMD_UNIT"
	else
		path="$INITD_SCRIPT"
	fi
	say "Boot mechanism: $mechanism"

	if [ -e "$ROOT$path" ] || [ -L "$ROOT$path" ]; then
		say "cloched service already installed at $path, leaving untouched"
		return 0
	fi

	if ! acquire_sudo "$path"; then
		warn_not_installed "$path" "$NO_SUDO_REASON"
		return 0
	fi

	local user home spath content
	user="$(installing_user)"
	home="$(user_home "$user")"
	spath="$(service_path)"
	if [ "$mechanism" = systemd ]; then
		content="$(render_systemd_unit "$user" "$home" "$spath")"
	else
		content="$(render_initd_script "$user" "$home" "$spath")"
	fi

	say "Registering cloched to start on boot as $user: $path"
	if ! write_unit "$mechanism" "$path" "$content"; then
		warn_not_installed "$path" "writing it failed"
		return 0
	fi
	if ! enable_unit "$mechanism"; then
		warn_not_installed "$path" "enabling it failed"
		return 0
	fi
	say "[dry-run] boot service not actually installed (fakeServiceInstall stub)"
	return 0
}

main
exit 0
