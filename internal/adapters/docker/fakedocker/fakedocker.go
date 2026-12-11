// Package fakedocker is a fake `docker` command for tests. Install writes a
// shell script named docker into a bin directory; put that directory first on
// PATH and the docker adapter's image code (inspect, image inspect, build,
// pull, rmi, images) runs against an on-disk image store instead of a real
// Docker daemon. Every call is logged so a test can check what was built or
// pulled, with which tag, Dockerfile, context and build args.
//
// It is shared by internal/adapters/docker's unit tests and the
// features/image_blocks.feature scenarios. It is test-only: nothing in
// production imports it.
package fakedocker

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Besides images it models just enough container and network state for the
// service starter: `network create/inspect/rm` (rm refuses while a container,
// running or stopped, is attached, like the design assumes), `run`, `exec`,
// `logs`, `stop`, `rm`, `ps` with label= and network= filters, and container
// `inspect`. Behaviour knobs (SetExecExit, ExitOnStart, FailRun, SetLogs)
// script failures.
//
// Fake is an installed fake docker command and its image store.
type Fake struct {
	dir string // holds bin/docker, images/ and calls.log
}

// Build is one recorded `docker build`.
type Build struct {
	Tag        string
	Dockerfile string
	Context    string
	BuildArgs  []string          // NAME=value, in command-line order
	Labels     map[string]string // --label NAME=value
}

// Install writes the fake docker command under dir (created if missing).
func Install(dir string) (*Fake, error) {
	f := &Fake{dir: dir}
	for _, d := range []string{f.BinDir(), filepath.Join(dir, "images")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return nil, err
		}
	}
	script := strings.ReplaceAll(fakeScript, "@STATE@", shellQuote(dir))
	if err := os.WriteFile(filepath.Join(f.BinDir(), "docker"), []byte(script), 0o755); err != nil {
		return nil, err
	}
	return f, nil
}

// BinDir is the directory holding the fake docker command, for PATH.
func (f *Fake) BinDir() string { return filepath.Join(f.dir, "bin") }

// AddImage puts ref in the local image store with the given labels, as if it
// had been built or pulled earlier.
func (f *Fake) AddImage(ref string, labels map[string]string) error {
	d := filepath.Join(f.dir, "images", imageKey(ref))
	if err := os.MkdirAll(d, 0o755); err != nil {
		return err
	}
	var b strings.Builder
	for k, v := range labels {
		fmt.Fprintf(&b, "%s=%s\n", k, v)
	}
	if err := os.WriteFile(filepath.Join(d, "labels"), []byte(b.String()), 0o644); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(d, "ref"), []byte(ref+"\n"), 0o644)
}

// SetImageID gives ref a new image ID, as if a pull had replaced it.
func (f *Fake) SetImageID(ref, id string) error {
	return os.WriteFile(filepath.Join(f.dir, "images", imageKey(ref), "id"), []byte(id+"\n"), 0o644)
}

// HasImage reports whether ref is in the local image store.
func (f *Fake) HasImage(ref string) bool {
	_, err := os.Stat(filepath.Join(f.dir, "images", imageKey(ref)))
	return err == nil
}

// Label returns label name of local image ref ("" if unset or no image).
func (f *Fake) Label(ref, name string) string {
	data, err := os.ReadFile(filepath.Join(f.dir, "images", imageKey(ref), "labels"))
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(data), "\n") {
		if v, ok := strings.CutPrefix(line, name+"="); ok {
			return v
		}
	}
	return ""
}

// ResetCalls forgets the calls recorded so far.
func (f *Fake) ResetCalls() error {
	err := os.Remove(filepath.Join(f.dir, "calls.log"))
	if os.IsNotExist(err) {
		return nil
	}
	return err
}

// Calls returns every docker invocation since Install or ResetCalls, each as
// its argument list.
func (f *Fake) Calls() ([][]string, error) {
	file, err := os.Open(filepath.Join(f.dir, "calls.log"))
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer file.Close()
	var calls [][]string
	sc := bufio.NewScanner(file)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for sc.Scan() {
		calls = append(calls, strings.Split(strings.TrimSuffix(sc.Text(), "\x1f"), "\x1f"))
	}
	return calls, sc.Err()
}

