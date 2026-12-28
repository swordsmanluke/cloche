package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	pb "github.com/swordsmanluke/cloche/api/clochepb"
	"github.com/swordsmanluke/cloche/internal/mailjson"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// fakeMailClient records mail RPCs. Unset responses are zero values.
type fakeMailClient struct {
	pb.ClocheServiceClient // nil: any other RPC panics, which a test would notice

	calls []string

	create  *pb.CreateMailboxRequest
	send    *pb.SendMailRequest
	answer  *pb.AnswerMailRequest
	reply   *pb.ReplyToMailRequest
	unread  *pb.MarkMailUnreadRequest
	del     *pb.DeleteMailMessageRequest
	delBox  *pb.DeleteMailboxRequest
	boxMsgs int32
	boxErr  error
	search  *pb.SearchMailRequest
	read    *pb.ReadMailboxRequest
	list    *pb.ListMailMessagesRequest
	hits    []*pb.SearchMailHit

	boxes    []*pb.MailboxInfo
	messages []*pb.MailMessageInfo
	msg      *pb.MailMessageInfo
	err      error
}

func (f *fakeMailClient) CreateMailbox(_ context.Context, in *pb.CreateMailboxRequest, _ ...grpc.CallOption) (*pb.MailboxInfo, error) {
	f.calls, f.create = append(f.calls, "CreateMailbox"), in
	return &pb.MailboxInfo{Name: in.Name, Type: in.Type, Addresses: in.Addresses}, f.err
}
func (f *fakeMailClient) ListMailboxes(context.Context, *pb.ListMailboxesRequest, ...grpc.CallOption) (*pb.ListMailboxesResponse, error) {
	f.calls = append(f.calls, "ListMailboxes")
	return &pb.ListMailboxesResponse{Mailboxes: f.boxes}, f.err
}
func (f *fakeMailClient) ListMailMessages(_ context.Context, in *pb.ListMailMessagesRequest, _ ...grpc.CallOption) (*pb.ListMailMessagesResponse, error) {
	f.calls, f.list = append(f.calls, "ListMailMessages"), in
	return &pb.ListMailMessagesResponse{Messages: f.messages}, f.err
}
func (f *fakeMailClient) ReadMailbox(_ context.Context, in *pb.ReadMailboxRequest, _ ...grpc.CallOption) (*pb.ReadMailboxResponse, error) {
	f.calls, f.read = append(f.calls, "ReadMailbox"), in
	return &pb.ReadMailboxResponse{Messages: f.messages}, f.err
}
func (f *fakeMailClient) GetMailMessage(context.Context, *pb.GetMailMessageRequest, ...grpc.CallOption) (*pb.MailMessageInfo, error) {
	f.calls = append(f.calls, "GetMailMessage")
	return f.msg, f.err
}
func (f *fakeMailClient) SendMail(_ context.Context, in *pb.SendMailRequest, _ ...grpc.CallOption) (*pb.MailMessageInfo, error) {
	f.calls, f.send = append(f.calls, "SendMail"), in
	return &pb.MailMessageInfo{Id: "m-1"}, f.err
}
func (f *fakeMailClient) ReplyToMail(_ context.Context, in *pb.ReplyToMailRequest, _ ...grpc.CallOption) (*pb.MailMessageInfo, error) {
	f.calls, f.reply = append(f.calls, "ReplyToMail"), in
	return &pb.MailMessageInfo{Id: "m-2"}, f.err
}
func (f *fakeMailClient) MarkMailUnread(_ context.Context, in *pb.MarkMailUnreadRequest, _ ...grpc.CallOption) (*pb.MarkMailUnreadResponse, error) {
	f.calls, f.unread = append(f.calls, "MarkMailUnread"), in
	return &pb.MarkMailUnreadResponse{}, f.err
}
func (f *fakeMailClient) DeleteMailMessage(_ context.Context, in *pb.DeleteMailMessageRequest, _ ...grpc.CallOption) (*pb.DeleteMailMessageResponse, error) {
	f.calls, f.del = append(f.calls, "DeleteMailMessage"), in
	return &pb.DeleteMailMessageResponse{}, f.err
}

func (f *fakeMailClient) DeleteMailbox(_ context.Context, in *pb.DeleteMailboxRequest, _ ...grpc.CallOption) (*pb.DeleteMailboxResponse, error) {
	f.calls, f.delBox = append(f.calls, "DeleteMailbox"), in
	if f.boxErr != nil {
		return nil, f.boxErr
	}
	return &pb.DeleteMailboxResponse{MessagesDeleted: f.boxMsgs}, f.err
}

