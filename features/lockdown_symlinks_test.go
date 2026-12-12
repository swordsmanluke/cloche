package features_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/cucumber/godog"

	"github.com/swordsmanluke/cloche/internal/adapters/docker"
	"github.com/swordsmanluke/cloche/internal/ports"
)

// Step definitions for lockdown_symlinks.feature (wrapped_cloche-h4p).
//   L1 — lockedWrapperCmd fix, exercised with stubbed chown/gosu and real find/chmod.
//   L2 — real locked container (skips without Docker / cloche-agent image).

func init() { registerScenarios(initLockdownSymlinkScenarios) }

func initLockdownSymlinkScenarios(ctx *godog.ScenarioContext) {
	// L1
	ctx.Before(func(c context.Context, _ *godog.Scenario) (context.Context, error) {
		lockdownW = &lockdownWorld{}
		return c, nil
	})
	ctx.After(func(c context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		lockdownW.cleanup()
		return c, nil
	})
	ctx.Step(`^a locked project containing a regular file$`, lockdownProjectWithRegularFile)
	ctx.Step(`^the locked project contains a dangling symlink "([^"]*)"$`, lockdownProjectDanglingSymlink)
	ctx.Step(`^a lock-down step fails for a reason other than a symlink$`, lockdownStepFails)
	ctx.Step(`^the locked-container lock-down runs$`, lockdownRuns)
	ctx.Step(`^the lock-down succeeds$`, lockdownSucceeds)
	ctx.Step(`^the lock-down exits with status (\d+)$`, lockdownExitsWith)
	ctx.Step(`^the agent command is started$`, lockdownAgentStarted)
	ctx.Step(`^the agent command is not started$`, lockdownAgentNotStarted)
	ctx.Step(`^the ownership change is applied to the symlink "([^"]*)" itself$`, lockdownChownOnLinkItself)
	ctx.Step(`^no permission change is applied to any symlink$`, lockdownNoChmodOnLinks)
	ctx.Step(`^every regular file and directory in the project is made root-owned$`, lockdownTreeRootOwned)
	ctx.Step(`^every regular file and directory in the project is made non-writable$`, lockdownTreeNonWritable)

	// L2
	ctx.Step(`^Docker and the agent image are available$`, lockdownDockerAvailable)
	ctx.Step(`^a locked project with a regular file, a dangling symlink in a nested data folder and a symlink pointing outside the workspace$`, lockdownRealProject)
	ctx.Step(`^a locked container is started on the project$`, lockdownStartRealContainer)
	ctx.Step(`^the container command exits with status (\d+)$`, lockdownContainerExit)
	ctx.Step(`^the regular file and the dangling symlink are owned by root$`, lockdownRealRootOwned)
	ctx.Step(`^the agent user cannot write to the regular file$`, lockdownAgentCannotWrite)
	ctx.Step(`^the agent user cannot replace the dangling symlink$`, lockdownAgentCannotReplaceLink)
	ctx.Step(`^the outward symlink's target keeps its original owner and mode$`, lockdownOutwardTargetUntouched)
}

// L1 world: a temp project standing in for /workspace. find and chmod are
// real (chmod wrapped to log its argv); chown, mkdir, touch and gosu are
// stubs. The chown stub mimics GNU chown: without -h it dereferences its
// operands and fails on a dangling symlink.
type lockdownWorld struct {
	tmp, root, bin, logs string
	realChmod            string
	chownFails           bool
	err                  error
	out                  string
}

var lockdownW *lockdownWorld

func (w *lockdownWorld) cleanup() {
	if w.tmp == "" {
		return
	}
	// The mode pass removes u-w from directories; restore it so removal works.
	// Best-effort: a leftover temp dir cannot affect any scenario's result.
	_ = exec.Command(w.realChmod, "-R", "u+w", w.root).Run()
	_ = os.RemoveAll(w.tmp)
}

