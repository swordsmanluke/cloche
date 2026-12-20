package main

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	pb "github.com/swordsmanluke/cloche/api/clochepb"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// fakeMailClient records mail RPCs. Unset responses are zero values.
type fakeMailClient struct {
	pb.ClocheServiceClient // nil: any other RPC panics, which a test would notice

	calls []string

	create *pb.CreateMailboxRequest
	send   *pb.SendMailRequest
	reply  *pb.ReplyToMailRequest
	unread *pb.MarkMailUnreadRequest
	del    *pb.DeleteMailMessageRequest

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
func (f *fakeMailClient) ListMailMessages(context.Context, *pb.ListMailMessagesRequest, ...grpc.CallOption) (*pb.ListMailMessagesResponse, error) {
	f.calls = append(f.calls, "ListMailMessages")
	return &pb.ListMailMessagesResponse{Messages: f.messages}, f.err
}
func (f *fakeMailClient) ReadMailbox(context.Context, *pb.ReadMailboxRequest, ...grpc.CallOption) (*pb.ReadMailboxResponse, error) {
	f.calls = append(f.calls, "ReadMailbox")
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
		{"check"},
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