func (f *fakeMailClient) AnswerMail(_ context.Context, in *pb.AnswerMailRequest, _ ...grpc.CallOption) (*pb.MailMessageInfo, error) {
	f.calls, f.answer = append(f.calls, "AnswerMail"), in
	return &pb.MailMessageInfo{Id: in.Id}, f.err
}

func runMail(f *fakeMailClient, stdin string, args ...string) (string, error) {
	var out bytes.Buffer
	err := mailCommand(context.Background(), f, args, strings.NewReader(stdin), &out, "lucas")
	return out.String(), err
}

func TestMailCreate(t *testing.T) {
	f := &fakeMailClient{}
	if _, err := runMail(f, "", "create", "ops", "--type", "qa", "--address", "@a", "--address", "@b"); err != nil {
		t.Fatal(err)
	}
	if f.create.Name != "ops" || f.create.Type != "qa" || strings.Join(f.create.Addresses, ",") != "@a,@b" {
		t.Errorf("request = %+v", f.create)
	}

	f = &fakeMailClient{}
	if _, err := runMail(f, "", "create", "ops"); err != nil {
		t.Fatal(err)
	}
	if f.create.Type != "general" || strings.Join(f.create.Addresses, ",") != "@ops" {
		t.Errorf("defaults = %+v", f.create)
	}
}

func TestMailCreateUsageErrorsMakeNoRPC(t *testing.T) {
	for _, args := range [][]string{
		{"create"},
		{"create", "ops", "--type", "bogus"},
		{"create", "a", "b"},
		{"send"},
		{"send", "@a", "--subject", "s", "--body", "b", "extra"},
		{"show"},
		{"reply"},
		{"unread"},
		{"delete"},
		{"delete-mailbox"},
		{"delete-mailbox", "a", "b"},
		{"list"},
	} {
		f := &fakeMailClient{}
		if _, err := runMail(f, "", args...); err == nil {
			t.Errorf("%v: no error", args)
		}
		if len(f.calls) != 0 {
			t.Errorf("%v: made RPCs %v", args, f.calls)
		}
	}
}

func TestMailBoxesAndListDoNotRead(t *testing.T) {
	f := &fakeMailClient{
		boxes: []*pb.MailboxInfo{{Name: "ops", Type: "general", Addresses: []string{"@ops", "@oncall"}}},
		messages: []*pb.MailMessageInfo{
			{Id: "m-1", Sender: &pb.MailSender{Human: "lucas"}, Subject: "first", ReadAt: "2026-01-01T00:00:00Z"},
			{Id: "m-2", Sender: &pb.MailSender{Project: "p", Run: "r1", Step: "s"}, Subject: "second"},
		},
	}
	out, err := runMail(f, "", "boxes")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"ops", "general", "@ops", "@oncall"} {
		if !strings.Contains(out, want) {
			t.Errorf("boxes output missing %q:\n%s", want, out)
		}
	}
	out, err = runMail(f, "", "list", "ops")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"m-1", "lucas", "first", "m-2", "second", "unread"} {
		if !strings.Contains(out, want) {
			t.Errorf("list output missing %q:\n%s", want, out)
		}
	}
	for _, c := range f.calls {
		if c == "ReadMailbox" {
			t.Fatal("list called ReadMailbox")
		}
	}
}

func TestMailShow(t *testing.T) {
	f := &fakeMailClient{msg: &pb.MailMessageInfo{
		Id: "m-1", Thread: "t-9", Address: "@ops", Sender: &pb.MailSender{Human: "ann"},
		Subject: "hello", Body: "the body text", ReplyId: "m-7", ExpectsReply: true,
	}}
	out, err := runMail(f, "", "show", "m-1")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"ann", "hello", "the body text", "t-9", "m-7"} {
		if !strings.Contains(out, want) {
			t.Errorf("show output missing %q:\n%s", want, out)
		}
	}

	f = &fakeMailClient{err: status.Error(codes.NotFound, `message "zz": mail not found`)}
	_, err = runMail(f, "", "show", "zz")
	if err == nil || !strings.Contains(err.Error(), "mail not found") || strings.Contains(err.Error(), "rpc error") {
		t.Errorf("err = %v", err)
	}
}

