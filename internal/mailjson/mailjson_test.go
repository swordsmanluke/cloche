package mailjson

import (
	"bytes"
	"testing"

	pb "github.com/swordsmanluke/cloche/api/clochepb"
)

var full = &pb.MailMessageInfo{
	Id: "msg-1", Address: "uuid-mine", AddressAlias: "@task (a1)", Subject: "which db", Body: "line one\nline two",
	Sender: &pb.MailSender{Project: "proj", Task: "t-9", Run: "run-1", Step: "build", Address: "uuid-mine", Alias: "@task (a1)"},
	SentAt: "2026-12-20T10:00:00Z", Thread: "msg-0", ExpectsReply: true, ReplyId: "msg-2",
	ReadAt: "2026-12-20T11:00:00Z", AnsweredAt: "2026-12-20T12:00:00Z",
	Attachments: []*pb.MailAttachment{{Name: "notes.txt", Size: 12}},
	Answers:     []*pb.MailAnswer{{Id: "msg-0.1", Prompt: "Which db?", Text: "two\nlines", Author: "ann"}},
}

const fullMeta = `"id":"msg-1","address":"uuid-mine","address_alias":"@task (a1)",` +
	`"sender":{"project":"proj","task":"t-9","run":"run-1","step":"build","alias":"@task (a1)"},"sender_address":"uuid-mine",` +
	`"subject":"which db","sent_at":"2026-12-20T10:00:00Z","thread":"msg-0","expects_reply":true,"reply_id":"msg-2",` +
	`"read_at":"2026-12-20T11:00:00Z","answered_at":"2026-12-20T12:00:00Z","attachments":[{"name":"notes.txt","size":12}],`

const fullAnswers = `"answers":[{"id":"msg-0.1","prompt":"Which db?","selected":[],"other":"","text":"two\nlines","author":"ann"}]`

func TestWriteOne_CarriesMetadataAndBody(t *testing.T) {
	var buf bytes.Buffer
	if err := WriteOne(&buf, full); err != nil {
		t.Fatal(err)
	}
	want := "{" + fullMeta + `"body":"line one\nline two",` + fullAnswers + "}\n"
	if buf.String() != want {
		t.Errorf("got\n%s\nwant\n%s", buf.String(), want)
	}
	// an empty body is still a body key, so a reader need not guess
	buf.Reset()
	_ = WriteOne(&buf, &pb.MailMessageInfo{Id: "m"})
	if want := `{"id":"m","subject":"","expects_reply":false,"attachments":[],"body":"","answers":[]}` + "\n"; buf.String() != want {
		t.Errorf("minimal = %s", buf.String())
	}
}

func TestWriteList_CarriesMetadataWithoutBodies(t *testing.T) {
	var buf bytes.Buffer
	if err := WriteList(&buf, []*pb.MailMessageInfo{full, {Id: "m", Body: "secret body", Sender: &pb.MailSender{Human: "ann"}}}); err != nil {
		t.Fatal(err)
	}
	want := "[{" + fullMeta + fullAnswers + `},{"id":"m","sender":{"human":"ann"},"subject":"","expects_reply":false,"attachments":[],"answers":[]}]` + "\n"
	if buf.String() != want {
		t.Errorf("got\n%s\nwant\n%s", buf.String(), want)
	}
	buf.Reset()
	_ = WriteList(&buf, nil)
	if buf.String() != "[]\n" {
		t.Errorf("empty list = %q", buf.String())
	}
}
