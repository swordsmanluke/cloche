package grpc

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	pb "github.com/swordsmanluke/cloche/api/clochepb"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/mailid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

// agentCtx is the context of a clo/cloche call made by a step of run runID,
// carrying that run's secret.
func agentCtx(runID string, kv ...string) context.Context {
	md := metadata.Pairs(mailid.RunKey, runID, mailid.SecretKey, testMailKey.RunSecret(runID))
	for i := 0; i+1 < len(kv); i += 2 {
		md.Append(kv[i], kv[i+1])
	}
	return metadata.NewIncomingContext(context.Background(), md)
}

// newAgentMailServer returns a server with mailboxes proj, alerts, notes and
// secret, and a running run "run-1" of workflow dev (step build) in project
// /work/proj whose mail block sends to alerts and reads notes.
func newAgentMailServer(t *testing.T) *ClocheServer {
	t.Helper()
	srv := newMailServer(t)
	ctx := humanCtx()
	for _, n := range []string{"proj", "alerts", "notes", "secret"} {
		if _, err := srv.CreateMailbox(ctx, &pb.CreateMailboxRequest{Name: n, Type: "general", Addresses: []string{"@" + n}}); err != nil {
			t.Fatal(err)
		}
	}
	err := srv.store.CreateRun(ctx, &domain.Run{ID: "run-1", WorkflowName: "dev", State: domain.RunStateRunning,
		ActiveSteps: []string{"build"}, ProjectDir: "/work/proj", TaskID: "task-9"})
	if err != nil {
		t.Fatal(err)
	}
	srv.SetMailAccessSources(
		func(dir, wf string) (domain.MailConfig, error) {
			return domain.MailConfig{Send: []string{"alerts"}, Read: []string{"notes"}}, nil
		},
		func(dir string) string { return "proj" },
	)
	return srv
}

func TestMailAgent_SendListedRecordsSender(t *testing.T) {
	srv := newAgentMailServer(t)
	// The client-supplied sender is ignored: identity comes from the run.
	m, err := srv.SendMail(agentCtx("run-1"), &pb.SendMailRequest{Address: "@alerts", Subject: "s", Body: "b",
		Sender: &pb.MailSender{Human: "mallory"}})
	if err != nil {
		t.Fatal(err)
	}
	got := m.Sender
	if got.Human != "" || got.Project != "proj" || got.Task != "task-9" || got.Run != "run-1" || got.Step != "build" {
		t.Fatalf("sender = %+v", got)
	}
}

func TestMailAgent_SendUnlistedRefused(t *testing.T) {
	srv := newAgentMailServer(t)
	for _, addr := range []string{"@secret", "@proj", "@notes"} {
		_, err := srv.SendMail(agentCtx("run-1"), &pb.SendMailRequest{Address: addr, Subject: "s"})
		wantCode(t, err, codes.PermissionDenied)
		if !strings.Contains(err.Error(), "mail block") || !strings.Contains(err.Error(), addr) {
			t.Errorf("%s: error does not name the mail block and address: %v", addr, err)
		}
	}
	for _, mb := range []string{"secret", "proj", "notes"} {
		msgs, _ := srv.mail.ListMessages(context.Background(), mb)
		if len(msgs) != 0 {
			t.Errorf("refused send stored a message in %s", mb)
		}
	}
}

