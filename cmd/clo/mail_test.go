package main

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	pb "github.com/swordsmanluke/cloche/api/clochepb"
	"github.com/swordsmanluke/cloche/internal/mailid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

type fakeMail struct {
	sent    *pb.SendMailRequest
	read    *pb.ReadMailboxRequest
	md      metadata.MD
	sendErr error
	msgs    []*pb.MailMessageInfo
	search  *pb.SearchMailRequest
	hits    []*pb.SearchMailHit
	reply   *pb.ReplyToMailRequest
	get     *pb.GetMailMessageRequest
}

func (f *fakeMail) GetMailMessage(ctx context.Context, in *pb.GetMailMessageRequest, _ ...grpc.CallOption) (*pb.MailMessageInfo, error) {
	f.md, _ = metadata.FromOutgoingContext(ctx)
	f.get = in
	if f.sendErr != nil {
		return nil, f.sendErr
	}
	return f.msgs[0], nil
}

func TestMailShow_PrintsOneMessageByIDWithRunIdentity(t *testing.T) {
	f := &fakeMail{msgs: []*pb.MailMessageInfo{{
		Id: "msg-9", Subject: "which db", Body: "line one\nline two", Address: "uuid-mine", AddressAlias: "@task (a1)",
		Sender: &pb.MailSender{Human: "ann"}, Thread: "msg-9", SentAt: "2026-12-20T10:00:00Z",
		Answers:     []*pb.MailAnswer{{Id: "msg-9.1", Prompt: "Which db?", Text: "two\nlines", Author: "ann"}},
		Attachments: []*pb.MailAttachment{{Name: "notes.txt", Size: 12}},
	}}}
	var out bytes.Buffer
	if err := mailCommand(context.Background(), f, []string{"show", "msg-9"}, strings.NewReader(""), &out, env); err != nil {
		t.Fatal(err)
	}
	if f.get.GetId() != "msg-9" || f.read != nil {
		t.Errorf("show sent %+v and read %+v; it must fetch by id and never check", f.get, f.read)
	}
	if got := f.md.Get(mailid.RunKey); len(got) != 1 || got[0] != "run-7" {
		t.Errorf("run identity = %v", got)
	}
	for _, want := range []string{"msg-9", "ann", "@task (a1)", "which db", "line one\nline two", "Which db?", "notes.txt"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("show output missing %q:\n%s", want, out.String())
		}
	}
	if strings.Contains(out.String(), "uuid-mine") {
		t.Errorf("text output shows the task address, not its alias:\n%s", out.String())
	}

	out.Reset()
	if err := mailCommand(context.Background(), f, []string{"show", "--json", "msg-9"}, strings.NewReader(""), &out, env); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"id":"msg-9"`, `"address":"uuid-mine"`, `"sender":{"human":"ann"}`, `"subject":"which db"`, `"body":"line one\nline two"`,
		`"attachments":[{"name":"notes.txt","size":12}]`, `"text":"two\nlines"`} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("show --json missing %s:\n%s", want, out.String())
		}
	}
}

func TestMailShow_UsageAndRefusal(t *testing.T) {
	for _, args := range [][]string{{"show"}, {"show", "a", "b"}} {
		if err := mailCommand(context.Background(), &fakeMail{}, args, strings.NewReader(""), &bytes.Buffer{}, env); err == nil || !strings.Contains(err.Error(), "clo mail show ID") {
			t.Errorf("%v: err = %v", args, err)
		}
	}
	f := &fakeMail{sendErr: status.Error(codes.PermissionDenied, "no message with that id")}
	err := mailCommand(context.Background(), f, []string{"show", "msg-1"}, strings.NewReader(""), &bytes.Buffer{}, env)
	if err == nil || err.Error() != "no message with that id" {
		t.Errorf("err = %v", err)
	}
}

func (f *fakeMail) SendMail(ctx context.Context, in *pb.SendMailRequest, _ ...grpc.CallOption) (*pb.MailMessageInfo, error) {
	f.md, _ = metadata.FromOutgoingContext(ctx)
	f.sent = in
	if f.sendErr != nil {
		return nil, f.sendErr
	}
	return &pb.MailMessageInfo{Id: "msg-1"}, nil
}

func (f *fakeMail) ReadMailbox(ctx context.Context, in *pb.ReadMailboxRequest, _ ...grpc.CallOption) (*pb.ReadMailboxResponse, error) {
	f.md, _ = metadata.FromOutgoingContext(ctx)
	f.read = in
	if f.sendErr != nil {
		return nil, f.sendErr
	}
	return &pb.ReadMailboxResponse{Messages: f.msgs}, nil
}

func (f *fakeMail) ReplyToMail(ctx context.Context, in *pb.ReplyToMailRequest, _ ...grpc.CallOption) (*pb.MailMessageInfo, error) {
	f.md, _ = metadata.FromOutgoingContext(ctx)
	f.reply = in
	return &pb.MailMessageInfo{Id: "msg-2"}, f.sendErr
}

var env = mailEnv{RunID: "run-7", Step: "build", Secret: "sec-7"}

func TestMailSend_BuildsRequestWithRunIdentity(t *testing.T) {
	f := &fakeMail{}
	var out bytes.Buffer
	err := mailCommand(context.Background(), f, []string{"send", "@alerts", "--subject", "hi", "--body", "text", "--expects-reply"}, strings.NewReader(""), &out, env)
	if err != nil {
		t.Fatal(err)
	}
	if f.sent.Address != "@alerts" || f.sent.Subject != "hi" || f.sent.Body != "text" || !f.sent.ExpectsReply {
		t.Fatalf("request = %+v", f.sent)
	}
	if f.sent.Sender != nil {
		t.Fatalf("clo must not claim a sender: %+v", f.sent.Sender)
	}
	if f.md.Get(mailid.RunKey)[0] != "run-7" || f.md.Get(mailid.StepKey)[0] != "build" || f.md.Get(mailid.SecretKey)[0] != "sec-7" {
		t.Fatalf("metadata = %v", f.md)
	}
	if !strings.Contains(out.String(), "msg-1") {
		t.Fatalf("output = %q", out.String())
	}
}

func TestMailSend_BodyFromStdin(t *testing.T) {
	f := &fakeMail{}
	if err := mailCommand(context.Background(), f, []string{"send", "@a", "--subject", "s"}, strings.NewReader("piped"), &bytes.Buffer{}, env); err != nil {
		t.Fatal(err)
	}
	if f.sent.Body != "piped" {
		t.Fatalf("body = %q", f.sent.Body)
	}
}

func TestMailCheck_DefaultsToProjectMailbox(t *testing.T) {
	f := &fakeMail{msgs: []*pb.MailMessageInfo{{Id: "m1", Subject: "hello", Body: "body", Sender: &pb.MailSender{Human: "lucas"}}}}
	var out bytes.Buffer
	if err := mailCommand(context.Background(), f, []string{"check"}, nil, &out, env); err != nil {
		t.Fatal(err)
	}
	if f.read.Mailbox != "" {
		t.Fatalf("mailbox = %q, want empty (the daemon picks the project mailbox)", f.read.Mailbox)
	}
	if !strings.Contains(out.String(), "hello") || !strings.Contains(out.String(), "lucas") {
		t.Fatalf("output = %q", out.String())
	}
	for _, args := range [][]string{{"check", "notes"}, {"check", "--mailbox", "notes"}} {
		if err := mailCommand(context.Background(), f, args, nil, &bytes.Buffer{}, env); err != nil {
			t.Fatal(err)
		}
		if f.read.Mailbox != "notes" {
			t.Fatalf("%v: mailbox = %q", args, f.read.Mailbox)
		}
	}
	f.msgs = nil
	out.Reset()
	mailCommand(context.Background(), f, []string{"check"}, nil, &out, env)
	if !strings.Contains(out.String(), "no new mail") {
		t.Fatalf("output = %q", out.String())
	}
}

func TestMail_RefusalIsReturnedAsPlainMessage(t *testing.T) {
	msg := `workflow "dev" may not send to "@x": list it under send in the workflow's mail block`
	f := &fakeMail{sendErr: status.Error(codes.PermissionDenied, msg)}
	err := mailCommand(context.Background(), f, []string{"send", "@x", "--subject", "s", "--body", "b"}, nil, &bytes.Buffer{}, env)
	if err == nil || err.Error() != msg {
		t.Fatalf("err = %v", err)
	}
	err = mailCommand(context.Background(), f, []string{"check", "secret"}, nil, &bytes.Buffer{}, env)
	if err == nil || !strings.Contains(err.Error(), "mail block") {
		t.Fatalf("err = %v", err)
	}
	f.sendErr = errors.New("boom")
	if err := mailCommand(context.Background(), f, []string{"check"}, nil, &bytes.Buffer{}, env); err == nil {
		t.Fatal("transport error swallowed")
	}
}

