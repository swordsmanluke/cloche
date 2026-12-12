package web

import (
	"testing"

	"github.com/stretchr/testify/assert"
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
