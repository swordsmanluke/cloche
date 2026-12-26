package grpc

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	pb "github.com/swordsmanluke/cloche/api/clochepb"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/ports"
	"google.golang.org/grpc/codes"
	grpcstatus "google.golang.org/grpc/status"
)

// addRun adds a running run of a task in the agent test project.
func addRun(t *testing.T, srv *ClocheServer, id, task, attempt string, started time.Time) {
	t.Helper()
	err := srv.store.CreateRun(context.Background(), &domain.Run{ID: id, WorkflowName: "dev", State: domain.RunStateRunning,
		ActiveSteps: []string{"build"}, ProjectDir: "/work/proj", TaskID: task, AttemptID: attempt, StartedAt: started})
	if err != nil {
		t.Fatal(err)
	}
}

// sendAs sends from run to address and returns the stored message.
func sendAs(t *testing.T, srv *ClocheServer, run, addr, subject string) *pb.MailMessageInfo {
	t.Helper()
	m, err := srv.SendMail(agentCtx(run), &pb.SendMailRequest{Address: addr, Subject: subject, Body: "b", ExpectsReply: true})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func ownAddress(t *testing.T, srv *ClocheServer, run string) string {
	t.Helper()
	c, err := srv.callerFromContext(agentCtx(run))
	if err != nil {
		t.Fatal(err)
	}
	return string(c.taskAddr)
}

func TestMailAgents_SenderAddressIsTheRunsTaskAddress(t *testing.T) {
	srv := newAgentMailServer(t)
	now := time.Now()
	addRun(t, srv, "run-2", "task-9", "a2", now)  // a second run of the same task
	addRun(t, srv, "run-3", "task-10", "a3", now) // another task
	m1, err := srv.SendMail(agentCtx("run-1"), &pb.SendMailRequest{Address: "@alerts", Subject: "s",
		Sender: &pb.MailSender{Human: "mallory", Address: "00000000-0000-4000-8000-000000000000"}})
	if err != nil {
		t.Fatal(err)
	}
	m2 := sendAs(t, srv, "run-2", "@alerts", "again")
	m3 := sendAs(t, srv, "run-3", "@alerts", "other")
	if !domain.IsTaskAddress(m1.Sender.Address) || m1.Sender.Address == "00000000-0000-4000-8000-000000000000" {
		t.Errorf("sender address = %q: want a minted address, not the request's", m1.Sender.Address)
	}
	got, _ := srv.mail.GetMessage(context.Background(), m1.Id)
	if got.Sender.Address != ownAddress(t, srv, "run-1") || got.Sender.Human != "" {
		t.Errorf("stored sender = %+v", got.Sender)
	}
	if m2.Sender.Address != got.Sender.Address {
		t.Error("a second run of the task got another address")
	}
	if m3.Sender.Address == got.Sender.Address {
		t.Error("another task shares the address")
	}
	// the stored mapping is the daemon's: task and project
	tasks, _ := srv.mail.ListTaskAddresses(context.Background())
	if len(tasks) != 2 {
		t.Fatalf("tasks = %+v", tasks)
	}
	// a human's message has none, even if the request names one
	h, err := srv.SendMail(humanCtx(), &pb.SendMailRequest{Address: "@alerts", Subject: "h",
		Sender: &pb.MailSender{Human: "lucas", Address: m1.Sender.Address}})
	if err != nil {
		t.Fatal(err)
	}
	if h.Sender.Address != "" {
		t.Errorf("human sender address = %q", h.Sender.Address)
	}
}

func TestMailAgents_StepReadsOwnAddressWithoutAMailBlock(t *testing.T) {
	srv := newAgentMailServer(t)
	srv.SetMailAccessSources(func(string, string) (domain.MailConfig, error) { return domain.MailConfig{}, nil },
		func(string) string { return "proj" })
	addRun(t, srv, "run-3", "task-10", "a3", time.Now())
	mine, other := ownAddress(t, srv, "run-1"), ownAddress(t, srv, "run-3")
	for _, a := range []string{mine, other} {
		if _, err := srv.SendMail(humanCtx(), &pb.SendMailRequest{Address: a, Sender: rpcHuman, Subject: "for " + a[:4]}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := srv.SendMail(humanCtx(), &pb.SendMailRequest{Address: "@proj", Sender: rpcHuman, Subject: "project"}); err != nil {
		t.Fatal(err)
	}
	// no mailbox: own address, plus the project mailbox
	r, err := srv.ReadMailbox(agentCtx("run-1"), &pb.ReadMailboxRequest{})
	if err != nil || len(r.Messages) != 2 {
		t.Fatalf("check = %+v, %v", r, err)
	}
	subjects := r.Messages[0].Subject + "|" + r.Messages[1].Subject
	if !strings.Contains(subjects, "for "+mine[:4]) || strings.Contains(subjects, "for "+other[:4]) {
		t.Errorf("check returned %q", subjects)
	}
	// own mail is marked read; the other task's is not
	if msgs, _ := srv.mail.ListMessages(context.Background(), mine); !msgs[0].Read() {
		t.Error("own mail not marked read")
	}
	if msgs, _ := srv.mail.ListMessages(context.Background(), other); msgs[0].Read() {
		t.Error("another task's mail was marked read")
	}
	if r, _ = srv.ReadMailbox(agentCtx("run-1"), &pb.ReadMailboxRequest{}); len(r.Messages) != 0 {
		t.Errorf("second check returned %d", len(r.Messages))
	}
}

func TestMailAgents_StepCannotReachAnotherTasksMail(t *testing.T) {
	srv := newAgentMailServer(t)
	// the workflow lists agents under read: it grants nothing more
	srv.SetMailAccessSources(func(string, string) (domain.MailConfig, error) {
		return domain.MailConfig{Read: []string{"agents"}, Declared: true}, nil
	}, func(string) string { return "proj" })
	addRun(t, srv, "run-3", "task-10", "a3", time.Now())
	mine, other := ownAddress(t, srv, "run-1"), ownAddress(t, srv, "run-3")
	for _, a := range []string{mine, other} {
		if _, err := srv.SendMail(humanCtx(), &pb.SendMailRequest{Address: a, Sender: rpcHuman, Subject: "secret " + a}); err != nil {
			t.Fatal(err)
		}
	}
	ctx := agentCtx("run-1")
	only := func(what string, msgs []*pb.MailMessageInfo) {
		t.Helper()
		if len(msgs) != 1 || msgs[0].Address != mine {
			t.Errorf("%s returned %d messages, want only the step's own", what, len(msgs))
		}
	}
	for _, box := range []string{"agents", "@agents", mine} {
		l, err := srv.ListMailMessages(ctx, &pb.ListMailMessagesRequest{Mailbox: box})
		if err != nil {
			t.Fatalf("list %s: %v", box, err)
		}
		only("list "+box, l.Messages)
		s, err := srv.SearchMail(ctx, &pb.SearchMailRequest{Query: "secret", Mailbox: box})
		if err != nil || len(s.Hits) != 1 || s.Hits[0].Message.Address != mine || s.Hits[0].Mailbox != "agents" {
			t.Errorf("search %s = %+v, %v", box, s, err)
		}
	}
	// another task's address by name: refused, from every command
	_, err := srv.ListMailMessages(ctx, &pb.ListMailMessagesRequest{Mailbox: other})
	wantCode(t, err, codes.PermissionDenied)
	_, err = srv.ReadMailbox(ctx, &pb.ReadMailboxRequest{Mailbox: other})
	wantCode(t, err, codes.PermissionDenied)
	_, err = srv.SearchMail(ctx, &pb.SearchMailRequest{Query: "secret", Mailbox: other})
	wantCode(t, err, codes.PermissionDenied)
	// a search with no mailbox covers the step's own mail only
	s, err := srv.SearchMail(ctx, &pb.SearchMailRequest{Query: "secret"})
	if err != nil || len(s.Hits) != 1 || s.Hits[0].Message.Address != mine {
		t.Errorf("implicit search = %+v, %v", s, err)
	}
	// check on agents reads only its own, and leaves the other unread
	r, err := srv.ReadMailbox(ctx, &pb.ReadMailboxRequest{Mailbox: "agents"})
	if err != nil {
		t.Fatal(err)
	}
	only("check agents", r.Messages)
	if msgs, _ := srv.mail.ListMessages(context.Background(), other); msgs[0].Read() {
		t.Error("another task's mail was marked read")
	}
	// by id, the step reads its own message and not the other task's
	got, err := srv.GetMailMessage(ctx, &pb.GetMailMessageRequest{Id: r.Messages[0].Id})
	if err != nil || got.Address != mine {
		t.Errorf("show of own message = %+v, %v", got, err)
	}
	theirs, _ := srv.mail.ListMessages(context.Background(), other)
	_, err = srv.GetMailMessage(ctx, &pb.GetMailMessageRequest{Id: theirs[0].ID})
	wantCode(t, err, codes.PermissionDenied)
	// and no UUID of another task is shown to a step
	for _, m := range r.Messages {
		if m.Sender != nil && m.Sender.Address != "" {
			t.Errorf("step sees a sender address: %q", m.Sender.Address)
		}
	}
}

func TestMailAgents_StepCannotSendToATaskAddress(t *testing.T) {
	srv := newAgentMailServer(t)
	addRun(t, srv, "run-3", "task-10", "a3", time.Now())
	other, mine := ownAddress(t, srv, "run-3"), ownAddress(t, srv, "run-1")
	// even listed in the mail block, a task address is not a valid target
	srv.SetMailAccessSources(func(string, string) (domain.MailConfig, error) {
		return domain.MailConfig{Send: []string{other, mine, "alerts"}}, nil
	}, func(string) string { return "proj" })
	for _, a := range []string{other, mine, "@" + other} {
		_, err := srv.SendMail(agentCtx("run-1"), &pb.SendMailRequest{Address: a, Subject: "s"})
		wantCode(t, err, codes.PermissionDenied)
	}
	// a human may send to any task address
	if _, err := srv.SendMail(humanCtx(), &pb.SendMailRequest{Address: other, Sender: rpcHuman, Subject: "h"}); err != nil {
		t.Errorf("human send: %v", err)
	}
}

func TestMailAgents_StepReplies(t *testing.T) {
	srv := newAgentMailServer(t)
	addRun(t, srv, "run-3", "task-10", "a3", time.Now())
	mine, other := ownAddress(t, srv, "run-1"), ownAddress(t, srv, "run-3")
	// a message delivered to the step's own address: the reply goes to its sender
	hm, _ := srv.SendMail(humanCtx(), &pb.SendMailRequest{Address: mine, Sender: rpcHuman, Subject: "ping"})
	_, err := srv.ReplyToMail(agentCtx("run-1"), &pb.ReplyToMailRequest{ToId: hm.Id, Body: "pong", Sender: &pb.MailSender{Human: "mallory"}})
	wantCode(t, err, codes.InvalidArgument) // a person's mail to the step's own address has nowhere to be answered
	// run-3 asks in the project mailbox (readable by run-1); run-1 replies to run-3's address
	q := sendAs(t, srv, "run-3", "@alerts", "question")
	srv.SetMailAccessSources(func(string, string) (domain.MailConfig, error) {
		return domain.MailConfig{Read: []string{"alerts"}}, nil
	}, func(string) string { return "proj" })
	r2, err := srv.ReplyToMail(agentCtx("run-1"), &pb.ReplyToMailRequest{ToId: q.Id, Body: "answer"})
	if err != nil {
		t.Fatalf("reply in a readable mailbox: %v", err)
	}
	stored, _ := srv.mail.GetMessage(context.Background(), r2.Id)
	if stored.Address != other || r2.Thread != q.Thread {
		t.Errorf("reply delivered to %s thread %s, want %s thread %s", stored.Address, r2.Thread, other, q.Thread)
	}
	if r2.Sender.Human != "" || r2.Sender.Address != mine || r2.Sender.Run != "run-1" {
		t.Errorf("reply sender = %+v", r2.Sender)
	}
	if r2.Address != "" {
		t.Errorf("a step is shown another task's address: %q", r2.Address)
	}
	// run-3 receives it at its own address
	got, err := srv.ReadMailbox(agentCtx("run-3"), &pb.ReadMailboxRequest{Mailbox: "agents"})
	if err != nil || len(got.Messages) != 1 || got.Messages[0].Id != r2.Id {
		t.Fatalf("run-3 check = %+v, %v", got, err)
	}
	// mail in a mailbox the step may not read, and another task's mail, are refused
	secret := mustSendHuman(t, srv, "@secret")
	_, err = srv.ReplyToMail(agentCtx("run-1"), &pb.ReplyToMailRequest{ToId: secret.Id, Body: "x"})
	wantCode(t, err, codes.PermissionDenied)
	theirs := mustSendHuman(t, srv, other)
	_, err = srv.ReplyToMail(agentCtx("run-1"), &pb.ReplyToMailRequest{ToId: theirs.Id, Body: "x"})
	wantCode(t, err, codes.PermissionDenied)
	_, err = srv.ReplyToMail(agentCtx("run-1"), &pb.ReplyToMailRequest{ToId: "no-such", Body: "x"})
	wantCode(t, err, codes.PermissionDenied)
	// the rest stays human-only
	_, err = srv.MarkMailUnread(agentCtx("run-1"), &pb.MarkMailUnreadRequest{Id: hm.Id})
	wantCode(t, err, codes.PermissionDenied)
	_, err = srv.DeleteMailMessage(agentCtx("run-1"), &pb.DeleteMailMessageRequest{Id: hm.Id})
	wantCode(t, err, codes.PermissionDenied)
	_, err = srv.ListMailboxes(agentCtx("run-1"), &pb.ListMailboxesRequest{})
	wantCode(t, err, codes.PermissionDenied)
	_, err = srv.ResolveMailAddress(agentCtx("run-1"), &pb.ResolveMailAddressRequest{Address: "@task-10"})
	wantCode(t, err, codes.PermissionDenied)
}

func mustSendHuman(t *testing.T, srv *ClocheServer, addr string) *pb.MailMessageInfo {
	t.Helper()
	m, err := srv.SendMail(humanCtx(), &pb.SendMailRequest{Address: addr, Sender: rpcHuman, Subject: "to " + addr})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestMailAgents_ReservedNames(t *testing.T) {
	srv := newMailServer(t)
	ctx := humanCtx()
	for _, req := range []*pb.CreateMailboxRequest{
		{Name: "agents", Type: "general", Addresses: []string{"@agents"}},
		{Name: "ok", Type: "general", Addresses: []string{"@ok", "@0a1b2c3d-4e5f-4a1b-8c2d-3e4f5a6b7c8d"}},
	} {
		_, err := srv.CreateMailbox(ctx, req)
		wantCode(t, err, codes.InvalidArgument)
	}
	_, err := srv.DeleteMailbox(ctx, &pb.DeleteMailboxRequest{Name: "agents", Force: true})
	wantCode(t, err, codes.InvalidArgument)
	// a step cannot create or delete anything
	srv2 := newAgentMailServer(t)
	_, err = srv2.CreateMailbox(agentCtx("run-1"), &pb.CreateMailboxRequest{Name: "x", Type: "general", Addresses: []string{"@x"}})
	wantCode(t, err, codes.PermissionDenied)
	_, err = srv2.DeleteMailbox(agentCtx("run-1"), &pb.DeleteMailboxRequest{Name: "agents", Force: true})
	wantCode(t, err, codes.PermissionDenied)
}

func TestMailAgents_AliasForPeopleUUIDInJSON(t *testing.T) {
	srv := newAgentMailServer(t)
	addRun(t, srv, "run-2", "task-9", "6gom", time.Now().Add(time.Hour)) // the latest run of task-9
	m := sendAs(t, srv, "run-1", "@alerts", "hello")
	got, err := srv.GetMailMessage(humanCtx(), &pb.GetMailMessageRequest{Id: m.Id})
	if err != nil {
		t.Fatal(err)
	}
	if got.Sender.Alias != "@task-9 (6gom)" || !domain.IsTaskAddress(got.Sender.Address) {
		t.Errorf("sender = %+v: want the alias and the UUID", got.Sender)
	}
	// a human message delivered to the task shows the alias as the delivered-to name
	to := mustSendHuman(t, srv, got.Sender.Address)
	if to.AddressAlias != "@task-9 (6gom)" || to.Address != got.Sender.Address {
		t.Errorf("to = %+v", to)
	}
}

func TestMailAgents_HumanAddressesATaskByAliasOrTaskID(t *testing.T) {
	srv := newAgentMailServer(t)
	addRun(t, srv, "run-2", "task-9", "6gom", time.Now().Add(time.Hour))
	addRun(t, srv, "run-3", "task-10", "zzzz", time.Now())
	m := sendAs(t, srv, "run-1", "@alerts", "hello")
	mine := m.Sender.Address
	sendAs(t, srv, "run-3", "@alerts", "hello") // mint task-10's address
	for _, in := range []string{"@task-9 (6gom)", "task-9", "@task-9"} {
		got, err := srv.SendMail(humanCtx(), &pb.SendMailRequest{Address: in, Sender: rpcHuman, Subject: "via " + in})
		if err != nil || got.Address != mine {
			t.Errorf("send to %q: %+v, %v; want delivery to the task's address", in, got, err)
		}
		mb, err := srv.ResolveMailAddress(humanCtx(), &pb.ResolveMailAddressRequest{Address: in})
		if err != nil || mb.Name != "agents" || len(mb.Addresses) != 0 {
			t.Errorf("resolve %q = %+v, %v", in, mb, err)
		}
	}
	if _, err := srv.SendMail(humanCtx(), &pb.SendMailRequest{Address: "@nobody", Sender: rpcHuman, Subject: "s"}); codeOf(err) != codes.NotFound {
		t.Errorf("unknown target: %v", err)
	}
	// the same task id in another project is a second candidate
	other := &domain.Run{ID: "run-x", WorkflowName: "dev", State: domain.RunStateRunning, ActiveSteps: []string{"build"},
		ProjectDir: "/work/other", TaskID: "task-9", AttemptID: "9999", StartedAt: time.Now()}
	if err := srv.store.CreateRun(context.Background(), other); err != nil {
		t.Fatal(err)
	}
	sendAs(t, srv, "run-x", "@alerts", "from the other project")
	_, err := srv.SendMail(humanCtx(), &pb.SendMailRequest{Address: "task-9", Sender: rpcHuman, Subject: "s"})
	wantCode(t, err, codes.InvalidArgument)
	if !strings.Contains(err.Error(), "@task-9 (6gom)") || !strings.Contains(err.Error(), "@task-9 (9999)") {
		t.Errorf("ambiguity error does not list the candidates: %v", err)
	}
	if _, err := srv.SendMail(humanCtx(), &pb.SendMailRequest{Address: "@task-9 (9999)", Sender: rpcHuman, Subject: "s"}); err != nil {
		t.Errorf("the alias disambiguates: %v", err)
	}
}

func codeOf(err error) codes.Code { return grpcstatus.Code(err) }

func TestMailAgents_HumanReplyAndAnswerReachTheAskingStep(t *testing.T) {
	srv := newAgentMailServer(t)
	addRun(t, srv, "run-3", "task-10", "a3", time.Now())
	if _, err := srv.CreateMailbox(humanCtx(), &pb.CreateMailboxRequest{Name: "ask", Type: "qa", Addresses: []string{"@ask"}}); err != nil {
		t.Fatal(err)
	}
	srv.SetMailAccessSources(func(string, string) (domain.MailConfig, error) {
		return domain.MailConfig{Send: []string{"alerts", "ask"}}, nil
	}, func(string) string { return "proj" })

	g := sendAs(t, srv, "run-1", "@alerts", "need a hand")
	if _, err := srv.ReplyToMail(humanCtx(), &pb.ReplyToMailRequest{ToId: g.Id, Sender: rpcHuman, Body: "here you go"}); err != nil {
		t.Fatal(err)
	}
	got, err := srv.ReadMailbox(agentCtx("run-1"), &pb.ReadMailboxRequest{})
	if err != nil || len(got.Messages) != 1 || got.Messages[0].Body != "here you go" || got.Messages[0].Thread != g.Thread {
		t.Fatalf("reply check = %+v, %v", got, err)
	}
	if again, _ := srv.ReadMailbox(agentCtx("run-1"), &pb.ReadMailboxRequest{}); len(again.Messages) != 0 {
		t.Errorf("second check = %+v", again.Messages)
	}

	batch := &pb.MailQuestionBatch{Title: "T", Questions: []*pb.MailQuestion{{Prompt: "A?"}, {Prompt: "B?"}}}
	q, err := srv.SendMail(agentCtx("run-1"), &pb.SendMailRequest{Address: "@ask", Subject: "s", Questions: batch})
	if err != nil {
		t.Fatal(err)
	}
	ans := []*pb.MailAnswer{
		{Id: q.Questions.Questions[0].Id, Prompt: "A?", Selected: []string{"x"}, Other: "o", Text: "t1", Author: "lucas"},
		{Id: q.Questions.Questions[1].Id, Prompt: "B?", Text: "t2", Author: "lucas"},
	}
	if _, err := srv.AnswerMail(humanCtx(), &pb.AnswerMailRequest{Id: q.Id, Answers: ans}); err != nil {
		t.Fatal(err)
	}
	got, err = srv.ReadMailbox(agentCtx("run-1"), &pb.ReadMailboxRequest{})
	if err != nil || len(got.Messages) != 1 || got.Messages[0].Thread != q.Thread || len(got.Messages[0].Answers) != 2 {
		t.Fatalf("answer check = %+v, %v", got, err)
	}
	if a := got.Messages[0].Answers[0]; a.Other != "o" || a.Text != "t1" || a.Selected[0] != "x" || a.Prompt != "A?" {
		t.Errorf("answer = %+v", a)
	}
	if other, _ := srv.ReadMailbox(agentCtx("run-3"), &pb.ReadMailboxRequest{}); len(other.Messages) != 0 {
		t.Errorf("another task saw %+v", other.Messages)
	}
}

func TestMailAgents_StepReplyToHumanAtOwnAddressRefused(t *testing.T) {
	srv := newAgentMailServer(t)
	mine := ownAddress(t, srv, "run-1")
	hm := mustSendHuman(t, srv, mine)
	_, err := srv.ReplyToMail(agentCtx("run-1"), &pb.ReplyToMailRequest{ToId: hm.Id, Body: "pong"})
	wantCode(t, err, codes.InvalidArgument)
	// nothing was delivered to the step's own address by its reply
	got, err := srv.ReadMailbox(agentCtx("run-1"), &pb.ReadMailboxRequest{Mailbox: "agents"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Messages) != 1 || got.Messages[0].Id != hm.Id {
		t.Errorf("step's check = %d messages, want only the human's", len(got.Messages))
	}
}

// getFailsStore makes GetMessage fail with a store error.
type getFailsStore struct {
	ports.MailStore
	err error
}

func (g getFailsStore) GetMessage(context.Context, string) (domain.MailMessage, error) {
	return domain.MailMessage{}, g.err
}

func TestMailAgents_StepReplyStoreErrorNotPermissionDenied(t *testing.T) {
	srv := newAgentMailServer(t)
	hm := mustSendHuman(t, srv, ownAddress(t, srv, "run-1"))
	real := srv.mail
	srv.mail = getFailsStore{MailStore: real, err: errors.New("disk I/O error")}
	_, err := srv.ReplyToMail(agentCtx("run-1"), &pb.ReplyToMailRequest{ToId: hm.Id, Body: "x"})
	wantCode(t, err, codes.Internal)
	// a missing message is still refused as unreadable
	srv.mail = real
	_, err = srv.ReplyToMail(agentCtx("run-1"), &pb.ReplyToMailRequest{ToId: "no-such", Body: "x"})
	wantCode(t, err, codes.PermissionDenied)
}

// readFailsForTask passes ReadMailbox through except for the task address,
// where it fails: the second read of an implicit check.
type readFailsForTask struct {
	ports.MailStore
	addr string
}

func (f readFailsForTask) ReadMailbox(ctx context.Context, mailbox string) ([]domain.MailMessage, error) {
	if mailbox == f.addr {
		return nil, errors.New("boom")
	}
	return f.MailStore.ReadMailbox(ctx, mailbox)
}

// A check that fails on the task address must not lose the project mail it
// already marked read: the mail is returned, or still unread.
func TestMailAgents_ImplicitCheckSecondReadFailsLosesNoMail(t *testing.T) {
	srv := newAgentMailServer(t)
	srv.SetMailAccessSources(func(string, string) (domain.MailConfig, error) { return domain.MailConfig{}, nil },
		func(string) string { return "proj" })
	if _, err := srv.SendMail(humanCtx(), &pb.SendMailRequest{Address: "@proj", Sender: rpcHuman, Subject: "project"}); err != nil {
		t.Fatal(err)
	}
	srv.SetMailStore(readFailsForTask{srv.mail, ownAddress(t, srv, "run-1")})
	r, err := srv.ReadMailbox(agentCtx("run-1"), &pb.ReadMailboxRequest{})
	delivered := err == nil && len(r.Messages) == 1 && r.Messages[0].Subject == "project"
	msgs, _ := srv.mail.ListMessages(context.Background(), "proj")
	if !delivered && (len(msgs) != 1 || msgs[0].Read()) {
		t.Fatalf("project mail lost: resp=%+v err=%v, read=%v", r, err, len(msgs) == 1 && msgs[0].Read())
	}
}

// With no failure and no project mailbox, the task's own mail still arrives.
func TestMailAgents_ImplicitCheckWithoutProjectMailbox(t *testing.T) {
	srv := newAgentMailServer(t)
	srv.SetMailAccessSources(func(string, string) (domain.MailConfig, error) { return domain.MailConfig{}, nil },
		func(string) string { return "nosuchproject" })
	mine := ownAddress(t, srv, "run-1")
	if _, err := srv.SendMail(humanCtx(), &pb.SendMailRequest{Address: mine, Sender: rpcHuman, Subject: "mine"}); err != nil {
		t.Fatal(err)
	}
	r, err := srv.ReadMailbox(agentCtx("run-1"), &pb.ReadMailboxRequest{})
	if err != nil || len(r.Messages) != 1 || r.Messages[0].Subject != "mine" {
		t.Fatalf("check = %+v, %v", r, err)
	}
}

// runSpy records the task id of every ListRunsFiltered call.
type runSpy struct {
	ports.RunStore
	taskIDs []string
}

func (s *runSpy) ListRunsFiltered(ctx context.Context, f domain.RunListFilter) ([]*domain.Run, error) {
	s.taskIDs = append(s.taskIDs, f.TaskID)
	return s.RunStore.ListRunsFiltered(ctx, f)
}

func TestMailAgents_ResolveMailTaskLooksUpOnlyMatchingTasks(t *testing.T) {
	srv := newAgentMailServer(t)
	now := time.Now()
	addRun(t, srv, "run-2", "task-10", "a2", now)
	addRun(t, srv, "run-3", "task-11", "a3", now)
	addRun(t, srv, "run-4", "task-10", "a4", now.Add(time.Hour)) // same task, later attempt
	for _, r := range []string{"run-1", "run-2", "run-3", "run-4"} {
		ownAddress(t, srv, r) // mints the address
	}
	spy := &runSpy{RunStore: srv.store}
	srv.store = spy
	for _, in := range []string{"task-10", "@task-10", "@task-10 (a4)"} {
		spy.taskIDs = nil
		got, ok, err := srv.ResolveMailTask(context.Background(), in)
		if err != nil || !ok || got.TaskID != "task-10" {
			t.Fatalf("resolve %q = %+v, %v, %v", in, got, ok, err)
		}
		if len(spy.taskIDs) == 0 {
			t.Fatalf("resolve %q looked up no attempt", in)
		}
		for _, id := range spy.taskIDs {
			if id != "task-10" {
				t.Errorf("resolve %q queried runs of %q", in, id)
			}
		}
	}
	if _, ok, _ := srv.ResolveMailTask(context.Background(), "nope"); ok {
		t.Error("unknown id resolved")
	}
	if _, ok, _ := srv.ResolveMailTask(context.Background(), "@task-10 (zzz)"); ok {
		t.Error("unknown attempt resolved")
	}
}