func TestMailAgent_Check(t *testing.T) {
	srv := newAgentMailServer(t)
	ctx := humanCtx()
	for _, a := range []string{"@proj", "@notes", "@secret"} {
		if _, err := srv.SendMail(ctx, &pb.SendMailRequest{Address: a, Sender: rpcHuman, Subject: "to " + a}); err != nil {
			t.Fatal(err)
		}
	}
	// project mailbox: readable without being listed
	r, err := srv.ReadMailbox(agentCtx("run-1"), &pb.ReadMailboxRequest{Mailbox: "proj"})
	if err != nil || len(r.Messages) != 1 || r.Messages[0].Subject != "to @proj" {
		t.Fatalf("project read = %+v, %v", r, err)
	}
	// an empty mailbox name means the project mailbox
	_, _ = srv.SendMail(ctx, &pb.SendMailRequest{Address: "@proj", Sender: rpcHuman, Subject: "second"})
	r, err = srv.ReadMailbox(agentCtx("run-1"), &pb.ReadMailboxRequest{})
	if err != nil || len(r.Messages) != 1 || r.Messages[0].Subject != "second" {
		t.Fatalf("default read = %+v, %v", r, err)
	}
	// listed mailbox
	r, err = srv.ReadMailbox(agentCtx("run-1"), &pb.ReadMailboxRequest{Mailbox: "notes"})
	if err != nil || len(r.Messages) != 1 {
		t.Fatalf("listed read = %+v, %v", r, err)
	}
	// list is guarded the same way
	if _, err = srv.ListMailMessages(agentCtx("run-1"), &pb.ListMailMessagesRequest{Mailbox: "notes"}); err != nil {
		t.Fatal(err)
	}
	// any other mailbox, and a send-only one, is refused and left unread
	for _, mb := range []string{"secret", "alerts"} {
		_, err = srv.ReadMailbox(agentCtx("run-1"), &pb.ReadMailboxRequest{Mailbox: mb})
		wantCode(t, err, codes.PermissionDenied)
		if !strings.Contains(err.Error(), "mail block") {
			t.Errorf("%s: %v", mb, err)
		}
		_, err = srv.ListMailMessages(agentCtx("run-1"), &pb.ListMailMessagesRequest{Mailbox: mb})
		wantCode(t, err, codes.PermissionDenied)
	}
	if msgs, _ := srv.mail.ListMessages(ctx, "secret"); len(msgs) != 1 || msgs[0].Read() {
		t.Fatalf("refused check changed read state: %+v", msgs)
	}
}

func TestMailAgent_OtherRPCsAreHumanOnly(t *testing.T) {
	srv := newAgentMailServer(t)
	m, serr := srv.SendMail(humanCtx(), &pb.SendMailRequest{Address: "@secret", Sender: rpcHuman})
	if serr != nil {
		t.Fatal(serr)
	}
	c := agentCtx("run-1")
	_, err := srv.GetMailMessage(c, &pb.GetMailMessageRequest{Id: m.Id})
	wantCode(t, err, codes.PermissionDenied)
	_, err = srv.ReplyToMail(c, &pb.ReplyToMailRequest{ToId: m.Id})
	wantCode(t, err, codes.PermissionDenied)
	_, err = srv.MarkMailUnread(c, &pb.MarkMailUnreadRequest{Id: m.Id})
	wantCode(t, err, codes.PermissionDenied)
	_, err = srv.DeleteMailMessage(c, &pb.DeleteMailMessageRequest{Id: m.Id})
	wantCode(t, err, codes.PermissionDenied)
	_, err = srv.DeleteMailbox(c, &pb.DeleteMailboxRequest{Name: "secret", Force: true})
	wantCode(t, err, codes.PermissionDenied)
	if _, err := srv.mail.GetMailbox(context.Background(), "secret"); err != nil {
		t.Errorf("mailbox deleted by an agent: %v", err)
	}
	_, err = srv.ListMailboxes(c, &pb.ListMailboxesRequest{})
	wantCode(t, err, codes.PermissionDenied)
	_, err = srv.CreateMailbox(c, &pb.CreateMailboxRequest{Name: "x", Type: "general", Addresses: []string{"@x"}})
	wantCode(t, err, codes.PermissionDenied)
}