func TestMailSend(t *testing.T) {
	f := &fakeMailClient{}
	out, err := runMail(f, "", "send", "@ops", "--subject", "S", "--body", "B", "--expects-reply")
	if err != nil {
		t.Fatal(err)
	}
	r := f.send
	if r.Address != "@ops" || r.Subject != "S" || r.Body != "B" || !r.ExpectsReply || r.Sender.GetHuman() != "lucas" || r.Sender.GetProject() != "" {
		t.Errorf("request = %+v", r)
	}
	if !strings.Contains(out, "m-1") {
		t.Errorf("output = %q", out)
	}

	f = &fakeMailClient{}
	if _, err := runMail(f, "from stdin\nline 2\n", "send", "@ops", "--subject", "S"); err != nil {
		t.Fatal(err)
	}
	if f.send.Body != "from stdin\nline 2\n" || f.send.ExpectsReply {
		t.Errorf("request = %+v", f.send)
	}
}

func TestMailReply(t *testing.T) {
	f := &fakeMailClient{}
	if _, err := runMail(f, "", "reply", "m-1", "--body", "B"); err != nil {
		t.Fatal(err)
	}
	if f.reply.ToId != "m-1" || f.reply.Body != "B" || f.reply.Sender.GetHuman() != "lucas" {
		t.Errorf("request = %+v", f.reply)
	}

	f = &fakeMailClient{err: status.Error(codes.AlreadyExists, `message "m-1": message already has a reply`)}
	_, err := runMail(f, "", "reply", "m-1", "--body", "B")
	if err == nil || !strings.Contains(err.Error(), "already has a reply") {
		t.Errorf("err = %v", err)
	}
}

func TestMailUnreadAndDelete(t *testing.T) {
	f := &fakeMailClient{}
	out, err := runMail(f, "", "unread", "m-1")
	if err != nil || f.unread.Id != "m-1" || len(f.calls) != 1 || !strings.Contains(out, "m-1") {
		t.Errorf("unread: %v %+v %v %q", err, f.unread, f.calls, out)
	}
	f = &fakeMailClient{}
	out, err = runMail(f, "", "delete", "m-1")
	if err != nil || f.del.Id != "m-1" || len(f.calls) != 1 || !strings.Contains(out, "m-1") {
		t.Errorf("delete: %v %+v %v %q", err, f.del, f.calls, out)
	}
}

func TestMailUnknownSubcommand(t *testing.T) {
	_, err := runMail(&fakeMailClient{}, "", "frobnicate")
	if err == nil {
		t.Fatal("no error")
	}
	for _, want := range []string{"frobnicate", "create", "boxes", "list", "show", "send", "check", "reply", "unread", "delete"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q missing %q", err, want)
		}
	}
	if _, err := runMail(&fakeMailClient{}, ""); err == nil {
		t.Error("no subcommand: no error")
	}
}

func TestMailHelpRegistered(t *testing.T) {
	if subcommandHelp["mail"] == "" {
		t.Fatal("no help text for mail")
	}
}

// USAGE.md must document every mail subcommand, under a cloche mail heading.
func TestUsageDocumentsMailCommands(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "docs", "USAGE.md"))
	if err != nil {
		t.Fatal(err)
	}
	doc := string(data)
	i := strings.Index(doc, "### `cloche mail`")
	if i < 0 {
		t.Fatal("USAGE.md has no cloche mail section")
	}
	section := doc[i+1:]
	if j := strings.Index(section, "\n### "); j >= 0 {
		section = section[:j]
	}
	for _, sub := range mailSubcommands {
		if !strings.Contains(section, "cloche mail "+sub) {
			t.Errorf("USAGE.md cloche mail section does not mention %q", sub)
		}
	}
}

func withTerminalStdin(t *testing.T, isTerm bool) {
	old := stdinIsTerminal
	stdinIsTerminal = func(io.Reader) bool { return isTerm }
	t.Cleanup(func() { stdinIsTerminal = old })
}

type failReader struct{ t *testing.T }

func (r failReader) Read([]byte) (int, error) {
	r.t.Error("stdin was read")
	return 0, io.EOF
}

