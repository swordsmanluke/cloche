package domain

import (
	"fmt"
	"io"
	"sort"
	"strings"
)

// AgentsMailbox is the reserved mailbox every task address resolves to (D26).
// The daemon creates it; nobody else may create, rename or delete it.
const AgentsMailbox = "agents"

// TaskAddress is the address the daemon minted for a task: a random UUID
// (version 4). It is a distinct type so that a task address is never mistaken
// for a mailbox name, and every path that accepts a string goes through
// IsTaskAddress / ParseTaskAddress.
type TaskAddress string

// NewTaskAddress mints an address from r (crypto/rand in the daemon). The
// address comes from r alone: nothing about the task or run goes in, so a step
// cannot predict it (D24).
func NewTaskAddress(r io.Reader) (TaskAddress, error) {
	var b [16]byte
	if _, err := io.ReadFull(r, b[:]); err != nil {
		return "", fmt.Errorf("minting a task address: %w", err)
	}
	b[6] = b[6]&0x0f | 0x40 // version 4
	b[8] = b[8]&0x3f | 0x80 // RFC 4122 variant
	return TaskAddress(fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])), nil
}

// ParseTaskAddress accepts any string in UUID form (8-4-4-4-12 hex digits,
// with or without a leading "@"), so the whole form is reserved and not only
// the version the daemon mints. It returns the normalised lower-case address.
func ParseTaskAddress(s string) (TaskAddress, bool) {
	s = strings.ToLower(MailName(s))
	if len(s) != 36 {
		return "", false
	}
	for i, c := range s {
		switch {
		case i == 8 || i == 13 || i == 18 || i == 23:
			if c != '-' {
				return "", false
			}
		case !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f'):
			return "", false
		}
	}
	return TaskAddress(s), true
}

// IsTaskAddress reports whether s is in the reserved task-address form.
func IsTaskAddress(s string) bool {
	_, ok := ParseTaskAddress(s)
	return ok
}

// IsAgentsMailbox reports whether name (with or without "@") is the reserved
// agents mailbox.
func IsAgentsMailbox(name string) bool { return MailName(name) == AgentsMailbox }

// NarrowAgentsTarget is how a step's list, check and search are confined to
// its own mail. The agents mailbox, or the step's own address, become the
// step's own address; another task address is refused; every other target is
// returned unchanged for the usual access check.
func NarrowAgentsTarget(target string, own TaskAddress) (string, error) {
	if IsAgentsMailbox(target) {
		return string(own), nil
	}
	if a, ok := ParseTaskAddress(target); ok {
		if a == own {
			return string(own), nil
		}
		return "", fmt.Errorf("a step may read only mail delivered to its own task address")
	}
	return target, nil
}

// TaskAlias is how people see a task address: the task and its latest run's
// attempt, such as "@wrapped_cloche-bzyq (6gom)". It is never the UUID.
func TaskAlias(taskID, attemptID string) string {
	if attemptID == "" {
		return "@" + taskID
	}
	return "@" + taskID + " (" + attemptID + ")"
}

// MailTask is a task address with the task it belongs to and the attempt of
// its latest run (empty when none is known).
type MailTask struct {
	Address       TaskAddress
	ProjectDir    string
	TaskID        string
	LatestAttempt string
}

// Alias is the task's display alias.
func (t MailTask) Alias() string { return TaskAlias(t.TaskID, t.LatestAttempt) }

// ParseMailTaskInput splits what a person typed to name a task ("@task
// (attempt)", "@task" or a bare task id) into the task id and the attempt
// ("" when none was given).
func ParseMailTaskInput(input string) (taskID, attempt string) {
	in := strings.TrimSpace(MailName(strings.TrimSpace(input)))
	if i := strings.Index(in, " ("); i > 0 && strings.HasSuffix(in, ")") {
		return in[:i], in[i+2 : len(in)-1]
	}
	return in, ""
}

// ResolveMailTask finds the one task a person means by input: an alias
// ("@task (attempt)"), "@task" or a bare task id. More than one match is
// refused, listing the candidates. ok is false when input names no task.
func ResolveMailTask(input string, tasks []MailTask) (t MailTask, ok bool, err error) {
	taskID, attempt := ParseMailTaskInput(input)
	var hits []MailTask
	for _, c := range tasks {
		if c.TaskID == taskID && (attempt == "" || c.LatestAttempt == attempt) {
			hits = append(hits, c)
		}
	}
	switch len(hits) {
	case 0:
		return MailTask{}, false, nil
	case 1:
		return hits[0], true, nil
	}
	var names []string
	for _, h := range hits {
		names = append(names, fmt.Sprintf("%s [%s]", h.Alias(), h.ProjectDir))
	}
	sort.Strings(names)
	return MailTask{}, true, fmt.Errorf("%q matches more than one task: %s", input, strings.Join(names, ", "))
}