func TestMail_Usage(t *testing.T) {
	f := &fakeMail{}
	for _, args := range [][]string{nil, {"bogus"}, {"send"}, {"send", "a", "b"}, {"check", "a", "b"}} {
		if err := mailCommand(context.Background(), f, args, strings.NewReader(""), &bytes.Buffer{}, env); err == nil {
			t.Errorf("%v accepted", args)
		}
	}
	if f.sent != nil || f.read != nil {
		t.Fatal("a bad command reached the daemon")
	}
}

func (f *fakeMail) SearchMail(ctx context.Context, in *pb.SearchMailRequest, _ ...grpc.CallOption) (*pb.SearchMailResponse, error) {
	f.md, _ = metadata.FromOutgoingContext(ctx)
	f.search = in
	if f.sendErr != nil {
		return nil, f.sendErr
	}
	return &pb.SearchMailResponse{Hits: f.hits}, nil
}

func TestMailSearch_SendsQueryWithRunIdentityAndPrintsHits(t *testing.T) {
	f := &fakeMail{hits: []*pb.SearchMailHit{{Mailbox: "notes",
		Message: &pb.MailMessageInfo{Id: "m1", Subject: "db", Sender: &pb.MailSender{Human: "lucas"},
			Answers: []*pb.MailAnswer{{Id: "q1", Prompt: "Which?", Text: "jsonb"}}},
		Replies: []*pb.MailMessageInfo{{Id: "m2", Subject: "Re: db", Body: "approved"}}}}}
	var out bytes.Buffer
	if err := mailCommand(context.Background(), f, []string{"search", "approved", "--mailbox", "notes", "jsonb"}, strings.NewReader(""), &out, env); err != nil {
		t.Fatal(err)
	}
	if f.search.Query != "approved jsonb" || f.search.Mailbox != "notes" {
		t.Errorf("request = %+v", f.search)
	}
	if r := f.md.Get(mailid.RunKey); len(r) == 0 || r[0] != "run-7" {
		t.Errorf("run identity not sent: %v", f.md)
	}
	for _, want := range []string{"Mailbox: notes", "m1", "jsonb", "m2", "approved"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, out.String())
		}
	}
}