// A step shows by id exactly the messages it could check: its project
// mailbox and the mailboxes under read. A message elsewhere and a missing id
// get the same refusal, and showing never marks a message read.
func TestMailAgent_ShowByID(t *testing.T) {
	srv := newAgentMailServer(t)
	ids := map[string]string{}
	for _, mb := range []string{"proj", "notes", "secret", "alerts"} {
		m, err := srv.SendMail(humanCtx(), &pb.SendMailRequest{Address: "@" + mb, Sender: rpcHuman, Subject: "to " + mb, Body: "body " + mb})
		if err != nil {
			t.Fatal(err)
		}
		ids[mb] = m.Id
	}
	c := agentCtx("run-1")
	for _, mb := range []string{"proj", "notes"} {
		got, err := srv.GetMailMessage(c, &pb.GetMailMessageRequest{Id: ids[mb]})
		if err != nil || got.Body != "body "+mb {
			t.Fatalf("show in %s = %+v, %v", mb, got, err)
		}
		if msgs, _ := srv.mail.ListMessages(context.Background(), mb); msgs[0].Read() {
			t.Errorf("show marked the message in %s read", mb)
		}
	}
	_, missing := srv.GetMailMessage(c, &pb.GetMailMessageRequest{Id: "msg-nope"})
	wantCode(t, missing, codes.PermissionDenied)
	for _, mb := range []string{"secret", "alerts"} { // unlisted, and send-only
		_, err := srv.GetMailMessage(c, &pb.GetMailMessageRequest{Id: ids[mb]})
		wantCode(t, err, codes.PermissionDenied)
		if err.Error() != missing.Error() {
			t.Errorf("%s: refusal differs from a missing id, so ids can be probed:\n%v\n%v", mb, err, missing)
		}
	}
	// a human still gets NotFound for a missing id
	_, err := srv.GetMailMessage(humanCtx(), &pb.GetMailMessageRequest{Id: "msg-nope"})
	wantCode(t, err, codes.NotFound)
	// no credential, no message
	_, err = srv.GetMailMessage(context.Background(), &pb.GetMailMessageRequest{Id: ids["proj"]})
	wantCode(t, err, codes.Unauthenticated)
}

func TestMailAgent_RunIdentity(t *testing.T) {
	srv := newAgentMailServer(t)
	_, err := srv.SendMail(agentCtx("nope"), &pb.SendMailRequest{Address: "@alerts"})
	wantCode(t, err, codes.NotFound)
	m1, err := srv.SendMail(agentCtx("run-1"), &pb.SendMailRequest{Address: "@alerts"})
	if err != nil || m1.Sender.Run != "run-1" || m1.Sender.Step != "build" {
		t.Fatalf("%+v, %v", m1, err)
	}

	// two active steps: the caller must say which one, and it must be active
	srv.store.CreateRun(context.Background(), &domain.Run{ID: "run-2", WorkflowName: "dev", State: domain.RunStateRunning,
		ActiveSteps: []string{"a", "b"}, ProjectDir: "/work/proj", TaskID: "t"})
	_, err = srv.SendMail(agentCtx("run-2"), &pb.SendMailRequest{Address: "@alerts"})
	wantCode(t, err, codes.FailedPrecondition)
	_, err = srv.SendMail(agentCtx("run-2", mailid.StepKey, "zzz"), &pb.SendMailRequest{Address: "@alerts"})
	wantCode(t, err, codes.FailedPrecondition)
	m, err := srv.SendMail(agentCtx("run-2", mailid.StepKey, "b"), &pb.SendMailRequest{Address: "@alerts"})
	if err != nil || m.Sender.Step != "b" {
		t.Fatalf("%+v, %v", m, err)
	}
}

func TestMailAgent_EmptyBlock(t *testing.T) {
	srv := newAgentMailServer(t)
	srv.SetMailAccessSources(
		func(dir, wf string) (domain.MailConfig, error) { return domain.MailConfig{}, nil },
		func(dir string) string { return "proj" })
	if _, err := srv.ReadMailbox(agentCtx("run-1"), &pb.ReadMailboxRequest{Mailbox: "proj"}); err != nil {
		t.Fatal(err)
	}
	_, err := srv.SendMail(agentCtx("run-1"), &pb.SendMailRequest{Address: "@alerts"})
	wantCode(t, err, codes.PermissionDenied)
}