// Builds returns the recorded `docker build` calls.
func (f *Fake) Builds() ([]Build, error) {
	calls, err := f.Calls()
	if err != nil {
		return nil, err
	}
	var builds []Build
	for _, c := range calls {
		if len(c) == 0 || c[0] != "build" {
			continue
		}
		b := Build{Labels: map[string]string{}}
		for i := 1; i < len(c); i++ {
			switch c[i] {
			case "-t", "-f", "--label", "--build-arg":
				if i+1 >= len(c) {
					return nil, fmt.Errorf("docker build: %s without a value", c[i])
				}
				v := c[i+1]
				switch c[i] {
				case "-t":
					b.Tag = v
				case "-f":
					b.Dockerfile = v
				case "--label":
					k, val, _ := strings.Cut(v, "=")
					b.Labels[k] = val
				case "--build-arg":
					b.BuildArgs = append(b.BuildArgs, v)
				}
				i++
			default:
				b.Context = c[i]
			}
		}
		builds = append(builds, b)
	}
	return builds, nil
}

// Pulls returns the references passed to `docker pull`.
func (f *Fake) Pulls() ([]string, error) {
	calls, err := f.Calls()
	if err != nil {
		return nil, err
	}
	var pulls []string
	for _, c := range calls {
		if len(c) == 2 && c[0] == "pull" {
			pulls = append(pulls, c[1])
		}
	}
	return pulls, nil
}

// Container is a container the fake holds, started by `docker run` or added
// with AddContainer.
type Container struct {
	Name    string
	Image   string
	Network string
	Aliases []string
	Env     []string
	Labels  map[string]string
	Running bool
}

func (f *Fake) readLines(rel string) []string {
	data, err := os.ReadFile(filepath.Join(f.dir, rel))
	if err != nil {
		return nil
	}
	var out []string
	for _, l := range strings.Split(string(data), "\n") {
		if l != "" {
			out = append(out, l)
		}
	}
	return out
}

// Containers returns every container the fake holds (running or stopped).
func (f *Fake) Containers() []Container {
	entries, _ := os.ReadDir(filepath.Join(f.dir, "containers"))
	var out []Container
	for _, e := range entries {
		out = append(out, f.container(e.Name()))
	}
	return out
}

func (f *Fake) container(name string) Container {
	rel := filepath.Join("containers", name)
	c := Container{Name: name, Labels: map[string]string{}}
	one := func(file string) string {
		if l := f.readLines(filepath.Join(rel, file)); len(l) > 0 {
			return l[0]
		}
		return ""
	}
	c.Image, c.Network = one("image"), one("network")
	c.Running = one("running") == "true"
	c.Aliases = f.readLines(filepath.Join(rel, "aliases"))
	c.Env = f.readLines(filepath.Join(rel, "env"))
	for _, l := range f.readLines(filepath.Join(rel, "labels")) {
		k, v, _ := strings.Cut(l, "=")
		c.Labels[k] = v
	}
	return c
}

// Container returns the named container and whether it exists.
func (f *Fake) Container(name string) (Container, bool) {
	if _, err := os.Stat(filepath.Join(f.dir, "containers", name)); err != nil {
		return Container{}, false
	}
	return f.container(name), true
}

// AddContainer adds a container joined to network (may be empty), as if
// `docker create` had made it, e.g. an agent container of an attempt.
func (f *Fake) AddContainer(name, network string, labels map[string]string, running bool) error {
	d := filepath.Join(f.dir, "containers", name)
	if err := os.MkdirAll(d, 0o755); err != nil {
		return err
	}
	var b strings.Builder
	for k, v := range labels {
		fmt.Fprintf(&b, "%s=%s\n", k, v)
	}
	files := map[string]string{
		"labels": b.String(), "network": network + "\n", "image": "fake\n",
		"running": fmt.Sprintf("%t\n", running), "logs": "",
	}
	for n, content := range files {
		if err := os.WriteFile(filepath.Join(d, n), []byte(content), 0o644); err != nil {
			return err
		}
	}
	return nil
}

// AddNetwork adds a network with the given labels, as if created earlier.
func (f *Fake) AddNetwork(name string, labels map[string]string) error {
	d := filepath.Join(f.dir, "networks", name)
	if err := os.MkdirAll(d, 0o755); err != nil {
		return err
	}
	var b strings.Builder
	for k, v := range labels {
		fmt.Fprintf(&b, "%s=%s\n", k, v)
	}
	return os.WriteFile(filepath.Join(d, "labels"), []byte(b.String()), 0o644)
}

