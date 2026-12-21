package domain

import (
	"fmt"
	"strings"
	"time"
)

// MailboxType says what a mailbox holds. It is chosen when the mailbox is
// created and never changes.
type MailboxType string

const (
	MailboxGeneral MailboxType = "general"
	MailboxQA      MailboxType = "qa"
)

// ParseMailboxType accepts exactly "general" and "qa".
func ParseMailboxType(s string) (MailboxType, error) {
	switch t := MailboxType(s); t {
	case MailboxGeneral, MailboxQA:
		return t, nil
	}
	return "", fmt.Errorf("invalid mailbox type %q: want %q or %q", s, MailboxGeneral, MailboxQA)
}

// Mailbox is a daemon-wide mailbox. Each address points at exactly one
// mailbox; a mailbox may have several.
type Mailbox struct {
	Name      string
	Type      MailboxType
	Addresses []string
}

// reservedMailboxNames are the names of the /mail/new and /mail/new-mailbox
// pages, so a mailbox called either could not be opened at /mail/{name}.
// "agents" is the reserved mailbox of task addresses (D26).
var reservedMailboxNames = map[string]bool{"new": true, "new-mailbox": true, AgentsMailbox: true}

// Validate checks the fields a mailbox needs at creation.
func (m Mailbox) Validate() error {
	if m.Name == "" {
		return fmt.Errorf("mailbox name is required")
	}
	if reservedMailboxNames[m.Name] {
		return fmt.Errorf("mailbox name %q is reserved (it is a /mail page); choose another name", m.Name)
	}
	if IsTaskAddress(m.Name) {
		return fmt.Errorf("mailbox name %q is in the reserved task-address form", m.Name)
	}
	if _, err := ParseMailboxType(string(m.Type)); err != nil {
		return err
	}
	if len(m.Addresses) == 0 {
		return fmt.Errorf("mailbox %q needs at least one address", m.Name)
	}
	for _, a := range m.Addresses {
		if a == "" {
			return fmt.Errorf("mailbox %q has an empty address", m.Name)
		}
		if IsTaskAddress(a) {
			return fmt.Errorf("address %q is in the reserved task-address form: only the daemon mints those", a)
		}
	}
	return nil
}

// Sender is who sent a message: a human, or the project, task, run and step
// of an agent. Exactly one of the two forms is set.
type Sender struct {
	Human   string
	Project string
	Task    string
	Run     string
	Step    string
	// Address is the task address of the run's task, set by the daemon from the
	// authenticated run; empty for a human.
	Address string
}

func (s Sender) isRun() bool {
	return s.Project != "" || s.Task != "" || s.Run != "" || s.Step != ""
}

// Validate refuses a sender that is neither form, or both.
func (s Sender) Validate() error {
	switch {
	case s.Human != "" && (s.isRun() || s.Address != ""):
		return fmt.Errorf("sender is both a human and a run")
	case s.Human != "":
		return nil
	case s.Project == "" || s.Run == "" || s.Step == "":
		return fmt.Errorf("sender needs a human, or a project, run and step")
	}
	return nil
}

// MailReplyRequest summarises a message that expects a reply and has none:
// enough to describe it, without its body.
type MailReplyRequest struct {
	Mailbox string
	ID      string
	Subject string
	SentAt  time.Time
}

// MailMessage is one message in a mailbox.
type MailMessage struct {
	ID           string
	Thread       string
	Address      string
	Sender       Sender
	Subject      string
	Body         string
	ExpectsReply bool
	SentAt       time.Time
	// ReadAt is the zero time while the message is unread.
	ReadAt time.Time
	// ReplyID is the id of the message that answers this one, or empty.
	ReplyID string
	// Questions is the question batch; set only in a qa mailbox.
	Questions *QuestionBatch
	// Answers answers Questions, in id order. Empty until answered.
	Answers []Answer
	// AnsweredAt is the zero time until the questions are answered. It is
	// independent of ReadAt.
	AnsweredAt time.Time
	// Attachments are the files stored with the message.
	Attachments []MailAttachment
	// CopyOf is the id of the stored message this one is a delivered copy of
	// (a human's reply or answers delivered to a step's task address). The
	// original is the one recorded copy: search skips copies, and an
	// expects-reply original with a copy is listed through the copy.
	CopyOf string
}

// Answered reports whether the question batch has been answered.
func (m MailMessage) Answered() bool { return !m.AnsweredAt.IsZero() }

// AwaitingReply reports whether the message expects a reply and has none.
// Answering a question message counts as its reply: a qa message cannot be
// replied to, so its answers are the only reply it can get.
func (m MailMessage) AwaitingReply() bool {
	if !m.ExpectsReply || m.ReplyID != "" {
		return false
	}
	return !(m.Questions != nil && m.Answered())
}

// Read reports whether the message has been read.
func (m MailMessage) Read() bool { return !m.ReadAt.IsZero() }

// MailConfig is a workflow's `mail` block: the addresses its steps may send
// to and the mailboxes they may read besides the project's own (D12, D16, D23).
// Any mailbox may be listed (D15).
type MailConfig struct {
	Send []string
	Read []string
	// Declared is true when the workflow has a mail block (even an empty one).
	Declared bool
}

// MailAction is what a step does with a mailbox.
type MailAction int

const (
	MailSend MailAction = iota + 1
	MailRead
)

func (a MailAction) String() string {
	switch a {
	case MailSend:
		return "send"
	case MailRead:
		return "read"
	}
	return "unknown"
}

// MailAccess decides whether a step of workflow may perform action on target:
// an address for MailSend, a mailbox name for MailRead. The project's own
// mailbox is readable without being listed; everything else must be listed
// under the matching key of the workflow's mail block. The refusal names that
// block. Sending to the project's own mailbox must be listed like any other.
func MailAccess(workflow string, cfg MailConfig, projectMailbox string, action MailAction, target string) error {
	switch action {
	case MailRead:
		if MailName(target) == MailName(projectMailbox) || contains(cfg.Read, target) {
			return nil
		}
		return fmt.Errorf("workflow %q may not read mailbox %q: list it under read in the workflow's mail block (it may read its project mailbox %q without listing it)", workflow, target, projectMailbox)
	case MailSend:
		if IsTaskAddress(target) {
			return fmt.Errorf("workflow %q may not send to a task address: a step may only reply to a message it received", workflow)
		}
		if contains(cfg.Send, target) {
			return nil
		}
		return fmt.Errorf("workflow %q may not send to %q: list it under send in the workflow's mail block", workflow, target)
	}
	return fmt.Errorf("workflow %q: unknown mail action %d", workflow, int(action))
}

// MailName strips the leading "@" of an address, so a mail block may write
// "alerts" or "@alerts" and a mailbox's name and default address agree.
func MailName(s string) string { return strings.TrimPrefix(s, "@") }

func contains(list []string, s string) bool {
	for _, v := range list {
		if MailName(v) == MailName(s) {
			return true
		}
	}
	return false
}

// MailAttachment is a file the daemon copied into its own store when the
// message was sent. Ref locates the copy inside the store and is meaningless
// anywhere else; Name is what a reader asks for.
type MailAttachment struct {
	Name string
	Size int64
	Ref  string
}
