package web

import (
	"context"
	"html/template"
	"log"
	"net/http"
	"net/url"
	"strings"

	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/ports"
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
	// MailboxSummaries is the cheap read for the cards and the header: one
	// entry per mailbox that has mail, with no message bodies.
	MailboxSummaries(ctx context.Context) ([]MailboxSummary, error)
}

// MailboxSummary is a mailbox's unread count and newest subject.
type MailboxSummary = ports.MailboxSummary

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

// buildMailCards makes one card per mailbox from the mailboxes and their
// summaries. It never loads a message.
func buildMailCards(ctx context.Context, src MailSource) ([]mailCard, error) {
	boxes, err := src.ListMailboxes(ctx)
	if err != nil {
		return nil, err
	}
	sums, err := src.MailboxSummaries(ctx)
	if err != nil {
		return nil, err
	}
	byName := make(map[string]MailboxSummary, len(sums))
	for _, s := range sums {
		byName[s.Mailbox] = s
	}
	cards := make([]mailCard, 0, len(boxes))
	for _, mb := range boxes {
		sum := byName[mb.Name]
		cards = append(cards, mailCard{
			Name: mb.Name, Href: mailboxHref(mb.Name),
			Addresses: strings.Join(mb.Addresses, ", "), Type: mailTypeLabel(mb.Type),
			Unread: sum.Unread, Subject: sum.NewestSubject,
		})
	}
	return cards, nil
}

// mailUnread is the header's count; zero when there is no source or it fails.
// It only needs the summaries, not the mailboxes or any message.
func (h *Handler) mailUnread(ctx context.Context) int {
	if h.mail == nil {
		return 0
	}
	sums, err := h.mail.MailboxSummaries(ctx)
	if err != nil {
		log.Printf("web: mail count: %v", err)
		return 0
	}
	n := 0
	for _, s := range sums {
		n += s.Unread
	}
	return n
}

// page returns the template of a page with the header's mail count bound to
// the request's context. Pages are cloned from templates that were never
// executed, because html/template refuses to clone or re-bind funcs after.
func (h *Handler) page(r *http.Request, name string) *template.Template {
	t, err := h.protos[name].Clone()
	if err != nil {
		log.Printf("web: clone %s: %v", name, err)
		return h.pages[name]
	}
	ctx := r.Context()
	return t.Funcs(template.FuncMap{"mailUnread": func() int { return h.mailUnread(ctx) }})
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
	if err := h.page(r, "mail").ExecuteTemplate(w, "layout", data); err != nil {
		log.Printf("web: render mail: %v", err)
	}
}
