package host

import (
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTaskEvents_RoundTripFiltersByTask(t *testing.T) {
	dir := t.TempDir()
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	require.NoError(t, RecordTaskEvent(dir, TaskEvent{At: at, TaskID: "a", Kind: TaskEventClaimed, Source: TaskEventSourceLoop}))
	require.NoError(t, RecordTaskEvent(dir, TaskEvent{At: at.Add(time.Minute), TaskID: "b", Kind: TaskEventClosed}))
	require.NoError(t, RecordTaskEvent(dir, TaskEvent{At: at.Add(time.Hour), TaskID: "a", Kind: TaskEventReleased, Source: TaskEventSourceUser}))

	got := ReadTaskEvents(dir, "a")
	require.Len(t, got, 2)
	assert.Equal(t, TaskEventClaimed, got[0].Kind)
	assert.True(t, got[0].At.Equal(at))
	assert.Equal(t, TaskEventReleased, got[1].Kind)
	assert.Empty(t, ReadTaskEvents(dir, "none"))
}

func TestTaskEvents_SkipsMalformedLinesAndMissingLog(t *testing.T) {
	dir := t.TempDir()
	assert.Empty(t, ReadTaskEvents(dir, "a"))
	require.NoError(t, RecordTaskEvent(dir, TaskEvent{TaskID: "a", Kind: TaskEventClaimed}))
	f, err := os.OpenFile(taskEventsPath(dir), os.O_APPEND|os.O_WRONLY, 0o644)
	require.NoError(t, err)
	_, _ = f.WriteString("not json\n")
	f.Close()
	assert.Len(t, ReadTaskEvents(dir, "a"), 1)
}
