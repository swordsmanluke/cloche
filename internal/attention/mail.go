package attention

import (
	"fmt"

	"github.com/swordsmanluke/cloche/internal/domain"
)

// ComputeMailReplies returns one KindMailReply item for every message the
// mail store reports as expecting a reply and having none, in the order given.
// Read or unread makes no difference: only the missing reply counts. Mail is
// daemon-wide, so the items belong to no project, task or run.
func ComputeMailReplies(pending []domain.MailReplyRequest) []Item {
	var items []Item
	for _, m := range pending {
		items = append(items, Item{
			Kind:   KindMailReply,
			Reason: fmt.Sprintf("mailbox %s: %q expects a reply", m.Mailbox, m.Subject),
			Since:  m.SentAt,
			Key:    string(KindMailReply) + ":" + m.ID,
		})
	}
	return items
}
