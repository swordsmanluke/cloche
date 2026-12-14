#!/usr/bin/env bash
# install-init-script_sudo_home_test.sh — checks that install-init-script.sh,
# run as if under `sudo` (HOME=/root, SUDO_USER=<user>, uid 0), generates a
# service pointing at the installing user's home, not /root.
#
# Runs without real root and touches nothing under /etc: the script runs with
# CLOCHE_INIT_ROOT pointing at a temp dir, and a restricted PATH of fakes:
#   fakeId        id reporting uid 0 / user root (or the plain user when direct)
#   fakeGetent    getent passwd <user> -> the user's temp-dir home (user_home)
#   fakeSudo      passes the command through (sandbox user is not really root)
#   fakeSystemctl logs calls to $DIR/state/systemctl.log, changes nothing
#
# Usage:
#   install-init-script_sudo_home_test.sh                  run the assertions
#   install-init-script_sudo_home_test.sh --sandbox DIR MODE [PREFIX]
#       run the installer once in DIR (MODE = sudo | direct) and leave the
#       results there: DIR/home/<user> (user home), DIR/root/etc/... (unit),
#       DIR/state/systemctl.log. Used by features/install_init_script_sudo_home_test.go.

set -u

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
SCRIPT="$HERE/install-init-script.sh"
USER_NAME=alice

sandbox() {
	local dir="$1" mode="$2" prefix="${3:-}"
	local fake="$dir/fakebin" tool real
	mkdir -p "$fake" "$dir/tools" "$dir/state" "$dir/home/$USER_NAME" \
		"$dir/root/run/systemd/system" "$dir/root/etc/systemd/system"
	for tool in bash sh env cat printf rm chmod cut sed tr basename dirname; do
		real="$(command -v "$tool")" && ln -sf "$real" "$dir/tools/$tool"
	done
	local uid=1000 who="$USER_NAME"
	[ "$mode" = sudo ] && { uid=0; who=root; }
	cat >"$fake/id" <<EOS
#!/bin/sh
case "\$1" in -u) echo $uid ;; -un) echo $who ;; -gn) echo $who ;; *) echo "uid=$uid($who)" ;; esac
EOS
	cat >"$fake/getent" <<EOS
#!/bin/sh
[ "\$1" = passwd ] && [ "\$2" = $USER_NAME ] && echo "$USER_NAME:x:1000:1000::$dir/home/$USER_NAME:/bin/sh"
EOS
	cat >"$fake/systemctl" <<EOS
#!/bin/sh
echo "systemctl \$*" >> "$dir/state/systemctl.log"
EOS
	# fakeSudo: grants without prompting, runs the command as-is.
	cat >"$fake/sudo" <<'EOS'
#!/bin/sh
case "$1" in -n) shift; [ "$1" = true ] && exit 0 ;; -v) exit 0 ;; esac
exec "$@"
EOS
	chmod +x "$fake"/*
	local -a envs=(PATH="$fake:$dir/tools" CLOCHE_INIT_ROOT="$dir/root" INSTALL_LAUNCHER=1)
	if [ "$mode" = sudo ]; then
		envs+=(HOME=/root SUDO_USER="$USER_NAME")
	else
		envs+=(HOME="$dir/home/$USER_NAME")
	fi
	[ -n "$prefix" ] && envs+=(PREFIX="$prefix")
	env -i "${envs[@]}" "$(command -v bash)" "$SCRIPT" >"$dir/out.log" 2>&1
}

if [ "${1:-}" = --sandbox ]; then
	sandbox "$2" "$3" "${4:-}"
	exit $?
fi

fails=0
fail() { echo "FAIL: $*" >&2; fails=$((fails + 1)); }
unit_of() { cat "$1/root/etc/systemd/system/cloched.service" 2>/dev/null; }

tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT

etc_before="$(ls -la /etc/systemd/system/cloched.service 2>&1)"

# --- under sudo, no PREFIX ---
d="$tmp/sudo"; sandbox "$d" sudo
home="$d/home/$USER_NAME"; unit="$(unit_of "$d")"
[ -n "$unit" ] || fail "sudo run wrote no unit: $(cat "$d/out.log")"
grep -qx "ExecStart=$home/.local/bin/cloched" <<<"$unit" ||
	fail "sudo: want ExecStart=$home/.local/bin/cloched, got: $(grep ExecStart <<<"$unit")"
grep -q '^Environment="PATH='"$home"'/.local/bin' <<<"$unit" ||
	fail "sudo: PATH should start with $home/.local/bin, got: $(grep PATH= <<<"$unit")"
grep -q '/root' <<<"$unit" && fail "sudo: unit mentions /root: $(grep /root <<<"$unit")"
grep -qx "StandardOutput=append:$home/.config/cloche/cloched.log" <<<"$unit" ||
	fail "sudo: want StandardOutput under $home/.config/cloche, got: $(grep StandardOutput <<<"$unit")"

# --- direct (no sudo), no PREFIX ---
d="$tmp/direct"; sandbox "$d" direct
home="$d/home/$USER_NAME"; unit="$(unit_of "$d")"
grep -qx "ExecStart=$home/.local/bin/cloched" <<<"$unit" ||
	fail "direct: want ExecStart=$home/.local/bin/cloched, got: $(grep ExecStart <<<"$unit")"

# --- explicit PREFIX wins under sudo ---
d="$tmp/prefix"; sandbox "$d" sudo "$tmp/custom"
unit="$(unit_of "$d")"
grep -qx "ExecStart=$tmp/custom/bin/cloched" <<<"$unit" ||
	fail "PREFIX: want ExecStart=$tmp/custom/bin/cloched, got: $(grep ExecStart <<<"$unit")"

# --- nothing real touched ---
[ "$(ls -la /etc/systemd/system/cloched.service 2>&1)" = "$etc_before" ] || fail "real /etc unit changed"
[ -s "$tmp/sudo/state/systemctl.log" ] || fail "fakeSystemctl was never called"

if [ "$fails" -eq 0 ]; then echo "PASS"; else echo "$fails failure(s)" >&2; exit 1; fi
