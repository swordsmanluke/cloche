package web

import (
	"context"
	"log"

	"github.com/swordsmanluke/cloche/internal/host"
)

// logHistorySource reads claim, release and close events from the project's
// persisted task event log (see host.RecordTaskEvent).
type logHistorySource struct{}

func (logHistorySource) ClaimEvents(_ context.Context, projectDir, taskID string) []taskHistoryEvent {
	var out []taskHistoryEvent
	for _, e := range host.ReadTaskEvents(projectDir, taskID) {
		var text string
		switch e.Kind {
		case host.TaskEventClaimed:
			text = "Claimed by the cloche loop"
			if e.Source == host.TaskEventSourceUser {
				text = "Claimed for a one-off run"
			}
		case host.TaskEventReleased:
			text = "Claim released"
		case host.TaskEventClosed:
			text = "Closed in tracker"
		default:
			continue
		}
		at := e.At.Local()
		out = append(out, taskHistoryEvent{At: at, Time: taskTime(at), Text: text})
	}
	return out
}

// recordTaskEvent logs a user-triggered claim/release/close. The action has
// already succeeded, so a failed log write is only logged, not returned.
func (h *Handler) recordTaskEvent(dir, taskID, kind string) {
	if err := host.RecordTaskEvent(dir, host.TaskEvent{TaskID: taskID, Kind: kind, Source: host.TaskEventSourceUser}); err != nil {
		log.Printf("recording %s event for task %s: %v", kind, taskID, err)
	}
}
