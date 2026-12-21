package grpc

import (
	"context"
	"errors"
	"github.com/swordsmanluke/cloche/internal/mailid"
	"google.golang.org/grpc/metadata"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	pb "github.com/swordsmanluke/cloche/api/clochepb"
	"github.com/swordsmanluke/cloche/internal/adapters/sqlite"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/ports"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func newMailServer(t *testing.T) *ClocheServer {
	t.Helper()
	store, err := sqlite.NewStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	srv := NewClocheServer(store, nil)
	srv.SetMailStore(store)
	srv.SetMailKey(testMailKey)
	return srv
}

var testMailKey = mailid.Key("test-mail-key")

// humanCtx is the context of a call from a human on the host: it carries the
// human proof.
func humanCtx() context.Context {
	return metadata.NewIncomingContext(context.Background(), metadata.Pairs(mailid.HumanKey, testMailKey.HumanProof()))
}

func wantCode(t *testing.T, err error, code codes.Code) {
	t.Helper()
	if got := status.Code(err); got != code {
		t.Fatalf("code = %v (%v), want %v", got, err, code)
	}
}

var (
	rpcHuman = &pb.MailSender{Human: "lucas"}
	rpcAgent = &pb.MailSender{Project: "p", Task: "t", Run: "r", Step: "s"}
)

func TestMailGRPC_Lifecycle(t *testing.T) {
	srv := newMailServer(t)
	ctx := humanCtx()

	mb, err := srv.CreateMailbox(ctx, &pb.CreateMailboxRequest{Name: "ops", Type: "general", Addresses: []string{"@ops", "@oncall"}})
	if err != nil || mb.Name != "ops" || mb.Type != "general" || len(mb.Addresses) != 2 {
		t.Fatalf("CreateMailbox = %+v, %v", mb, err)
	}
	res, err := srv.ResolveMailAddress(ctx, &pb.ResolveMailAddressRequest{Address: "@oncall"})
	if err != nil || res.Name != "ops" {
		t.Fatalf("Resolve = %+v, %v", res, err)
	}

	sent, err := srv.SendMail(ctx, &pb.SendMailRequest{Address: "@ops", Sender: rpcAgent, Subject: "s", Body: "b", ExpectsReply: true})
	if err != nil {
		t.Fatal(err)
	}
	if sent.Id == "" || sent.Thread == "" || sent.Address != "@ops" || sent.Subject != "s" || sent.Body != "b" ||
		!sent.ExpectsReply || sent.ReadAt != "" || sent.SentAt == "" ||
		sent.Sender.Project != "p" || sent.Sender.Task != "t" || sent.Sender.Run != "r" || sent.Sender.Step != "s" {
		t.Fatalf("SendMail = %+v", sent)
	}

	read, err := srv.ReadMailbox(ctx, &pb.ReadMailboxRequest{Mailbox: "ops"})
	if err != nil || len(read.Messages) != 1 || read.Messages[0].Id != sent.Id || read.Messages[0].ReadAt == "" {
		t.Fatalf("ReadMailbox = %+v, %v", read, err)
	}
	if again, _ := srv.ReadMailbox(ctx, &pb.ReadMailboxRequest{Mailbox: "ops"}); len(again.Messages) != 0 {
		t.Fatalf("second read = %+v", again)
	}

	if _, err := srv.MarkMailUnread(ctx, &pb.MarkMailUnreadRequest{Id: sent.Id}); err != nil {
		t.Fatal(err)
	}
	got, err := srv.GetMailMessage(ctx, &pb.GetMailMessageRequest{Id: sent.Id})
	if err != nil || got.ReadAt != "" {
		t.Fatalf("after unread = %+v, %v", got, err)
	}

	reply, err := srv.ReplyToMail(ctx, &pb.ReplyToMailRequest{ToId: sent.Id, Sender: rpcHuman, Subject: "re", Body: "ok"})
	if err != nil || reply.Thread != sent.Thread || reply.Sender.Human != "lucas" {
		t.Fatalf("ReplyToMail = %+v, %v", reply, err)
	}
	got, _ = srv.GetMailMessage(ctx, &pb.GetMailMessageRequest{Id: sent.Id})
	if got.ReplyId != reply.Id {
		t.Fatalf("reply_id = %q, want %q", got.ReplyId, reply.Id)
	}

	if _, err := srv.DeleteMailMessage(ctx, &pb.DeleteMailMessageRequest{Id: reply.Id}); err != nil {
		t.Fatal(err)
	}
	_, err = srv.GetMailMessage(ctx, &pb.GetMailMessageRequest{Id: reply.Id})
	wantCode(t, err, codes.NotFound)
}

