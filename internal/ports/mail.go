package ports

import (
	"context"
	"errors"
	"fmt"

	"github.com/swordsmanluke/cloche/internal/domain"
)

var (
	// ErrMailNotFound is wrapped when a mailbox, address or message does not exist.
	ErrMailNotFound = errors.New("mail not found")
	// ErrMailExists is wrapped when a mailbox name or address is already taken.
	ErrMailExists = errors.New("mail already exists")
	// ErrMailAlreadyReplied is wrapped when a message already has a reply.
	ErrMailAlreadyReplied = errors.New("message already has a reply")
	// ErrMailInvalid is wrapped when a message or its answers break a rule:
	// a qa mailbox without a question batch, a general mailbox with one, or
	// answers that do not fit the batch.
	ErrMailInvalid = errors.New("invalid mail")
)

// MailboxNotEmptyError is returned by DeleteMailbox without force when the
// mailbox still holds messages. Callers read the count with errors.As.
type MailboxNotEmptyError struct {
	Name     string
	Messages int
}

func (e *MailboxNotEmptyError) Error() string {
	return fmt.Sprintf("mailbox %q holds %d message(s)", e.Name, e.Messages)
}

// DeletedMailbox describes what DeleteMailbox removed. Attachments are the
// stored files' records; the store never touches the files themselves.
type DeletedMailbox struct {
	Messages    int
	Attachments []domain.MailAttachment
}

// MailStore is the daemon-owned store of mailboxes, addresses and messages.
// Nothing in it is deleted except by DeleteMessage and DeleteMailbox.
type MailStore interface {
	// CreateMailbox creates a mailbox with all its addresses, or nothing.
	// A taken name or address wraps ErrMailExists.
	CreateMailbox(ctx context.Context, mb domain.Mailbox) error
	GetMailbox(ctx context.Context, name string) (domain.Mailbox, error)
	// ListMailboxes returns every mailbox with its addresses, ordered by name.
	ListMailboxes(ctx context.Context) ([]domain.Mailbox, error)
	// ListMessages returns all of a mailbox's messages, read and unread, oldest
	// first, without changing read state.
	ListMessages(ctx context.Context, mailbox string) ([]domain.MailMessage, error)
	// ResolveAddress returns the one mailbox an address points at.
	ResolveAddress(ctx context.Context, address string) (domain.Mailbox, error)
	// SendMessage stores a new message in a new thread and returns it with
	// its daemon-assigned id and thread. The address must exist. Types are
	// strict: a qa mailbox needs a question batch and a general mailbox
	// refuses one, both wrapping ErrMailInvalid. The stored batch has its
	// question ids assigned. The attachments are files already copied into the
	// daemon's store; the store records them with the message and never
	// touches the files.
	SendMessage(ctx context.Context, address string, sender domain.Sender, subject, body string, expectsReply bool, questions *domain.QuestionBatch, attachments ...domain.MailAttachment) (domain.MailMessage, error)
	// AnswerMessage records the answers to a message's question batch and
	// returns the message. It does not touch read state. A message with no
	// batch wraps ErrMailNotFound, one already answered wraps ErrMailExists,
	// and answers that do not fit the batch wrap ErrMailInvalid.
	AnswerMessage(ctx context.Context, id string, answers []domain.Answer) (domain.MailMessage, error)
	// ReadMailbox returns the mailbox's unread messages, oldest first, and
	// marks them read in the same operation.
	ReadMailbox(ctx context.Context, mailbox string) ([]domain.MailMessage, error)
	GetMessage(ctx context.Context, id string) (domain.MailMessage, error)
	// MarkRead marks one message read, keeping the time of an earlier read.
	// An unknown id wraps ErrMailNotFound.
	MarkRead(ctx context.Context, id string) error
	MarkUnread(ctx context.Context, id string) error
	// ReplyToMessage stores a message in the thread of the one it answers,
	// at the same address. A message has at most one reply.
	ReplyToMessage(ctx context.Context, toID string, sender domain.Sender, subject, body string, expectsReply bool) (domain.MailMessage, error)
	DeleteMessage(ctx context.Context, id string) error
	// DeleteMailbox deletes a mailbox with its addresses. A mailbox that
	// holds messages is refused with *MailboxNotEmptyError unless force is
	// set; with force its messages, replies, answers and attachment rows go
	// too, in one transaction. An unknown name wraps ErrMailNotFound.
	DeleteMailbox(ctx context.Context, name string, force bool) (DeletedMailbox, error)
	// ListUnansweredRequests returns a summary of every message that expects
	// a reply and has none, read or unread, ordered by mailbox name then
	// oldest first. It loads no bodies and changes no state.
	ListUnansweredRequests(ctx context.Context) ([]domain.MailReplyRequest, error)
	// TaskAddress returns the address of a task, minting it on first use (a
	// random UUID, stored with the project directory and task id). Every run
	// of the task shares it. Messages delivered to it live in the agents
	// mailbox; ListMessages and ReadMailbox also accept a task address in place
	// of a mailbox name, and then cover only that task's mail.
	TaskAddress(ctx context.Context, projectDir, taskID string) (domain.TaskAddress, error)
	// ListTaskAddresses returns every task address with its project directory
	// and task id (LatestAttempt is left empty).
	ListTaskAddresses(ctx context.Context) ([]domain.MailTask, error)
	// UnreadCounts returns the number of unread messages per mailbox name.
	// Mailboxes with none are absent. It does not mark anything read.
	UnreadCounts(ctx context.Context) (map[string]int, error)
}

// MailboxSummary is a mailbox's unread count and the subject of its newest
// message, read or not. A mailbox without mail may be absent from a result.
type MailboxSummary struct {
	Mailbox       string
	Unread        int
	NewestSubject string
}
