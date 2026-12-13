package web

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/logstream"
)

func TestMergeLiveLines_AddsOnlyUnarchivedLinesPerStep(t *testing.T) {
	l := func(step, c string) logstream.LogLine {
		return logstream.LogLine{Type: "script", Content: c, StepName: step}
	}
	archived := []logstream.LogLine{l("a", "a1"), l("a", "a2"), l("b", "b1")}
	live := []logstream.LogLine{l("a", "a1"), l("a", "a2"), l("b", "b1"), l("b", "b2"), l("c", "c1")}

	got := mergeLiveLines(archived, live)

	var contents []string
	for _, x := range got {
		contents = append(contents, x.Content)
	}
	assert.Equal(t, []string{"a1", "a2", "b1", "b2", "c1"}, contents)
}

func TestStepStarts_IndexesEachStart(t *testing.T) {
	lines := []logstream.LogLine{
		{Type: "status", Content: "step_started: x"},
		{Type: "script", Content: "step_started: not-a-status"},
		{Type: "status", Content: "step_started: y"},
	}
	assert.Equal(t, []stepStart{{"x", 0}, {"y", 2}}, stepStarts(lines))
}

func contents(ls []logstream.LogLine) []string {
	var out []string
	for _, x := range ls {
		out = append(out, x.Content)
	}
	return out
}

func ll(c string) logstream.LogLine { return logstream.LogLine{Type: "script", Content: c} }

func TestMergeLiveLines_TrimmedLiveWindow(t *testing.T) {
	archived := []logstream.LogLine{ll("1"), ll("2"), ll("3"), ll("4"), ll("5")}
	live := []logstream.LogLine{ll("4"), ll("5"), ll("6"), ll("7")} // 1..3 evicted
	assert.Equal(t, []string{"1", "2", "3", "4", "5", "6", "7"}, contents(mergeLiveLines(archived, live)))
}

func TestMergeLiveLines_RerunWithIdenticalOutput(t *testing.T) {
	archived := []logstream.LogLine{ll("ok"), ll("done")}
	live := []logstream.LogLine{ll("ok"), ll("done"), ll("ok"), ll("done")}
	assert.Equal(t, []string{"ok", "done", "ok", "done"}, contents(mergeLiveLines(archived, live)))
}

func TestMergeLiveLines_EmptyStepNameLinesAreNotCounted(t *testing.T) {
	archived := []logstream.LogLine{{Type: "script", Content: "t1", StepName: "test"}, {Type: "script", Content: "t2", StepName: "test"}}
	live := []logstream.LogLine{ll("stray"), {Type: "script", Content: "t1", StepName: "test"}, {Type: "script", Content: "t2", StepName: "test"}}
	assert.Equal(t, []string{"t1", "t2", "stray"}, contents(mergeLiveLines(archived, live)))
}

func TestMergeLiveLines_NoArchiveKeepsAllLive(t *testing.T) {
	assert.Equal(t, []string{"a", "a"}, contents(mergeLiveLines(nil, []logstream.LogLine{ll("a"), ll("a")})))
}

func TestUnarchivedLiveLines_DoesNotMutateArchive(t *testing.T) {
	archived := make([]logstream.LogLine, 1, 8)
	archived[0] = ll("a")
	got := unarchivedLiveLines(archived, []logstream.LogLine{ll("a"), ll("b")})
	assert.Equal(t, []string{"b"}, contents(got))
	assert.Len(t, archived, 1)
}

func TestMergeAttemptLive_ChildLineEqualToArchivedHostLineIsKept(t *testing.T) {
	bc := logstream.NewBroadcaster()
	h := &Handler{logBroadcast: bc}
	pub := func(run, c string) {
		bc.Publish(run, logstream.LogLine{Type: "script", Content: c, RunID: run})
	}
	bc.Start("host")
	bc.Start("child")
	pub("host", "h1")
	pub("host", "dup")
	pub("child", "dup")
	archived := []logstream.LogLine{ll("h1"), ll("dup")}
	host := &domain.Run{ID: "host"}
	runs := []*domain.Run{host, {ID: "child", ParentRunID: "host"}}

	got := h.mergeAttemptLive(archived, host, runs)
	assert.Equal(t, []string{"h1", "dup", "dup"}, contents(got))
	assert.Equal(t, "child", got[2].RunID)
}

func TestMergeAttemptLive_ChildArchivedWhileHostLive_KeepsTotalAndFromConsistent(t *testing.T) {
	bc := logstream.NewBroadcaster()
	h := &Handler{logBroadcast: bc}
	pub := func(run, c string) {
		bc.Publish(run, logstream.LogLine{Type: "script", Content: c, RunID: run})
	}
	bc.Start("host")
	bc.Start("child")
	pub("host", "h1")
	pub("child", "c1")
	pub("child", "c2")
	host := &domain.Run{ID: "host"}
	runs := []*domain.Run{host, {ID: "child", ParentRunID: "host"}}

	first := h.mergeAttemptLive(nil, host, runs)
	assert.Equal(t, []string{"h1", "c1", "c2"}, contents(first))

	// the child's lines are archived and it finishes; the host goes on
	bc.Finish("child")
	pub("host", "h2")
	second := h.mergeAttemptLive([]logstream.LogLine{ll("c1"), ll("c2")}, host, runs)
	assert.Equal(t, 4, len(second))
	assert.Equal(t, []string{"h2"}, contents(second[len(first):]))
}