func TestMailSearch_NoResultsAndNoWords(t *testing.T) {
	f := &fakeMail{}
	var out bytes.Buffer
	if err := mailCommand(context.Background(), f, []string{"search", "x"}, strings.NewReader(""), &out, env); err != nil || !strings.Contains(out.String(), "no results") {
		t.Fatalf("out=%q err=%v", out.String(), err)
	}
	f = &fakeMail{}
	if err := mailCommand(context.Background(), f, []string{"search"}, strings.NewReader(""), &out, env); err == nil || f.search != nil {
		t.Errorf("err=%v search=%v", err, f.search)
	}
}

func TestMailSend_Attach(t *testing.T) {
	f := &fakeMail{}
	var out bytes.Buffer
	err := mailCommand(context.Background(), f, []string{"send", "--attach", ".cloche/runs/run-7/a.txt", "@alerts", "--subject", "s", "--body", "b", "--attach", "/workspace/.cloche/runs/run-7/b/c.txt"}, strings.NewReader(""), &out, env)
	if err != nil {
		t.Fatal(err)
	}
	if got := f.sent.AttachPaths; len(got) != 2 || got[0] != "a.txt" || got[1] != "b/c.txt" {
		t.Fatalf("AttachPaths = %v", got)
	}
	f = &fakeMail{}
	if err := mailCommand(context.Background(), f, []string{"send", "@alerts", "--subject", "s", "--body", "b"}, strings.NewReader(""), &out, env); err != nil {
		t.Fatal(err)
	}
	if len(f.sent.AttachPaths) != 0 {
		t.Fatalf("AttachPaths = %v", f.sent.AttachPaths)
	}
}

