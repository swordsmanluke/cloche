package web

import (
	"context"
	"log"
	"net/http"
	"net/url"
	"strings"

	"github.com/swordsmanluke/cloche/internal/domain"
)

// MailSource is what the Mail pages use. Only the mailbox page's open step
// calls MarkRead; the Mail page, the header count and the plain list use the
// two read-only methods.
type MailSource interface {
	ListMailboxes(ctx context.Context) ([]domain.Mailbox, error)
	// ListMessages returns a mailbox's messages, oldest first, without
	// changing read state.
	ListMessages(ctx context.Context, mailbox string) ([]domain.MailMessage, error)
	MarkRead(ctx context.Context, id string) error
	MarkUnread(ctx context.Context, id string) error
	ReplyToMessage(ctx context.Context, toID string, sender domain.Sender, subject, body string, expectsReply bool) (domain.MailMessage, error)
	DeleteMessage(ctx context.Context, id string) error
}

// WithMailSource sets where the Mail page and the header's unread count read
// mail. Without one the page shows no mailboxes and the header no count.
func WithMailSource(s MailSource) HandlerOption {
	return func(h *Handler) { h.mail = s }
}

// mailCard is one mailbox card of the Mail page.
type mailCard struct {
	Name      string
	Href      string // the mailbox page
	Addresses string
	Type      string // "General" or "Q&A"
	Unread    int
	Subject   string // of the newest message, read or not; empty when none
}

func mailTypeLabel(t domain.MailboxType) string {
	switch t {
	case domain.MailboxQA:
		return "Q&A"
	case domain.MailboxGeneral:
		return "General"
	}
	return string(t)
}

// mailboxHref is the one URL of a mailbox's page.
func mailboxHref(name string) string { return "/mail/" + url.PathEscape(name) }

// totalUnread is the count the header's Mail item shows.
func totalUnread(cards []mailCard) int {
	n := 0
	for _, c := range cards {
		n += c.Unread
	}
	return n
}

// buildMailCards makes one card per mailbox from its messages.
func buildMailCards(ctx context.Context, src MailSource) ([]mailCard, error) {
	boxes, err := src.ListMailboxes(ctx)
	if err != nil {
		return nil, err
	}
	cards := make([]mailCard, 0, len(boxes))
	for _, mb := range boxes {
		msgs, err := src.ListMessages(ctx, mb.Name)
		if err != nil {
			return nil, err
		}
		c := mailCard{
			Name: mb.Name, Href: mailboxHref(mb.Name),
			Addresses: strings.Join(mb.Addresses, ", "), Type: mailTypeLabel(mb.Type),
		}
		var newest *domain.MailMessage
		for i := range msgs {
			if !msgs[i].Read() {
				c.Unread++
			}
			if newest == nil || !msgs[i].SentAt.Before(newest.SentAt) {
				newest = &msgs[i]
			}
		}
		if newest != nil {
			c.Subject = newest.Subject
		}
		cards = append(cards, c)
	}
	return cards, nil
}

// mailUnread is the header's count; zero when there is no source or it fails.
func (h *Handler) mailUnread() int {
	if h.mail == nil {
		return 0
	}
	cards, err := buildMailCards(context.Background(), h.mail)
	if err != nil {
		log.Printf("web: mail count: %v", err)
		return 0
	}
	return totalUnread(cards)
}

type mailPage struct {
	Title         string
	HeaderPickers bool // read by templates/header.html; always false here
	Cards         []mailCard
	Error         string
}

func (h *Handler) handleMail(w http.ResponseWriter, r *http.Request) {
	data := mailPage{Title: "Mail"}
	if h.mail != nil {
		cards, err := buildMailCards(r.Context(), h.mail)
		if err != nil {
			log.Printf("web: mail page: %v", err)
			data.Error = "Could not read the mailboxes."
		}
		data.Cards = cards
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := h.pages["mail"].ExecuteTemplate(w, "layout", data); err != nil {
		log.Printf("web: render mail: %v", err)
	}
}