// A request with no run metadata and no human proof is not a human.
func TestMailAgent_NoCredentialIsRefused(t *testing.T) {
	srv := newAgentMailServer(t)
	c, err := srv.callerFromContext(context.Background())
	if c != nil {
		t.Fatalf("caller = %+v", c)
	}
	wantCode(t, err, codes.Unauthenticated)
	_, err = srv.SendMail(context.Background(), &pb.SendMailRequest{Address: "@secret", Subject: "s",
		Sender: &pb.MailSender{Human: "alice"}})
	wantCode(t, err, codes.Unauthenticated)
	msgs, _ := srv.mail.ListMessages(humanCtx(), "secret")
	if len(msgs) != 0 {
		t.Fatal("refused send stored a message")
	}
}

func TestMailHuman_ProofIsFullAccess(t *testing.T) {
	srv := newAgentMailServer(t)
	c, err := srv.callerFromContext(humanCtx())
	if err != nil || c == nil || !c.human {
		t.Fatalf("callerFromContext = %+v, %v", c, err)
	}
	// @secret is not in the workflow's mail block; a human may send to it.
	if _, err := srv.SendMail(humanCtx(), &pb.SendMailRequest{Address: "@secret", Subject: "s",
		Sender: &pb.MailSender{Human: "alice"}}); err != nil {
		t.Fatal(err)
	}
}

func TestMailHuman_WrongProofRefused(t *testing.T) {
	srv := newAgentMailServer(t)
	for name, md := range map[string]metadata.MD{
		"wrong proof":         metadata.Pairs(mailid.HumanKey, "guess"),
		"run secret as proof": metadata.Pairs(mailid.HumanKey, testMailKey.RunSecret("run-1")),
		"proof, other key":    metadata.Pairs(mailid.HumanKey, mailid.Key("other").HumanProof()),
	} {
		_, err := srv.callerFromContext(metadata.NewIncomingContext(context.Background(), md))
		if status.Code(err) != codes.Unauthenticated {
			t.Errorf("%s: %v", name, err)
		}
	}
	// No key installed: nothing is accepted, not even an empty proof.
	srv.SetMailKey(nil)
	if _, err := srv.callerFromContext(humanCtx()); err == nil {
		t.Error("accepted with no key")
	}
	if _, err := srv.callerFromContext(metadata.NewIncomingContext(context.Background(), metadata.Pairs(mailid.HumanKey, ""))); err == nil {
		t.Error("empty proof accepted with no key")
	}
}