func TestMailBodyFromTerminalIsAnError(t *testing.T) {
	withTerminalStdin(t, true)
	f := &fakeMailClient{}
	var out bytes.Buffer
	err := mailCommand(context.Background(), f, []string{"send", "@ops", "--subject", "S"}, failReader{t}, &out, "lucas")
	if err == nil || !strings.Contains(err.Error(), "--body") {
		t.Errorf("err = %v", err)
	}
	if len(f.calls) != 0 {
		t.Errorf("calls = %v", f.calls)
	}
	// --body (even empty) never touches the terminal.
	if err := mailCommand(context.Background(), f, []string{"send", "@ops", "--subject", "S", "--body", ""}, failReader{t}, &out, "lucas"); err != nil {
		t.Fatal(err)
	}
}

func TestMailSendRequiresSubject(t *testing.T) {
	for _, args := range [][]string{
		{"send", "@ops", "--body", "B"},
		{"send", "@ops", "--subject", "", "--body", "B"},
	} {
		f := &fakeMailClient{}
		_, err := runMail(f, "", args...)
		if err == nil || !strings.Contains(err.Error(), "--subject") {
			t.Errorf("%v: err = %v", args, err)
		}
		if len(f.calls) != 0 {
			t.Errorf("%v: calls = %v", args, f.calls)
		}
	}
}

func writeTemp(t *testing.T, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "f.json")
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestMailShowQuestionBatch(t *testing.T) {
	f := &fakeMailClient{msg: &pb.MailMessageInfo{
		Id: "m-1", Address: "@qa", Sender: &pb.MailSender{Human: "ann"}, Subject: "ask",
		Questions: &pb.MailQuestionBatch{Title: "Pick one", Context: "some context", Questions: []*pb.MailQuestion{
			{Id: "m-1.1", Prompt: "Which db?", Detail: "long detail", Options: []*pb.MailQuestionOption{{Label: "sqlite", Description: "small", Recommended: true}}},
		}},
		Answers:    []*pb.MailAnswer{{Id: "m-1.1", Prompt: "Which db?", Selected: []string{"sqlite"}, Text: "because", Author: "ann"}},
		AnsweredAt: "2026-12-20T10:00:00Z",
	}}
	out, err := runMail(f, "", "show", "m-1")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Pick one", "some context", "m-1.1", "Which db?", "long detail", "sqlite", "small", "recommended", "Answers:", "because", "ann"} {
		if !strings.Contains(out, want) {
			t.Errorf("show output missing %q:\n%s", want, out)
		}
	}
	if strings.Join(f.calls, ",") != "GetMailMessage" {
		t.Errorf("show made calls %v; it must not read or answer", f.calls)
	}
}

func TestMailSendQuestions(t *testing.T) {
	f := &fakeMailClient{}
	file := writeTemp(t, `{"title":"T","context":"c","questions":[{"prompt":"p","detail":"d","options":[{"label":"a","description":"da"}],"docs":["x"],"attach":"f"},{"prompt":"p2","attach":["g","h"]}]}`)
	if _, err := runMail(f, "", "send", "@qa", "--subject", "s", "--questions", file); err != nil {
		t.Fatal(err)
	}
	b := f.send.GetQuestions()
	if b == nil || b.Title != "T" || b.Context != "c" || len(b.Questions) != 2 {
		t.Fatalf("batch = %+v", b)
	}
	q := b.Questions[0]
	if q.Prompt != "p" || q.Detail != "d" || strings.Join(q.Attach, ",") != "f" || strings.Join(b.Questions[1].Attach, ",") != "g,h" || len(q.Docs) != 1 || q.Options[0].Label != "a" || q.Options[0].Description != "da" {
		t.Errorf("question = %+v", q)
	}

	for name, path := range map[string]string{
		"missing": filepath.Join(t.TempDir(), "none.json"),
		"invalid": writeTemp(t, `{"title":"T","questions":[]}`),
		"garbage": writeTemp(t, `nope`),
	} {
		f = &fakeMailClient{}
		if _, err := runMail(f, "", "send", "@qa", "--subject", "s", "--questions", path); err == nil || len(f.calls) != 0 {
			t.Errorf("%s: err=%v calls=%v", name, err, f.calls)
		}
	}

	f = &fakeMailClient{err: status.Error(codes.InvalidArgument, "a general mailbox does not take a question batch")}
	_, err := runMail(f, "", "send", "@gen", "--subject", "s", "--questions", file)
	if err == nil || !strings.Contains(err.Error(), "does not take a question batch") {
		t.Errorf("err = %v", err)
	}
}

