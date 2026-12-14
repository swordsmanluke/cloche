package domain

import "testing"

func TestPrevStepFor(t *testing.T) {
	wf := &Workflow{
		Steps: map[string]*Step{
			"a": {Name: "a", Type: StepTypeScript},
			"b": {Name: "b", Type: StepTypeAgent},
			"c": {Name: "c", Type: StepTypeAgent, Config: map[string]string{"prompt_step": "a"}},
			"d": {Name: "d", Type: StepTypeAgent, Config: map[string]string{"prompt_step": "nope"}},
			"e": {Name: "e", Type: StepTypeAgent},
		},
		Wiring: []Wire{
			{From: "a", Result: "success", To: "b"},
			{From: "a", Result: "fail", To: "e"},
			{From: "b", Result: "success", To: "c"},
			{From: "b", Result: "success", To: "d"},
		},
	}
	tests := []struct {
		step     string
		wantName string
		wantType StepType
	}{
		{"a", "", ""},              // first step
		{"b", "a", StepTypeScript}, // default wire
		{"e", "a", StepTypeScript}, // non-default result wire
		{"c", "a", StepTypeScript}, // prompt_step overrides wire from agent b
		{"d", "b", StepTypeAgent},  // unknown prompt_step falls back to wiring
	}
	for _, tt := range tests {
		name, typ := wf.PrevStepFor(wf.Steps[tt.step])
		if name != tt.wantName || typ != tt.wantType {
			t.Errorf("%s: got (%q,%q) want (%q,%q)", tt.step, name, typ, tt.wantName, tt.wantType)
		}
	}
}
