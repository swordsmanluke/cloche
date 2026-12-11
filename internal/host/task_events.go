package host

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// Task event kinds recorded in the claim/release/close log.
const (
	TaskEventClaimed  = "claimed"
	TaskEventReleased = "released"
	TaskEventClosed   = "closed"
)

// Task event sources: who caused the event.
const (
	TaskEventSourceLoop = "loop" // the orchestration loop
	TaskEventSourceUser = "user" // a dashboard/API action (run once, release, close)
)

// TaskEvent is one persisted claim, release or close of a task.
type TaskEvent struct {
	At     time.Time `json:"at"`
	TaskID string    `json:"task_id"`
	Kind   string    `json:"kind"`
	Source string    `json:"source,omitempty"`
}

// taskEventsPath is the append-only JSON-lines log inside the project's
// .cloche directory.
func taskEventsPath(projectDir string) string {
	return filepath.Join(projectDir, ".cloche", "task-events.jsonl")
}

var taskEventsMu sync.Mutex

// RecordTaskEvent appends an event to projectDir's task event log. A zero At
// means now. Failures are returned but callers treat the log as best-effort.
func RecordTaskEvent(projectDir string, ev TaskEvent) error {
	if ev.At.IsZero() {
		ev.At = time.Now()
	}
	ev.At = ev.At.UTC()
	line, err := json.Marshal(ev)
	if err != nil {
		return err
	}
	taskEventsMu.Lock()
	defer taskEventsMu.Unlock()
	p := taskEventsPath(projectDir)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(p, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.Write(append(line, '\n'))
	return err
}

// ReadTaskEvents returns the logged events of taskID in file (oldest first)
// order. A missing log is no events; malformed lines are skipped.
func ReadTaskEvents(projectDir, taskID string) []TaskEvent {
	f, err := os.Open(taskEventsPath(projectDir))
	if err != nil {
		return nil
	}
	defer f.Close()
	var out []TaskEvent
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for sc.Scan() {
		var ev TaskEvent
		if json.Unmarshal(sc.Bytes(), &ev) != nil || ev.TaskID != taskID || ev.At.IsZero() {
			continue
		}
		out = append(out, ev)
	}
	return out
}
