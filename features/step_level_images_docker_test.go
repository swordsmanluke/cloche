package features_test

// Real-Docker steps for the L3 scenario of features/step_level_images.feature:
// the production workspace syncer (adaptgrpc.NewWorkspaceSyncer over a
// docker.Runtime pool) copying /workspace between two running containers
// built from different base images. The L1/L2 scenarios check the same
// syncer against simgRuntime; this one checks what that fake only imitates:
// `docker cp` entry names, the root-owned copy-in, symlink and hard-link
// extraction, and the shell tools the runtime execs in the target.
//
// Opt-in: the scenario runs only when CLOCHE_DOCKER_TESTS=1 and `docker info`
// succeeds, and is skipped otherwise. It pulls the two base images on first
// run.

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/cucumber/godog"

	"github.com/swordsmanluke/cloche/internal/adapters/docker"
	adaptgrpc "github.com/swordsmanluke/cloche/internal/adapters/grpc"
)

// simgDockerEnv gates the real-Docker scenario.
const simgDockerEnv = "CLOCHE_DOCKER_TESTS"

// simgDockerTimeout bounds each step, image pulls included.
const simgDockerTimeout = 5 * time.Minute

// simgDockerBase is one base image and how to give it an agent user.
type simgDockerBase struct {
	image   string
	addUser string
}

// simgDockerBases are the images the scenario's two containers start from,
// in the order the Given step names them. The second is the sync target, so
// busybox's stat/chown/rm run the target side. The agent users get
// different uids, so a file keeping the owner's uid would not pass for the
// target's agent user.
var simgDockerBases = []simgDockerBase{
	{image: "debian:bookworm-slim", addUser: "useradd -m -u 1500 agent"},
	{image: "alpine:3.20", addUser: "adduser -D -u 1000 agent"},
}

// simgDockerProject is the project copy each container starts with: nested
// directories, a dotdir, an executable, a relative symlink and a hard link.
const simgDockerProject = `set -e; cd /workspace
mkdir -p src .config
printf 'hello\n' > README.md
ln README.md README.hard
printf 'package main\n' > src/main.go
printf 'stale\n' > src/old.txt
printf 'k=v\n' > .config/settings
printf '#!/bin/sh\necho hi\n' > run.sh
chmod 755 run.sh
ln -s src/main.go main-link`

// simgDockerEdit is what a step in the owner container does to /workspace:
// a deletion, a new nested file with a hard link to it, a new dotfile, an
// edit through a hard link, an absolute symlink out of /workspace, and a
// relative one that escapes it (which docker cp refuses unless rebaseTar
// makes it absolute).
const simgDockerEdit = `set -e; cd /workspace
rm src/old.txt
mkdir -p src/deep/er
printf 'package er\n' > src/deep/er/new.go
ln src/deep/er/new.go new.hard
printf 'TOKEN=x\n' > .env
printf 'more\n' >> README.hard
ln -s /etc/passwd passwd-link
ln -s ../../etc/hostname src/up-link`

// simgDockerListing prints one line per entry under /workspace: path, then
// the resolved target for a symlink, the mode for a directory, or mode,
// link count and checksum for a file.
const simgDockerListing = `cd /workspace && find . | LC_ALL=C sort | while IFS= read -r p; do
  [ "$p" = . ] && continue
  if [ -L "$p" ]; then echo "$p -> $(readlink -f "$p")"
  elif [ -d "$p" ]; then echo "$p/ $(stat -c %a "$p")"
  else echo "$p $(stat -c 'mode=%a links=%h' "$p") $(md5sum < "$p" | cut -d' ' -f1)"
  fi
done`

// simgDockerOwnersScript prints "<user> <path>" for /workspace, everything
// under it (symlinks themselves, not their targets), and /etc/passwd, which
// passwd-link points at.
const simgDockerOwnersScript = `find /workspace | while IFS= read -r p; do stat -c '%U %n' "$p"; done
stat -c '%U %n' /etc/passwd`

// simgDockerState is the scenario's running containers.
type simgDockerState struct {
	ids map[string]string // scenario image name -> docker container id
}

var simgDock *simgDockerState

// simgDocker runs a docker command and returns its trimmed stdout.
func simgDocker(ctx context.Context, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "docker", args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("docker %s: %w: %s", args[0], err, strings.TrimSpace(stderr.String()))
	}
	return strings.TrimSpace(stdout.String()), nil
}

// simgDockerSh runs script with sh in a container as user.
func simgDockerSh(ctx context.Context, id, user, script string) (string, error) {
	return simgDocker(ctx, "exec", "--user", user, id, "sh", "-c", script)
}

func simgDockerID(image string) (string, error) {
	if simgDock == nil {
		return "", fmt.Errorf("no simg docker containers started")
	}
	id, ok := simgDock.ids[image]
	if !ok {
		return "", fmt.Errorf("no simg docker container for image %q", image)
	}
	return id, nil
}

// simgDockerCleanup force-removes the scenario's containers. Called from the
// feature's After hook.
func simgDockerCleanup() {
	if simgDock == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	for _, id := range simgDock.ids {
		simgDocker(ctx, "rm", "-f", id) //nolint:errcheck // best effort
	}
	simgDock = nil
}