func TestMailGRPC_ErrorCodes(t *testing.T) {
	srv := newMailServer(t)
	ctx := humanCtx()
	if _, err := srv.CreateMailbox(ctx, &pb.CreateMailboxRequest{Name: "a", Type: "general", Addresses: []string{"@a"}}); err != nil {
		t.Fatal(err)
	}

	_, err := srv.CreateMailbox(ctx, &pb.CreateMailboxRequest{Name: "b", Type: "general", Addresses: []string{"@a"}})
	wantCode(t, err, codes.AlreadyExists)
	_, err = srv.CreateMailbox(ctx, &pb.CreateMailboxRequest{Name: "c", Type: "bogus", Addresses: []string{"@c"}})
	wantCode(t, err, codes.InvalidArgument)
	_, err = srv.CreateMailbox(ctx, &pb.CreateMailboxRequest{Name: "c", Type: "", Addresses: []string{"@c"}})
	wantCode(t, err, codes.InvalidArgument)
	_, err = srv.ResolveMailAddress(ctx, &pb.ResolveMailAddressRequest{Address: "@zzz"})
	wantCode(t, err, codes.NotFound)
	_, err = srv.SendMail(ctx, &pb.SendMailRequest{Address: "@zzz", Sender: rpcHuman})
	wantCode(t, err, codes.NotFound)
	_, err = srv.SendMail(ctx, &pb.SendMailRequest{Address: "@a"})
	wantCode(t, err, codes.InvalidArgument)
	_, err = srv.ReadMailbox(ctx, &pb.ReadMailboxRequest{Mailbox: "zzz"})
	wantCode(t, err, codes.NotFound)
	_, err = srv.MarkMailUnread(ctx, &pb.MarkMailUnreadRequest{Id: "zzz"})
	wantCode(t, err, codes.NotFound)
	_, err = srv.ReplyToMail(ctx, &pb.ReplyToMailRequest{ToId: "zzz", Sender: rpcHuman})
	wantCode(t, err, codes.NotFound)
	_, err = srv.DeleteMailMessage(ctx, &pb.DeleteMailMessageRequest{Id: "zzz"})
	wantCode(t, err, codes.NotFound)

	m, _ := srv.SendMail(ctx, &pb.SendMailRequest{Address: "@a", Sender: rpcHuman})
	if _, err := srv.ReplyToMail(ctx, &pb.ReplyToMailRequest{ToId: m.Id, Sender: rpcHuman}); err != nil {
		t.Fatal(err)
	}
	_, err = srv.ReplyToMail(ctx, &pb.ReplyToMailRequest{ToId: m.Id, Sender: rpcHuman})
	wantCode(t, err, codes.AlreadyExists)

	bare := NewClocheServer(nil, nil)
	_, err = bare.ReadMailbox(ctx, &pb.ReadMailboxRequest{Mailbox: "a"})
	wantCode(t, err, codes.FailedPrecondition)
}

