//go:build !windows

package features_test

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/cucumber/godog"
	"golang.org/x/sys/unix"
)

func init() { registerScenarios(initImportPromptsScenarios) }

// promptRule answers one interactive prompt of the cloche binary once its
// marker text appears in the terminal output.
type promptRule struct {
	marker, answer string
	fired          bool
}

// importWorld is one scenario's project, fake home, PATH of stub agents and
// the terminal session the cloche binary runs in.
type importWorld struct {
	tmp, proj, home, stubDir, binDir string
	files                            map[string]string
	homeFiles                        map[string]string
	stubAgent                        string // path of the agent for init-workflow --agent
	stubName                         string
	env                              []string
	rules                            []*promptRule

	output   string
	exitErr  error
	started  time.Time
	elapsed  time.Duration
	ran      bool
	async    *ptySession
	clockCut bool
	lastArgs []string
}

// ptySession is a cloche process attached to a real pseudo terminal.
type ptySession struct {
	cmd    *exec.Cmd
	master *os.File
	mu     sync.Mutex
	buf    bytes.Buffer
	done   chan struct{}
	stop   chan struct{}
	exited chan error
}

func (s *ptySession) output() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.String()
}

func startPty(bin string, args, env []string, dir string, rules []*promptRule) (*ptySession, error) {
	master, err := os.OpenFile("/dev/ptmx", os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		return nil, err
	}
	if err := unix.IoctlSetPointerInt(int(master.Fd()), unix.TIOCSPTLCK, 0); err != nil {
		return nil, err
	}
	n, err := unix.IoctlGetInt(int(master.Fd()), unix.TIOCGPTN)
	if err != nil {
		return nil, err
	}
	slave, err := os.OpenFile("/dev/pts/"+strconv.Itoa(n), os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(bin, args...)
	// daemon-addr:ok env is startPty's parameter; callers pass w.env, built with withDaemonAddr at setup.
	cmd.Dir, cmd.Env = dir, env
	cmd.Stdin, cmd.Stdout, cmd.Stderr = slave, slave, slave
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true, Ctty: 0}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	slave.Close()
	s := &ptySession{cmd: cmd, master: master, done: make(chan struct{}), stop: make(chan struct{}), exited: make(chan error, 1)}
	go func() {
		defer close(s.done)
		b := make([]byte, 4096)
		for {
			n, err := master.Read(b)
			if n > 0 {
				s.mu.Lock()
				s.buf.Write(b[:n])
				s.mu.Unlock()
			}
			if err != nil {
				return
			}
		}
	}()
	go func() { s.exited <- cmd.Wait() }()
	go func() {
		for {
			select {
			case <-s.stop:
				return
			case <-time.After(30 * time.Millisecond):
			}
			out := s.output()
			for _, r := range rules {
				if !r.fired && strings.Contains(out, r.marker) {
					r.fired = true
					master.Write([]byte(r.answer + "\n"))
				}
			}
		}
	}()
	return s, nil
}

// wait blocks until the process exits and the terminal is drained.
func (s *ptySession) wait(limit time.Duration) (string, error) {
	var err error
	select {
	case err = <-s.exited:
	case <-time.After(limit):
		s.cmd.Process.Kill()
		err = fmt.Errorf("cloche did not exit within %s", limit)
	}
	select {
	case <-s.done:
	case <-time.After(2 * time.Second):
	}
	close(s.stop)
	s.master.Close()
	return s.output(), err
}

func (w *importWorld) git(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@t"}, args...)...)
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

func (w *importWorld) setup() error {
	var err error
	if w.tmp, err = os.MkdirTemp("", "init-import-"); err != nil {
		return err
	}
	w.proj = filepath.Join(w.tmp, "proj")
	w.home = filepath.Join(w.tmp, "home")
	w.stubDir = filepath.Join(w.tmp, "stubs")
	w.binDir = filepath.Join(w.tmp, "bin")
	for _, d := range []string{w.proj, w.home, w.stubDir, w.binDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return err
		}
	}
	// A minimal PATH: only the tools init needs, so agents that happen to be
	// installed on the machine never leak into a scenario.
	for _, tool := range []string{"git", "sh", "bash", "env", "sleep", "cp", "mkdir", "cat", "rm", "grep", "printf", "echo", "true", "dirname", "ssh-keygen"} {
		if p, err := exec.LookPath(tool); err == nil {
			os.Symlink(p, filepath.Join(w.binDir, tool))
		}
	}
	w.files = map[string]string{}
	w.homeFiles = map[string]string{}
	w.env = withDaemonAddr([]string{"PATH=" + w.binDir, "HOME=" + w.home, "TERM=xterm", "GIT_CONFIG_NOSYSTEM=1", "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t"})
	w.rules = []*promptRule{
		{marker: "Build the initial workflow from them", answer: "y"},
		{marker: "Which agent should build the workflow?", answer: "1"},
		{marker: "Also look in your home directory", answer: "n"},
		{marker: "Configure a project-specific git push key", answer: "n"},
	}
	return nil
}

