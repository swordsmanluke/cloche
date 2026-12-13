package grpc

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/swordsmanluke/cloche/internal/adapters/sqlite"
	"github.com/swordsmanluke/cloche/internal/attention"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/signal"
)

func TestRepeatFailureSignal(t *testing.T) {
	st := attention.FailureStreak{Count: 3, LatestRunID: "run-9", FailedStep: "test", Error: "boom"}

	sig, ok := repeatFailureSignal("T-1", st, 3)
	require.True(t, ok)
	assert.Equal(t, "T-1:test", sig.Key)
	assert.Equal(t, signal.SeverityHigh, sig.Severity)
	assert.Contains(t, sig.Title, "T-1")
	assert.Contains(t, sig.Title, "keeps failing")
	assert.Contains(t, sig.Evidence, "run-9")
	assert.NoError(t, sig.Validate())

	// Below the threshold a failure is not a signal; past it, it already signalled.
	st.Count = 2
	_, ok = repeatFailureSignal("T-1", st, 3)
	assert.False(t, ok)
	st.Count = 4
	_, ok = repeatFailureSignal("T-1", st, 3)
	assert.False(t, ok)

	// Unknown step still yields a valid, stable key.
	sig, ok = repeatFailureSignal("T-1", attention.FailureStreak{Count: 3}, 3)
	require.True(t, ok)
	assert.Equal(t, "T-1:unknown", sig.Key)
	assert.NoError(t, sig.Validate())
}

type fakeSubmitter struct{ got []signal.Signal }

func (f *fakeSubmitter) Submit(_ context.Context, _ string, s signal.Signal) (signal.Result, error) {
	f.got = append(f.got, s)
	return signal.Result{}, nil
}

func TestSignalRepeatFailure_NoSubmitterIsNoop(t *testing.T) {
	s := &ClocheServer{}
	s.signalRepeatFailure("/p", "T-1") // must not panic
	f := &fakeSubmitter{}
	s.SetSignalSubmitter(f)
	assert.Empty(t, f.got)
}

// Three failed attempts file a "find out why" task, but not when the failing
// task is itself one: the chain would never end.
func TestSignalRepeatFailure_DoesNotChain(t *testing.T) {
	for title, want := range map[string]int{"Add a flag": 1, repeatFailureTitlePrefix + "T-0 keeps failing at step test": 0} {
		store, err := sqlite.NewStore(":memory:")
		require.NoError(t, err)
		defer store.Close()
		ctx := context.Background()
		for _, id := range []string{"a", "b", "c"} {
			run := domain.NewRun("main:"+id, "main")
			run.ProjectDir, run.IsHost, run.TaskID, run.AttemptID, run.TaskTitle = "/p", true, "T-1", id, title
			require.NoError(t, store.CreateRun(ctx, run))
			run.Fail("boom")
			require.NoError(t, store.UpdateRun(ctx, run))
		}
		s := NewClocheServer(store, nil)
		f := &fakeSubmitter{}
		s.SetSignalSubmitter(f)
		s.signalRepeatFailure("/p", "T-1")
		assert.Len(t, f.got, want, title)
	}
}

// The step comes from the run's captures: run listings carry no step
// executions. Captures of a descendant run of the failed attempt count, and a
// run with none still signals, as "unknown".
func TestSignalRepeatFailure_NamesTheStepFromCaptures(t *testing.T) {
	cases := []struct {
		name                string
		hostStep, childStep string
		wantStep            string
	}{
		{"host run captures", "test", "", "test"},
		{"only the child run's captures", "", "build", "build"},
		{"no captures", "", "", "unknown"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			require.NoError(t, os.MkdirAll(filepath.Join(dir, ".cloche"), 0o755))
			require.NoError(t, os.WriteFile(filepath.Join(dir, ".cloche", "config.toml"), []byte("[attention]\nrepeat_failure_threshold = 2\n"), 0o644))
			store, err := sqlite.NewStore(":memory:")
			require.NoError(t, err)
			defer store.Close()
			ctx := context.Background()
			captureFail := func(runID, step string) {
				now := time.Now()
				require.NoError(t, store.SaveCapture(ctx, runID, &domain.StepExecution{StepName: step, StartedAt: now}))
				require.NoError(t, store.SaveCapture(ctx, runID, &domain.StepExecution{StepName: step, Result: "fail", StartedAt: now, CompletedAt: now}))
			}
			base := time.Now().Add(-time.Hour)
			for i := 0; i < 2; i++ {
				hostID, attempt := fmt.Sprintf("host-%d", i), fmt.Sprintf("att-%d", i)
				host := domain.NewRun(hostID, "main")
				host.ProjectDir, host.IsHost, host.TaskID, host.AttemptID = dir, true, "T-1", attempt
				require.NoError(t, store.CreateRun(ctx, host))
				host.StartedAt = base.Add(time.Duration(i) * time.Minute)
				host.Fail("boom")
				require.NoError(t, store.UpdateRun(ctx, host))
				child := domain.NewRun(fmt.Sprintf("child-%d", i), "develop")
				child.ProjectDir, child.TaskID, child.AttemptID, child.ParentRunID = dir, "T-1", attempt, hostID
				require.NoError(t, store.CreateRun(ctx, child))
				child.Fail("boom")
				require.NoError(t, store.UpdateRun(ctx, child))
				if c.hostStep != "" {
					captureFail(hostID, c.hostStep)
				}
				if c.childStep != "" {
					captureFail(child.ID, c.childStep)
				}
			}

			s := NewClocheServerWithCaptures(store, store, nil, "")
			f := &fakeSubmitter{}
			s.SetSignalSubmitter(f)
			s.signalRepeatFailure(dir, "T-1")

			require.Len(t, f.got, 1)
			assert.Equal(t, "T-1:"+c.wantStep, f.got[0].Key)
			assert.True(t, strings.HasSuffix(f.got[0].Title, "at step "+c.wantStep), f.got[0].Title)
			if c.wantStep != "unknown" {
				for _, field := range []string{f.got[0].Key, f.got[0].Title, f.got[0].Evidence} {
					assert.NotContains(t, field, "unknown")
				}
			}
		})
	}
}