func simgDockerContainers(a, b string) error {
	if os.Getenv(simgDockerEnv) != "1" {
		return godog.ErrSkip
	}
	if exec.Command("docker", "info").Run() != nil {
		return godog.ErrSkip
	}
	ctx, cancel := context.WithTimeout(context.Background(), simgDockerTimeout)
	defer cancel()
	simgDock = &simgDockerState{ids: map[string]string{}}
	for i, name := range []string{a, b} {
		base := simgDockerBases[i]
		id, err := simgDocker(ctx, "run", "-d", "--label", "cloche-features=simg-docker", base.image, "tail", "-f", "/dev/null")
		if err != nil {
			return err
		}
		simgDock.ids[name] = id
		// What the cloche start-up wrapper leaves: /workspace owned by the
		// agent user, holding the project copy.
		if _, err := simgDockerSh(ctx, id, "root", base.addUser+" && mkdir -p /workspace && chown agent:agent /workspace"); err != nil {
			return fmt.Errorf("setting up the %s container (%s): %w", name, base.image, err)
		}
		if _, err := simgDockerSh(ctx, id, "agent", simgDockerProject); err != nil {
			return fmt.Errorf("seeding the %s container's workspace: %w", name, err)
		}
	}
	return nil
}

func simgDockerEdits(image string) error {
	id, err := simgDockerID(image)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), simgDockerTimeout)
	defer cancel()
	if _, err := simgDockerSh(ctx, id, "agent", simgDockerEdit); err != nil {
		return fmt.Errorf("editing the %s container's workspace: %w", image, err)
	}
	return nil
}

func simgDockerSync(from, to string) error {
	fromID, err := simgDockerID(from)
	if err != nil {
		return err
	}
	toID, err := simgDockerID(to)
	if err != nil {
		return err
	}
	rt, err := docker.NewRuntime()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), simgDockerTimeout)
	defer cancel()
	return adaptgrpc.NewWorkspaceSyncer(docker.NewContainerPool(rt)).Sync(ctx, fromID, toID)
}

func simgDockerList(image string) ([]string, error) {
	id, err := simgDockerID(image)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), simgDockerTimeout)
	defer cancel()
	out, err := simgDockerSh(ctx, id, "root", simgDockerListing)
	if err != nil {
		return nil, fmt.Errorf("listing the %s container's workspace: %w", image, err)
	}
	return strings.Split(out, "\n"), nil
}

func simgDockerMatches(target, owner string) error {
	want, err := simgDockerList(owner)
	if err != nil {
		return err
	}
	got, err := simgDockerList(target)
	if err != nil {
		return err
	}
	// Guard against a vacuous match: the owner must show the edit.
	ownerText := strings.Join(want, "\n")
	for _, s := range []string{"./src/deep/er/new.go mode=644 links=2", "./.env ", "./passwd-link -> /etc/passwd", "./src/up-link -> /etc/hostname", "./main-link -> /workspace/src/main.go"} {
		if !strings.Contains(ownerText, s) {
			return fmt.Errorf("the %s container's workspace lacks %q after the edit:\n%s", owner, s, ownerText)
		}
	}
	if strings.Contains(ownerText, "./src/old.txt") {
		return fmt.Errorf("the %s container's workspace still has src/old.txt after the edit", owner)
	}
	if strings.Join(got, "\n") != ownerText {
		return fmt.Errorf("the %s container's workspace differs from the %s container's:\n%s",
			target, owner, simgDockerDiff(want, got))
	}
	return nil
}

// simgDockerDiff lists lines only in want ("-") or only in got ("+").
func simgDockerDiff(want, got []string) string {
	in := func(lines []string) map[string]bool {
		m := map[string]bool{}
		for _, l := range lines {
			m[l] = true
		}
		return m
	}
	w, g := in(want), in(got)
	var b strings.Builder
	for _, l := range want {
		if !g[l] {
			fmt.Fprintf(&b, "- %s\n", l)
		}
	}
	for _, l := range got {
		if !w[l] {
			fmt.Fprintf(&b, "+ %s\n", l)
		}
	}
	return b.String()
}

func simgDockerOwners(image string) error {
	id, err := simgDockerID(image)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), simgDockerTimeout)
	defer cancel()
	out, err := simgDockerSh(ctx, id, "root", simgDockerOwnersScript)
	if err != nil {
		return fmt.Errorf("reading the %s container's file owners: %w", image, err)
	}
	var wrong []string
	n := 0
	for _, line := range strings.Split(out, "\n") {
		user, p, _ := strings.Cut(line, " ")
		switch {
		case p == "/etc/passwd":
			if user != "root" {
				wrong = append(wrong, line+" (the sync chowned a symlink's target)")
			}
		case user != "agent":
			wrong = append(wrong, line)
		default:
			n++
		}
	}
	if len(wrong) > 0 {
		return fmt.Errorf("in the %s container, not owned as expected:\n%s", image, strings.Join(wrong, "\n"))
	}
	if n < 2 {
		return fmt.Errorf("the %s container's workspace is empty:\n%s", image, out)
	}
	return nil
}