func (w *importWorld) answer(marker, answer string) {
	for _, r := range w.rules {
		if r.marker == marker {
			r.answer = answer
		}
	}
}

func (w *importWorld) cleanup() {
	if w.async != nil {
		w.async.cmd.Process.Kill()
	}
	if w.tmp != "" {
		os.RemoveAll(w.tmp)
	}
}

// writeProject (re)creates the project directory as a git repository holding w.files.
func (w *importWorld) writeProject(dir string) error {
	os.RemoveAll(dir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	if out, err := w.git(dir, "init", "-q", "-b", "main"); err != nil {
		return fmt.Errorf("git init: %v\n%s", err, out)
	}
	w.files["README.md"] = "# project\n"
	for rel, content := range w.files {
		full := filepath.Join(dir, rel)
		os.MkdirAll(filepath.Dir(full), 0o755)
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			return err
		}
	}
	if out, err := w.git(dir, "add", "-A"); err != nil {
		return fmt.Errorf("git add: %v\n%s", err, out)
	}
	if out, err := w.git(dir, "commit", "-q", "-m", "initial"); err != nil {
		return fmt.Errorf("git commit: %v\n%s", err, out)
	}
	for rel, content := range w.homeFiles {
		full := filepath.Join(w.home, rel)
		os.MkdirAll(filepath.Dir(full), 0o755)
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			return err
		}
	}
	return nil
}

func (w *importWorld) projectWith(paths ...string) error {
	for _, p := range paths {
		w.files[p] = "existing agent material in " + p + "\n"
	}
	return w.writeProject(w.proj)
}

// stub installs a fake agent. Every stub records its invocations and its
// stdin prompt under stubs/<name>.calls and stubs/<name>.prompt, then runs body.
func (w *importWorld) stub(dir, name, body string) (string, error) {
	script := fmt.Sprintf("#!/bin/sh\necho \"$0 $*\" >> %s/%s.calls\ncat > %s/%s.prompt\n%s\n",
		w.stubDir, name, w.stubDir, name, body)
	path := filepath.Join(dir, name)
	return path, os.WriteFile(path, []byte(script), 0o755)
}

func (w *importWorld) onPath(name, body string) error {
	p, err := w.stub(w.binDir, name, body)
	if err == nil {
		w.stubAgent, w.stubName = p, name
	}
	return err
}

const stubValidWorkflow = `mkdir -p .cloche/prompts/claude_commands
cp .claude/commands/review.md .cloche/prompts/claude_commands/review.md
if [ -d .claude/skills/lint ]; then
  mkdir -p .cloche/prompts/claude_skills
  cp -r .claude/skills/lint .cloche/prompts/claude_skills/lint
fi
cat > .cloche/develop.cloche <<'WF'
workflow develop {
  step review {
    prompt  = file(".cloche/prompts/claude_commands/review.md")
    results = [success, fail]
  }

  step commit {
    run     = "git add -A && git commit -m \"implement task changes\" || true"
    results = [success, fail]
  }

  step test {
    run     = "echo ok"
    results = [success, fail]
  }

  review:success -> commit
  review:fail    -> abort
  commit:success -> test
  commit:fail    -> abort
  test:success   -> done
  test:fail      -> abort
}
WF
`

func (w *importWorld) runCloche(args []string, tty bool, extraEnv ...string) error {
	bin, err := questionsBinary()
	if err != nil {
		return err
	}
	w.lastArgs = args
	env := append(append([]string{}, w.env...), extraEnv...)
	w.started = time.Now()
	if !tty {
		cmd := exec.Command(bin, args...)
		// daemon-addr:ok w.env is built with withDaemonAddr in the world setup.
		cmd.Dir, cmd.Env = w.proj, env
		out, err := cmd.CombinedOutput()
		w.output, w.exitErr, w.ran = string(out), err, true
		w.elapsed = time.Since(w.started)
		return nil
	}
	s, err := startPty(bin, args, env, w.proj, w.rules)
	if err != nil {
		return err
	}
	if w.clockCut {
		w.async = s
		return nil
	}
	w.output, w.exitErr = s.wait(90 * time.Second)
	w.ran = true
	w.elapsed = time.Since(w.started)
	return nil
}

func (w *importWorld) calls(name string) string {
	b, _ := os.ReadFile(filepath.Join(w.stubDir, name+".calls"))
	return string(b)
}

func (w *importWorld) prompt(name string) string {
	b, _ := os.ReadFile(filepath.Join(w.stubDir, name+".prompt"))
	return string(b)
}

func (w *importWorld) read(rel string) (string, error) {
	b, err := os.ReadFile(filepath.Join(w.proj, rel))
	return string(b), err
}

func (w *importWorld) outputHas(substrs ...string) error {
	for _, s := range substrs {
		if !strings.Contains(w.output, s) {
			return fmt.Errorf("output does not contain %q:\n%s", s, w.output)
		}
	}
	return nil
}

