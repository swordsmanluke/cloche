// Package mailjson is the JSON form of a mail message printed by
// `cloche mail` and `clo mail` (show --json, check --json), so both commands
// print one shape and one parser reads either.
package mailjson

import (
	"encoding/json"
	"fmt"
	"io"

	pb "github.com/swordsmanluke/cloche/api/clochepb"
)

// Answer is one answer of a question batch, in the answers-file format.
type Answer struct {
	ID       string   `json:"id"`
	Prompt   string   `json:"prompt"`
	Selected []string `json:"selected"`
	Other    string   `json:"other"`
	Text     string   `json:"text"`
	Author   string   `json:"author"`
}

// Sender is who sent a message: a person (human), or a step (project, task,
// run, step), with the alias of its task address when it has one.
type Sender struct {
	Human   string `json:"human,omitempty"`
	Project string `json:"project,omitempty"`
	Task    string `json:"task,omitempty"`
	Run     string `json:"run,omitempty"`
	Step    string `json:"step,omitempty"`
	Alias   string `json:"alias,omitempty"`
}

// Attachment names a file attached to a message.
type Attachment struct {
	Name string `json:"name"`
	Size int64  `json:"size"`
}

// Doc is one message. address and sender_address are task addresses (UUIDs),
// printed nowhere else; the daemon leaves another task's out for a step. Body
// is set only for a single message (show): a list (check) carries metadata,
// and each body is fetched with show.
type Doc struct {
	ID            string       `json:"id"`
	Address       string       `json:"address,omitempty"`
	AddressAlias  string       `json:"address_alias,omitempty"`
	Sender        *Sender      `json:"sender,omitempty"`
	SenderAddress string       `json:"sender_address,omitempty"`
	Subject       string       `json:"subject"`
	SentAt        string       `json:"sent_at,omitempty"`
	Thread        string       `json:"thread,omitempty"`
	ExpectsReply  bool         `json:"expects_reply"`
	ReplyID       string       `json:"reply_id,omitempty"`
	ReadAt        string       `json:"read_at,omitempty"`
	AnsweredAt    string       `json:"answered_at,omitempty"`
	Attachments   []Attachment `json:"attachments"`
	Body          *string      `json:"body,omitempty"`
	Answers       []Answer     `json:"answers"`
}

// Message builds the metadata form of m, without its body.
func Message(m *pb.MailMessageInfo) Doc {
	doc := Doc{
		ID: m.GetId(), Address: m.GetAddress(), AddressAlias: m.GetAddressAlias(),
		Subject: m.GetSubject(), SentAt: m.GetSentAt(), Thread: m.GetThread(),
		ExpectsReply: m.GetExpectsReply(), ReplyID: m.GetReplyId(),
		ReadAt: m.GetReadAt(), AnsweredAt: m.GetAnsweredAt(),
		Attachments: []Attachment{}, Answers: []Answer{},
	}
	if s := m.GetSender(); s != nil {
		doc.SenderAddress = s.GetAddress()
		doc.Sender = &Sender{Human: s.GetHuman(), Project: s.GetProject(), Task: s.GetTask(), Run: s.GetRun(), Step: s.GetStep(), Alias: s.GetAlias()}
	}
	for _, a := range m.GetAttachments() {
		doc.Attachments = append(doc.Attachments, Attachment{Name: a.GetName(), Size: a.GetSize()})
	}
	for _, a := range m.GetAnswers() {
		sel := a.GetSelected()
		if sel == nil {
			sel = []string{}
		}
		doc.Answers = append(doc.Answers, Answer{a.GetId(), a.GetPrompt(), sel, a.GetOther(), a.GetText(), a.GetAuthor()})
	}
	return doc
}

// WriteOne prints m as one JSON object on one line, with its body.
func WriteOne(w io.Writer, m *pb.MailMessageInfo) error {
	doc := Message(m)
	body := m.GetBody()
	doc.Body = &body
	return writeLine(w, doc)
}

// WriteList prints ms as a JSON list on one line ("[]" when empty), one entry
// per message, without bodies.
func WriteList(w io.Writer, ms []*pb.MailMessageInfo) error {
	docs := make([]Doc, 0, len(ms))
	for _, m := range ms {
		docs = append(docs, Message(m))
	}
	return writeLine(w, docs)
}

func writeLine(w io.Writer, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(w, "%s\n", data)
	return err
}
