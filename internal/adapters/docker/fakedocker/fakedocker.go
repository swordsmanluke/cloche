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
	for _, d := range []string{f.BinDir(), filepath.Join(dir, "images"),
		filepath.Join(dir, "containers"), filepath.Join(dir, "networks")} {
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

// AddContainer creates a container with the given labels attached to the
// given networks, as if started earlier.
func (f *Fake) AddContainer(name string, labels map[string]string, networks ...string) error {
	d := filepath.Join(f.dir, "containers", name)
	if err := os.MkdirAll(d, 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(d, "labels"), []byte(labelLines(labels)), 0o644); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(d, "nets"), []byte(strings.Join(networks, "\n")+"\n"), 0o644)
}

// AddNetwork creates a network with the given labels.
func (f *Fake) AddNetwork(name string, labels map[string]string) error {
	d := filepath.Join(f.dir, "networks", name)
	if err := os.MkdirAll(d, 0o755); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(d, "labels"), []byte(labelLines(labels)), 0o644)
}

// HasContainer reports whether the container exists.
func (f *Fake) HasContainer(name string) bool {
	_, err := os.Stat(filepath.Join(f.dir, "containers", name))
	return err == nil
}

// HasNetwork reports whether the network exists.
func (f *Fake) HasNetwork(name string) bool {
	_, err := os.Stat(filepath.Join(f.dir, "networks", name))
	return err == nil
}

func labelLines(labels map[string]string) string {
	var b strings.Builder
	for k, v := range labels {
		fmt.Fprintf(&b, "%s=%s\n", k, v)
	}
	return b.String()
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
{ for a in "$@"; do printf '%s\037' "$a"; done; printf '\n'; } >> "$S/calls.log"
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
      case "$1" in --format) fmt="$2"; shift 2 ;; *) ref="$1"; shift ;; esac
    done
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
  ps)
    # Lists containers carrying every label named by a --filter label=KEY;
    # prints name|cloche.attempt|cloche.keep (the format the sweep asks for).
    keys=""
    while [ $# -gt 0 ]; do
      case "$1" in --filter) keys="$keys ${2#label=}"; shift 2 ;; *) shift ;; esac
    done
    for d in "$S"/containers/*/; do
      [ -f "$d/labels" ] || continue
      ok=1; for k in $keys; do grep -q "^$k=" "$d/labels" || ok=0; done
      [ $ok = 1 ] || continue
      a=$(sed -n 's/^cloche.attempt=//p' "$d/labels"); k=$(sed -n 's/^cloche.keep=//p' "$d/labels")
      echo "$(basename "$d")|$a|$k"
    done ;;
  rm)
    for r in "$@"; do case "$r" in -*) ;; *)
      [ -d "$S/containers/$r" ] || { echo "Error: No such container: $r" >&2; exit 1; }
      rm -rf "$S/containers/$r" ;; esac; done ;;
  network)
    sub="$1"; shift
    case "$sub" in
      ls)
        keys=""
        while [ $# -gt 0 ]; do
          case "$1" in --filter) keys="$keys ${2#label=}"; shift 2 ;; *) shift ;; esac
        done
        for d in "$S"/networks/*/; do
          [ -f "$d/labels" ] || continue
          ok=1; for k in $keys; do grep -q "^$k=" "$d/labels" || ok=0; done
          [ $ok = 1 ] || continue
          echo "$(basename "$d")|$(sed -n 's/^cloche.attempt=//p' "$d/labels")"
        done ;;
      inspect)
        # Prints the number of attached containers (the sweep's -f '{{len .Containers}}').
        n="" ; while [ $# -gt 0 ]; do case "$1" in -f|--format) shift 2 ;; *) n="$1"; shift ;; esac; done
        [ -d "$S/networks/$n" ] || { echo "Error: No such network: $n" >&2; exit 1; }
        c=0; for d in "$S"/containers/*/; do
          [ -f "$d/nets" ] && grep -qx "$n" "$d/nets" && c=$((c+1))
        done
        echo "$c" ;;
      rm)
        for n in "$@"; do
          [ -d "$S/networks/$n" ] || { echo "Error: No such network: $n" >&2; exit 1; }
          for d in "$S"/containers/*/; do
            if [ -f "$d/nets" ] && grep -qx "$n" "$d/nets"; then
              echo "Error: network $n has active endpoints" >&2; exit 1
            fi
          done
          rm -rf "$S/networks/$n"
        done ;;
    esac ;;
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