func TestMailSend_AttachRejected(t *testing.T) {
	for _, p := range []string{"src/a.txt", "/etc/passwd", "/workspace/.cloche/runs/other/a.txt"} {
		f := &fakeMail{}
		err := mailCommand(context.Background(), f, []string{"send", "@alerts", "--subject", "s", "--body", "b", "--attach", p}, strings.NewReader(""), &bytes.Buffer{}, env)
		if err == nil || f.sent != nil {
			t.Errorf("%s: err=%v sent=%v", p, err, f.sent)
		}
	}
	f := &fakeMail{}
	err := mailCommand(context.Background(), f, []string{"send", "@alerts", "--subject", "s", "--body", "b", "--attach", "a.txt"}, strings.NewReader(""), &bytes.Buffer{}, mailEnv{})
	if err == nil || !strings.Contains(err.Error(), "CLOCHE_RUN_ID") || f.sent != nil {
		t.Errorf("no run id: err=%v sent=%v", err, f.sent)
	}
}

func TestMapAttachPath(t *testing.T) {
	ok := map[string]string{
		".cloche/runs/run-77/out/a.txt":                 "out/a.txt",
		"./.cloche/runs/run-77/a.txt":                   "a.txt",
		"/workspace/.cloche/runs/run-77/out/a.txt":      "out/a.txt",
		"/workspace/.cloche/runs/run-77/x/../out/a.txt": "out/a.txt",
	}
	for in, want := range ok {
		if got, err := mapAttachPath("run-77", in); err != nil || got != want {
			t.Errorf("%q = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{"src/a.txt", "../x", "a.txt", ".cloche/runs/run-77", "/workspace/.cloche/runs/run-77", "/workspace/.cloche/runs/run-77/../run-78/a",
		"/workspace/.cloche/runs/run-7/a", "/etc/passwd", "/workspace/.cloche/runs/run-77/../../../etc/passwd", ""} {
		if got, err := mapAttachPath("run-77", in); err == nil {
			t.Errorf("%q accepted: %q", in, got)
		}
	}
	if _, err := mapAttachPath("", "a"); err == nil {
		t.Error("empty run id accepted")
	}
}

// Deleting a mailbox is a host command: clo has no such subcommand.
func TestMail_NoDeleteMailbox(t *testing.T) {
	f := &fakeMail{}
	err := mailCommand(context.Background(), f, []string{"delete-mailbox", "proj"}, strings.NewReader(""), &bytes.Buffer{}, env)
	if err == nil || !strings.Contains(err.Error(), "unknown mail subcommand") {
		t.Fatalf("err = %v", err)
	}
	if strings.Contains(mailUsage, "delete") {
		t.Errorf("usage lists delete: %s", mailUsage)
	}
}

func TestMailCheck_ExpectsReplyClearedByAnswer(t *testing.T) {
	for _, tc := range []struct {
		answered string
		want     bool
	}{{"", true}, {"2026-12-20T10:00:00Z", false}} {
		f := &fakeMail{msgs: []*pb.MailMessageInfo{{Id: "m1", Subject: "q", ExpectsReply: true, AnsweredAt: tc.answered}}}
		var out bytes.Buffer
		if err := mailCommand(context.Background(), f, []string{"check"}, nil, &out, env); err != nil {
			t.Fatal(err)
		}
		if got := strings.Contains(out.String(), "Expects: a reply"); got != tc.want {
			t.Errorf("answered=%q: Expects line = %v, want %v\n%s", tc.answered, got, tc.want, out.String())
		}
	}
}

func TestMailReply_SendsOnlyTheIdBodyAndRunIdentity(t *testing.T) {
	f := &fakeMail{}
	var out bytes.Buffer
	err := mailCommand(context.Background(), f, []string{"reply", "msg-9", "--body", "pong", "--subject", "re"}, strings.NewReader(""), &out, env)
	if err != nil {
		t.Fatal(err)
	}
	if f.reply.ToId != "msg-9" || f.reply.Body != "pong" || f.reply.Subject != "re" || f.reply.Sender != nil {
		t.Fatalf("request = %+v", f.reply)
	}
	if f.md.Get(mailid.RunKey)[0] != "run-7" || f.md.Get(mailid.SecretKey)[0] != "sec-7" {
		t.Fatalf("metadata = %v", f.md)
	}
	if !strings.Contains(out.String(), "msg-2") {
		t.Errorf("output = %q", out.String())
	}
	if err := mailCommand(context.Background(), f, []string{"reply"}, strings.NewReader(""), &out, env); err == nil {
		t.Error("reply without an id: want usage")
	}
}

func TestMailCheck_NoMailboxChecksTheStepsOwnAddress(t *testing.T) {
	f := &fakeMail{msgs: []*pb.MailMessageInfo{{Id: "m-1", Subject: "hi", Address: "0a1b2c3d-4e5f-4a1b-8c2d-3e4f5a6b7c8d", AddressAlias: "@task-1 (6gom)",
		Sender: &pb.MailSender{Human: "lucas"}}}}
	var out bytes.Buffer
	if err := mailCommand(context.Background(), f, []string{"check"}, strings.NewReader(""), &out, env); err != nil {
		t.Fatal(err)
	}
	if f.read.Mailbox != "" {
		t.Errorf("mailbox = %q, want none", f.read.Mailbox)
	}
	if !strings.Contains(out.String(), "@task-1 (6gom)") || strings.Contains(out.String(), "0a1b2c3d") {
		t.Errorf("output = %q: want the alias and no UUID", out.String())
	}
}

func TestMailCheck_JSON(t *testing.T) {
	f := &fakeMail{msgs: []*pb.MailMessageInfo{
		{Id: "msg-1", Address: "uuid-mine", Answers: []*pb.MailAnswer{{Id: "msg-0.1", Prompt: "Which db?", Selected: []string{"sqlite"}, Text: "two\nlines", Author: "ann"}}},
		{Id: "msg-2", Subject: "plain", Body: "do not list me"},
	}}
	var out bytes.Buffer
	if err := mailCommand(context.Background(), f, []string{"check", "--json", "notes"}, strings.NewReader(""), &out, env); err != nil {
		t.Fatal(err)
	}
	if f.read.GetMailbox() != "notes" {
		t.Errorf("mailbox = %q", f.read.GetMailbox())
	}
	for _, want := range []string{`"id":"msg-1"`, `"address":"uuid-mine"`, `"selected":["sqlite"]`, `"text":"two\nlines"`, `"id":"msg-2"`, `"subject":"plain"`} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("check --json missing %s:\n%s", want, out.String())
		}
	}
	// a list carries metadata only: bodies are read one at a time with show
	if strings.Contains(out.String(), `"body"`) || strings.Contains(out.String(), "do not list me") {
		t.Errorf("check --json carries a body:\n%s", out.String())
	}
	// no new mail is an empty list, not prose
	out.Reset()
	if err := mailCommand(context.Background(), &fakeMail{}, []string{"check", "--json"}, strings.NewReader(""), &out, env); err != nil {
		t.Fatal(err)
	}
	if out.String() != "[]\n" {
		t.Errorf("empty check --json = %q", out.String())
	}
}
