package attention

import (
	"sort"
	"strings"

	"github.com/swordsmanluke/cloche/internal/domain"
)

// FailureStreak describes a task's run of consecutive failed attempts.
type FailureStreak struct {
	// Count is the number of consecutive failed attempts, newest first.
	Count int
	// LatestRunID is the top-level run of the newest failed attempt.
	LatestRunID string
	// FailedStep is the step that failed in the newest attempt: the deepest
	// failing step (a child workflow's step if one failed, else the host
	// run's own step). Empty when no failing step was recorded.
	FailedStep string
	// FailedRunID is the run that recorded FailedStep (the host run or one of
	// its descendants). Empty when FailedStep is.
	FailedRunID string
	// Error is the newest failed run's error message, if any.
	Error string
}

// TaskFailureStreak counts taskID's consecutive failed attempts in runs, using
// the same attempt grouping as the repeat-failure "Needs you" item.
func TaskFailureStreak(runs []*domain.Run, taskID string) FailureStreak {
	topLevel, parentMap := topLevelRuns(runs)
	var group []*domain.Run
	for _, r := range topLevel {
		if r.TaskID == taskID {
			group = append(group, r)
		}
	}
	sort.SliceStable(group, func(i, j int) bool { return group[i].StartedAt.After(group[j].StartedAt) })

	var fs FailureStreak
	for _, r := range group {
		attemptRuns := append([]*domain.Run{r}, parentMap[r.ID]...)
		if domain.AttemptAggregateStatus(attemptRuns) != domain.RunStateFailed {
			break
		}
		if fs.Count == 0 {
			fs.LatestRunID = r.ID
			fs.FailedStep, fs.FailedRunID = failedStep(r, parentMap)
			fs.Error = r.ErrorMessage
		}
		fs.Count++
	}
	return fs
}

// failedStep returns the last failing step of the deepest failed descendant
// run (newest first within a depth), falling back to the host run's own last
// failing step.
func failedStep(host *domain.Run, parentMap map[string][]*domain.Run) (step, runID string) {
	var levels [][]*domain.Run
	seen := map[string]bool{host.ID: true}
	current := []*domain.Run{host}
	for len(current) > 0 {
		var next []*domain.Run
		for _, r := range current {
			for _, c := range parentMap[r.ID] {
				if !seen[c.ID] {
					seen[c.ID] = true
					next = append(next, c)
				}
			}
		}
		if len(next) > 0 {
			sort.SliceStable(next, func(i, j int) bool { return next[i].StartedAt.After(next[j].StartedAt) })
			levels = append(levels, next)
		}
		current = next
	}
	for d := len(levels) - 1; d >= 0; d-- {
		for _, c := range levels[d] {
			if c.State != domain.RunStateFailed {
				continue
			}
			if s := lastFailingStep(c); s != "" {
				return s, c.ID
			}
		}
	}
	if s := lastFailingStep(host); s != "" {
		return s, host.ID
	}
	return "", ""
}

func lastFailingStep(r *domain.Run) string {
	for i := len(r.StepExecutions) - 1; i >= 0; i-- {
		e := r.StepExecutions[i]
		if e.Skipped {
			continue
		}
		if e.Result == "fail" || e.Result == "failed" || e.Result == "error" {
			return e.StepName
		}
	}
	return ""
}

// TailLines returns the last n lines of text (without a trailing newline), or
// all of it when it has fewer. A non-positive n yields "".
func TailLines(text string, n int) string {
	if n <= 0 {
		return ""
	}
	lines := strings.Split(strings.TrimRight(text, "\r\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}
