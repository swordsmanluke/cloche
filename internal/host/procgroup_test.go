//go:build !windows

package host

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/swordsmanluke/cloche/internal/domain"
)

// bgScript starts a long sleep in the background, records its pid and waits.
func bgScript(pidFile string) string {
	return "sleep 300 & echo $! > " + pidFile + "; wait"
}

// cancelOncePidFile runs fn with a cancellable context, cancels it once the
// pid file exists, requires fn to return promptly, and asserts the
// grandchild process is gone.
func cancelOncePidFile(t *testing.T, pidFile string, fn func(ctx context.Context)) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() { defer close(done); fn(ctx) }()

	var pid int
	require.Eventually(t, func() bool {
		b, err := os.ReadFile(pidFile)
		if err != nil {
			return false
		}
		p, err := strconv.Atoi(strings.TrimSpace(string(b)))
		pid = p
		return err == nil && p > 0
	}, 10*time.Second, 20*time.Millisecond)
	t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGKILL) })

	cancel()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("did not return after cancel")
	}
	require.Eventually(t, func() bool {
		return syscall.Kill(pid, 0) == syscall.ESRCH
	}, 5*time.Second, 50*time.Millisecond, "grandchild %d survived cancel", pid)
}

func TestExecuteScript_CancelKillsGrandchildren(t *testing.T) {
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "pid")
	e := &Executor{ProjectDir: dir, OutputDir: filepath.Join(dir, "out")}
	step := &domain.Step{Name: "s", Type: domain.StepTypeScript, Config: map[string]string{"run": bgScript(pidFile)}}
	cancelOncePidFile(t, pidFile, func(ctx context.Context) { _, _ = e.executeScript(ctx, step) })
}

func TestRunPollScript_CancelKillsGrandchildren(t *testing.T) {
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "pid")
	e := &Executor{ProjectDir: dir, OutputDir: filepath.Join(dir, "out")}
	step := &domain.Step{Name: "p", Type: domain.StepTypeScript, Config: map[string]string{"poll": bgScript(pidFile)}}
	cancelOncePidFile(t, pidFile, func(ctx context.Context) { _, _ = e.runPollScript(ctx, step) })
}

func TestListTasks_CancelKillsGrandchildren(t *testing.T) {
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "pid")
	a := &ScriptTaskAssigner{Command: bgScript(pidFile)}
	cancelOncePidFile(t, pidFile, func(ctx context.Context) { _, _ = a.ListTasks(ctx, dir) })
}