func TestMailGRPC_ConcurrentRead(t *testing.T) {
	srv := newMailServer(t)
	ctx := humanCtx()
	srv.CreateMailbox(ctx, &pb.CreateMailboxRequest{Name: "a", Type: "general", Addresses: []string{"@a"}})
	const n = 30
	for i := 0; i < n; i++ {
		if _, err := srv.SendMail(ctx, &pb.SendMailRequest{Address: "@a", Sender: rpcHuman}); err != nil {
			t.Fatal(err)
		}
	}
	var mu sync.Mutex
	seen := map[string]int{}
	var wg sync.WaitGroup
	for r := 0; r < 4; r++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 4; i++ {
				resp, err := srv.ReadMailbox(ctx, &pb.ReadMailboxRequest{Mailbox: "a"})
				if err != nil {
					t.Error(err)
					return
				}
				mu.Lock()
				for _, m := range resp.Messages {
					seen[m.Id]++
				}
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if len(seen) != n {
		t.Fatalf("saw %d messages, want %d", len(seen), n)
	}
	for id, c := range seen {
		if c != 1 {
			t.Errorf("message %s read %d times", id, c)
		}
	}
}

func TestMailGRPC_ListDoesNotMarkRead(t *testing.T) {
	srv := newMailServer(t)
	ctx := humanCtx()
	srv.CreateMailbox(ctx, &pb.CreateMailboxRequest{Name: "ops", Type: "general", Addresses: []string{"@ops"}})
	srv.CreateMailbox(ctx, &pb.CreateMailboxRequest{Name: "ask", Type: "qa", Addresses: []string{"@ask"}})
	m, _ := srv.SendMail(ctx, &pb.SendMailRequest{Address: "@ops", Sender: rpcHuman, Subject: "s"})

	boxes, err := srv.ListMailboxes(ctx, &pb.ListMailboxesRequest{})
	// agents, the reserved mailbox, sorts first
	if err != nil || len(boxes.Mailboxes) != 3 || boxes.Mailboxes[0].Name != "agents" || boxes.Mailboxes[1].Name != "ask" || boxes.Mailboxes[2].Type != "general" {
		t.Fatalf("ListMailboxes = %+v, %v", boxes, err)
	}
	list, err := srv.ListMailMessages(ctx, &pb.ListMailMessagesRequest{Mailbox: "ops"})
	if err != nil || len(list.Messages) != 1 || list.Messages[0].Id != m.Id || list.Messages[0].ReadAt != "" {
		t.Fatalf("ListMailMessages = %+v, %v", list, err)
	}
	read, _ := srv.ReadMailbox(ctx, &pb.ReadMailboxRequest{Mailbox: "ops"})
	if len(read.Messages) != 1 {
		t.Fatalf("ReadMailbox after list = %+v", read)
	}
	_, err = srv.ListMailMessages(ctx, &pb.ListMailMessagesRequest{Mailbox: "zzz"})
	wantCode(t, err, codes.NotFound)
	nomail := NewClocheServer(nil, nil)
	nomail.SetMailKey(testMailKey)
	_, err = nomail.ListMailboxes(ctx, &pb.ListMailboxesRequest{})
	wantCode(t, err, codes.FailedPrecondition)
}

func TestMailGRPC_GetAttentionMailReply(t *testing.T) {
	srv := newMailServer(t)
	ctx := humanCtx()
	srv.CreateMailbox(ctx, &pb.CreateMailboxRequest{Name: "ops", Type: "general", Addresses: []string{"@ops"}})
	q, err := srv.SendMail(ctx, &pb.SendMailRequest{Address: "@ops", Sender: rpcAgent, Subject: "deploy?", ExpectsReply: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := srv.SendMail(ctx, &pb.SendMailRequest{Address: "@ops", Sender: rpcAgent, Subject: "fyi"}); err != nil {
		t.Fatal(err)
	}
	mailItems := func() []*pb.AttentionItem {
		resp, err := srv.GetAttention(ctx, &pb.GetAttentionRequest{All: true})
		if err != nil {
			t.Fatal(err)
		}
		var out []*pb.AttentionItem
		for _, it := range resp.Items {
			if it.Kind == "mail-reply" {
				out = append(out, it)
			}
		}
		return out
	}
	items := mailItems()
	if len(items) != 1 || !strings.Contains(items[0].Reason, "deploy?") {
		t.Fatalf("items = %+v", items)
	}
	// Reading does not answer it.
	srv.ReadMailbox(ctx, &pb.ReadMailboxRequest{Mailbox: "ops"})
	if len(mailItems()) != 1 {
		t.Fatal("read message must stay under Needs you")
	}
	if _, err := srv.ReplyToMail(ctx, &pb.ReplyToMailRequest{ToId: q.Id, Sender: rpcHuman, Body: "yes"}); err != nil {
		t.Fatal(err)
	}
	if got := mailItems(); len(got) != 0 {
		t.Fatalf("after reply: %+v", got)
	}
}

func TestMailGRPC_QuestionBatches(t *testing.T) {
	srv := newMailServer(t)
	ctx := humanCtx()
	srv.CreateMailbox(ctx, &pb.CreateMailboxRequest{Name: "qa", Type: "qa", Addresses: []string{"@qa"}})
	srv.CreateMailbox(ctx, &pb.CreateMailboxRequest{Name: "gen", Type: "general", Addresses: []string{"@gen"}})
	batch := &pb.MailQuestionBatch{Title: "T", Questions: []*pb.MailQuestion{{Prompt: "A?"}, {Prompt: "B?"}}}

	_, err := srv.SendMail(ctx, &pb.SendMailRequest{Address: "@qa", Sender: rpcHuman, Subject: "s", Body: "b"})
	wantCode(t, err, codes.InvalidArgument)
	_, err = srv.SendMail(ctx, &pb.SendMailRequest{Address: "@gen", Sender: rpcHuman, Subject: "s", Body: "b", Questions: batch})
	wantCode(t, err, codes.InvalidArgument)
	for _, mb := range []string{"qa", "gen"} {
		l, err := srv.ListMailMessages(ctx, &pb.ListMailMessagesRequest{Mailbox: mb})
		if err != nil || len(l.Messages) != 0 {
			t.Fatalf("%s stored refused mail: %v, %v", mb, l, err)
		}
	}

	sent, err := srv.SendMail(ctx, &pb.SendMailRequest{Address: "@qa", Sender: rpcHuman, Subject: "s", Questions: batch})
	if err != nil || len(sent.Questions.Questions) != 2 || sent.Questions.Questions[0].Id == "" {
		t.Fatalf("SendMail = %+v, %v", sent, err)
	}

	// Reading and getting a question leave it unanswered.
	got, err := srv.GetMailMessage(ctx, &pb.GetMailMessageRequest{Id: sent.Id})
	if err != nil || got.Questions == nil || len(got.Answers) != 0 || got.AnsweredAt != "" {
		t.Fatalf("GetMailMessage = %+v, %v", got, err)
	}
	read, err := srv.ReadMailbox(ctx, &pb.ReadMailboxRequest{Mailbox: "qa"})
	if err != nil || len(read.Messages) != 1 || read.Messages[0].Questions == nil ||
		len(read.Messages[0].Answers) != 0 || read.Messages[0].AnsweredAt != "" || read.Messages[0].ReadAt == "" {
		t.Fatalf("ReadMailbox = %+v, %v", read, err)
	}

	q := sent.Questions.Questions
	_, err = srv.AnswerMail(ctx, &pb.AnswerMailRequest{Id: sent.Id, Answers: []*pb.MailAnswer{{Id: "zz"}}})
	wantCode(t, err, codes.InvalidArgument)
	ans, err := srv.AnswerMail(ctx, &pb.AnswerMailRequest{Id: sent.Id, Answers: []*pb.MailAnswer{
		{Id: q[1].Id, Text: "b"}, {Id: q[0].Id, Text: "a", Author: "ann"}}})
	if err != nil || ans.AnsweredAt == "" || len(ans.Answers) != 2 || ans.Answers[0].Id != q[0].Id || ans.Answers[0].Prompt != "A?" {
		t.Fatalf("AnswerMail = %+v, %v", ans, err)
	}
	_, err = srv.AnswerMail(ctx, &pb.AnswerMailRequest{Id: sent.Id, Answers: ans.Answers})
	wantCode(t, err, codes.AlreadyExists)
	_, err = srv.AnswerMail(ctx, &pb.AnswerMailRequest{Id: "nope"})
	wantCode(t, err, codes.NotFound)
}

type chunkStream struct {
	pb.ClocheService_GetMailAttachmentServer
	ctx  context.Context
	data []byte
}

func (c *chunkStream) Context() context.Context { return c.ctx }
func (c *chunkStream) Send(m *pb.MailAttachmentChunk) error {
	c.data = append(c.data, m.Data...)
	return nil
}

func TestMailGRPC_Attachments(t *testing.T) {
	srv := newMailServer(t)
	srv.SetMailAttachmentDir(filepath.Join(t.TempDir(), "store"))
	ctx := humanCtx()
	if _, err := srv.CreateMailbox(ctx, &pb.CreateMailboxRequest{Name: "ops", Type: "general", Addresses: []string{"@ops"}}); err != nil {
		t.Fatal(err)
	}
	run := t.TempDir()
	good := filepath.Join(run, "notes.txt")
	os.WriteFile(good, []byte("hello"), 0o644)
	link := filepath.Join(run, "evil.txt")
	if err := os.Symlink(good, link); err != nil {
		t.Skip(err)
	}

	// An unsafe attachment refuses the whole message, naming the file.
	_, err := srv.SendMail(ctx, &pb.SendMailRequest{Address: "@ops", Sender: rpcHuman, Subject: "s", AttachPaths: []string{good, link}})
	wantCode(t, err, codes.InvalidArgument)
	if !strings.Contains(err.Error(), "evil.txt") {
		t.Errorf("error does not name the file: %v", err)
	}
	if msgs, _ := srv.ListMailMessages(ctx, &pb.ListMailMessagesRequest{Mailbox: "ops"}); len(msgs.Messages) != 0 {
		t.Errorf("a message was stored despite the refusal: %v", msgs.Messages)
	}

	sent, err := srv.SendMail(ctx, &pb.SendMailRequest{Address: "@ops", Sender: rpcHuman, Subject: "s", AttachPaths: []string{good}})
	if err != nil {
		t.Fatal(err)
	}
	if len(sent.Attachments) != 1 || sent.Attachments[0].Name != "notes.txt" || sent.Attachments[0].Size != 5 {
		t.Fatalf("attachments = %v", sent.Attachments)
	}
	os.RemoveAll(run)
	cs := &chunkStream{ctx: ctx}
	if err := srv.GetMailAttachment(&pb.GetMailAttachmentRequest{Id: sent.Id, Name: "notes.txt"}, cs); err != nil || string(cs.data) != "hello" {
		t.Fatalf("GetMailAttachment = %q, %v", cs.data, err)
	}
	wantCode(t, srv.GetMailAttachment(&pb.GetMailAttachmentRequest{Id: sent.Id, Name: "../x"}, &chunkStream{ctx: ctx}), codes.NotFound)

	// Deleting the message removes its stored files.
	if _, err := srv.DeleteMailMessage(ctx, &pb.DeleteMailMessageRequest{Id: sent.Id}); err != nil {
		t.Fatal(err)
	}
	entries, _ := os.ReadDir(srv.mailAttachDir)
	if len(entries) != 0 {
		t.Errorf("store not emptied: %v", entries)
	}
}

func TestMailGRPC_ReplyToQAMailboxRefused(t *testing.T) {
	srv := newMailServer(t)
	ctx := humanCtx()
	srv.CreateMailbox(ctx, &pb.CreateMailboxRequest{Name: "qa", Type: "qa", Addresses: []string{"@qa"}})
	batch := &pb.MailQuestionBatch{Title: "T", Questions: []*pb.MailQuestion{{Prompt: "A?"}}}
	sent, err := srv.SendMail(ctx, &pb.SendMailRequest{Address: "@qa", Sender: rpcHuman, Subject: "s", Questions: batch})
	if err != nil {
		t.Fatal(err)
	}
	_, err = srv.ReplyToMail(ctx, &pb.ReplyToMailRequest{ToId: sent.Id, Sender: rpcHuman, Body: "x"})
	wantCode(t, err, codes.InvalidArgument)
	l, err := srv.ListMailMessages(ctx, &pb.ListMailMessagesRequest{Mailbox: "qa"})
	if err != nil || len(l.Messages) != 1 {
		t.Fatalf("ListMailMessages = %+v, %v; want 1 message", l, err)
	}
}

// noScanStore fails the test if status-path code lists whole mailboxes.
type noScanStore struct {
	ports.MailStore
	t *testing.T
}

func (n noScanStore) ListMessages(context.Context, string) ([]domain.MailMessage, error) {
	n.t.Error("ListMessages called: mail was scanned")
	return nil, nil
}

func (n noScanStore) ListMailboxes(context.Context) ([]domain.Mailbox, error) {
	n.t.Error("ListMailboxes called: mail was scanned")
	return nil, nil
}

func TestMailGRPC_ReplyItemsDoNotScanMail(t *testing.T) {
	srv := newMailServer(t)
	ctx := humanCtx()
	srv.CreateMailbox(ctx, &pb.CreateMailboxRequest{Name: "ops", Type: "general", Addresses: []string{"@ops"}})
	srv.SendMail(ctx, &pb.SendMailRequest{Address: "@ops", Sender: rpcAgent, Subject: "deploy?", ExpectsReply: true})
	srv.SendMail(ctx, &pb.SendMailRequest{Address: "@ops", Sender: rpcAgent, Subject: "fyi"})

	srv.SetMailStore(noScanStore{MailStore: srv.mail, t: t})
	items := srv.mailReplyItems(ctx)
	if len(items) != 1 || !strings.Contains(items[0].Reason, `mailbox ops: "deploy?"`) {
		t.Fatalf("items = %+v", items)
	}
	srv.SetMailStore(nil)
	if got := srv.mailReplyItems(ctx); got != nil {
		t.Fatalf("nil store gave %+v", got)
	}
}

type failingMailStore struct{ ports.MailStore }

func (failingMailStore) ListUnansweredRequests(context.Context) ([]domain.MailReplyRequest, error) {
	return nil, errors.New("boom")
}

func TestMailGRPC_ReplyItemsStoreError(t *testing.T) {
	srv := newMailServer(t)
	srv.SetMailStore(failingMailStore{srv.mail})
	if got := srv.mailReplyItems(humanCtx()); got != nil {
		t.Fatalf("store error gave %+v", got)
	}
}

func TestMailGRPC_ListMailboxesReportsUnread(t *testing.T) {
	srv := newMailServer(t)
	ctx := humanCtx()
	srv.CreateMailbox(ctx, &pb.CreateMailboxRequest{Name: "ops", Type: "general", Addresses: []string{"@ops"}})
	srv.CreateMailbox(ctx, &pb.CreateMailboxRequest{Name: "ask", Type: "general", Addresses: []string{"@ask"}})
	srv.SendMail(ctx, &pb.SendMailRequest{Address: "@ops", Sender: rpcHuman, Subject: "a"})
	srv.SendMail(ctx, &pb.SendMailRequest{Address: "@ops", Sender: rpcHuman, Subject: "b"})
	boxes, err := srv.ListMailboxes(ctx, &pb.ListMailboxesRequest{})
	if err != nil || len(boxes.Mailboxes) != 3 {
		t.Fatalf("ListMailboxes = %+v, %v", boxes, err)
	}
	if boxes.Mailboxes[1].Name != "ask" || boxes.Mailboxes[1].Unread != 0 || boxes.Mailboxes[2].Unread != 2 {
		t.Errorf("unread = %+v", boxes.Mailboxes)
	}
}

func TestMailGRPC_DeleteMailbox(t *testing.T) {
	srv := newMailServer(t)
	srv.SetMailAttachmentDir(filepath.Join(t.TempDir(), "store"))
	ctx := humanCtx()
	for _, n := range []string{"empty", "full"} {
		if _, err := srv.CreateMailbox(ctx, &pb.CreateMailboxRequest{Name: n, Type: "general", Addresses: []string{"@" + n}}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := srv.DeleteMailbox(ctx, &pb.DeleteMailboxRequest{Name: "empty"}); err != nil {
		t.Fatal(err)
	}
	_, err := srv.DeleteMailbox(ctx, &pb.DeleteMailboxRequest{Name: "empty"})
	wantCode(t, err, codes.NotFound)

	run := t.TempDir()
	f := filepath.Join(run, "notes.txt")
	os.WriteFile(f, []byte("hello"), 0o644)
	for i := 0; i < 2; i++ {
		req := &pb.SendMailRequest{Address: "@full", Sender: rpcHuman, Subject: "s"}
		if i == 0 {
			req.AttachPaths = []string{f}
		}
		if _, err := srv.SendMail(ctx, req); err != nil {
			t.Fatal(err)
		}
	}
	_, err = srv.DeleteMailbox(ctx, &pb.DeleteMailboxRequest{Name: "full"})
	wantCode(t, err, codes.FailedPrecondition)
	if !strings.Contains(err.Error(), "2 message") {
		t.Errorf("error lacks the count: %v", err)
	}
	if l, _ := srv.ListMailMessages(ctx, &pb.ListMailMessagesRequest{Mailbox: "full"}); len(l.Messages) != 2 {
		t.Fatalf("refusal deleted messages")
	}
	resp, err := srv.DeleteMailbox(ctx, &pb.DeleteMailboxRequest{Name: "full", Force: true})
	if err != nil || resp.MessagesDeleted != 2 {
		t.Fatalf("force: %v, %v", resp, err)
	}
	if entries, _ := os.ReadDir(srv.mailAttachDir); len(entries) != 0 {
		t.Errorf("attachment files left: %v", entries)
	}
	boxes, _ := srv.ListMailboxes(ctx, &pb.ListMailboxesRequest{})
	if len(boxes.Mailboxes) != 1 { // only the reserved agents mailbox
		t.Errorf("mailboxes left: %v", boxes.Mailboxes)
	}
}
