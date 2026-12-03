# Installation

This document covers the various ways to install Cloche on your machine.

## Prerequisites

All installation methods require:

- **Docker** — Cloche runs workflows in containers
- **Git** — result extraction uses git worktrees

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

After installing the binaries, `make install` registers `cloched` to
start on boot:

- On a **systemd** host (`/run/systemd/system` exists, or PID 1 is systemd) it
  installs and enables `/etc/systemd/system/cloched.service`.
- Otherwise it falls back to an **init.d** script, `/etc/init.d/cloched`,
  enabled with `update-rc.d`.

The output names the mechanism it chose. The service runs `cloched` as the
user who ran `make install` (not root), with that user's `HOME` and `PATH`.

This is the only part of `make install` that needs `sudo`, and it asks only at
this point, after the binaries are installed. The step never fails the install:

- If a `cloched` unit or init.d script already exists, it is left untouched.
  Edit or remove it yourself if you want it regenerated.
- If `sudo` is not installed, the password is refused, or you press Ctrl-C at
  the prompt, `make install` prints a `WARNING` naming the init script it did
  not install and carries on: the binaries are installed and the daemon is
  started as usual.

To skip the step entirely (no detection, no `sudo` prompt):

```
make install NO_INIT_SCRIPT=1
```

> **Note:** the service install is currently a dry run: `make install` prints
> the unit or script it would write and the command that would enable it, but
> does not write or enable anything yet.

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
and restarts the daemon automatically. It waits (up to 30s, then escalates to
`SIGKILL` and waits up to another 10s) for the old daemon to fully exit before
installing, and aborts the install if it never does.

## Next Steps

- [Usage guide](USAGE.md) — quick start, CLI reference, and workflow setup
- [Workflow DSL reference](workflows.md) — full syntax for `.cloche` files
- [How to set up Claude Code](agent-setup-claude.md) — container setup for Claude
- [How to set up Codex](agent-setup-codex.md) — container setup for Codex
