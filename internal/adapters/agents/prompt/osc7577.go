package prompt

import (
	"bytes"
	"context"
	"log"
	"path/filepath"
	"strings"
)

// kvAgentResumeCmdPrefix prefixes the KV keys holding the resume command line
// an agent reported through OSC 7577 (`ESC ] 7577 ; <command line> BEL|ST`).
// The key is suffixed with the base name of the report's first token, so
// reports from different agents never overwrite or leak into each other.
const kvAgentResumeCmdPrefix = "_help.agent_resume_cmd."

// resumeCmdKey returns the KV key for reports made by the named command.
func resumeCmdKey(command string) string {
	return kvAgentResumeCmdPrefix + filepath.Base(command)
}

var osc7577Prefix = []byte("\x1b]7577;")

// findResumeCommand returns the payload of the last complete OSC 7577
// sequence in output (terminated by BEL or ST), or "" when there is none.
func findResumeCommand(output []byte) string {
	found := ""
	rest := output
	for {
		i := bytes.Index(rest, osc7577Prefix)
		if i < 0 {
			return found
		}
		rest = rest[i+len(osc7577Prefix):]
		end := bytes.IndexAny(rest, "\x07\x1b")
		if end < 0 {
			return found
		}
		if rest[end] == 0x1b && !(end+1 < len(rest) && rest[end+1] == '\\') {
			// ESC not followed by '\': malformed, skip it.
			continue
		}
		if p := strings.TrimSpace(string(rest[:end])); p != "" {
			found = p
		}
		rest = rest[end+1:]
	}
}

// matchResumeCmd returns the resume args in a reported command line when its
// first token names the same command as command (compared by base name);
// otherwise nil.
func matchResumeCmd(cmdline, command string) []string {
	fields := strings.Fields(cmdline)
	if len(fields) < 2 || filepath.Base(fields[0]) != filepath.Base(command) {
		return nil
	}
	return fields[1:]
}

// captureResumeCommand persists a resume command reported in output to KV,
// under a key scoped to the reporting command's base name. No-op without a
// KVWriter or a report.
func (a *Adapter) captureResumeCommand(ctx context.Context, output []byte) {
	if a.KVWriter == nil {
		return
	}
	cmdline := findResumeCommand(output)
	fields := strings.Fields(cmdline)
	if len(fields) < 2 {
		return
	}
	if err := a.KVWriter.Set(ctx, resumeCmdKey(fields[0]), cmdline); err != nil {
		log.Printf("prompt: failed to persist resume command: %v", err)
	}
}

// discoveredResumeArgs returns the resume args that command itself reported:
// from raw output when given, else from KV. Reports by other agents are ignored.
func (a *Adapter) discoveredResumeArgs(ctx context.Context, command string, raw []byte) []string {
	if args := matchResumeCmd(findResumeCommand(raw), command); len(args) > 0 {
		return args
	}
	if a.KV == nil {
		return nil
	}
	v, _, _ := a.KV.Get(ctx, resumeCmdKey(command))
	return matchResumeCmd(v, command)
}