// A step that claims a run id without that run's secret is neither that run
// nor a human, even when it also sends the human header.
func TestMailAgent_RunSecretBindsIdentity(t *testing.T) {
	srv := newAgentMailServer(t)
	srv.store.CreateRun(context.Background(), &domain.Run{ID: "run-2", WorkflowName: "dev", State: domain.RunStateRunning,
		ActiveSteps: []string{"a"}, ProjectDir: "/work/proj", TaskID: "t"})
	in := func(kv ...string) context.Context {
		return metadata.NewIncomingContext(context.Background(), metadata.Pairs(kv...))
	}
	bad := map[string]context.Context{
		"id only":               in(mailid.RunKey, "run-1"),
		"other run's secret":    in(mailid.RunKey, "run-2", mailid.SecretKey, testMailKey.RunSecret("run-1")),
		"wrong secret":          in(mailid.RunKey, "run-1", mailid.SecretKey, "guess"),
		"empty secret":          in(mailid.RunKey, "run-1", mailid.SecretKey, ""),
		"human proof as secret": in(mailid.RunKey, "run-1", mailid.SecretKey, testMailKey.HumanProof()),
		"id + human proof":      in(mailid.RunKey, "run-1", mailid.HumanKey, testMailKey.HumanProof()),
	}
	for name, ctx := range bad {
		_, err := srv.SendMail(ctx, &pb.SendMailRequest{Address: "@alerts", Subject: "s"})
		if status.Code(err) != codes.Unauthenticated {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if strings.Contains(err.Error(), testMailKey.RunSecret("run-1")) {
			t.Errorf("%s: error reveals the secret", name)
		}
	}
	msgs, _ := srv.mail.ListMessages(humanCtx(), "alerts")
	if len(msgs) != 0 {
		t.Fatal("refused sends stored mail")
	}
	// run-2's own secret works for run-2.
	if m, err := srv.SendMail(agentCtx("run-2"), &pb.SendMailRequest{Address: "@alerts", Subject: "s"}); err != nil || m.Sender.Run != "run-2" {
		t.Fatalf("%+v %v", m, err)
	}
}

// Every mail RPC refuses an unidentified caller.
func TestMailAgent_EveryRPCRefusesNoCredential(t *testing.T) {
	srv := newAgentMailServer(t)
	ctx := context.Background()
	calls := map[string]func() error{
		"send": func() error {
			_, e := srv.SendMail(ctx, &pb.SendMailRequest{Address: "@alerts", Subject: "s"})
			return e
		},
		"read": func() error { _, e := srv.ReadMailbox(ctx, &pb.ReadMailboxRequest{Mailbox: "notes"}); return e },
		"list": func() error {
			_, e := srv.ListMailMessages(ctx, &pb.ListMailMessagesRequest{Mailbox: "notes"})
			return e
		},
		"attachment": func() error {
			return srv.GetMailAttachment(&pb.GetMailAttachmentRequest{Id: "x", Name: "a"}, &chunkStream{ctx: ctx})
		},
		"search": func() error { _, e := srv.SearchMail(ctx, &pb.SearchMailRequest{Query: "x"}); return e },
		"boxes":  func() error { _, e := srv.ListMailboxes(ctx, &pb.ListMailboxesRequest{}); return e },
		"create": func() error {
			_, e := srv.CreateMailbox(ctx, &pb.CreateMailboxRequest{Name: "n", Type: "general"})
			return e
		},
	}
	for name, f := range calls {
		if status.Code(f()) != codes.Unauthenticated {
			t.Errorf("%s: not refused", name)
		}
	}
}

// attachMsg stores a message with one attachment, sent to address by a human.
func attachMsg(t *testing.T, srv *ClocheServer, address string) string {
	t.Helper()
	f := filepath.Join(t.TempDir(), "a.txt")
	if err := os.WriteFile(f, []byte("secret-bytes"), 0o644); err != nil {
		t.Fatal(err)
	}
	m, err := srv.SendMail(humanCtx(), &pb.SendMailRequest{Address: address, Subject: "s", Sender: rpcHuman, AttachPaths: []string{f}})
	if err != nil {
		t.Fatal(err)
	}
	return m.Id
}

func TestMailAgent_AttachmentAccess(t *testing.T) {
	srv := newAgentMailServer(t)
	srv.SetMailAttachmentDir(filepath.Join(t.TempDir(), "store"))
	get := func(ctx context.Context, id string) (*chunkStream, error) {
		cs := &chunkStream{ctx: ctx}
		return cs, srv.GetMailAttachment(&pb.GetMailAttachmentRequest{Id: id, Name: "a.txt"}, cs)
	}
	secret := attachMsg(t, srv, "@secret")
	notes := attachMsg(t, srv, "@notes")
	alerts := attachMsg(t, srv, "@alerts") // send-only for the step
	proj := attachMsg(t, srv, "@proj")

	cs, err := get(context.Background(), notes)
	wantCode(t, err, codes.Unauthenticated)
	if len(cs.data) != 0 {
		t.Errorf("sent %q without credential", cs.data)
	}
	for name, id := range map[string]string{"unlisted": secret, "send-only": alerts, "missing": "nope"} {
		cs, err := get(agentCtx("run-1"), id)
		if status.Code(err) != codes.PermissionDenied || len(cs.data) != 0 {
			t.Errorf("%s: err=%v data=%q", name, err, cs.data)
		}
	}
	for name, id := range map[string]string{"read-listed": notes, "own project": proj} {
		if cs, err := get(agentCtx("run-1"), id); err != nil || string(cs.data) != "secret-bytes" {
			t.Errorf("%s: %q, %v", name, cs.data, err)
		}
	}
	for _, id := range []string{secret, notes, alerts, proj} {
		if cs, err := get(humanCtx(), id); err != nil || string(cs.data) != "secret-bytes" {
			t.Errorf("human: %q, %v", cs.data, err)
		}
	}
	wantCode(t, func() error { _, e := get(humanCtx(), "nope"); return e }(), codes.NotFound)
}