// HasNetwork reports whether the network exists.
func (f *Fake) HasNetwork(name string) bool {
	_, err := os.Stat(filepath.Join(f.dir, "networks", name))
	return err == nil
}

// NetworkLabels returns the labels the network was created with.
func (f *Fake) NetworkLabels(name string) map[string]string {
	out := map[string]string{}
	for _, l := range f.readLines(filepath.Join("networks", name, "labels")) {
		k, v, _ := strings.Cut(l, "=")
		out[k] = v
	}
	return out
}

func (f *Fake) behavior(container, kind, content string) error {
	d := filepath.Join(f.dir, "behavior")
	if err := os.MkdirAll(d, 0o755); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(d, container+"."+kind), []byte(content), 0o644)
}

// SetExecExit makes `docker exec` in the named container exit with code
// (default 0), e.g. a ready command that never succeeds.
func (f *Fake) SetExecExit(container string, code int) error {
	return f.behavior(container, "exec_exit", fmt.Sprintf("%d\n", code))
}

// SetLogs sets the output `docker logs` shows for the named container once
// `docker run` creates it.
func (f *Fake) SetLogs(container, text string) error {
	return f.behavior(container, "logs", text)
}

// ExitOnStart makes `docker run` of the named container leave it exited.
func (f *Fake) ExitOnStart(container string) error {
	return f.behavior(container, "exit_on_start", "")
}

// FailRun makes `docker run` of the named container fail without creating it.
func (f *Fake) FailRun(container string) error {
	return f.behavior(container, "fail_run", "")
}

// EnableWorkspace makes the named container's /workspace a real directory:
// docker exec runs git commands in it (as the calling user, since this is a
// test) and docker cp mirrors copies into it. Without it exec and cp do
// nothing. Returns the directory standing in for /workspace.
func (f *Fake) EnableWorkspace(container string) (string, error) {
	dir := filepath.Join(f.dir, "containers", container, "workspace")
	return dir, os.MkdirAll(dir, 0o755)
}

// RemoveContainer deletes the named container, as docker rm -f does.
func (f *Fake) RemoveContainer(name string) error {
	return os.RemoveAll(filepath.Join(f.dir, "containers", name))
}

// RootExecInput is everything fed on stdin to commands run as root in the named
// container with a workspace (see EnableWorkspace); those commands are not run.
func (f *Fake) RootExecInput(container string) string {
	b, _ := os.ReadFile(filepath.Join(f.dir, "containers", container, "root_stdin"))
	return string(b)
}

// FailPush makes the git receive-pack a seed push runs in the named container
// (with a workspace, see EnableWorkspace) fail.
func (f *Fake) FailPush(container string) error {
	return f.behavior(container, "fail_push", "")
}

// FailCopy makes `docker cp` into the named container fail, as a copy that
// breaks midway does.
func (f *Fake) FailCopy(container string) error {
	return f.behavior(container, "fail_cp", "")
}

// FailStart makes `docker start` of the named container fail.
func (f *Fake) FailStart(container string) error {
	return f.behavior(container, "fail_start", "")
}

// NotRunningFor makes the named container's next n state inspects report it as
// not yet running, as a container slow to start does.
func (f *Fake) NotRunningFor(container string, n int) error {
	return f.behavior(container, "not_running_for", fmt.Sprintf("%d\n", n))
}

// HoldNetworkCreate makes `docker network create` of the named network block
// until the returned release function is called.
func (f *Fake) HoldNetworkCreate(network string) (release func() error, err error) {
	if err := f.behavior(network, "hold_network", ""); err != nil {
		return nil, err
	}
	return func() error {
		err := os.Remove(filepath.Join(f.dir, "behavior", network+".hold_network"))
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}, nil
}