func lockdownProjectWithRegularFile() error {
	w := lockdownW
	var err error
	if w.realChmod, err = exec.LookPath("chmod"); err != nil {
		return err
	}
	if w.tmp, err = os.MkdirTemp("", "lockdown-"); err != nil {
		return err
	}
	w.root = filepath.Join(w.tmp, "workspace")
	w.bin = filepath.Join(w.tmp, "bin")
	w.logs = filepath.Join(w.tmp, "logs")
	for _, d := range []string{w.bin, w.logs, filepath.Join(w.root, ".cloche", "runs")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return err
		}
	}
	return os.WriteFile(filepath.Join(w.root, "README.md"), []byte("hello\n"), 0o644)
}

func lockdownProjectDanglingSymlink(rel string) error {
	p := filepath.Join(lockdownW.root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	return os.Symlink("/nonexistent/"+filepath.Base(rel), p)
}

func lockdownStepFails() error {
	lockdownW.chownFails = true
	return nil
}

func lockdownRuns() error {
	w := lockdownW
	realFind, err := exec.LookPath("find")
	if err != nil {
		return err
	}
	stub := func(name, body string) error {
		return os.WriteFile(filepath.Join(w.bin, name), []byte("#!/bin/sh\n"+body+"\n"), 0o755)
	}
	logArgs := func(name string) string {
		return `{ for a in "$@"; do printf '%s\n' "$a"; done; echo ---; } >> ` + filepath.Join(w.logs, name)
	}
	chownFail := ""
	if w.chownFails {
		chownFail = `case "$*" in *` + w.root + `*) echo "chown: Operation not permitted" >&2; exit 1;; esac`
	}
	for name, body := range map[string]string{
		"chown": logArgs("chown") + "\n" + chownFail + `
noderef=0
for a in "$@"; do [ "$a" = -h ] && noderef=1; done
if [ $noderef = 0 ]; then
  for a in "$@"; do
    if [ -L "$a" ] && [ ! -e "$a" ]; then echo "chown: cannot dereference '$a'" >&2; exit 1; fi
  done
fi
exit 0`,
		"chmod": logArgs("chmod") + "\nexec " + w.realChmod + ` "$@"`,
		"find":  "exec " + realFind + ` "$@"`,
		"mkdir": "exit 0",
		"touch": "exit 0",
		"gosu":  "echo called >> " + filepath.Join(w.logs, "gosu"),
	} {
		if err := stub(name, body); err != nil {
			return err
		}
	}
	script := docker.LockedWrapperCmd([]string{"cloche-agent"})
	script = strings.ReplaceAll(script, "/home/agent/.claude", filepath.Join(w.tmp, "no-claude"))
	script = strings.ReplaceAll(script, "/workspace", w.root)
	cmd := exec.Command("/bin/sh", "-c", script)
	cmd.Env = []string{"PATH=" + w.bin}
	out, err := cmd.CombinedOutput()
	w.out, w.err = string(out), err
	return nil
}

func (w *lockdownWorld) calls(name string) ([][]string, error) {
	data, err := os.ReadFile(filepath.Join(w.logs, name))
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var calls [][]string
	for _, c := range strings.Split(strings.TrimSuffix(string(data), "---\n"), "---\n") {
		calls = append(calls, strings.Split(strings.TrimSuffix(c, "\n"), "\n"))
	}
	return calls, nil
}

// lockedPaths walks the project as the lock-down sees it: every regular file
// and directory except the pruned runs dir.
func (w *lockdownWorld) lockedPaths(fn func(p string, fi os.FileInfo) error) error {
	runs := filepath.Join(w.root, ".cloche", "runs")
	return filepath.Walk(w.root, func(p string, fi os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if p == runs {
			return filepath.SkipDir
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			return nil
		}
		return fn(p, fi)
	})
}

func lockdownSucceeds() error {
	if lockdownW.err != nil {
		return fmt.Errorf("lock-down failed: %v\n%s", lockdownW.err, lockdownW.out)
	}
	return nil
}

func lockdownExitsWith(code int) error {
	var exitErr *exec.ExitError
	if !errors.As(lockdownW.err, &exitErr) {
		return fmt.Errorf("lock-down did not exit non-zero (err=%v)\n%s", lockdownW.err, lockdownW.out)
	}
	if exitErr.ExitCode() != code {
		return fmt.Errorf("lock-down exited %d, want %d\n%s", exitErr.ExitCode(), code, lockdownW.out)
	}
	return nil
}

func lockdownAgentRan() bool {
	_, err := os.Stat(filepath.Join(lockdownW.logs, "gosu"))
	return err == nil
}

func lockdownAgentStarted() error {
	if !lockdownAgentRan() {
		return fmt.Errorf("agent command (gosu) was not started\n%s", lockdownW.out)
	}
	return nil
}

func lockdownAgentNotStarted() error {
	if lockdownAgentRan() {
		return fmt.Errorf("agent command (gosu) was started after a failed lock-down")
	}
	return nil
}

func lockdownChownOnLinkItself(rel string) error {
	link := filepath.Join(lockdownW.root, filepath.FromSlash(rel))
	calls, err := lockdownW.calls("chown")
	if err != nil {
		return err
	}
	for _, call := range calls {
		for _, a := range call {
			if a != link {
				continue
			}
			for _, f := range call {
				if f == "-h" {
					return nil
				}
			}
			return fmt.Errorf("symlink %s was chowned without -h (dereferencing): %v", rel, call)
		}
	}
	return fmt.Errorf("symlink %s was never chowned", rel)
}

func lockdownNoChmodOnLinks() error {
	calls, err := lockdownW.calls("chmod")
	if err != nil {
		return err
	}
	if len(calls) == 0 {
		return fmt.Errorf("chmod was never run")
	}
	for _, call := range calls {
		for _, a := range call {
			if fi, err := os.Lstat(a); err == nil && fi.Mode()&os.ModeSymlink != 0 {
				return fmt.Errorf("chmod was handed the symlink %s", a)
			}
		}
	}
	return nil
}

func lockdownTreeRootOwned() error {
	calls, err := lockdownW.calls("chown")
	if err != nil {
		return err
	}
	rootOwned := map[string]bool{}
	for _, call := range calls {
		isRoot := false
		for _, a := range call {
			if a == "root:root" {
				isRoot = true
			}
		}
		for _, a := range call {
			if isRoot {
				rootOwned[a] = true
			}
		}
	}
	return lockdownW.lockedPaths(func(p string, _ os.FileInfo) error {
		if !rootOwned[p] {
			return fmt.Errorf("%s was not chowned to root:root", p)
		}
		return nil
	})
}

func lockdownTreeNonWritable() error {
	return lockdownW.lockedPaths(func(p string, fi os.FileInfo) error {
		if fi.Mode().Perm()&0o222 != 0 {
			return fmt.Errorf("%s is still writable (mode %v)", p, fi.Mode().Perm())
		}
		return nil
	})
}

// L2 world: a real locked container on a temp project. The container's
// command is a probe run as the agent user; it reports what it sees and can
// do as key=value lines, which the Then steps check. The probe must contain no
// single quote (it is passed through the wrapper as sh -c '<probe>').
type realLockdownWorld struct {
	proj     string
	baseline string // owner:mode of /home/agent in the image, before any lock-down
	code     int
	logs     string
	probe    map[string]string
}

var realLockdownW *realLockdownWorld

const realLockdownProbe = `echo file_owner=$(stat -c %u /workspace/README.md)
echo link_owner=$(stat -c %u /workspace/data/audio/x.wav)
if echo x >> /workspace/README.md 2>/dev/null; then echo file_write=allowed; else echo file_write=denied; fi
if touch /workspace/data/audio/new.wav 2>/dev/null; then echo new_file=allowed; else echo new_file=denied; fi
if ln -sfn /tmp/elsewhere /workspace/data/audio/x.wav 2>/dev/null; then echo link_replace=allowed; else echo link_replace=denied; fi
if rm -f /workspace/data/audio/x.wav 2>/dev/null; then echo link_remove=allowed; else echo link_remove=denied; fi
echo outward_target=$(stat -c %U:%a /home/agent)
exit 0`

func lockdownDockerAvailable() error {
	if err := dockerImageOrSkip(); err != nil {
		return err
	}
	realLockdownW = &realLockdownWorld{}
	return nil
}

// The outward link points at /home/agent, which is agent-owned in the image:
// a lock-down that followed it would make it root-owned and non-writable.
func lockdownRealProject() error {
	w := realLockdownW
	out, err := exec.Command("docker", "run", "--rm", "--entrypoint", "stat", lockdownImage, "-c", "%U:%a", "/home/agent").Output()
	if err != nil {
		return fmt.Errorf("reading /home/agent baseline: %w", err)
	}
	w.baseline = strings.TrimSpace(string(out))
	if w.proj, err = os.MkdirTemp("", "lockdown-real-"); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Join(w.proj, "data", "audio"), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(w.proj, "README.md"), []byte("hello\n"), 0o644); err != nil {
		return err
	}
	if err := os.Symlink("../../missing/x.wav", filepath.Join(w.proj, "data", "audio", "x.wav")); err != nil {
		return err
	}
	return os.Symlink("/home/agent", filepath.Join(w.proj, "agent-home"))
}

