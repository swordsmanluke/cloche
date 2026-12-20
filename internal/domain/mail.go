package domain

import (
	"fmt"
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

// Validate checks the fields a mailbox needs at creation.
func (m Mailbox) Validate() error {
	if m.Name == "" {
		return fmt.Errorf("mailbox name is required")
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
}

func (s Sender) isRun() bool {
	return s.Project != "" || s.Task != "" || s.Run != "" || s.Step != ""
}

// Validate refuses a sender that is neither form, or both.
func (s Sender) Validate() error {
	switch {
	case s.Human != "" && s.isRun():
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
}

// Answered reports whether the question batch has been answered.
func (m MailMessage) Answered() bool { return !m.AnsweredAt.IsZero() }

// Read reports whether the message has been read.
func (m MailMessage) Read() bool { return !m.ReadAt.IsZero() }
