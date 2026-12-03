package drawaketest

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"

	"github.com/swordsmanluke/cloche/internal/adapters/web"
)

// FakeTracker is an in-memory task tracker standing in for the project's
// tracker phases (update-task / create-task, normally the beads-tasks module)
// behind the DRA API, so the Docker-backed wake test needs no bd project.
//
// TODO(wrapped_cloche-9xy): this is the only mocked layer of the wake test;
// the network path, egress sidecar, DRA credential and DRA API handler are
// real. Replace it with a real tracker module if an end-to-end test against
// beads-tasks is ever wanted.
type FakeTracker struct {
	mu     sync.Mutex
	labels map[string][]string // task ID -> labels
}

// NewFakeTracker returns a tracker holding the given tasks and their labels.
func NewFakeTracker(tasks map[string][]string) *FakeTracker {
	f := &FakeTracker{labels: map[string][]string{}}
	for id, l := range tasks {
		f.labels[id] = append([]string(nil), l...)
	}
	return f
}

// Add puts a task with the given labels in the tracker.
func (f *FakeTracker) Add(taskID string, labels ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.labels[taskID] = append([]string(nil), labels...)
}

// Labels returns a task's current labels, sorted.
func (f *FakeTracker) Labels(taskID string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := append([]string(nil), f.labels[taskID]...)
	sort.Strings(out)
	return out
}

// HasLabel reports whether the task carries label.
func (f *FakeTracker) HasLabel(taskID, label string) bool {
	for _, l := range f.Labels(taskID) {
		if l == label {
			return true
		}
	}
	return false
}

func splitList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// RunTrackerPhase implements web.TrackerPhaseRunner for the update-task
// actions the DRA API uses: get (labels) and update (add/remove labels).
func (f *FakeTracker) RunTrackerPhase(_ context.Context, _, slot string, in map[string]string) (map[string]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if slot != "update-task" {
		return nil, fmt.Errorf("fake tracker: phase %q not supported", slot)
	}
	id := in["target_task_id"]
	labels, found := f.labels[id]
	switch in["action"] {
	case "get":
		if !found {
			return map[string]string{"task_found": "false"}, nil
		}
		return map[string]string{"task_found": "true", "task_labels": strings.Join(labels, ",")}, nil
	case "update":
		if !found {
			return nil, fmt.Errorf("fake tracker: no task %q", id)
		}
		remove := map[string]bool{}
		for _, l := range splitList(in["remove_labels"]) {
			remove[l] = true
		}
		var next []string
		for _, l := range labels {
			if !remove[l] {
				next = append(next, l)
			}
		}
		for _, l := range splitList(in["add_labels"]) {
			dup := false
			for _, have := range next {
				dup = dup || have == l
			}
			if !dup {
				next = append(next, l)
			}
		}
		f.labels[id] = next
		return map[string]string{"task_found": "true"}, nil
	}
	return nil, fmt.Errorf("fake tracker: action %q not supported", in["action"])
}

// The rest of web.TaskProvider is unused by the wake test.

func (f *FakeTracker) GetLoopTasks(string) []web.TaskEntry { return nil }
func (f *FakeTracker) ReleaseTask(context.Context, string, string) error {
	return fmt.Errorf("fake tracker: release not supported")
}
func (f *FakeTracker) CloseTask(context.Context, string, string) error {
	return fmt.Errorf("fake tracker: close not supported")
}
func (f *FakeTracker) RunOnce(context.Context, string, string, string, string) (string, error) {
	return "", fmt.Errorf("fake tracker: run-once not supported")
}