func (w *importWorld) outputLacks(substrs ...string) error {
	for _, s := range substrs {
		if strings.Contains(w.output, s) {
			return fmt.Errorf("output unexpectedly contains %q:\n%s", s, w.output)
		}
	}
	return nil
}

func (w *importWorld) exists(rel string) bool {
	_, err := os.Stat(filepath.Join(w.proj, rel))
	return err == nil
}

func (w *importWorld) commitCount() int {
	out, _ := w.git(w.proj, "rev-list", "--count", "HEAD")
	n, _ := strconv.Atoi(out)
	return n
}

func (w *importWorld) clochePathsTracked() bool {
	out, _ := w.git(w.proj, "ls-files", ".cloche")
	return out != ""
}

func initImportPromptsScenarios(ctx *godog.ScenarioContext) {
	w := &importWorld{}
	ctx.Before(func(c context.Context, sc *godog.Scenario) (context.Context, error) {
		*w = importWorld{}
		return c, w.setup()
	})
	ctx.After(func(c context.Context, sc *godog.Scenario, err error) (context.Context, error) {
		w.cleanup()
		return c, nil
	})

	ctx.Step(`^a project directory with a git repository containing "\.claude/commands/review\.md" and "\.claude/skills/lint/SKILL\.md"$`, func() error {
		return w.projectWith(".claude/commands/review.md", ".claude/skills/lint/SKILL.md")
	})
	ctx.Step(`^a stub agent that copies the review command and the lint skill and writes a valid workflow using them$`, func() error {
		return w.onPath("claude", stubValidWorkflow)
	})
	ctx.Step(`^the user runs "cloche init \-\-new" in a terminal and picks the stub agent$`, func() error {
		w.answer("Which agent should build the workflow?", "1")
		return w.runCloche([]string{"init", "--new", "--no-llm"}, true, w.timeoutEnv()...)
	})
	ctx.Step(`^"\.cloche/prompts/claude_commands/" contains "review\.md"$`, func() error {
		if !w.exists(".cloche/prompts/claude_commands/review.md") {
			return fmt.Errorf("review.md not copied; output:\n%s", w.output)
		}
		return nil
	})
	ctx.Step(`^"\.cloche/prompts/claude_skills/lint/" contains "SKILL\.md"$`, func() error {
		if !w.exists(".cloche/prompts/claude_skills/lint/SKILL.md") {
			return fmt.Errorf("lint skill not copied; output:\n%s", w.output)
		}
		return nil
	})
	ctx.Step(`^the generated workflow parses successfully$`, func() error {
		wf, err := w.read(".cloche/develop.cloche")
		if err != nil {
			return err
		}
		if !strings.Contains(wf, "claude_commands/review.md") {
			return fmt.Errorf("workflow does not use the copied review command:\n%s", wf)
		}
		bin, err := questionsBinary()
		if err != nil {
			return err
		}
		cmd := exec.Command(bin, "validate")
		// daemon-addr:ok w.env is built with withDaemonAddr in the world setup.
		cmd.Dir, cmd.Env = w.proj, w.env
		if out, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("cloche validate failed: %v\n%s", err, out)
		}
		return nil
	})
	ctx.Step(`^the scaffold files are left uncommitted$`, func() error {
		if w.clochePathsTracked() {
			return fmt.Errorf("files under .cloche are committed")
		}
		out, _ := w.git(w.proj, "status", "--porcelain", ".cloche")
		if !strings.Contains(out, ".cloche") {
			return fmt.Errorf("no uncommitted .cloche files in git status:\n%s", out)
		}
		return nil
	})
	ctx.Step(`^init makes no scaffold commit$`, func() error {
		if n := w.commitCount(); n != 1 {
			log, _ := w.git(w.proj, "log", "--format=%s")
			return fmt.Errorf("expected only the initial commit, got %d:\n%s", n, log)
		}
		return nil
	})
	ctx.Step(`^the output tells the user to review with git and commit because containers only see committed files$`, func() error {
		return w.outputHas("Review them with 'git status'", "commit them", "containers only see committed files")
	})
	ctx.Step(`^a stub agent that writes a workflow the parser rejects$`, func() error {
		return w.onPath("claude", `printf 'workflow develop {\n  step broken {\n' > .cloche/develop.cloche
mkdir -p .cloche/prompts/claude_commands && cp .claude/commands/review.md .cloche/prompts/claude_commands/
echo AGENT-CLOBBER >> .cloche/prompts/implement.md`)
	})
}

func (w *importWorld) timeoutEnv() []string {
	if w.clockCut {
		return []string{"CLOCHE_INIT_AGENT_TIMEOUT=3s"}
	}
	return nil
}

func (w *importWorld) scaffoldWritten() error {
	for _, rel := range []string{".cloche/develop.cloche", ".cloche/host.cloche", ".cloche/prompts/implement.md", ".cloche/Dockerfile"} {
		if !w.exists(rel) {
			return fmt.Errorf("%s missing; output:\n%s", rel, w.output)
		}
	}
	return nil
}