func lockdownStartRealContainer() error {
	w := realLockdownW
	// Best-effort: a leftover temp dir cannot affect any scenario's result.
	defer os.RemoveAll(w.proj)
	seed, err := commitForSeed(w.proj)
	if err != nil {
		return err
	}
	rt, err := docker.NewRuntime()
	if err != nil {
		return err
	}
	ctx := context.Background()
	cid, err := rt.Start(ctx, ports.ContainerConfig{
		Image: lockdownImage, RunID: "bdd-lock-sym", ProjectDir: w.proj, SeedPush: seed,
		Cmd:    []string{"sh", "-c", "'" + realLockdownProbe + "'"},
		Locked: &ports.LockedConfig{},
	})
	if err != nil {
		return err
	}
	defer rt.Remove(ctx, cid)
	if w.code, err = rt.Wait(ctx, cid); err != nil {
		return err
	}
	if w.logs, err = rt.Logs(ctx, cid); err != nil {
		return err
	}
	w.probe = map[string]string{}
	for _, line := range strings.Split(w.logs, "\n") {
		if k, v, ok := strings.Cut(strings.TrimSpace(line), "="); ok {
			w.probe[k] = v
		}
	}
	return nil
}

func lockdownContainerExit(want int) error {
	if w := realLockdownW; w.code != want {
		return fmt.Errorf("container exited %d, want %d (97 = lock-down failed); logs:\n%s", w.code, want, w.logs)
	}
	return nil
}