func TestMailAnswer(t *testing.T) {
	f := &fakeMailClient{}
	file := writeTemp(t, `[{"id":"m-1.1","prompt":"p","selected":["a"],"other":"","text":"t","author":"ann"}]`)
	if _, err := runMail(f, "", "answer", "m-1", "--answers", file); err != nil {
		t.Fatal(err)
	}
	if f.answer == nil || f.answer.Id != "m-1" || len(f.answer.Answers) != 1 {
		t.Fatalf("request = %+v", f.answer)
	}
	a := f.answer.Answers[0]
	if a.Id != "m-1.1" || a.Prompt != "p" || a.Selected[0] != "a" || a.Text != "t" || a.Author != "ann" {
		t.Errorf("answer = %+v", a)
	}
	for name, args := range map[string][]string{
		"no file": {"answer", "m-1"},
		"missing": {"answer", "m-1", "--answers", filepath.Join(t.TempDir(), "none.json")},
		"garbage": {"answer", "m-1", "--answers", writeTemp(t, `{"id":1}`)},
		"unknown": {"answer", "m-1", "--answers", writeTemp(t, `[{"id":"x","bogus":1}]`)},
	} {
		f = &fakeMailClient{}
		if _, err := runMail(f, "", args...); err == nil || len(f.calls) != 0 {
			t.Errorf("%s: err=%v calls=%v", name, err, f.calls)
		}
	}
}

// chunkClient streams fixed chunks, or an error when the name is unknown.
type chunkStream struct {
	grpc.ClientStream
	chunks [][]byte
}

func (c *chunkStream) Recv() (*pb.MailAttachmentChunk, error) {
	if len(c.chunks) == 0 {
		return nil, io.EOF
	}
	d := c.chunks[0]
	c.chunks = c.chunks[1:]
	return &pb.MailAttachmentChunk{Data: d}, nil
}

type attachClient struct {
	fakeMailClient
	req *pb.GetMailAttachmentRequest
}

func (a *attachClient) GetMailAttachment(_ context.Context, in *pb.GetMailAttachmentRequest, _ ...grpc.CallOption) (grpc.ServerStreamingClient[pb.MailAttachmentChunk], error) {
	a.req = in
	if in.Name != "notes.txt" {
		return nil, status.Error(codes.NotFound, "message m1 has no attachment \""+in.Name+"\"")
	}
	return &chunkStream{chunks: [][]byte{[]byte("hel"), []byte("lo")}}, nil
}

func TestMailShow_ListsAttachments(t *testing.T) {
	f := &fakeMailClient{msg: &pb.MailMessageInfo{Id: "m1", Attachments: []*pb.MailAttachment{{Name: "notes.txt", Size: 5}, {Name: "b.bin", Size: 0}}}}
	out, err := runMail(f, "", "show", "m1")
	if err != nil || !strings.Contains(out, "notes.txt (5 bytes)") || !strings.Contains(out, "b.bin (0 bytes)") {
		t.Fatalf("out %q err %v", out, err)
	}
}

func TestMailShow_WritesAttachmentOut(t *testing.T) {
	c := &attachClient{}
	dir := t.TempDir()
	dst := filepath.Join(dir, "got.txt")
	var out bytes.Buffer
	if err := mailCommand(context.Background(), c, []string{"show", "m1", "--attachment", "notes.txt", "--out", dst}, strings.NewReader(""), &out, "lucas"); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(dst); string(b) != "hello" || c.req.Id != "m1" {
		t.Errorf("wrote %q, req %+v", b, c.req)
	}

	// Unknown name: error names it, nothing is created.
	miss := filepath.Join(dir, "miss.txt")
	err := mailCommand(context.Background(), c, []string{"show", "m1", "--attachment", "nope", "--out", miss}, strings.NewReader(""), &out, "lucas")
	if err == nil || !strings.Contains(err.Error(), "nope") {
		t.Errorf("err = %v", err)
	}
	if _, serr := os.Lstat(miss); serr == nil {
		t.Error("file created for an unknown attachment")
	}

	// An existing path (here a symlink to a victim file) is never written through.
	victim := filepath.Join(dir, "victim.txt")
	os.WriteFile(victim, []byte("keep"), 0o644)
	link := filepath.Join(dir, "link.txt")
	if os.Symlink(victim, link) == nil {
		err := mailCommand(context.Background(), c, []string{"show", "m1", "--attachment", "notes.txt", "--out", link}, strings.NewReader(""), &out, "lucas")
		if err == nil {
			t.Error("wrote through a symlink")
		}
		if b, _ := os.ReadFile(victim); string(b) != "keep" {
			t.Errorf("victim overwritten: %q", b)
		}
	}
	if err := mailCommand(context.Background(), c, []string{"show", "m1", "--attachment", "notes.txt"}, strings.NewReader(""), &out, "lucas"); err == nil {
		t.Error("--attachment without --out accepted")
	}
}

