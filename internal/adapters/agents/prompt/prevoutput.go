package prompt

import (
	"bytes"
	"encoding/json"
	"strings"
	"unicode/utf8"

	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/protocol"
)

// CondensePrevOutput reduces a predecessor step's output log to the text worth
// handing to a later agent step's prompt. Agent step logs hold the raw
// stream-json transcript (every tool call, tool result, and usage event),
// which is what the console renders but is useless — and can run to megabytes
// — as prompt context: a transcript that size crowds out the step's own
// instructions and the agent stops following them.
//
// For a stream-json log the result is the final "result" event's text (the
// last one, since the log accumulates across loop iterations); producers with
// no result event (opencode) fall back to their concatenated text output.
// Logs with no stream-json events at all, and every log of a script (or
// unknown) step, pass through unchanged. The result is capped to its last
// maxBytes. CLOCHE_RESULT marker lines are dropped from extracted text: the
// raw-line strip applied when the log was written can't see a marker embedded
// in a JSON string.
func CondensePrevOutput(log []byte, kind PrevKind, maxBytes int) string {
	return capTail(condense(log, kind), maxBytes)
}

// PrevKind is the kind of step whose output feeds a prompt. Only an agent
// step's log is a stream-json transcript; the zero value (unknown) is treated
// like a script, so nothing is condensed by guesswork.
type PrevKind int

const (
	PrevKindUnknown PrevKind = iota
	PrevKindAgent
	PrevKindScript
)

// MaxPrevOutputBytes is the cap on a predecessor's output handed to a prompt.
const MaxPrevOutputBytes = 64 * 1024

// ParsePrevKind converts the wire form ("agent", "script") to a PrevKind.
func ParsePrevKind(s string) PrevKind {
	switch s {
	case "agent":
		return PrevKindAgent
	case "script":
		return PrevKindScript
	}
	return PrevKindUnknown
}

// PrevKindOf maps a step type to the kind of log it leaves behind.
func PrevKindOf(t domain.StepType) PrevKind {
	switch t {
	case domain.StepTypeAgent:
		return PrevKindAgent
	case domain.StepTypeScript, domain.StepTypePoll:
		return PrevKindScript
	}
	return PrevKindUnknown
}

// String is the wire form of k; empty for unknown.
func (k PrevKind) String() string {
	switch k {
	case PrevKindAgent:
		return "agent"
	case PrevKindScript:
		return "script"
	}
	return ""
}

// capTail keeps the last maxBytes of s (the end of a log is where failures
// are), led by a truncation note that counts within the cap.
func capTail(s string, maxBytes int) string {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s
	}
	const note = "[... output truncated; showing the end ...]\n"
	keep := maxBytes - len(note)
	if keep <= 0 {
		return s[len(s)-maxBytes:]
	}
	tail := s[len(s)-keep:]
	// Do not start mid-rune.
	for len(tail) > 0 && !utf8.RuneStart(tail[0]) {
		tail = tail[1:]
	}
	return note + tail
}

func condense(log []byte, kind PrevKind) string {
	if kind != PrevKindAgent {
		return string(log)
	}
	var final string
	var text strings.Builder
	sawEvent := false
	for _, line := range bytes.Split(log, []byte("\n")) {
		if !isStreamEvent(line) {
			continue
		}
		sawEvent = true
		if r := extractResultText(line); r != "" {
			final = r
			continue
		}
		text.WriteString(extractStreamText(line))
	}
	if !sawEvent {
		return string(log)
	}
	if final == "" {
		final = text.String()
	}
	return stripResultMarkers(final)
}

// isStreamEvent reports whether line is a streaming-JSON event object.
func isStreamEvent(line []byte) bool {
	line = bytes.TrimSpace(line)
	if len(line) == 0 || line[0] != '{' || !bytes.Contains(line, []byte(`"type"`)) {
		return false
	}
	var envelope struct {
		Type string `json:"type"`
	}
	return json.Unmarshal(line, &envelope) == nil && envelope.Type != ""
}

func stripResultMarkers(s string) string {
	_, clean, _ := protocol.ExtractResult([]byte(s))
	return strings.TrimSpace(string(clean))
}

// PrevCandidate is a step whose output log may feed {{ $prev_output }}.
type PrevCandidate struct {
	Name string
	Kind PrevKind
}

// EncodePrevCandidates packs candidates, in preference order, into the
// ExecuteStep command's prev_step_name and prev_step_kind fields: both are
// comma-separated and parallel. One candidate encodes exactly as the old
// single name and kind, so an older agent still reads the first-listed one.
func EncodePrevCandidates(cands []PrevCandidate) (names, kinds string) {
	ns := make([]string, len(cands))
	ks := make([]string, len(cands))
	for i, c := range cands {
		ns[i], ks[i] = c.Name, c.Kind.String()
	}
	return strings.Join(ns, ","), strings.Join(ks, ",")
}

// DecodePrevCandidates is the inverse of EncodePrevCandidates. A missing kind
// is unknown; empty names are dropped.
func DecodePrevCandidates(names, kinds string) []PrevCandidate {
	if names == "" {
		return nil
	}
	ks := strings.Split(kinds, ",")
	var out []PrevCandidate
	for i, n := range strings.Split(names, ",") {
		if n == "" {
			continue
		}
		var k PrevKind
		if i < len(ks) {
			k = ParsePrevKind(ks[i])
		}
		out = append(out, PrevCandidate{Name: n, Kind: k})
	}
	return out
}
