package prompt

import (
	"bytes"
	"context"
	"log"
	"strings"
)

// kvAgentResumeCmd holds the resume command line an agent reported through
// OSC 7577 (`ESC ] 7577 ; <command line> BEL|ST`).
const kvAgentResumeCmd = "_help.agent_resume_cmd"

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

// resumeArgsFromCommand turns a reported resume command line into the args
// to append to the already-configured agent command: the command name is
// dropped. A bare command (or empty input) yields nil.
func resumeArgsFromCommand(cmdline string) []string {
	fields := strings.Fields(cmdline)
	if len(fields) < 2 {
		return nil
	}
	return fields[1:]
}

// captureResumeCommand persists a resume command reported in output to KV.
// Not gated on the agent's name; no-op without a KVWriter or a report.
func (a *Adapter) captureResumeCommand(ctx context.Context, output []byte) {
	if a.KVWriter == nil {
		return
	}
	cmdline := findResumeCommand(output)
	if len(resumeArgsFromCommand(cmdline)) == 0 {
		return
	}
	if err := a.KVWriter.Set(ctx, kvAgentResumeCmd, cmdline); err != nil {
		log.Printf("prompt: failed to persist resume command: %v", err)
	}
}

// discoveredResumeArgs returns the resume args an agent reported: from raw
// output when given, else from KV.
func (a *Adapter) discoveredResumeArgs(ctx context.Context, raw []byte) []string {
	if args := resumeArgsFromCommand(findResumeCommand(raw)); len(args) > 0 {
		return args
	}
	if a.KV == nil {
		return nil
	}
	v, _, _ := a.KV.Get(ctx, kvAgentResumeCmd)
	return resumeArgsFromCommand(v)
}
