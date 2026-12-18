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
	assert.Equal(t, "fake --resume abc", kv.data[resumeCmdKey("fake")])
}

func TestMatchResumeCmd(t *testing.T) {
	tests := []struct {
		name, cmdline, command string
		want                   []string
	}{
		{"same", "claude --resume abc", "claude", []string{"--resume", "abc"}},
		{"command has path", "claude --resume abc", "/opt/bin/claude", []string{"--resume", "abc"}},
		{"report has path", "/usr/bin/claude --resume abc", "claude", []string{"--resume", "abc"}},
		{"other agent", "claude --resume abc", "gemini", nil},
		{"bare", "claude", "claude", nil},
		{"empty", "", "claude", nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, matchResumeCmd(tt.cmdline, tt.command))
		})
	}
}

type fakeKVStore struct{ fakeKV }

func (k *fakeKVStore) Get(_ context.Context, key string) (string, bool, error) {
	v, ok := k.data[key]
	return v, ok, nil
}

func TestDiscoveredResumeArgs_ScopedToReportingAgent(t *testing.T) {
	ctx := context.Background()
	kv := &fakeKVStore{fakeKV{data: map[string]string{}}}
	a := &Adapter{KVWriter: kv, KV: kv}

	a.captureResumeCommand(ctx, []byte("\x1b]7577;claude --resume abc\x07"))
	a.captureResumeCommand(ctx, []byte("\x1b]7577;gemini --foo bar\x07"))
	assert.Equal(t, []string{"--resume", "abc"}, a.discoveredResumeArgs(ctx, "/usr/bin/claude", nil))
	assert.Equal(t, []string{"--foo", "bar"}, a.discoveredResumeArgs(ctx, "gemini", nil))
	assert.Nil(t, a.discoveredResumeArgs(ctx, "codex", nil))

	// Raw output from another agent is ignored too.
	raw := []byte("\x1b]7577;claude --resume abc\x07")
	assert.Nil(t, (&Adapter{}).discoveredResumeArgs(ctx, "codex", raw))
	assert.Equal(t, []string{"--resume", "abc"}, (&Adapter{}).discoveredResumeArgs(ctx, "claude", raw))
}

func TestResumeArgs_ReportByOtherAgentIgnored(t *testing.T) {
	ctx := context.Background()
	kv := &fakeKVStore{fakeKV{data: map[string]string{
		resumeCmdKey("claude"): "claude --resume claude-session",
	}}}
	a := &Adapter{KV: kv}
	got := resumeArgs("gemini", "", ResumeConfig{}, a.discoveredResumeArgs(ctx, "gemini", nil))
	assert.Equal(t, []string{"-c"}, got)

	// Matching agent: report replaces defaults; explicit config still wins.
	kv.data[resumeCmdKey("fake")] = "fake --resume xyz"
	disc := a.discoveredResumeArgs(ctx, "fake", nil)
	assert.Equal(t, []string{"--resume", "xyz"}, resumeArgs("fake", "sid", ResumeConfig{}, disc))
	assert.Equal(t, []string{"--resume", "xyz"}, resumeArgs("fake", "", ResumeConfig{}, disc))
	assert.Equal(t, []string{"r", "sid"}, resumeArgs("fake", "sid", ResumeConfig{ByID: "r {session}"}, disc))
}
