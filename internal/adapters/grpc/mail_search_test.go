package grpc

import (
	"context"
	"testing"

	pb "github.com/swordsmanluke/cloche/api/clochepb"
	"google.golang.org/grpc/codes"
)

// seedSearchMail sends "zebra" to proj, notes, secret and alerts, and reads
// the proj message so one is read and the rest unread.
func seedSearchMail(t *testing.T, srv *ClocheServer) {
	t.Helper()
	h := context.Background()
	for _, mb := range []string{"proj", "notes", "secret", "alerts"} {
		if _, err := srv.SendMail(h, &pb.SendMailRequest{Address: "@" + mb, Subject: "about " + mb, Body: "the zebra plan",
			Sender: &pb.MailSender{Human: "lucas"}}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := srv.ReadMailbox(h, &pb.ReadMailboxRequest{Mailbox: "proj"}); err != nil {
		t.Fatal(err)
	}
}

func hitBoxes(r *pb.SearchMailResponse) map[string]bool {
	out := map[string]bool{}
	for _, h := range r.Hits {
		out[h.Mailbox] = true
	}
	return out
}

func unreadCounts(t *testing.T, srv *ClocheServer) map[string]int {
	t.Helper()
	out := map[string]int{}
	for _, mb := range []string{"proj", "notes", "secret", "alerts"} {
		msgs, err := srv.mail.ListMessages(context.Background(), mb)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range msgs {
			if !m.Read() {
				out[mb]++
			}
		}
	}
	return out
}

func TestSearchMail_AgentSeesOnlyReadableMailboxes(t *testing.T) {
	srv := newAgentMailServer(t)
	seedSearchMail(t, srv)
	before := unreadCounts(t, srv)
	resp, err := srv.SearchMail(agentCtx("run-1"), &pb.SearchMailRequest{Query: "zebra"})
	if err != nil {
		t.Fatal(err)
	}
	got := hitBoxes(resp)
	if len(got) != 2 || !got["proj"] || !got["notes"] {
		t.Fatalf("agent hits from %v, want proj and notes only", got)
	}
	for _, h := range resp.Hits {
		if h.Mailbox == "proj" && h.Message.ReadAt == "" {
			t.Error("the earlier, read proj message should come back as read")
		}
	}
	after := unreadCounts(t, srv)
	for mb, n := range before {
		if after[mb] != n {
			t.Errorf("search changed unread count of %s: %d -> %d", mb, n, after[mb])
		}
	}
}

func TestSearchMail_AgentNamedMailboxMustBeReadable(t *testing.T) {
	srv := newAgentMailServer(t)
	seedSearchMail(t, srv)
	before := unreadCounts(t, srv)
	for _, mb := range []string{"secret", "alerts"} { // alerts is send-only
		_, err := srv.SearchMail(agentCtx("run-1"), &pb.SearchMailRequest{Query: "zebra", Mailbox: mb})
		wantCode(t, err, codes.PermissionDenied)
	}
	if resp, err := srv.SearchMail(agentCtx("run-1"), &pb.SearchMailRequest{Query: "zebra", Mailbox: "notes"}); err != nil || len(resp.Hits) != 1 {
		t.Fatalf("notes search = %+v, %v", resp, err)
	}
	after := unreadCounts(t, srv)
	for mb, n := range before {
		if after[mb] != n {
			t.Errorf("unread of %s changed: %d -> %d", mb, n, after[mb])
		}
	}
}

func TestSearchMail_HumanSearchesAllMailboxes(t *testing.T) {
	srv := newAgentMailServer(t)
	seedSearchMail(t, srv)
	resp, err := srv.SearchMail(context.Background(), &pb.SearchMailRequest{Query: "zebra"})
	if err != nil {
		t.Fatal(err)
	}
	if got := hitBoxes(resp); len(got) != 4 || !got["secret"] {
		t.Fatalf("human hits from %v, want all four", got)
	}
	one, err := srv.SearchMail(context.Background(), &pb.SearchMailRequest{Query: "zebra", Mailbox: "secret"})
	if err != nil || len(one.Hits) != 1 {
		t.Fatalf("named search = %+v, %v", one, err)
	}
}

func TestSearchMail_FindsReplyAndLeavesUnreadAlone(t *testing.T) {
	srv := newAgentMailServer(t)
	h := context.Background()
	m, err := srv.SendMail(h, &pb.SendMailRequest{Address: "@notes", Subject: "q", Body: "ok?", ExpectsReply: true, Sender: &pb.MailSender{Human: "lucas"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := srv.ReplyToMail(h, &pb.ReplyToMailRequest{ToId: m.Id, Body: "approved by ops", Sender: &pb.MailSender{Human: "lucas"}}); err != nil {
		t.Fatal(err)
	}
	before := unreadCounts(t, srv)
	resp, err := srv.SearchMail(agentCtx("run-1"), &pb.SearchMailRequest{Query: "approved"})
	if err != nil || len(resp.Hits) != 1 || resp.Hits[0].Message.Id != m.Id || len(resp.Hits[0].Replies) != 1 {
		t.Fatalf("resp = %+v, %v", resp, err)
	}
	if after := unreadCounts(t, srv); after["notes"] != before["notes"] || before["notes"] == 0 {
		t.Errorf("unread notes %d -> %d", before["notes"], after["notes"])
	}
	_, err = srv.SearchMail(h, &pb.SearchMailRequest{Query: "  "})
	wantCode(t, err, codes.InvalidArgument)
}
