package domain

import "testing"

func TestPrevCandidates(t *testing.T) {
	wf := &Workflow{
		Steps: map[string]*Step{
			"a": {Name: "a", Type: StepTypeScript},
			"b": {Name: "b", Type: StepTypeAgent},
			"c": {Name: "c", Type: StepTypeAgent, Config: map[string]string{"prompt_step": "a"}},
			"m": {Name: "m", Type: StepTypeAgent},
			"d": {Name: "d", Type: StepTypeAgent, Config: map[string]string{"prompt_step": "nope"}},
		},
		Wiring: []Wire{
			{From: "a", Result: "success", To: "b"},
			{From: "a", Result: "success", To: "m"},
			{From: "b", Result: "fail", To: "m"},
			{From: "b", Result: "success", To: "c"},
			{From: "ghost", Result: "success", To: "c"},
			{From: "a", Result: "fail", To: "m"},
			{From: "b", Result: "success", To: "d"},
		},
	}
	tests := []struct {
		step string
		want []PrevCandidate
	}{
		{"a", nil},
		{"d", []PrevCandidate{{"b", StepTypeAgent}}}, // unknown prompt_step falls back to wiring
		{"m", []PrevCandidate{{"a", StepTypeScript}, {"b", StepTypeAgent}}},
		{"c", []PrevCandidate{{"a", StepTypeScript}, {"b", StepTypeAgent}, {"ghost", ""}}},
	}
	for _, tt := range tests {
		got := wf.PrevCandidates(wf.Steps[tt.step])
		if len(got) != len(tt.want) {
			t.Fatalf("%s: got %v want %v", tt.step, got, tt.want)
		}
		for i := range got {
			if got[i] != tt.want[i] {
				t.Errorf("%s[%d]: got %v want %v", tt.step, i, got[i], tt.want[i])
			}
		}
	}
}
