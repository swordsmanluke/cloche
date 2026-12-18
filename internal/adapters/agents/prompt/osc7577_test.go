package prompt

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestFindResumeCommand(t *testing.T) {
	tests := []struct{ name, in, want string }{
		{"BEL", "\x1b]7577;claude --resume abc123\x07", "claude --resume abc123"},
		{"ST", "\x1b]7577;claude --resume abc123\x1b\\", "claude --resume abc123"},
		{"last wins", "noise\n\x1b]7577;a b\x07\n{\"x\":1}\n\x1b]7577;a --last\x07", "a --last"},
		{"unterminated", "\x1b]7577;claude --resume x", ""},
		{"other OSC", "\x1b]0;title\x07\x1b]7;file:///\x07", ""},
		{"empty payload", "\x1b]7577;\x07", ""},
		{"empty input", "", ""},
		{"stray ESC then valid", "\x1b]7577;bad\x1bx\x07\x1b]7577;a b\x07", "a b"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, findResumeCommand([]byte(tt.in)))
		})
	}
}

func TestResumeArgsFromCommand(t *testing.T) {
	assert.Equal(t, []string{"--resume", "abc123"}, resumeArgsFromCommand("claude --resume abc123"))
	assert.Equal(t, []string{"--resume", "abc"}, resumeArgsFromCommand("  claude   --resume \t abc "))
	assert.Nil(t, resumeArgsFromCommand("claude"))
	assert.Nil(t, resumeArgsFromCommand(""))
}

func TestResumeArgs_Discovered(t *testing.T) {
	disc := []string{"--found", "x"}
	tests := []struct {
		name, command, session string
		cfg                    ResumeConfig
		want                   []string
	}{
		{"config ByID beats discovered", "codex", "abc", ResumeConfig{ByID: "r {session}"}, []string{"r", "abc"}},
		{"config Latest beats discovered", "codex", "", ResumeConfig{Latest: "--last"}, []string{"--last"}},
		{"discovered replaces built-in ByID", "claude", "abc", ResumeConfig{}, disc},
		{"discovered replaces built-in latest", "claude", "", ResumeConfig{}, disc},
		{"discovered replaces -c", "codex", "", ResumeConfig{}, disc},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, resumeArgs(tt.command, tt.session, tt.cfg, disc))
		})
	}
}

type fakeKV struct{ data map[string]string }

func (k *fakeKV) Set(_ context.Context, key, v string) error { k.data[key] = v; return nil }

func TestCaptureResumeCommand(t *testing.T) {
	kv := &fakeKV{data: map[string]string{}}
	a := &Adapter{KVWriter: kv}
	a.captureResumeCommand(context.Background(), []byte("hi\n"))
	assert.Empty(t, kv.data)
	a.captureResumeCommand(context.Background(), []byte("\x1b]7577;fake --resume abc\x07"))
	assert.Equal(t, "fake --resume abc", kv.data[kvAgentResumeCmd])
}
