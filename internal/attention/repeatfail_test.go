package attention

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/swordsmanluke/cloche/internal/domain"
)

func failedAttempt(id, task string, at time.Time, hostStep, childStep string) []*domain.Run {
	host := &domain.Run{ID: id, TaskID: task, IsHost: true, WorkflowName: "main", State: domain.RunStateFailed,
		StartedAt: at, ErrorMessage: "boom",
		StepExecutions: []*domain.StepExecution{{StepName: hostStep, Result: "fail"}}}
	runs := []*domain.Run{host}
	if childStep != "" {
		runs = append(runs, &domain.Run{ID: id + "-c", TaskID: task, ParentRunID: id, WorkflowName: "develop",
			State: domain.RunStateFailed, StartedAt: at,
			StepExecutions: []*domain.StepExecution{
				{StepName: "implement", Result: "success"}, {StepName: childStep, Result: "fail"}}})
	}
	return runs
}

func TestTaskFailureStreak(t *testing.T) {
	t0 := time.Now().Add(-time.Hour)
	var runs []*domain.Run
	runs = append(runs, failedAttempt("r1", "T-1", t0, "develop", "test")...)
	runs = append(runs, failedAttempt("r2", "T-1", t0.Add(time.Minute), "develop", "test")...)
	runs = append(runs, failedAttempt("r3", "T-1", t0.Add(2*time.Minute), "develop", "verify-changes")...)
	runs = append(runs, failedAttempt("o1", "T-2", t0, "develop", "")...)

	st := TaskFailureStreak(runs, "T-1")
	assert.Equal(t, 3, st.Count)
	assert.Equal(t, "r3", st.LatestRunID)
	assert.Equal(t, "verify-changes", st.FailedStep)
	assert.Equal(t, "boom", st.Error)

	// No child run: the host run's own failing step.
	st = TaskFailureStreak(runs, "T-2")
	assert.Equal(t, 1, st.Count)
	assert.Equal(t, "develop", st.FailedStep)

	// A success breaks the streak.
	ok := &domain.Run{ID: "r4", TaskID: "T-1", IsHost: true, WorkflowName: "main",
		State: domain.RunStateSucceeded, StartedAt: t0.Add(3 * time.Minute)}
	assert.Equal(t, 0, TaskFailureStreak(append(runs, ok), "T-1").Count)
}

func TestTaskFailureStreakNestedAndFallback(t *testing.T) {
	t0 := time.Now().Add(-time.Hour)
	// host -> develop (no failing step of its own) -> grandchild fails at publish.
	runs := failedAttempt("n1", "T-3", t0, "develop", "")
	runs = append(runs,
		&domain.Run{ID: "n1-c", TaskID: "T-3", ParentRunID: "n1", WorkflowName: "develop",
			State: domain.RunStateFailed, StartedAt: t0},
		&domain.Run{ID: "n1-g", TaskID: "T-3", ParentRunID: "n1-c", WorkflowName: "publish",
			State: domain.RunStateFailed, StartedAt: t0,
			StepExecutions: []*domain.StepExecution{{StepName: "build", Result: "success"}, {StepName: "publish", Result: "fail"}}})
	st := TaskFailureStreak(runs, "T-3")
	assert.Equal(t, 1, st.Count)
	assert.Equal(t, "publish", st.FailedStep)

	// No descendant records a failing step: fall back to the host's own step.
	runs = failedAttempt("n2", "T-4", t0, "develop", "")
	runs = append(runs, &domain.Run{ID: "n2-c", TaskID: "T-4", ParentRunID: "n2", WorkflowName: "develop",
		State: domain.RunStateFailed, StartedAt: t0})
	assert.Equal(t, "develop", TaskFailureStreak(runs, "T-4").FailedStep)

	// A succeeded child with no failing step is not blamed; the failed grandchild is.
	runs = failedAttempt("n4", "T-6", t0, "develop", "")
	runs = append(runs,
		&domain.Run{ID: "n4-c", TaskID: "T-6", ParentRunID: "n4", WorkflowName: "develop",
			State: domain.RunStateSucceeded, StartedAt: t0,
			StepExecutions: []*domain.StepExecution{{StepName: "build", Result: "success"}}},
		&domain.Run{ID: "n4-g", TaskID: "T-6", ParentRunID: "n4-c", WorkflowName: "test",
			State: domain.RunStateFailed, StartedAt: t0,
			StepExecutions: []*domain.StepExecution{{StepName: "test", Result: "fail"}}})
	assert.Equal(t, "test", TaskFailureStreak(runs, "T-6").FailedStep)

	// Nothing failing anywhere: empty.
	bare := &domain.Run{ID: "n3", TaskID: "T-5", IsHost: true, WorkflowName: "main", State: domain.RunStateFailed, StartedAt: t0}
	assert.Equal(t, "", TaskFailureStreak([]*domain.Run{bare}, "T-5").FailedStep)
}

func TestTailLines(t *testing.T) {
	cases := []struct {
		in   string
		n    int
		want string
	}{
		{"a\nb\nc\n", 2, "b\nc"},
		{"a\nb", 5, "a\nb"},
		{"a\nb", 0, ""},
		{"", 3, ""},
	}
	for _, c := range cases {
		if got := TailLines(c.in, c.n); got != c.want {
			t.Errorf("TailLines(%q, %d) = %q, want %q", c.in, c.n, got, c.want)
		}
	}
}
