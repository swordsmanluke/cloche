package web

import (
	"context"
	"errors"
	"log"
	"net/http"
	"net/url"
	"strings"

	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/ports"
)

// MailboxCreator creates mailboxes. It is separate from MailSource so that
// the read side stays read-only. The daemon's mail store satisfies it.
type MailboxCreator interface {
	CreateMailbox(ctx context.Context, mb domain.Mailbox) error
}

// WithMailboxCreator sets where the New mailbox page creates mailboxes.
// Without one, the page refuses to create.
func WithMailboxCreator(c MailboxCreator) HandlerOption {
	return func(h *Handler) { h.mailboxes = c }
}

// parseNewMailbox reads the New mailbox form the way `cloche mail create`
// reads its flags: with no address given the address is "@name", and the
// addresses are otherwise taken as typed (the mailbox's own name is not forced
// into them). It only trims and drops blank and repeated addresses.
func parseNewMailbox(v url.Values) (domain.Mailbox, error) {
	mb := domain.Mailbox{Name: strings.TrimSpace(v.Get("name"))}
	typ, err := domain.ParseMailboxType(v.Get("type"))
	if err != nil {
		return domain.Mailbox{}, err
	}
	mb.Type = typ
	seen := map[string]bool{}
	for _, a := range v["address"] {
		a = strings.TrimSpace(a)
		if a != "" && !seen[a] {
			seen[a] = true
			mb.Addresses = append(mb.Addresses, a)
		}
	}
	if len(mb.Addresses) == 0 && mb.Name != "" {
		mb.Addresses = []string{"@" + mb.Name}
	}
	if err := mb.Validate(); err != nil {
		return domain.Mailbox{}, err
	}
	return mb, nil
}

type newMailboxPage struct {
	Title         string
	HeaderPickers bool
	Name          string
	Type          string // "general" or "qa"; the radio that is checked
	Addresses     []string
	Error         string
}

func (h *Handler) renderNewMailbox(w http.ResponseWriter, r *http.Request, code int, data newMailboxPage) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(code)
	if err := h.page(r, "mail_new_mailbox").ExecuteTemplate(w, "layout", data); err != nil {
		log.Printf("web: render new mailbox: %v", err)
	}
}

func (h *Handler) handleNewMailboxPage(w http.ResponseWriter, r *http.Request) {
	h.renderNewMailbox(w, r, http.StatusOK, newMailboxPage{Title: "Mail", Type: string(domain.MailboxGeneral)})
}

func (h *Handler) handleNewMailboxCreate(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	// What was submitted comes back with any refusal, so the form keeps it.
	data := newMailboxPage{Title: "Mail", Name: r.PostForm.Get("name"), Type: r.PostForm.Get("type")}
	for _, a := range r.PostForm["address"] {
		if a = strings.TrimSpace(a); a != "" {
			data.Addresses = append(data.Addresses, a)
		}
	}
	if data.Type != string(domain.MailboxQA) {
		data.Type = string(domain.MailboxGeneral)
	}
	mb, err := parseNewMailbox(r.PostForm)
	if err != nil {
		data.Error = err.Error()
		h.renderNewMailbox(w, r, http.StatusBadRequest, data)
		return
	}
	if h.mailboxes == nil {
		data.Error = "Creating mailboxes is not available."
		h.renderNewMailbox(w, r, http.StatusServiceUnavailable, data)
		return
	}
	if err := h.mailboxes.CreateMailbox(r.Context(), mb); err != nil {
		if errors.Is(err, ports.ErrMailExists) {
			// The store's error names the mailbox or address that is taken.
			data.Error = err.Error()
			h.renderNewMailbox(w, r, http.StatusConflict, data)
			return
		}
		log.Printf("web: create mailbox: %v", err)
		data.Error = "Could not create the mailbox."
		h.renderNewMailbox(w, r, http.StatusInternalServerError, data)
		return
	}
	http.Redirect(w, r, mailboxHref(mb.Name), http.StatusSeeOther)
}
