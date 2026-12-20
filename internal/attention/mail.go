package attention

import (
	"fmt"

	"github.com/swordsmanluke/cloche/internal/domain"
)

// MailBox is one mailbox's messages, as the mail store lists them.
type MailBox struct {
	Name     string
	Messages []domain.MailMessage
}

// ComputeMailReplies returns one KindMailReply item for every message that
// expects a reply and has none, in mailbox order. Read or unread makes no
// difference: only the missing reply counts. Mail is daemon-wide, so the items
// belong to no project, task or run.
func ComputeMailReplies(boxes []MailBox) []Item {
	var items []Item
	for _, b := range boxes {
		for _, m := range b.Messages {
			if !m.ExpectsReply || m.ReplyID != "" {
				continue
			}
			items = append(items, Item{
				Kind:   KindMailReply,
				Reason: fmt.Sprintf("mailbox %s: %q expects a reply", b.Name, m.Subject),
				Since:  m.SentAt,
				Key:    string(KindMailReply) + ":" + m.ID,
			})
		}
	}
	return items
}
