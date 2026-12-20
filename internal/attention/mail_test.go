package attention

import (
	"testing"
	"time"

	"github.com/swordsmanluke/cloche/internal/domain"
)

func TestComputeMailReplies(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	sent := now.Add(-45 * time.Minute)
	boxes := []MailBox{{Name: "ops", Messages: []domain.MailMessage{
		{ID: "m1", Subject: "deploy?", ExpectsReply: true, SentAt: sent},
		{ID: "m2", Subject: "read but unanswered", ExpectsReply: true, SentAt: sent, ReadAt: now},
		{ID: "m3", Subject: "answered", ExpectsReply: true, SentAt: sent, ReplyID: "m4"},
		{ID: "m5", Subject: "fyi", SentAt: sent},
	}}}
	items := ComputeMailReplies(boxes)
	if len(items) != 2 {
		t.Fatalf("items = %+v, want m1 and m2 only", items)
	}
	it := items[0]
	if it.Kind != KindMailReply || it.Key != "mail-reply:m1" || !it.Since.Equal(sent) || now.Sub(it.Since) != 45*time.Minute {
		t.Errorf("item = %+v", it)
	}
	if want := `mailbox ops: "deploy?" expects a reply`; it.Reason != want {
		t.Errorf("reason = %q, want %q", it.Reason, want)
	}
	if items[1].Key != "mail-reply:m2" {
		t.Errorf("read message must still count: %+v", items[1])
	}
}
