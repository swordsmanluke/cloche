# Installation

This document covers the various ways to install Cloche on your machine.

## Prerequisites

All installation methods require:

- **Docker** — Cloche runs workflows in containers
- **Git** — result extraction uses git (fetch into a per-run scoped repository; no worktrees)

## Build from Source

Clone the repository, build the binaries and Docker image, and install them:

```
git clone https://github.com/swordsmanluke/cloche.git
cd cloche
make install
```

`make install` builds `cloche`, `cloched`, `cloche-agent`, and `clo`, builds the
`cloche-agent:latest` Docker image, installs `cloche`, `cloched`, and `cloche-agent`
to `~/.local/bin/`, and starts the daemon. (`clo` is baked into container images and
is not installed to the host prefix.) You can change the install
prefix:

```
make install PREFIX=/usr/local
```

### Starting cloched on boot

`make install` on its own does not register `cloched` to start on boot: it
never touches the service manager and never asks for `sudo`. To register it,
opt in:

```
make install INSTALL_LAUNCHER=1
```

After installing the binaries, this registers `cloched` to start on boot:

- On a **systemd** host (`/run/systemd/system` exists, or PID 1 is systemd) it
  installs and enables `/etc/systemd/system/cloched.service`.
- Otherwise it falls back to an **init.d** script, `/etc/init.d/cloched`
  (mode 0755, with `start`/`stop`/`restart`/`status`), enabled with
  `update-rc.d` or `chkconfig`, whichever exists.