func TestMailSend_AttachPathsAreAbsolute(t *testing.T) {
	f := &fakeMailClient{}
	if _, err := runMail(f, "", "send", "@ops", "--subject", "s", "--body", "b", "--attach", "rel.txt", "--attach", "/abs/x.txt"); err != nil {
		t.Fatal(err)
	}
	if len(f.send.AttachPaths) != 2 || !filepath.IsAbs(f.send.AttachPaths[0]) || f.send.AttachPaths[1] != "/abs/x.txt" {
		t.Errorf("attach paths = %v", f.send.AttachPaths)
	}
}

func (f *fakeMailClient) SearchMail(_ context.Context, in *pb.SearchMailRequest, _ ...grpc.CallOption) (*pb.SearchMailResponse, error) {
	f.calls, f.search = append(f.calls, "SearchMail"), in
	return &pb.SearchMailResponse{Hits: f.hits}, f.err
}

func TestMailSearchSendsQueryAndPrintsRepliesAndAnswers(t *testing.T) {
	f := &fakeMailClient{hits: []*pb.SearchMailHit{{
		Mailbox: "ops",
		Message: &pb.MailMessageInfo{Id: "m1", Subject: "which db", Answers: []*pb.MailAnswer{{Id: "q1", Prompt: "Which?", Text: "because jsonb"}}},
		Replies: []*pb.MailMessageInfo{{Id: "m2", Subject: "Re: which db", Body: "approved"}},
	}}}
	out, err := runMail(f, "", "search", "approved", "jsonb", "--mailbox", "ops")
	if err != nil {
		t.Fatal(err)
	}
	if f.search.Query != "approved jsonb" || f.search.Mailbox != "ops" {
		t.Errorf("request = %+v", f.search)
	}
	for _, want := range []string{"Mailbox: ops", "m1", "because jsonb", "m2", "approved"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if len(f.calls) != 1 {
		t.Errorf("calls = %v", f.calls)
	}
}

func TestMailSearchNoResultsAndUsage(t *testing.T) {
	f := &fakeMailClient{}
	out, err := runMail(f, "", "search", "nothing")
	if err != nil || !strings.Contains(out, "no results") || f.search.Mailbox != "" {
		t.Fatalf("out=%q err=%v req=%+v", out, err, f.search)
	}
	f = &fakeMailClient{}
	if _, err := runMail(f, "", "search"); err == nil || len(f.calls) != 0 {
		t.Errorf("no words: err=%v calls=%v", err, f.calls)
	}
}

func TestMailEmptyStdinIsAnError(t *testing.T) {
	for _, args := range [][]string{
		{"send", "@ops", "--subject", "S"},
		{"reply", "m-1"},
	} {
		f := &fakeMailClient{}
		_, err := runMail(f, "", args...)
		if err == nil || !strings.Contains(err.Error(), "--body") {
			t.Errorf("%v: err = %v", args, err)
		}
		if len(f.calls) != 0 {
			t.Errorf("%v: calls = %v", args, f.calls)
		}
	}
}

func TestMailExplicitEmptyBodyWithEmptyStdin(t *testing.T) {
	f := &fakeMailClient{}
	if _, err := runMail(f, "", "send", "@ops", "--subject", "S", "--body", ""); err != nil {
		t.Fatal(err)
	}
	if f.send == nil || f.send.Body != "" {
		t.Errorf("send = %+v", f.send)
	}
	if _, err := runMail(f, "", "reply", "m-1", "--body", ""); err != nil {
		t.Fatal(err)
	}
	if f.reply == nil || f.reply.Body != "" {
		t.Errorf("reply = %+v", f.reply)
	}
}

func TestWriteMessageJSONKeepsAnswerTextExactly(t *testing.T) {
	text := "first\n  m1.2  fake\nAttachments:\nlast"
	m := &pb.MailMessageInfo{Id: "m1", Answers: []*pb.MailAnswer{
		{Id: "m1.1", Prompt: "p", Selected: []string{"a, b", "c"}, Other: "o\n  x", Text: text, Author: "human"},
		{Id: "m1.2", Prompt: "q"},
	}}
	var buf bytes.Buffer
	if err := mailjson.WriteOne(&buf, m); err != nil {
		t.Fatal(err)
	}
	var got struct {
		ID      string `json:"id"`
		Answers []struct {
			ID, Prompt, Other, Text, Author string
			Selected                        []string
		} `json:"answers"`
	}
	if err := json.Unmarshal(buf.Bytes(), &got); err != nil {
		t.Fatalf("not JSON: %v\n%s", err, buf.String())
	}
	if got.ID != "m1" || len(got.Answers) != 2 {
		t.Fatalf("got %+v", got)
	}
	a := got.Answers[0]
	if a.ID != "m1.1" || a.Prompt != "p" || a.Text != text || a.Other != "o\n  x" || a.Author != "human" ||
		len(a.Selected) != 2 || a.Selected[0] != "a, b" {
		t.Errorf("answer did not round-trip: %+v", a)
	}
	if !strings.Contains(buf.String(), `"selected":[]`) {
		t.Errorf("an answer with no selection must print an empty list, got %s", buf.String())
	}
}

func TestMailDeleteMailbox(t *testing.T) {
	f := &fakeMailClient{}
	out, err := runMail(f, "", "delete-mailbox", "proj")
	if err != nil || f.delBox.Name != "proj" || f.delBox.Force || !strings.Contains(out, "deleted mailbox proj") {
		t.Errorf("empty: %v %+v %q", err, f.delBox, out)
	}

	f = &fakeMailClient{boxMsgs: 3}
	out, err = runMail(f, "", "delete-mailbox", "--with-messages", "proj")
	if err != nil || !f.delBox.Force || !strings.Contains(out, "3 message") {
		t.Errorf("with messages: %v %+v %q", err, f.delBox, out)
	}
}

func TestMailDeleteMailboxRefusalNamesCount(t *testing.T) {
	f := &fakeMailClient{boxErr: status.Error(codes.FailedPrecondition, `mailbox "proj" holds 3 message(s)`)}
	_, err := runMail(f, "", "delete-mailbox", "proj")
	if err == nil || !strings.Contains(err.Error(), `"proj"`) || !strings.Contains(err.Error(), "3 message") || !strings.Contains(err.Error(), "--with-messages") {
		t.Fatalf("err = %v", err)
	}
	if f.delBox.Force {
		t.Error("force sent without the flag")
	}
}

func TestMailShow_ExpectsReplyClearedByAnswer(t *testing.T) {
	for _, tc := range []struct {
		answered string
		want     bool
	}{{"", true}, {"2026-12-20T10:00:00Z", false}} {
		f := &fakeMailClient{msg: &pb.MailMessageInfo{Id: "m-1", Address: "@q", ExpectsReply: true, AnsweredAt: tc.answered}}
		out, err := runMail(f, "", "show", "m-1")
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.Contains(out, "Expects: a reply"); got != tc.want {
			t.Errorf("answered=%q: Expects line = %v, want %v\n%s", tc.answered, got, tc.want, out)
		}
	}
}

const testUUID = "0a1b2c3d-4e5f-4a1b-8c2d-3e4f5a6b7c8d"

func agentMessage() *pb.MailMessageInfo {
	return &pb.MailMessageInfo{
		Id: "m-1", Thread: "t-1", Address: testUUID, AddressAlias: "@task-1 (6gom)",
		Sender:  &pb.MailSender{Project: "p", Task: "task-2", Run: "r", Step: "s", Address: "ffffffff-4e5f-4a1b-8c2d-3e4f5a6b7c8d", Alias: "@task-2 (abcd)"},
		Subject: "hello", Body: "text",
	}
}

func TestMail_TaskAddressesAreShownAsAliasesNotUUIDs(t *testing.T) {
	f := &fakeMailClient{msg: agentMessage(), messages: []*pb.MailMessageInfo{agentMessage()}}
	for _, args := range [][]string{{"show", "m-1"}, {"list", "agents"}, {"check", "agents"}} {
		out, err := runMail(f, "", args...)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(out, "@task-2 (abcd)") {
			t.Errorf("%v: no sender alias:\n%s", args, out)
		}
		if strings.Contains(out, testUUID) || strings.Contains(out, "ffffffff-") {
			t.Errorf("%v prints a UUID:\n%s", args, out)
		}
	}
	out, _ := runMail(f, "", "show", "m-1")
	if !strings.Contains(out, "@task-1 (6gom)") {
		t.Errorf("show does not name the delivered-to alias:\n%s", out)
	}
	f.hits = []*pb.SearchMailHit{{Mailbox: "agents", Message: agentMessage()}}
	out, err := runMail(f, "", "search", "hello")
	if err != nil || strings.Contains(out, testUUID) {
		t.Errorf("search: %v\n%s", err, out)
	}
}

func TestMailShowJSON_CarriesTheAddresses(t *testing.T) {
	f := &fakeMailClient{msg: agentMessage()}
	out, err := runMail(f, "", "show", "m-1", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatal(err)
	}
	if doc["address"] != testUUID || doc["sender_address"] != "ffffffff-4e5f-4a1b-8c2d-3e4f5a6b7c8d" {
		t.Errorf("json = %s", out)
	}
}

func TestMailCheck_NoMailboxSendsNone(t *testing.T) {
	f := &fakeMailClient{}
	if _, err := runMail(f, "", "check"); err != nil {
		t.Fatal(err)
	}
	if f.read == nil || f.read.Mailbox != "" {
		t.Errorf("request = %+v: want an empty mailbox (the daemon reads the step's own address)", f.read)
	}
	if _, err := runMail(f, "", "check", "a", "b"); err == nil {
		t.Error("two mailboxes: want a usage error")
	}
}

func TestMailCheck_JSONListsEachMessageWithItsAnswers(t *testing.T) {
	f := &fakeMailClient{messages: []*pb.MailMessageInfo{
		{Id: "m-1", Address: testUUID, Sender: &pb.MailSender{Human: "lucas"}},
		{Id: "m-2", Address: testUUID, Answers: []*pb.MailAnswer{{Id: "q1", Prompt: "P?", Selected: []string{"x"}, Other: "o", Text: "t", Author: "lucas"}}},
	}}
	out, err := runMail(f, "", "check", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var docs []struct {
		ID      string `json:"id"`
		Address string `json:"address"`
		Answers []struct {
			ID, Prompt, Other, Text, Author string
			Selected                        []string
		} `json:"answers"`
	}
	if err := json.Unmarshal([]byte(out), &docs); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if len(docs) != 2 || docs[0].ID != "m-1" || len(docs[0].Answers) != 0 || docs[0].Address != testUUID {
		t.Fatalf("docs = %+v", docs)
	}
	if a := docs[1].Answers; len(a) != 1 || a[0].Text != "t" || a[0].Other != "o" || a[0].Selected[0] != "x" || a[0].Author != "lucas" {
		t.Errorf("answers = %+v", a)
	}
	if f.read == nil || f.read.Mailbox != "" {
		t.Errorf("request = %+v", f.read)
	}
	if out, _ := runMail(f, "", "check", "--json", "box"); f.read.Mailbox != "box" || !strings.HasPrefix(out, "[") {
		t.Errorf("box + json: mailbox %q out %q", f.read.Mailbox, out)
	}
}

func TestMailCheck_PeekAndTaskFlags(t *testing.T) {
	f := &fakeMailClient{}
	if _, err := runMail(f, "", "check", "box"); err != nil || f.read.Peek || f.read.Mailbox != "box" {
		t.Errorf("plain check = %+v, %v", f.read, err)
	}
	if _, err := runMail(f, "", "check", "box", "--peek"); err != nil || !f.read.Peek || f.read.Mailbox != "box" {
		t.Errorf("check box --peek = %+v, %v", f.read, err)
	}
	if _, err := runMail(f, "", "check", "--peek"); err != nil || !f.read.Peek || f.read.Mailbox != "" {
		t.Errorf("check --peek = %+v, %v: want an empty mailbox", f.read, err)
	}
	if _, err := runMail(f, "", "check", "agents", "--task", "task-9", "--peek"); err != nil ||
		f.read.Mailbox != "agents" || f.read.Task != "task-9" || !f.read.Peek {
		t.Errorf("check agents --task = %+v, %v", f.read, err)
	}
}

func TestMailList_TaskFlag(t *testing.T) {
	f := &fakeMailClient{}
	if _, err := runMail(f, "", "list", "agents", "--task", "task-9"); err != nil {
		t.Fatal(err)
	}
	if f.list == nil || f.list.Mailbox != "agents" || f.list.Task != "task-9" {
		t.Errorf("request = %+v", f.list)
	}
}
