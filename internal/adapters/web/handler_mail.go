package web

import (
	"context"
	"errors"
	"html/template"
	"io"
	"log"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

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
	// DeleteMailbox deletes a mailbox; one that holds messages is refused
	// with *ports.MailboxNotEmptyError unless force is set.
	DeleteMailbox(ctx context.Context, name string, force bool) (ports.DeletedMailbox, error)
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

// pageTemplate is one page's template set, pooled so that a request does not
// clone it. Each pooled clone has its own mailUnread bound to a context slot
// that is set while a request holds the clone; a clone serves one request at
// a time. Clones are made from a prototype that was never executed, because
// html/template refuses to clone or re-bind funcs after execution.
type pageTemplate struct {
	pool sync.Pool
}

type pooledPage struct {
	t   *template.Template
	ctx context.Context
}

func (h *Handler) newPageTemplate(proto *template.Template) *pageTemplate {
	p := &pageTemplate{}
	p.pool.New = func() any {
		t, err := proto.Clone()
		if err != nil {
			log.Printf("web: clone page: %v", err)
			return nil
		}
		pp := &pooledPage{ctx: context.Background()}
		pp.t = t.Funcs(template.FuncMap{"mailUnread": func() int { return h.mailUnread(pp.ctx) }})
		return pp
	}
	return p
}

// boundPage is a page's templates bound to one request's context.
type boundPage struct {
	p   *pageTemplate
	ctx context.Context
}

// ExecuteTemplate runs the named template with the header's mail count read
// under the request's context.
func (b boundPage) ExecuteTemplate(w io.Writer, name string, data any) error {
	pp, _ := b.p.pool.Get().(*pooledPage)
	if pp == nil {
		return errors.New("page templates unavailable")
	}
	pp.ctx = b.ctx
	defer func() {
		pp.ctx = context.Background()
		b.p.pool.Put(pp)
	}()
	return pp.t.ExecuteTemplate(w, name, data)
}

// page returns the page's templates with the header's mail count bound to
// the request's context.
func (h *Handler) page(r *http.Request, name string) boundPage {
	return boundPage{p: h.protos[name], ctx: r.Context()}
}

// mailboxHits is one mailbox's search hits.
type mailboxHits struct {
	Box  domain.Mailbox
	Hits []domain.MailHit
}

// mailResult is one search result row: a thread or question batch, with its
// mailbox, sender and age.
type mailResult struct {
	Href    string // the message in its mailbox page
	Subject string
	Mailbox string
	Sender  string
	Age     string
	Unread  bool
}

// buildMailResults makes the result rows, in mailbox order and, within one,
// newest first. It reads nothing but its arguments.
func buildMailResults(groups []mailboxHits, now time.Time) []mailResult {
	var out []mailResult
	for _, g := range groups {
		for i := len(g.Hits) - 1; i >= 0; i-- {
			head := g.Hits[i].Message
			unread := !head.Read()
			for _, r := range g.Hits[i].Replies {
				unread = unread || !r.Read()
			}
			out = append(out, mailResult{
				Href:    mailboxHref(g.Box.Name) + "/" + url.PathEscape(head.ID),
				Subject: head.Subject,
				Mailbox: strings.Join(g.Box.Addresses, ", "),
				Sender:  buildSenderView(head.Sender).Text(),
				Age:     mailAge(now, head.SentAt),
				Unread:  unread,
			})
		}
	}
	return out
}

// searchMail searches every mailbox through the read-only methods only.
func searchMail(ctx context.Context, src MailSource, query string) ([]mailboxHits, error) {
	boxes, err := src.ListMailboxes(ctx)
	if err != nil {
		return nil, err
	}
	var groups []mailboxHits
	for _, mb := range boxes {
		msgs, err := src.ListMessages(ctx, mb.Name)
		if err != nil {
			return nil, err
		}
		if hits := domain.SearchMail(msgs, query); len(hits) > 0 {
			groups = append(groups, mailboxHits{Box: mb, Hits: hits})
		}
	}
	return groups, nil
}

type mailPage struct {
	Title         string
	HeaderPickers bool // read by templates/header.html; always false here
	Cards         []mailCard
	Error         string
	Query         string // the search, trimmed; empty when not searching
	Searching     bool
	Results       []mailResult
}

func (h *Handler) handleMail(w http.ResponseWriter, r *http.Request) {
	data := mailPage{Title: "Mail", Query: strings.TrimSpace(r.URL.Query().Get("q"))}
	data.Searching = data.Query != ""
	if h.mail != nil && data.Searching {
		groups, err := searchMail(r.Context(), h.mail, data.Query)
		if err != nil {
			log.Printf("web: mail search: %v", err)
			data.Error = "Could not search the mail."
		}
		data.Results = buildMailResults(groups, h.now())
	} else if h.mail != nil {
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

// The fragments below are what the Mail pages poll (static/mail-live.js).
// They live under /mail-live/, apart from /mail/{name}, so that no mailbox
// name can shadow them. Each renders the same template block as the full
// page and reads only: fetching a fragment never opens a message (D14).

// handleMailCards serves the mailbox cards container.
func (h *Handler) handleMailCards(w http.ResponseWriter, r *http.Request) {
	data := mailPage{Title: "Mail"}
	if h.mail != nil {
		cards, err := buildMailCards(r.Context(), h.mail)
		if err != nil {
			log.Printf("web: mail cards: %v", err)
			http.Error(w, "Could not read the mailboxes.", http.StatusInternalServerError)
			return
		}
		data.Cards = cards
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := h.page(r, "mail").ExecuteTemplate(w, "mail_cards", data); err != nil {
		log.Printf("web: mail cards: %v", err)
	}
}

// handleMailNavCount serves the header's Mail count.
func (h *Handler) handleMailNavCount(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := h.page(r, "mail").ExecuteTemplate(w, "mail_nav_count", nil); err != nil {
		log.Printf("web: mail nav count: %v", err)
	}
}

// mailLiveListHref is where a mailbox page's list fragment is served.
func mailLiveListHref(name string) string { return "/mail-live/" + url.PathEscape(name) + "/list" }
