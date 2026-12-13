//go:build !windows

package generic_test

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/swordsmanluke/cloche/internal/adapters/agents/generic"
	"github.com/swordsmanluke/cloche/internal/domain"
)

func executeAndCancel(t *testing.T, run, dir string, ready func()) (domain.StepResult, error, time.Duration) {
	t.Helper()
	step := &domain.Step{
		Name:    "cancel",
		Type:    domain.StepTypeScript,
		Results: []string{"success", "fail"},
		Config:  map[string]string{"run": run},
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	type out struct {
		sr  domain.StepResult
		err error
	}
	ch := make(chan out, 1)
	start := time.Now()
	go func() {
		sr, err := generic.New().Execute(ctx, step, dir)
		ch <- out{sr, err}
	}()
	ready()
	cancel()
	select {
	case o := <-ch:
		return o.sr, o.err, time.Since(start)
	case <-time.After(10 * time.Second):
		t.Fatal("Execute did not return after cancel")
		return domain.StepResult{}, nil, 0
	}
}

func TestGenericAdapter_CancelReturnsPromptly(t *testing.T) {
	sr, err, elapsed := executeAndCancel(t, "sh -c 'sleep 30'", t.TempDir(), func() { time.Sleep(300 * time.Millisecond) })
	assert.Less(t, elapsed, 5*time.Second)
	assert.True(t, err != nil || sr.Result != "success", "cancelled step must not succeed")
}

func TestGenericAdapter_CancelKillsBackgroundChild(t *testing.T) {
	// The delay makes the shell slow to write the pid file, proving the test
	// waits for it rather than cancelling after a fixed sleep.
	for _, tc := range []struct {
		name  string
		delay string
	}{
		{"no delay", ""},
		{"delay 1s", "sleep 1; "},
	} {
		t.Run(tc.name, func(t *testing.T) {
			testCancelKillsBackgroundChild(t, tc.delay)
		})
	}
}

func testCancelKillsBackgroundChild(t *testing.T, delay string) {
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "child.pid")
	run := "sleep 30 & " + delay + "echo $! > " + pidFile + "; wait"
	_, _, elapsed := executeAndCancel(t, run, dir, func() {
		require.Eventually(t, func() bool {
			b, err := os.ReadFile(pidFile)
			if err != nil {
				return false
			}
			_, err = strconv.Atoi(strings.TrimSpace(string(b)))
			return err == nil
		}, 10*time.Second, 20*time.Millisecond, "pid file was never written")
	})
	assert.Less(t, elapsed, 5*time.Second)

	data, err := os.ReadFile(pidFile)
	require.NoError(t, err)
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	require.NoError(t, err)
	t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGKILL) })

	require.Eventually(t, func() bool {
		if syscall.Kill(pid, 0) != nil {
			return true
		}
		stat, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
		if err != nil {
			return true
		}
		i := strings.LastIndex(string(stat), ") ")
		return i >= 0 && strings.HasPrefix(string(stat)[i+2:], "Z")
	}, 3*time.Second, 50*time.Millisecond, "background child still running")
}

// Cancelling the context after Execute returned is harmless: the earlier
// successful result stands.
func TestGenericAdapter_CancelAfterStepExitedIsHarmless(t *testing.T) {
	step := &domain.Step{
		Name:    "done",
		Type:    domain.StepTypeScript,
		Results: []string{"success", "fail"},
		Config:  map[string]string{"run": "true"},
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sr, err := generic.New().Execute(ctx, step, t.TempDir())
	require.NoError(t, err)
	assert.Equal(t, "success", sr.Result)
	cancel()
	assert.Equal(t, "success", sr.Result)
}
