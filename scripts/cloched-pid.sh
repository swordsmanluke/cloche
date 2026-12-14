#!/usr/bin/env bash
# Pid-based helpers for `make install`. The daemon records its pid in
# ~/.config/cloche/cloched.pid; everything here works on that pid and never on
# the process name, because dev containers run cloched/fakecloched test
# processes (some of them zombies) that a name match also finds.
#
#   cloched-pid.sh current        print the live daemon's pid (nothing if none)
#   cloched-pid.sh listener       print the pid listening on the daemon's gRPC
#                                 port (CLOCHE_GRPC_PORT, else the port of
#                                 CLOCHE_ADDR, else daemon.listen in
#                                 ~/.config/cloche/config, else 50051), found without a
#                                 process-name match: for an old daemon that
#                                 wrote no pid file (nothing if unknown)
#   cloched-pid.sh is-cloched PID exit 0 if PID's executable is named cloched
#   cloched-pid.sh wait-port      wait up to CLOCHE_PORT_TIMEOUT s (30) for the
#                                 gRPC port to be free; exit 1 if it is not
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

# is_cloched PID: PID's executable is named cloched. A pid file can outlive
# its daemon, and the pid can be recycled by an unrelated process, which must
# never be reported, waited on or signalled.
is_cloched() {
	local comm arg0
	comm=$(cat "/proc/$1/comm" 2>/dev/null) || return 1
	[ "$comm" = cloched ] && return 0
	arg0=$(tr '\0' '\n' < "/proc/$1/cmdline" 2>/dev/null | { read -r l; echo "$l"; })
	[ "${arg0##*/}" = cloched ]
}

current() {
	local pid
	pid=$({ tr -dc '0-9' < "$PID_FILE"; } 2>/dev/null) || return 0
	if [ -n "$pid" ] && alive "$pid" && is_cloched "$pid"; then echo "$pid"; fi
	return 0
}

# config_listen: daemon.listen from the global config, the same file cloched
# reads (config.LoadGlobal): ~/.config/cloche/config, no extension. Only the
# `listen` key of the [daemon] table counts; comments and other tables are
# ignored. Prints nothing if unset.
config_listen() {
	local f="${HOME:-/}/.config/cloche/config" line table= v
	[ -r "$f" ] || return 0
	while IFS= read -r line || [ -n "$line" ]; do
		line="${line#"${line%%[![:space:]]*}"}"
		case "$line" in
		\#*|"") ;;
		\[*) table="${line%%]*}"; table="${table#[}"; table="${table//[[:space:]]/}" ;;
		listen[[:space:]=]*)
			[ "$table" = daemon ] || continue
			v="${line#*=}"
			v="${v#"${v%%[![:space:]]*}"}"
			case "$v" in
			\"*) v="${v#\"}"; v="${v%%\"*}" ;;
			\'*) v="${v#\'}"; v="${v%%\'*}" ;;
			*) v="${v%%#*}"; v="${v%"${v##*[![:space:]]}"}" ;;
			esac
			echo "$v"; return 0 ;;
		esac
	done < "$f"
}

# grpc_port: the daemon's gRPC port. CLOCHE_GRPC_PORT (install override), else
# the port of CLOCHE_ADDR, else of daemon.listen in the global config, else
# 50051. An address's port is what follows its last ':' ("[::]:p", ":p").
grpc_port() {
	local a="${CLOCHE_ADDR:-}"
	[ -n "${CLOCHE_GRPC_PORT:-}" ] && { echo "$CLOCHE_GRPC_PORT"; return; }
	[ -n "$a" ] || a=$(config_listen)
	if [ -n "$a" ]; then echo "${a##*:}"; else echo 50051; fi
}

# port_pid PORT: pid of the process listening on TCP PORT, via ss, lsof, or
# (no tools) /proc/net/tcp + the fd links. Prints nothing if unknown.
port_pid() {
	local port=$1 out pid hex inode f proto
	if command -v ss >/dev/null 2>&1; then
		out=$(ss -H -ltnp "sport = :$port" 2>/dev/null | sed -n 's/.*pid=\([0-9]*\).*/\1/p' | { read -r l; echo "$l"; })
		if [ -n "$out" ]; then echo "$out"; return 0; fi
	fi
	if command -v lsof >/dev/null 2>&1; then
		out=$(lsof -t -nP -iTCP:"$port" -sTCP:LISTEN 2>/dev/null | { read -r l; echo "$l"; })
		if [ -n "$out" ]; then echo "$out"; return 0; fi
	fi
	command -v readlink >/dev/null 2>&1 || return 0
	hex=$(printf '%04X' "$port")
	inode=
	for proto in tcp tcp6; do
		while read -r _ addr _ st _ _ _ _ _ ino _; do
			if [ "$st" = 0A ] && [ "${addr##*:}" = "$hex" ]; then inode=$ino; fi
		done < "/proc/net/$proto" 2>/dev/null
	done
	[ -n "$inode" ] || return 0
	for f in /proc/[0-9]*/fd/*; do
		if [ "$(readlink "$f" 2>/dev/null)" = "socket:[$inode]" ]; then
			pid=${f#/proc/}; echo "${pid%%/*}"; return 0
		fi
	done
	return 0
}

port_in_use() { (exec 3<>"/dev/tcp/127.0.0.1/$1") 2>/dev/null; }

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
listener) port_pid "$(grpc_port)" ;;
is-cloched) is_cloched "${2:?usage: cloched-pid.sh is-cloched PID}" ;;
wait-port)
	port=$(grpc_port)
	for ((i = 0; i < ${CLOCHE_PORT_TIMEOUT:-30}; i++)); do
		port_in_use "$port" || exit 0
		sleep 1
	done
	! port_in_use "$port"
	;;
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
*) echo "usage: cloched-pid.sh current|listener|is-cloched PID|wait-port|wait PID|started" >&2; exit 2 ;;
esac