The output names the mechanism it chose. The service runs `cloched` as the
user who ran `make install INSTALL_LAUNCHER=1` (not root), with that user's `HOME` and `PATH`
(`$PREFIX/bin` is added to the front if missing). The systemd unit sets
`User=`/`Group=` and `Restart=on-failure` and is wanted by
`multi-user.target`; check it with `systemctl status cloched`. Its logs are in `journalctl -u cloched`; see
[Where to find logs](USAGE.md#where-to-find-logs).

When the script runs under `sudo` (e.g. `sudo bash scripts/install-init-script.sh`),
`PREFIX` defaults to the invoking user's `~/.local`, not `/root/.local`, so the
unit's `ExecStart` and `PATH` point at the installed binaries. An explicit
`PREFIX` still wins.

The boot step asks for `sudo` only after the binaries are installed. It never
fails the install:

- If a `cloched` unit or init.d script already exists, it is left
  byte-for-byte untouched. Edit or remove it yourself if you want it
  regenerated.
- If `sudo` is not installed, the password is refused, or you press Ctrl-C at
  the prompt, it prints a `WARNING` naming the init script it did
  not install and carries on: the binaries are installed and the daemon is
  started as usual (with `nohup`, logging to `~/.config/cloche/cloched.log`, or `CLOCHE_LOG` if set).
- If writing or enabling the service fails, the same `WARNING` is printed;
  a file written before a failed enable is removed again.

The service logs to `~/.config/cloche/cloched.log` of the installing user, the
same file the CLI uses. The systemd unit appends to it (`StandardOutput=` and
`StandardError=`); the path is fixed in the unit when it is rendered, so set
`CLOCHE_LOG` in the environment of the install to use another file (an empty
value counts as unset). It must be an absolute path: a relative or `~`
value, or one containing a newline or carriage return, is ignored with a
warning and the default is used (systemd installs only; the init.d install
does not warn). `sudo` may strip
`CLOCHE_LOG` from the environment, so use `sudo CLOCHE_LOG=... make install` or
`sudo -E`. The init.d script honors `CLOCHE_LOG` at run time. The
installer creates the log's directory. Units installed earlier are left untouched, so they keep
their old log location (under `/tmp` for init.d scripts) until you remove
and reinstall them.

#### Restarts when the service is installed

Once a `cloched` unit or init.d script exists, `make install INSTALL_LAUNCHER=1`
stops and starts the daemon through the service manager (`systemctl stop`/`start
cloched.service`, or `service cloched stop`/`start`) instead of `nohup`, so a
service-managed copy and a hand-started copy never fight over the ports.
`cloche shutdown` still runs after the service stop to catch any copy started
by hand. This uses `sudo`, so on upgrades you may be
prompted before the binaries are installed. If the service manager cannot
start it, it warns and starts `cloched` with `nohup` instead.

Without `INSTALL_LAUNCHER=1`, or when no unit or script is installed,
`make install` never touches the service manager: it stops the daemon with
`cloche shutdown` and starts it with `nohup`.

#### Extra environment variables for cloched (systemd only)

To give the service more environment variables, write them to
`~/.config/cloche/env` in the home of the user `cloched` runs as. The file is
optional: `make install` never creates or changes it, and `cloched` starts
without it. Only systemd installs read it; init.d installs do not.

The file is not shell. Write one `KEY=value` per line, with no `export` and no
`$VAR` expansion (`$HOME` is not replaced, so write paths in full). Lines
starting with `#` are comments.

```
# ~/.config/cloche/env
PROJECT_REGION=eu
PROJECT_CACHE_DIR=/home/alice/.cache/project
```

Values in the file override the installer's `HOME` and `PATH`: systemd applies
`EnvironmentFile=` over `Environment=`, whatever the line order in the unit.
A `PATH=` line replaces the whole `PATH`, so include `$PREFIX/bin` and every
other directory `cloched` needs, written out in full.

Restart `cloched` after editing the file:

```
sudo systemctl restart cloched
```

Use `systemctl` for this: `cloche shutdown --restart` starts `cloched` outside
systemd, which does not read the file.

**Existing installs:** `make install` leaves an existing unit untouched, so a
unit written by an earlier version does not load the file. Either add this line
to the `[Service]` section of `/etc/systemd/system/cloched.service`, replacing
`<home>` with that user's home directory:

```
EnvironmentFile=-<home>/.config/cloche/env
```

then reload systemd and restart:

```
sudo systemctl daemon-reload
sudo systemctl restart cloched
```

Or remove the unit as described below (which includes `daemon-reload`) and run
`make install INSTALL_LAUNCHER=1` again to regenerate it.

#### Disabling or removing the service

systemd:

```
sudo systemctl disable --now cloched     # stop it and don't start on boot
sudo rm /etc/systemd/system/cloched.service
sudo systemctl daemon-reload
```

init.d:

```
sudo service cloched stop
sudo update-rc.d -f cloched remove       # or: sudo chkconfig --del cloched
sudo rm /etc/init.d/cloched
```

Once the file is removed, only `make install INSTALL_LAUNCHER=1` writes it
again.

Make sure the install prefix is on your `PATH`:

```
export PATH="$HOME/.local/bin:$PATH"
```

### Build Requirements

- Go 1.25.3+

## `go install`

If you have Go installed, you can install the binaries directly:

```
go install github.com/swordsmanluke/cloche/cmd/cloche@latest
go install github.com/swordsmanluke/cloche/cmd/cloched@latest
go install github.com/swordsmanluke/cloche/cmd/cloche-agent@latest
go install github.com/swordsmanluke/cloche/cmd/clo@latest
```

This places the binaries in `$GOPATH/bin` (or `$HOME/go/bin` by default).

You still need to build the Docker image separately. Clone the repository and
run:

```
git clone https://github.com/swordsmanluke/cloche.git
cd cloche
make docker-build
```

## Pre-built Release Binaries (Planned)

> **Note:** Pre-built release binaries are not yet available. This section
> describes the planned installation method for when releases are published.

Download pre-built binaries from the
[GitHub Releases](https://github.com/swordsmanluke/cloche/releases) page. Each
release will include archives for common platforms (Linux amd64, Linux arm64,
macOS amd64, macOS arm64).

```
# Example: Linux amd64
curl -LO https://github.com/swordsmanluke/cloche/releases/latest/download/cloche-linux-amd64.tar.gz
tar xzf cloche-linux-amd64.tar.gz
sudo install cloche cloched cloche-agent /usr/local/bin/
```

You still need to build the Docker image. Clone the repo and run
`make docker-build`:

```
git clone https://github.com/swordsmanluke/cloche.git
cd cloche
make docker-build
```

## Homebrew (macOS / Linux) (Planned)

> **Note:** A Homebrew tap is not yet published. This section describes the
> planned installation method.

```
brew tap swordsmanluke/tap
brew install cloche
```

This will install the `cloche`, `cloched`, and `cloche-agent` binaries. You will still need the Docker image —
the formula will print post-install instructions for building or pulling it.

## Verifying the Installation

After installing, verify that everything works:

```
# Check versions
cloche --version

# Start the daemon (if not already running)
cloched &

# Build the agent image
make docker-build

# Run a quick test from any git repository with a .cloche/ directory
cloche list
```

## Upgrading

To upgrade an existing installation, repeat your original installation method.
If you built from source:

```
cd cloche
git pull
make install
```

The `make install` target stops the running daemon, installs the new binaries,
and restarts the daemon automatically (through the service manager if a
`cloched` service is installed; see above). It waits (up to 30s, then escalates to
`SIGKILL` and waits up to another 10s) for the old daemon to fully exit before
installing, and aborts the install if it never does. It waits on the pid of the
daemon it stopped, read from `~/.config/cloche/cloched.pid` (written by `cloched`
at startup, removed on exit), and only ever signals that pid, never processes
matched by name. `cloched` or `fakecloched` test processes in running dev
containers therefore do not delay or abort the install.

A pid from that file is used only if the process is still named `cloched`
(`/proc/<pid>/comm` or `cmdline`), so a stale file whose pid was recycled by an
unrelated process is ignored and that process is never signalled. If there is
no usable pid file (for example the first upgrade from a daemon that never wrote
one, or a different `HOME` under `sudo`), the install waits on the pid listening
on the daemon's gRPC port (`CLOCHE_GRPC_PORT`, else the port of `CLOCHE_ADDR`,
else `daemon.listen` in `~/.config/cloche/config`, else 50051), but only if that
pid is named `cloched`: if another program holds the port, the install prints an
`ERROR` naming the pid and aborts without signalling it. If that pid cannot be
found either, it prints a warning and waits
up to `CLOCHE_PORT_TIMEOUT` seconds (30) for the port to be free, aborting if it
is not.

## Next Steps

- [Usage guide](USAGE.md) — quick start, CLI reference, and workflow setup
- [Workflow DSL reference](workflows.md) — full syntax for `.cloche` files
- [How to set up Claude Code](agent-setup-claude.md) — container setup for Claude
- [How to set up Codex](agent-setup-codex.md) — container setup for Codex
