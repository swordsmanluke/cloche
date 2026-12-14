#!/usr/bin/env bash
# Pid-based helpers for `make install`. The daemon records its pid in
# ~/.config/cloche/cloched.pid; everything here works on that pid and never on
# the process name, because dev containers run cloched/fakecloched test
# processes (some of them zombies) that a name match also finds.
#
#   cloched-pid.sh current        print the live daemon's pid (nothing if none)
#   cloched-pid.sh wait PID       wait for PID to exit; after
#                                 CLOCHE_STOP_TIMEOUT s (30) kill -9 PID, then
#                                 wait CLOCHE_KILL_TIMEOUT s (10); exit 1 if
#                                 it is still alive
#   cloched-pid.sh started        wait up to CLOCHE_START_TIMEOUT s (10) for the
#                                 pid file to name a live process; print it
set -u
PID_FILE="${CLOCHE_PID_FILE:-${HOME:-/}/.config/cloche/cloched.pid}"

# A zombie (killed, not yet reaped by its parent) holds no ports: it is gone.
alive() {
	local stat
	kill -0 "$1" 2>/dev/null || return 1
	stat=$(cat "/proc/$1/stat" 2>/dev/null) || return 0
	stat=${stat##*) }
	[ "${stat%% *}" != Z ]
}

current() {
	local pid
	pid=$({ tr -dc '0-9' < "$PID_FILE"; } 2>/dev/null) || return 0
	if [ -n "$pid" ] && alive "$pid"; then echo "$pid"; fi
	return 0
}

wait_gone() { # pid seconds
	local i
	for ((i = 0; i < $2; i++)); do
		alive "$1" || return 0
		sleep 1
	done
	! alive "$1"
}

case "${1:-}" in
current) current ;;
wait)
	pid="${2:?usage: cloched-pid.sh wait PID}"
	wait_gone "$pid" "${CLOCHE_STOP_TIMEOUT:-30}" && exit 0
	echo "==> cloched (pid $pid) still running after ${CLOCHE_STOP_TIMEOUT:-30}s, sending SIGKILL"
	kill -9 "$pid" 2>/dev/null || true
	wait_gone "$pid" "${CLOCHE_KILL_TIMEOUT:-10}"
	;;
started)
	for ((i = 0; i < ${CLOCHE_START_TIMEOUT:-10}; i++)); do
		pid=$(current)
		if [ -n "$pid" ]; then echo "$pid"; exit 0; fi
		sleep 1
	done
	exit 1
	;;
*) echo "usage: cloched-pid.sh current|wait PID|started" >&2; exit 2 ;;
esac
