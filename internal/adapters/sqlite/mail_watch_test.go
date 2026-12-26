package sqlite

import (
	"context"
	"testing"

	"github.com/swordsmanluke/cloche/internal/domain"
)

func changed(ch <-chan struct{}) bool {
	select {
	case <-ch:
		return true
	default:
		return false
	}
}

// Every change of mail state reaches a subscriber; reads and failed writes do
// not.
func TestMailWatch_NotifiesOnEveryChangeAndOnlyOnChange(t *testing.T) {
	s := newMailStore(t)
	ctx := context.Background()
	ch, cancel := s.SubscribeMail()
	defer cancel()

	expect := func(what string, want bool) {
		t.Helper()
		if got := changed(ch); got != want {
			t.Errorf("%s: notified = %v, want %v", what, got, want)
		}
	}
	mustMailbox(t, s, "ops", domain.MailboxGeneral, "@ops")
	expect("create mailbox", true)
	m := mustSend(t, s, "@ops", "hello")
	expect("send", true)

	// reads
	if _, err := s.ListMessages(ctx, "ops"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetMessage(ctx, m.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.MailboxSummaries(ctx); err != nil {
		t.Fatal(err)
	}
	expect("reads", false)

	// failed writes
	if _, err := s.SendMessage(ctx, "@nope", human, "s", "b", false, nil); err == nil {
		t.Fatal("send to an unknown address succeeded")
	}
	if err := s.MarkUnread(ctx, "msg-nope"); err == nil {
		t.Fatal("mark unread of an unknown id succeeded")
	}
	expect("failed writes", false)

	if msgs, err := s.ReadMailbox(ctx, "ops"); err != nil || len(msgs) != 1 {
		t.Fatalf("check = %v, %v", msgs, err)
	}
	expect("check that marks mail read", true)
	if msgs, err := s.ReadMailbox(ctx, "ops"); err != nil || len(msgs) != 0 {
		t.Fatalf("second check = %v, %v", msgs, err)
	}
	expect("check that finds nothing", false)

	if err := s.MarkUnread(ctx, m.ID); err != nil {
		t.Fatal(err)
	}
	expect("mark unread", true)
	if err := s.MarkRead(ctx, m.ID); err != nil {
		t.Fatal(err)
	}
	expect("mark read", true)
	if _, err := s.ReplyToMessage(ctx, m.ID, human, "re", "b", false); err != nil {
		t.Fatal(err)
	}
	expect("reply", true)
	if err := s.DeleteMessage(ctx, m.ID); err != nil {
		t.Fatal(err)
	}
	expect("delete message", true)
	if _, err := s.DeleteMailbox(ctx, "ops", true); err != nil {
		t.Fatal(err)
	}
	expect("delete mailbox", true)
}

// Changes are coalesced per subscriber and never block the writer; a
// cancelled subscription gets nothing more.
func TestMailWatch_CoalescesAndCancels(t *testing.T) {
	s := newMailStore(t)
	slow, cancelSlow := s.SubscribeMail()
	defer cancelSlow()
	gone, cancelGone := s.SubscribeMail()
	mustMailbox(t, s, "ops", domain.MailboxGeneral, "@ops")
	if !changed(gone) {
		t.Fatal("second subscriber not notified")
	}
	cancelGone()
	for i := 0; i < 5; i++ { // nobody reads slow: sends must not block
		mustSend(t, s, "@ops", "x")
	}
	if !changed(slow) || changed(slow) {
		t.Error("want exactly one pending notification for many changes")
	}
	if changed(gone) {
		t.Error("cancelled subscriber was notified")
	}
}