// imageKey is a ref's directory name in the store; it must match the
// script's `key` function.
func imageKey(ref string) string {
	return strings.NewReplacer("/", "_", ":", "_", "@", "_").Replace(ref)
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// fakeScript implements the docker subcommands the image code uses. Images
// live in @STATE@/images/<key>/ with a ref file and a labels file of
// NAME=value lines.
const fakeScript = `#!/bin/sh
S=@STATE@
# One write per call: concurrent invocations must not interleave inside a line.
US=$(printf '\037'); line=; for a in "$@"; do line="$line$a$US"; done
printf '%s\n' "$line" >> "$S/calls.log"
key() { printf '%s' "$1" | tr '/:@' '___'; }
store() { # store REF [label lines...]
  d="$S/images/$(key "$1")"; mkdir -p "$d"; printf '%s\n' "$1" > "$d/ref"; : > "$d/labels"
  shift; for l in "$@"; do printf '%s\n' "$l" >> "$d/labels"; done
}
cmd="$1"; shift
case "$cmd" in
  image)
    [ "$1" = inspect ] || exit 0
    [ -d "$S/images/$(key "$2")" ] && exit 0
    echo "Error: No such image: $2" >&2; exit 1 ;;
  inspect)
    fmt=""; ref=""
    while [ $# -gt 0 ]; do
      case "$1" in --format|-f) fmt="$2"; shift 2 ;; *) ref="$1"; shift ;; esac
    done
    c="$S/containers/$ref"
    if [ -d "$c" ]; then
      case "$fmt" in
        *IPAddress*) echo 10.0.0.2 ;;
        *State.ExitCode*)
          running=$(cat "$c/running"); slow="$S/behavior/$ref.not_running_for"
          if [ -f "$slow" ] && [ "$(cat "$slow")" -gt 0 ]; then
            echo $(($(cat "$slow") - 1)) > "$slow"; running=false
          fi
          printf '%s 0 0001-01-01T00:00:00Z\n' "$running" ;;
        *State.Running*) cat "$c/running" ;;
        *Config.Labels*)
          name=$(printf '%s' "$fmt" | sed -n 's/.*Labels "\([^"]*\)".*/\1/p')
          val=$(grep -F "$name=" "$c/labels" | head -n 1)
          val=${val#"$name="}
          if [ -n "$val" ]; then echo "$val"; else echo "<no value>"; fi ;;
        *) echo "fake-$ref" ;;
      esac
      exit 0
    fi
    d="$S/images/$(key "$ref")"
    if [ ! -d "$d" ]; then echo "Error: No such object: $ref" >&2; exit 1; fi
    case "$fmt" in
      *Labels*)
        name=$(printf '%s' "$fmt" | sed -n 's/.*Labels "\([^"]*\)".*/\1/p')
        val=$(grep -F "$name=" "$d/labels" | head -n 1)
        val=${val#"$name="}
        if [ -n "$val" ]; then echo "$val"; else echo "<no value>"; fi ;;
      *) if [ -f "$d/id" ]; then cat "$d/id"; else echo "sha256:fake-$(key "$ref")"; fi ;;
    esac ;;
  build)
    tag=""; set_labels=""
    while [ $# -gt 1 ]; do
      case "$1" in
        -t) tag="$2"; shift 2 ;;
        --label) set_labels="$set_labels
$2"; shift 2 ;;
        -f|--build-arg) shift 2 ;;
        *) shift ;;
      esac
    done
    echo "Step 1/1 : fake build of $tag"
    d="$S/images/$(key "$tag")"; mkdir -p "$d"; printf '%s\n' "$tag" > "$d/ref"
    printf '%s\n' "$set_labels" | sed '/^$/d' > "$d/labels" ;;
  pull)
    echo "fake pull of $1"
    store "$1" ;;
  rmi)
    for r in "$@"; do case "$r" in -*) ;; *) rm -rf "$S/images/$(key "$r")" ;; esac; done ;;
  network)
    sub="$1"; shift
    case "$sub" in
      ls)
        want=""
        while [ $# -gt 0 ]; do
          case "$1" in --filter) case "$2" in label=*) want="${2#label=}" ;; esac; shift 2 ;; *) shift ;; esac
        done
        for d in "$S"/networks/*/; do
          [ -d "$d" ] || continue
          if [ -z "$want" ]; then basename "$d"; continue; fi
          grep -q "^$want=" "$d/labels" || continue
          printf '%s|%s\n' "$(basename "$d")" "$(sed -n 's/^cloche.attempt=//p' "$d/labels")"
        done ;;
      create)
        labels=""
        while [ $# -gt 1 ]; do
          case "$1" in --label) labels="$labels
$2"; shift 2 ;; *) shift ;; esac
        done
        n="$1"
        while [ -f "$S/behavior/$n.hold_network" ]; do sleep 0.02; done
        if [ -d "$S/networks/$n" ]; then echo "Error response from daemon: network with name $n already exists" >&2; exit 1; fi
        mkdir -p "$S/networks/$n"; printf '%s\n' "$labels" | sed '/^$/d' > "$S/networks/$n/labels"
        echo "fake-network-$n" ;;
      inspect)
        [ -d "$S/networks/$1" ] && exit 0
        echo "Error: No such network: $1" >&2; exit 1 ;;
      rm)
        n="$1"
        if [ ! -d "$S/networks/$n" ]; then echo "Error: No such network: $n" >&2; exit 1; fi
        for c in "$S"/containers/*/; do
          [ -f "$c/network" ] && [ "$(cat "$c/network")" = "$n" ] && {
            echo "Error response from daemon: network $n has active endpoints" >&2; exit 1; }
        done
        rm -rf "$S/networks/$n" ;;
    esac ;;
  run)
    name=""; net=""; aliases=""; labels=""; envs=""
    while [ $# -gt 1 ]; do
      case "$1" in
        --name) name="$2"; shift 2 ;;
        --network) net="$2"; shift 2 ;;
        --network-alias) aliases="$aliases
$2"; shift 2 ;;
        --label) labels="$labels
$2"; shift 2 ;;
        -e) envs="$envs
$2"; shift 2 ;;
        *) shift ;;
      esac
    done
    image="$1"
    b="$S/behavior/$name"
    if [ -f "$b.fail_run" ]; then echo "docker: Error response from daemon: cannot start $name" >&2; exit 125; fi
    if [ -d "$S/containers/$name" ]; then echo "docker: Conflict. The container name \"$name\" is already in use" >&2; exit 125; fi
    c="$S/containers/$name"; mkdir -p "$c"
    printf '%s\n' "$labels" | sed '/^$/d' > "$c/labels"
    printf '%s\n' "$aliases" | sed '/^$/d' > "$c/aliases"
    printf '%s\n' "$envs" | sed '/^$/d' > "$c/env"
    printf '%s\n' "$image" > "$c/image"; printf '%s\n' "$net" > "$c/network"
    if [ -f "$b.exit_on_start" ]; then echo false > "$c/running"; else echo true > "$c/running"; fi
    if [ -f "$b.logs" ]; then cp "$b.logs" "$c/logs"; else : > "$c/logs"; fi
    echo "fake-container-$name" ;;
  create)
    name=""; net=""
    while [ $# -gt 1 ]; do
      case "$1" in
        --name) name="$2"; shift 2 ;;
        --network) net="$2"; shift 2 ;;
        *) shift ;;
      esac
    done
    c="$S/containers/$name"; mkdir -p "$c"
    : > "$c/labels"; : > "$c/aliases"; : > "$c/env"; : > "$c/logs"
    printf '%s\n' "$net" > "$c/network"; echo false > "$c/running"
    echo "$name" ;;
  start)
    for n in "$@"; do
      if [ -f "$S/behavior/$n.fail_start" ]; then echo "Error response from daemon: cannot start $n" >&2; exit 1; fi
      [ -d "$S/containers/$n" ] && echo true > "$S/containers/$n/running"
    done ;;
  cp)
    stdin_tar=0
    for a in "$@"; do
      case "$a" in
        -) stdin_tar=1 ;;
        *:*) n="${a%%:*}"
          if [ -f "$S/behavior/$n.fail_cp" ]; then echo "Error: copy into $n failed" >&2; exit 1; fi ;;
      esac
    done
    # A container with a workspace dir (see EnableWorkspace) mirrors copies
    # into /workspace there; anything else is discarded.
    for last in "$@"; do :; done
    mirrored=0
    case "$last" in
      *:/workspace|*:/workspace/*)
        n="${last%%:*}"; W="$S/containers/$n/workspace"
        if [ -d "$W" ]; then
          mirrored=1; dst="$W${last#*:/workspace}"; mkdir -p "$dst"
          if [ "$stdin_tar" = 1 ]; then tar -x -m -C "$dst"; else cp -a "$1" "$dst"; fi
        fi ;;
    esac
    [ "$stdin_tar" = 1 ] && [ "$mirrored" = 0 ] && cat > /dev/null ;;
  wait)
    n="$1"
    while [ "$(cat "$S/containers/$n/running" 2>/dev/null)" = true ]; do sleep 0.05; done
    echo 0 ;;
  exec)
    user=""
    while [ $# -gt 0 ]; do
      case "$1" in
        -u|--user) user="$2"; shift 2 ;;
        -e|--env|-w|--workdir) shift 2 ;;
        -*) shift ;;
        *) break ;;
      esac
    done
    name="$1"; shift
    if [ ! -d "$S/containers/$name" ] || [ "$(cat "$S/containers/$name/running")" != true ]; then
      echo "Error: container $name is not running" >&2; exit 1; fi
    if [ -f "$S/behavior/$name.exec_exit" ]; then
      code=$(cat "$S/behavior/$name.exec_exit")
      [ "$code" = 0 ] || { echo "ready probe failed" >&2; exit "$code"; }
    fi
    # A container with a workspace dir (see EnableWorkspace) really runs git
    # commands as itself, with /workspace mapped to that dir. Commands run as
    # root (chown, rm) and anything but git, rm and sh are not run.
    W="$S/containers/$name/workspace"
    if [ -d "$W" ] && [ $# -gt 0 ]; then
      if [ -f "$S/behavior/$name.fail_push" ]; then
        case " $* " in *" receive-pack "*) echo "fake docker: cannot exec receive-pack in $name" >&2; exit 1 ;; esac
      fi
      if [ "$user" = root ]; then cat >> "$S/containers/$name/root_stdin"; exit 0; fi
      case "$1" in git|rm|sh) ;; *) exit 0 ;; esac
      n=$#; i=0
      while [ $i -lt $n ]; do
        a="$1"; shift
        case "$a" in /workspace|/workspace/*) a="$W${a#/workspace}" ;; esac
        set -- "$@" "$a"; i=$((i+1))
      done
      exec "$@"
    fi ;;
  logs)
    n=1000000
    while [ $# -gt 1 ]; do case "$1" in --tail) n="$2"; shift 2 ;; *) shift ;; esac; done
    [ -d "$S/containers/$1" ] || { echo "Error: No such container: $1" >&2; exit 1; }
    tail -n "$n" "$S/containers/$1/logs" ;;
  stop)
    for n in "$@"; do [ -d "$S/containers/$n" ] && echo false > "$S/containers/$n/running"; done ;;
  rm)
    for n in "$@"; do case "$n" in -*) ;; *) rm -rf "$S/containers/$n" ;; esac; done ;;
  ps)
    filters=""; fmt=""
    while [ $# -gt 0 ]; do
      case "$1" in --filter) filters="$filters
$2"; shift 2 ;; --format) fmt="$2"; shift 2 ;; *) shift ;; esac
    done
    for c in "$S"/containers/*/; do
      [ -d "$c" ] || continue
      ok=1
      for f in $(printf '%s' "$filters" | tr '\n' ' '); do
        case "$f" in
          label=*)
            l="${f#label=}"
            case "$l" in
              *=*) grep -q -F -x -e "$l" "$c/labels" || ok=0 ;;
              *) grep -q -F -e "$l=" "$c/labels" || ok=0 ;;
            esac ;;
          network=*) [ "$(cat "$c/network")" = "${f#network=}" ] || ok=0 ;;
        esac
      done
      [ "$ok" = 1 ] || continue
      case "$fmt" in
        *'.Label "'*)
          printf '%s|%s|%s\n' "$(basename "$c")" "$(sed -n 's/^cloche.attempt=//p' "$c/labels")" "$(sed -n 's/^cloche.keep=//p' "$c/labels")" ;;
        *) basename "$c" ;;
      esac
    done ;;
  images)
    want=""
    while [ $# -gt 0 ]; do
      case "$1" in --filter) want="${2#label=}"; shift 2 ;; --format) shift 2 ;; *) shift ;; esac
    done
    for d in "$S"/images/*/; do
      [ -f "$d/ref" ] || continue
      if [ -z "$want" ] || grep -q -F "$want=" "$d/labels"; then cat "$d/ref"; fi
    done ;;
esac
exit 0
`
