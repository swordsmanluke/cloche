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
	"time"

	"github.com/cucumber/godog"
	"github.com/swordsmanluke/cloche/internal/adapters/agents/generic"
	"github.com/swordsmanluke/cloche/internal/domain"
)

func init() { registerScenarios(initCancelTestDeflakeScenarios) }

const cancelTestPkg = "./internal/adapters/agents/generic/"
const cancelTestFile = "internal/adapters/agents/generic/generic_cancel_test.go"

func initCancelTestDeflakeScenarios(ctx *godog.ScenarioContext) {
	var (
		slow    bool
		lastOut string
		lastErr error
		source  string
		body    string
		dir     string
		pidFile string
		cancel  context.CancelFunc
		done    chan struct{}
	)

	repoRoot := func() (string, error) {
		out, err := exec.Command("git", "rev-parse", "--show-toplevel").Output()
		return strings.TrimSpace(string(out)), err
	}
	runTest := func(count int) error {
		root, err := repoRoot()
		if err != nil {
			return err
		}
		cmd := exec.Command("go", "test", "-count="+strconv.Itoa(count), "-run", "CancelKillsBackgroundChild", cancelTestPkg)
		cmd.Dir = root
		cmd.Env = os.Environ()
		if slow {
			cmd.Env = append(cmd.Env, "CLOCHE_TEST_PIDFILE_DELAY=1")
		}
		var buf bytes.Buffer
		cmd.Stdout, cmd.Stderr = &buf, &buf
		lastErr = cmd.Run()
		lastOut = buf.String()
		return nil
	}
	passed := func() error {
		if lastErr != nil {
			return fmt.Errorf("test failed: %v\n%s", lastErr, lastOut)
		}
		if !strings.Contains(lastOut, "ok") {
			return fmt.Errorf("no ok line in output:\n%s", lastOut)
		}
		return nil
	}

	ctx.Step(`^the maintainer runs the CancelKillsBackgroundChild test 20 times$`, func() error { return runTest(20) })
	ctx.Step(`^every run passes$`, passed)

	ctx.Step(`^the shell is slow to write the pid file$`, func() error { slow = true; return nil })
	ctx.Step(`^the maintainer runs the CancelKillsBackgroundChild test$`, func() error { return runTest(1) })
	ctx.Step(`^the test still passes because it waited for the pid file before cancelling$`, passed)

	ctx.Step(`^the maintainer reads the CancelKillsBackgroundChild test source$`, func() error {
		root, err := repoRoot()
		if err != nil {
			return err
		}
		b, err := os.ReadFile(filepath.Join(root, cancelTestFile))
		if err != nil {
			return err
		}
		source = string(b)
		i := strings.Index(source, "func TestGenericAdapter_CancelKillsBackgroundChild")
		if i < 0 {
			return fmt.Errorf("test function not found")
		}
		body = source[i:]
		return nil
	})
	ctx.Step(`^it polls for the pid file with require\.Eventually before cancelling$`, func() error {
		e := strings.Index(body, "require.Eventually")
		c := strings.Index(body, "executeAndCancel(")
		if e < 0 || c < 0 {
			return fmt.Errorf("test body lacks require.Eventually or executeAndCancel")
		}
		// The wait is the ready hook passed to executeAndCancel, which runs
		// right before cancel().
		if e < c {
			return fmt.Errorf("require.Eventually appears before the run is started")
		}
		if !strings.Contains(source, "ready()\n\tcancel()") {
			return fmt.Errorf("helper does not run the ready hook immediately before cancel()")
		}
		if !strings.Contains(body[e:], "child.pid") && !strings.Contains(body[e:], "pidFile") {
			return fmt.Errorf("Eventually does not look at the pid file")
		}
		return nil
	})
	ctx.Step(`^it no longer cancels after a fixed 500ms delay$`, func() error {
		if strings.Contains(source, "500*time.Millisecond") || strings.Contains(source, "500 * time.Millisecond") {
			return fmt.Errorf("fixed 500ms delay still present")
		}
		return nil
	})

	ctx.Step(`^the pid file has been written$`, func() error {
		var err error
		dir, err = os.MkdirTemp("", "cancel-deflake")
		if err != nil {
			return err
		}
		pidFile = filepath.Join(dir, "child.pid")
		step := &domain.Step{
			Name: "cancel", Type: domain.StepTypeScript, Results: []string{"success", "fail"},
			Config: map[string]string{"run": "sleep 30 & echo $! > " + pidFile + "; wait"},
		}
		var cctx context.Context
		cctx, cancel = context.WithCancel(context.Background())
		done = make(chan struct{})
		go func() {
			defer close(done)
			// The result of a cancelled step is irrelevant; the scenario checks the child process.
			_, _ = generic.New().Execute(cctx, step, dir)
		}()
		deadline := time.Now().Add(10 * time.Second)
		for time.Now().Before(deadline) {
			if b, err := os.ReadFile(pidFile); err == nil {
				if _, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil {
					return nil
				}
			}
			time.Sleep(20 * time.Millisecond)
		}
		cancel()
		return fmt.Errorf("pid file never written")
	})
	ctx.Step(`^the step is cancelled$`, func() error {
		cancel()
		select {
		case <-done:
			return nil
		case <-time.After(10 * time.Second):
			return fmt.Errorf("Execute did not return after cancel")
		}
	})
	ctx.Step(`^the background child process is no longer running$`, func() error {
		defer os.RemoveAll(dir)
		b, err := os.ReadFile(pidFile)
		if err != nil {
			return err
		}
		pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
		if err != nil {
			return err
		}
		defer killPID(pid)
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			if !pidExists(pid) {
				return nil
			}
			stat, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
			if err != nil {
				return nil
			}
			if i := strings.LastIndex(string(stat), ") "); i >= 0 && strings.HasPrefix(string(stat)[i+2:], "Z") {
				return nil
			}
			time.Sleep(50 * time.Millisecond)
		}
		return fmt.Errorf("background child %d still running", pid)
	})
}