func (w *realLockdownWorld) expect(key, want string) error {
	if got := w.probe[key]; got != want {
		return fmt.Errorf("%s = %q, want %q; logs:\n%s", key, got, want, w.logs)
	}
	return nil
}

func lockdownRealRootOwned() error {
	if err := realLockdownW.expect("file_owner", "0"); err != nil {
		return err
	}
	return realLockdownW.expect("link_owner", "0")
}

func lockdownAgentCannotWrite() error {
	if err := realLockdownW.expect("file_write", "denied"); err != nil {
		return err
	}
	return realLockdownW.expect("new_file", "denied")
}

func lockdownAgentCannotReplaceLink() error {
	if err := realLockdownW.expect("link_replace", "denied"); err != nil {
		return err
	}
	return realLockdownW.expect("link_remove", "denied")
}

func lockdownOutwardTargetUntouched() error {
	return realLockdownW.expect("outward_target", realLockdownW.baseline)
}

// commitForSeed commits the project, symlinks included: a container's
// workspace is seeded from a commit, never copied from the live tree.
func commitForSeed(dir string) (*ports.PushSeed, error) {
	var sha string
	for _, args := range [][]string{
		{"init", "-q", "-b", "master"},
		{"add", "-A"},
		{"-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "-m", "base"},
		{"rev-parse", "HEAD"},
	} {
		out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
		if err != nil {
			return nil, fmt.Errorf("git %s: %s: %w", args[0], out, err)
		}
		sha = strings.TrimSpace(string(out))
	}
	return &ports.PushSeed{RepoDir: dir, BaseSHA: sha, Branch: "master"}, nil
}

// lockdownImage is the image the real-container scenarios run in; it needs the
// agent user and gosu, as every agent image has.
const lockdownImage = "cloche-agent:latest"

// dockerImageOrSkip skips the scenario when Docker or the agent image is absent.
func dockerImageOrSkip() error {
	if exec.Command("docker", "image", "inspect", lockdownImage).Run() != nil {
		return godog.ErrSkip
	}
	return nil
}
