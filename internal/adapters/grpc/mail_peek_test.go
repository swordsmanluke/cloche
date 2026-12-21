package grpc

import (
	"context"
	"reflect"
	"testing"
	"time"

	pb "github.com/swordsmanluke/cloche/api/clochepb"
	"google.golang.org/grpc/codes"
)

func subjects(ms []*pb.MailMessageInfo) []string {
	var out []string
	for _, m := range ms {
		out = append(out, m.Subject)
	}
	return out
}

func unreadCount(t *testing.T, srv *ClocheServer, target string) int {
	t.Helper()
	msgs, err := srv.mail.ListMessages(context.Background(), target)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, m := range msgs {
		if !m.Read() {
			n++
		}
	}
	return n
}

func TestMailPeek_LeavesUnreadAndPlainCheckMarksRead(t *testing.T) {
	srv := newAgentMailServer(t)
	for _, s := range []string{"one", "two"} {
		if _, err := srv.SendMail(humanCtx(), &pb.SendMailRequest{Address: "@notes", Sender: rpcHuman, Subject: s}); err != nil {
			t.Fatal(err)
		}
	}
	peeked, err := srv.ReadMailbox(humanCtx(), &pb.ReadMailboxRequest{Mailbox: "notes", Peek: true})
	if err != nil || !reflect.DeepEqual(subjects(peeked.Messages), []string{"one", "two"}) {
		t.Fatalf("peek = %v, %v", subjects(peeked.Messages), err)
	}
	if n := unreadCount(t, srv, "notes"); n != 2 {
		t.Fatalf("after peek %d unread, want 2", n)
	}
	plain, err := srv.ReadMailbox(humanCtx(), &pb.ReadMailboxRequest{Mailbox: "notes"})
	if err != nil {
		t.Fatal(err)
	}
	for i := range plain.Messages {
		if plain.Messages[i].Id != peeked.Messages[i].Id {
			t.Errorf("plain check message %d = %s, peek had %s", i, plain.Messages[i].Id, peeked.Messages[i].Id)
		}
	}
	if len(plain.Messages) != 2 || unreadCount(t, srv, "notes") != 0 {
		t.Errorf("plain check returned %d, %d unread left", len(plain.Messages), unreadCount(t, srv, "notes"))
	}
	if again, _ := srv.ReadMailbox(humanCtx(), &pb.ReadMailboxRequest{Mailbox: "notes"}); len(again.Messages) != 0 {
		t.Errorf("second plain check returned %d", len(again.Messages))
	}
	if again, _ := srv.ReadMailbox(humanCtx(), &pb.ReadMailboxRequest{Mailbox: "notes", Peek: true}); len(again.Messages) != 0 {
		t.Errorf("peek after read returned %d", len(again.Messages))
	}
}

func TestMailPeek_HumanReadsOneTasksMailInAgents(t *testing.T) {
	srv := newAgentMailServer(t)
	addRun(t, srv, "run-3", "task-10", "a3", time.Now())
	mine, other := ownAddress(t, srv, "run-1"), ownAddress(t, srv, "run-3")
	for addr, s := range map[string]string{mine: "for nine", other: "for ten"} {
		if _, err := srv.SendMail(humanCtx(), &pb.SendMailRequest{Address: addr, Sender: rpcHuman, Subject: s}); err != nil {
			t.Fatal(err)
		}
	}
	for _, task := range []string{"task-9", "@task-9"} {
		r, err := srv.ReadMailbox(humanCtx(), &pb.ReadMailboxRequest{Mailbox: "agents", Task: task, Peek: true})
		if err != nil || !reflect.DeepEqual(subjects(r.Messages), []string{"for nine"}) {
			t.Errorf("peek task %q = %v, %v", task, subjects(r.Messages), err)
		}
	}
	if unreadCount(t, srv, mine) != 1 || unreadCount(t, srv, other) != 1 {
		t.Error("peek changed read state")
	}
	_, err := srv.ReadMailbox(humanCtx(), &pb.ReadMailboxRequest{Mailbox: "agents", Task: "nobody", Peek: true})
	wantCode(t, err, codes.NotFound)
	_, err = srv.ReadMailbox(humanCtx(), &pb.ReadMailboxRequest{Mailbox: "notes", Task: "task-9", Peek: true})
	wantCode(t, err, codes.InvalidArgument)
}

func TestMailList_HumanListsOneTasksMailInAgents(t *testing.T) {
	srv := newAgentMailServer(t)
	addRun(t, srv, "run-3", "task-10", "a3", time.Now())
	mine, other := ownAddress(t, srv, "run-1"), ownAddress(t, srv, "run-3")
	for _, a := range []string{mine, mine, other} {
		if _, err := srv.SendMail(humanCtx(), &pb.SendMailRequest{Address: a, Sender: rpcHuman, Subject: "s"}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := srv.ReadMailbox(humanCtx(), &pb.ReadMailboxRequest{Mailbox: "agents", Task: "task-9"}); err != nil {
		t.Fatal(err) // one task's mail read: list still shows read and unread
	}
	one, err := srv.ListMailMessages(humanCtx(), &pb.ListMailMessagesRequest{Mailbox: "agents", Task: "task-9"})
	if err != nil || len(one.Messages) != 2 {
		t.Fatalf("list task = %d, %v; want 2 (read and unread)", len(one.Messages), err)
	}
	all, err := srv.ListMailMessages(humanCtx(), &pb.ListMailMessagesRequest{Mailbox: "agents"})
	if err != nil || len(all.Messages) != 3 {
		t.Fatalf("list agents = %d, %v; want 3", len(all.Messages), err)
	}
	if unreadCount(t, srv, other) != 1 {
		t.Error("list changed read state")
	}
	_, err = srv.ListMailMessages(humanCtx(), &pb.ListMailMessagesRequest{Mailbox: "agents", Task: "nobody"})
	wantCode(t, err, codes.NotFound)
}

func TestMailPeek_StepMayPeekOwnAddressOnly(t *testing.T) {
	srv := newAgentMailServer(t)
	addRun(t, srv, "run-3", "task-10", "a3", time.Now())
	mine, other := ownAddress(t, srv, "run-1"), ownAddress(t, srv, "run-3")
	for _, a := range []string{mine, other} {
		if _, err := srv.SendMail(humanCtx(), &pb.SendMailRequest{Address: a, Sender: rpcHuman, Subject: "s"}); err != nil {
			t.Fatal(err)
		}
	}
	r, err := srv.ReadMailbox(agentCtx("run-1"), &pb.ReadMailboxRequest{Mailbox: "agents", Peek: true})
	if err != nil || len(r.Messages) != 1 || unreadCount(t, srv, mine) != 1 {
		t.Fatalf("step peek = %v, %v; unread %d", r, err, unreadCount(t, srv, mine))
	}
	if r, err = srv.ReadMailbox(agentCtx("run-1"), &pb.ReadMailboxRequest{Mailbox: "agents", Task: "task-9", Peek: true}); err != nil || len(r.Messages) != 1 {
		t.Errorf("step naming its own task = %v, %v", r, err)
	}
	_, err = srv.ReadMailbox(agentCtx("run-1"), &pb.ReadMailboxRequest{Mailbox: "agents", Task: "task-10", Peek: true})
	wantCode(t, err, codes.PermissionDenied)
	_, err = srv.ListMailMessages(agentCtx("run-1"), &pb.ListMailMessagesRequest{Mailbox: "agents", Task: "task-10"})
	wantCode(t, err, codes.PermissionDenied)
	if unreadCount(t, srv, other) != 1 {
		t.Error("another task's mail was touched")
	}
}
