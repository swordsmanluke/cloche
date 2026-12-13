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
	w.env = []string{"PATH=" + w.binDir, "HOME=" + w.home, "TERM=xterm", "GIT_CONFIG_NOSYSTEM=1", "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t"}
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

// stubFollowsPrompt copies home skills only when the prompt names them, like a
// real agent that was told where to look.
const stubFollowsPrompt = `if grep -q '~/.claude/skills' ` + "%s/%s.prompt" + `; then
  mkdir -p .cloche/prompts/claude_skills
  cp -r "$HOME"/.claude/skills/* .cloche/prompts/claude_skills/ 2>/dev/null
fi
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

	ctx.Step(`^a project directory with a git repository containing "\.claude/commands/review\.md" and "AGENTS\.md"$`, func() error {
		return w.projectWith(".claude/commands/review.md", "AGENTS.md")
	})
	ctx.Step(`^a stub agent named "claude" and a stub agent named "codex" are on PATH$`, func() error {
		if err := w.onPath("claude", "true"); err != nil {
			return err
		}
		return w.onPath("codex", "true")
	})
	ctx.Step(`^the user runs "cloche init \-\-new" in a terminal and accepts the workflow offer$`, func() error {
		w.answer("Build the initial workflow from them", "y")
		return w.runCloche([]string{"init", "--new", "--no-llm"}, true)
	})
	ctx.Step(`^init offers to build the initial workflow from the existing agent material$`, func() error {
		return w.outputHas("Found existing agent prompts, skills or commands", "Build the initial workflow from them with an agent? [Y/n]")
	})
	ctx.Step(`^init prompts for which agent to use listing "claude" and "codex"$`, func() error {
		return w.outputHas("Which agent should build the workflow?", "1) claude", "2) codex")
	})
	ctx.Step(`^init does not list agents that are not on PATH$`, func() error {
		return w.outputLacks("opencode")
	})
	ctx.Step(`^a stub agent named "claude" is on PATH that records its prompt and takes a moment to finish$`, func() error {
		return w.onPath("claude", "sleep 2")
	})
	ctx.Step(`^the user runs "cloche init \-\-new" in a terminal and picks "claude"$`, func() error {
		w.answer("Which agent should build the workflow?", "claude")
		return w.runCloche([]string{"init", "--new", "--no-llm"}, true)
	})
	ctx.Step(`^the stub agent prompt lists "AGENTS\.md", "CLAUDE\.md", "\.claude/skills/", "\.claude/commands/", "\.claude/agents/", "\.codex/prompts/", "\.agents/skills/", "\.cursor/rules/" and "\.cursorrules"$`, func() error {
		p := w.prompt("claude")
		if p == "" {
			return fmt.Errorf("stub agent never received a prompt; output:\n%s", w.output)
		}
		for _, s := range []string{"AGENTS.md", "CLAUDE.md", ".claude/skills/", ".claude/commands/", ".claude/agents/", ".codex/prompts/", ".agents/skills/", ".cursor/rules/", ".cursorrules"} {
			if !strings.Contains(p, s) {
				return fmt.Errorf("prompt does not list %q:\n%s", s, p)
			}
		}
		return nil
	})
	ctx.Step(`^the stub agent prompt does not mention GitHub Copilot paths$`, func() error {
		p := strings.ToLower(w.prompt("claude"))
		if p == "" {
			return fmt.Errorf("stub agent never received a prompt")
		}
		for _, s := range []string{"copilot", ".github/"} {
			if strings.Contains(p, s) {
				return fmt.Errorf("prompt mentions %q", s)
			}
		}
		return nil
	})
	ctx.Step(`^a progress indicator is displayed while the agent session runs$`, func() error {
		// The bar is redrawn in place with carriage returns; the first frame
		// shows the 10 minute limit.
		return w.outputHas("\r[", "/ 10:00 building workflow")
	})
	ctx.Step(`^a project directory with a git repository containing no agent prompts, skills or commands$`, func() error {
		return w.projectWith()
	})
	ctx.Step(`^a stub agent named "claude" is on PATH$`, func() error { return w.onPath("claude", "true") })
	ctx.Step(`^the user runs "cloche init \-\-new" in a terminal$`, func() error {
		return w.runCloche([]string{"init", "--new", "--no-llm"}, true)
	})
	ctx.Step(`^init does not offer to build a workflow$`, func() error {
		if err := w.outputLacks("Build the initial workflow", "Which agent"); err != nil {
			return err
		}
		if w.calls("claude") != "" {
			return fmt.Errorf("stub agent was invoked: %s", w.calls("claude"))
		}
		return nil
	})
	ctx.Step(`^the standard scaffold is written and committed$`, func() error {
		if err := w.scaffoldWritten(); err != nil {
			return err
		}
		if !w.clochePathsTracked() {
			return fmt.Errorf("scaffold is not committed; output:\n%s", w.output)
		}
		log, _ := w.git(w.proj, "log", "--format=%s")
		if !strings.Contains(log, "Add cloche scaffold") {
			return fmt.Errorf("no scaffold commit in log:\n%s", log)
		}
		return nil
	})
	ctx.Step(`^a project directory with a git repository containing "\.claude/commands/review\.md"$`, func() error {
		return w.projectWith(".claude/commands/review.md")
	})
	ctx.Step(`^a stub agent named "claude" is on PATH that records its invocations$`, func() error { return w.onPath("claude", "true") })
	ctx.Step(`^the user runs "cloche init \-\-new \-\-non\-interactive"$`, func() error {
		return w.runCloche([]string{"init", "--new", "--non-interactive", "--no-llm"}, false)
	})
	ctx.Step(`^the stub agent was never invoked$`, func() error {
		if c := w.calls("claude"); c != "" {
			return fmt.Errorf("stub agent was invoked:\n%s", c)
		}
		return nil
	})
	ctx.Step(`^init does not ask which agent to use$`, func() error {
		return w.outputLacks("Which agent", "Build the initial workflow")
	})
	ctx.Step(`^the output names the command "cloche init\-workflow"$`, func() error {
		return w.outputHas("cloche init-workflow")
	})
	ctx.Step(`^the standard scaffold is written$`, func() error { return w.scaffoldWritten() })
	ctx.Step(`^the user runs "cloche init" in a terminal$`, func() error {
		return w.runCloche([]string{"init"}, true)
	})
	ctx.Step(`^the output hints at "cloche init\-workflow"$`, func() error {
		return w.outputHas("cloche init-workflow")
	})
	ctx.Step(`^no workflow files are generated$`, func() error {
		for _, rel := range []string{".cloche/develop.cloche", ".cloche/host.cloche", ".cloche/prompts/implement.md"} {
			if w.exists(rel) {
				return fmt.Errorf("%s was generated by plain init", rel)
			}
		}
		return nil
	})
	ctx.Step(`^the home directory contains "\.claude/skills/secret\-skill/SKILL\.md"$`, func() error {
		w.homeFiles[".claude/skills/secret-skill/SKILL.md"] = "SECRET-HOME-CONTENT\n"
		return w.writeProject(w.proj)
	})
	ctx.Step(`^a stub agent named "claude" is on PATH that records its prompt$`, func() error {
		return w.onPath("claude", fmt.Sprintf(stubFollowsPrompt, w.stubDir, "claude"))
	})
	ctx.Step(`^the user runs "cloche init \-\-new" in a terminal, picks "claude" and declines the home directory permission$`, func() error {
		w.answer("Which agent should build the workflow?", "claude")
		w.answer("Also look in your home directory", "n")
		return w.runCloche([]string{"init", "--new", "--no-llm"}, true)
	})
	ctx.Step(`^the stub agent prompt does not mention the home directory paths$`, func() error {
		p := w.prompt("claude")
		if p == "" {
			return fmt.Errorf("stub agent never received a prompt; output:\n%s", w.output)
		}
		for _, s := range []string{"~/", w.home, "secret-skill"} {
			if strings.Contains(p, s) {
				return fmt.Errorf("prompt mentions home path %q:\n%s", s, p)
			}
		}
		return nil
	})
	ctx.Step(`^nothing from the home directory is copied into "\.cloche/prompts/"$`, func() error {
		out, _ := exec.Command("grep", "-r", "-l", "-e", "SECRET-HOME-CONTENT", "-e", "my-home-content", filepath.Join(w.proj, ".cloche")).CombinedOutput()
		if strings.TrimSpace(string(out)) != "" {
			return fmt.Errorf("home content was copied:\n%s", out)
		}
		if w.exists(".cloche/prompts/claude_skills/secret-skill") {
			return fmt.Errorf("home skill was copied")
		}
		return nil
	})
	ctx.Step(`^the home directory contains "\.claude/skills/my\-skill/SKILL\.md"$`, func() error {
		w.homeFiles[".claude/skills/my-skill/SKILL.md"] = "my-home-content\n"
		return w.writeProject(w.proj)
	})
	ctx.Step(`^the user runs "cloche init \-\-new \-\-include\-home\-directory" in a terminal and picks "claude"$`, func() error {
		w.answer("Which agent should build the workflow?", "claude")
		return w.runCloche([]string{"init", "--new", "--no-llm", "--include-home-directory"}, true)
	})
	ctx.Step(`^the stub agent prompt lists "~/\.claude/skills" and "~/\.claude/commands"$`, func() error {
		if err := w.outputLacks("Also look in your home directory"); err != nil {
			return fmt.Errorf("flag should skip the home question: %w", err)
		}
		return w.promptListsHome()
	})
	ctx.Step(`^when the user runs "cloche init \-\-new" in a terminal and grants the separate home directory permission, the prompt also lists them$`, func() error {
		os.Remove(filepath.Join(w.stubDir, "claude.prompt"))
		if err := w.writeProject(w.proj); err != nil {
			return err
		}
		for _, r := range w.rules {
			r.fired = false
		}
		w.answer("Which agent should build the workflow?", "claude")
		w.answer("Also look in your home directory", "y")
		if err := w.runCloche([]string{"init", "--new", "--no-llm"}, true); err != nil {
			return err
		}
		if err := w.outputHas("Also look in your home directory"); err != nil {
			return err
		}
		return w.promptListsHome()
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
	ctx.Step(`^the project already has a user\-edited file under "\.cloche/"$`, func() error {
		w.files[".cloche/prompts/implement.md"] = "MY OWN IMPLEMENT PROMPT\n"
		return w.writeProject(w.proj)
	})
	ctx.Step(`^init warns that the generated workflow is invalid$`, func() error {
		return w.outputHas("the generated workflow is invalid")
	})
	ctx.Step(`^the invalid workflow is not kept$`, func() error {
		wf, _ := w.read(".cloche/develop.cloche")
		if strings.Contains(wf, "broken") {
			return fmt.Errorf("invalid workflow still in place:\n%s", wf)
		}
		if w.exists(".cloche/prompts/claude_commands/review.md") {
			return fmt.Errorf("files from the discarded run were kept")
		}
		return nil
	})
	ctx.Step(`^the standard scaffold workflow is in place$`, func() error {
		wf, err := w.read(".cloche/develop.cloche")
		if err != nil {
			return err
		}
		if !strings.Contains(wf, "step fix-tests") || !strings.Contains(wf, "implement:success") {
			return fmt.Errorf("develop.cloche is not the standard scaffold:\n%s", wf)
		}
		return nil
	})
	ctx.Step(`^the user\-edited file under "\.cloche/" is unchanged$`, func() error {
		got, err := w.read(".cloche/prompts/implement.md")
		if err != nil {
			return err
		}
		if got != "MY OWN IMPLEMENT PROMPT\n" {
			return fmt.Errorf("user file changed: %q", got)
		}
		return nil
	})
	ctx.Step(`^a stub agent that never exits$`, func() error {
		return w.onPath("claude", fmt.Sprintf("echo $$ > %s/never.pid\nprintf 'workflow develop {\\n' > .cloche/develop.cloche\nexec sleep 1000", w.stubDir))
	})
	ctx.Step(`^the agent session clock can be advanced$`, func() error {
		// The session limit is 10 minutes. The binary reads an override so the
		// scenario "advances" the clock to the limit in seconds.
		w.clockCut = true
		return nil
	})
	ctx.Step(`^10 minutes pass$`, func() error {
		if w.async == nil {
			return fmt.Errorf("init is not running")
		}
		select {
		case err := <-w.async.exited:
			return fmt.Errorf("init ended before the time limit (%v):\n%s", err, w.async.output())
		case <-time.After(1 * time.Second):
		}
		var err error
		w.output, err = w.async.wait(60 * time.Second)
		w.exitErr, w.ran = err, true
		w.async = nil
		return nil
	})
	ctx.Step(`^the stub agent process has been stopped$`, func() error {
		b, err := os.ReadFile(filepath.Join(w.stubDir, "never.pid"))
		if err != nil {
			return fmt.Errorf("stub agent never started: %v\n%s", err, w.output)
		}
		pid, _ := strconv.Atoi(strings.TrimSpace(string(b)))
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			if syscall.Kill(pid, 0) != nil {
				return nil
			}
			if st, _ := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid)); strings.Contains(string(st), ") Z") {
				return nil
			}
			time.Sleep(100 * time.Millisecond)
		}
		return fmt.Errorf("stub agent process %d is still running", pid)
	})
	ctx.Step(`^init warns that the agent timed out$`, func() error { return w.outputHas("the agent timed out") })
	ctx.Step(`^the standard scaffold is written and no existing "\.cloche/" file is overwritten$`, func() error {
		if err := w.scaffoldWritten(); err != nil {
			return err
		}
		wf, _ := w.read(".cloche/develop.cloche")
		if !strings.Contains(wf, "step fix-tests") {
			return fmt.Errorf("partial agent output kept:\n%s", wf)
		}
		return nil
	})
	ctx.Step(`^an initialized project containing "\.claude/commands/review\.md"$`, func() error {
		if err := w.projectWith(".claude/commands/review.md"); err != nil {
			return err
		}
		if err := w.runCloche([]string{"init", "--new", "--non-interactive", "--no-llm", "--no-commit"}, false); err != nil {
			return err
		}
		if w.exitErr != nil || !w.exists(".cloche/develop.cloche") {
			return fmt.Errorf("could not initialize project: %v\n%s", w.exitErr, w.output)
		}
		// init-workflow never overwrites an existing .cloche/ file, so the
		// workflow it is asked to generate must not exist yet.
		if err := os.Remove(filepath.Join(w.proj, ".cloche/develop.cloche")); err != nil {
			return err
		}
		return nil
	})
	ctx.Step(`^a stub agent that copies the review command and writes a valid workflow using it$`, func() error {
		p, err := w.stub(w.tmp, "agent-stub", stubValidWorkflow)
		w.stubAgent, w.stubName = p, "agent-stub"
		return err
	})
	ctx.Step(`^the user runs "cloche init\-workflow \-\-agent" with the stub agent command$`, func() error {
		return w.runCloche([]string{"init-workflow", "--agent", w.stubAgent, "--non-interactive"}, false)
	})
	ctx.Step(`^the generated files are left uncommitted$`, func() error {
		if w.exitErr != nil {
			return fmt.Errorf("init-workflow failed: %v\n%s", w.exitErr, w.output)
		}
		if w.clochePathsTracked() || w.commitCount() != 1 {
			return fmt.Errorf("init-workflow committed files")
		}
		return nil
	})
	ctx.Step(`^running "cloche init \-\-agent\-command true" is rejected as an unknown flag$`, func() error {
		if err := w.runCloche([]string{"init", "--agent-command", "true"}, false); err != nil {
			return err
		}
		if w.exitErr == nil {
			return fmt.Errorf("init accepted --agent-command")
		}
		return w.outputHas("unknown flag", "--agent-command")
	})
}

func (w *importWorld) timeoutEnv() []string {
	if w.clockCut {
		return []string{"CLOCHE_INIT_AGENT_TIMEOUT=3s"}
	}
	return nil
}

func (w *importWorld) promptListsHome() error {
	p := w.prompt("claude")
	if p == "" {
		return fmt.Errorf("stub agent never received a prompt; output:\n%s", w.output)
	}
	for _, s := range []string{"~/.claude/skills", "~/.claude/commands"} {
		if !strings.Contains(p, s) {
			return fmt.Errorf("prompt does not list %q:\n%s", s, p)
		}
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
