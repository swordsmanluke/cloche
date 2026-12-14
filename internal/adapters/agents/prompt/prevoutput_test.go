package prompt

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestCondensePrevOutput_StreamJSONKeepsOnlyFinalResult(t *testing.T) {
	log := strings.Join([]string{
		`{"type":"system","subtype":"init","tools":["Bash","Read"]}`,
		`{"type":"assistant","message":{"content":[{"type":"text","text":"reading sources"},{"type":"tool_use","name":"Read","input":{"file_path":"/big/file"}}]}}`,
		`{"type":"user","message":{"content":[{"type":"tool_result","content":"HUGE TOOL RESULT"}]}}`,
		`{"type":"result","subtype":"success","result":"first iteration summary\nCLOCHE_RESULT:abc123:success"}`,
		`{"type":"assistant","message":{"content":[{"type":"text","text":"second pass"}]}}`,
		`{"type":"result","subtype":"success","result":"Wrote 4 candidates to candidates.json\nCLOCHE_RESULT:abc123:success\n"}`,
		``,
	}, "\n")

	assert.Equal(t, "Wrote 4 candidates to candidates.json", CondensePrevOutput([]byte(log), PrevKindAgent, 1<<20))
}

func TestCondensePrevOutput_NoResultEventFallsBackToText(t *testing.T) {
	log := strings.Join([]string{
		`{"type":"step_start","part":{}}`,
		`{"type":"text","part":{"text":"all "}}`,
		`{"type":"text","part":{"text":"done"}}`,
	}, "\n")

	assert.Equal(t, "all done", CondensePrevOutput([]byte(log), PrevKindAgent, 1<<20))
}

func TestCondensePrevOutput_PlainLogPassesThrough(t *testing.T) {
	log := "created 1, superseded 0, merged 0, dropped 0\n"
	assert.Equal(t, log, CondensePrevOutput([]byte(log), PrevKindScript, 1<<20))

	// JSON that isn't a stream event (no "type") is still plain output.
	jsonLog := `{"actions":[]}` + "\n"
	assert.Equal(t, jsonLog, CondensePrevOutput([]byte(jsonLog), PrevKindAgent, 1<<20))
}

func TestCondensePrevOutput_ScriptLogWithTypeLinesIsNotReduced(t *testing.T) {
	log := "start\n" + `{"type":"x","result":"y"}` + "\nend\n"
	assert.Equal(t, log, CondensePrevOutput([]byte(log), PrevKindScript, 1<<20))
	// Unknown kind is treated as a script: no guessing.
	assert.Equal(t, log, CondensePrevOutput([]byte(log), PrevKindUnknown, 1<<20))
	// Same log read as an agent transcript is reduced.
	tr := `{"type":"assistant","message":{}}` + "\n" + `{"type":"result","subtype":"success","result":"y"}` + "\n"
	assert.Equal(t, "y", CondensePrevOutput([]byte(tr), PrevKindAgent, 1<<20))
}

func TestCondensePrevOutput_CapKeepsTail(t *testing.T) {
	big := strings.Repeat("line of output\n", 90000) + "FAILURE: the end\n" // ~1.3 MB
	got := CondensePrevOutput([]byte(big), PrevKindScript, 1000)
	assert.LessOrEqual(t, len(got), 1000)
	assert.True(t, strings.HasSuffix(got, "FAILURE: the end\n"))
	assert.Contains(t, got[:200], "truncated")

	small := "short\n"
	assert.Equal(t, small, CondensePrevOutput([]byte(small), PrevKindScript, 1000))
}

func TestParsePrevKind(t *testing.T) {
	assert.Equal(t, PrevKindAgent, ParsePrevKind("agent"))
	assert.Equal(t, PrevKindScript, ParsePrevKind("script"))
	assert.Equal(t, PrevKindUnknown, ParsePrevKind(""))
	assert.Equal(t, PrevKindUnknown, ParsePrevKind("poll"))
}

func TestPrevCandidatesRoundTrip(t *testing.T) {
	in := []PrevCandidate{{"a", PrevKindScript}, {"b", PrevKindAgent}, {"c", 0}}
	n, k := EncodePrevCandidates(in)
	out := DecodePrevCandidates(n, k)
	if len(out) != 3 || out[0] != in[0] || out[1] != in[1] || out[2].Name != "c" {
		t.Fatalf("round trip: %q %q -> %v", n, k, out)
	}
	if got := DecodePrevCandidates("only", "script"); len(got) != 1 || got[0].Name != "only" || got[0].Kind != PrevKindScript {
		t.Fatalf("single name: %v", got)
	}
	if DecodePrevCandidates("", "") != nil {
		t.Fatal("empty should decode to none")
	}
}
