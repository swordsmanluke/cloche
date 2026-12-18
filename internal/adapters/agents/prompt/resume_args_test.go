package prompt

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestResumeArgs(t *testing.T) {
	custom := ResumeConfig{ByID: "resume {session} --yes", Latest: "continue"}
	tests := []struct {
		name, command, session string
		cfg                    ResumeConfig
		want                   []string
	}{
		{"claude with id", "claude", "abc", ResumeConfig{}, []string{"--resume", "abc"}},
		{"claude absolute path", "/usr/bin/claude", "abc", ResumeConfig{}, []string{"--resume", "abc"}},
		{"claude no id", "claude", "", ResumeConfig{}, []string{"-c"}},
		{"unknown agent default", "codex", "abc", ResumeConfig{}, []string{"-c"}},
		{"configured with id", "codex", "abc", custom, []string{"resume", "abc", "--yes"}},
		{"configured no id", "codex", "", custom, []string{"continue"}},
		{"only latest configured, id known", "codex", "abc", ResumeConfig{Latest: "--last"}, []string{"--last"}},
		{"config overrides claude", "claude", "abc", ResumeConfig{ByID: "-r {session}"}, []string{"-r", "abc"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, resumeArgs(tt.command, tt.session, tt.cfg, nil))
		})
	}
}

func TestResumeConfigFrom(t *testing.T) {
	assert.Equal(t, ResumeConfig{}, resumeConfigFrom(nil))
	assert.Equal(t, ResumeConfig{}, resumeConfigFrom(map[string]string{"resume_args": "  "}))
	assert.Equal(t, ResumeConfig{ByID: "r {session}", Latest: "c"},
		resumeConfigFrom(map[string]string{"resume_args": " r {session} ", "continue_args": "c"}))
}
