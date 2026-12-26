package web

import (
	"context"
	"errors"
	"fmt"
	"log"
	"mime"
	"net/http"
	"net/url"
	"os/user"
	"strconv"
	"strings"
	"time"

	"github.com/swordsmanluke/cloche/internal/adapters/mailfiles"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/ports"
)

// WithMailAttachmentDir sets the daemon's attachment store, where the mailbox
// page's downloads are read from. Without it attachments are listed but not
// downloadable.
func WithMailAttachmentDir(dir string) HandlerOption {
	return func(h *Handler) { h.mailAttachDir = dir }
}

// senderLink is one link of a run sender.
type senderLink struct{ Label, Href string }

// senderView is how a message's sender is drawn: a human is plain text; a run
// is its project followed by links to its task, run and step.
type senderView struct {
	Human   string
	Project string
	Links   []senderLink
}

// Text is the sender without links, for the list rows.
func (v senderView) Text() string {
	if len(v.Links) == 0 {
		return v.Human
	}
	parts := []string{v.Project}
	for _, l := range v.Links {
		parts = append(parts, l.Label)
	}
	return strings.Join(parts, " · ")
}

// buildSenderView links a run sender to the task, run and step pages, using
// the URLs those pages already have.
func buildSenderView(s domain.Sender) senderView {
	if s.Human != "" || (s.Project == "" && s.Task == "" && s.Run == "" && s.Step == "") {
		return senderView{Human: s.Human}
	}
	v := senderView{Project: s.Project}
	base := "/" + url.PathEscape(s.Project)
	if s.Task != "" {
		v.Links = append(v.Links, senderLink{s.Task, base + "/tasks/" + url.PathEscape(s.Task)})
	}
	if s.Run != "" {
		run := base + "/runs/" + url.PathEscape(s.Run)
		if s.Task != "" {
			run = base + "/tasks/" + url.PathEscape(s.Task) + "/runs/" + url.PathEscape(s.Run)
		}
		v.Links = append(v.Links, senderLink{"run " + s.Run, run})
		if s.Step != "" {
			v.Links = append(v.Links, senderLink{"step " + s.Step, run + "?step=" + url.QueryEscape(s.Step)})
		}
	}
	return v
}

// mailAge is a short age: "now", "4m", "3h", "2d".
func mailAge(now, t time.Time) string {
	d := now.Sub(t)
	switch {
	case d < time.Minute:
		return "now"
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d/time.Minute))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh", int(d/time.Hour))
	}
	return fmt.Sprintf("%dd", int(d/(24*time.Hour)))
}

func replySubject(subject string) string {
	if strings.HasPrefix(subject, "Re: ") {
		return subject
	}
	return "Re: " + subject
}

// deleteConfirm is the text of the confirmation; it names the message.
func deleteConfirm(subject string) string {
	return fmt.Sprintf("Delete “%s”? It is removed from the mailbox for good.", subject)
}

// mailThreads groups a mailbox's messages into reply chains. Heads are the
// messages no other message answers; a chain follows ReplyID from a head.
type mailThreads struct {
	byID  map[string]domain.MailMessage
	prev  map[string]string // reply id -> id it answers
	heads []string          // oldest first
}

func newMailThreads(msgs []domain.MailMessage) mailThreads {
	t := mailThreads{byID: map[string]domain.MailMessage{}, prev: map[string]string{}}
	for _, m := range msgs {
		t.byID[m.ID] = m
	}
	for _, m := range msgs {
		if _, ok := t.byID[m.ReplyID]; ok && m.ReplyID != "" {
			t.prev[m.ReplyID] = m.ID
		}
	}
	for _, m := range msgs {
		if _, answered := t.prev[m.ID]; !answered {
			t.heads = append(t.heads, m.ID)
		}
	}
	return t
}

// chain returns the thread holding id, oldest message first.
func (t mailThreads) chain(id string) ([]domain.MailMessage, bool) {
	if _, ok := t.byID[id]; !ok {
		return nil, false
	}
	head := id
	for i := 0; i <= len(t.byID); i++ {
		p, ok := t.prev[head]
		if !ok {
			break
		}
		head = p
	}
	var out []domain.MailMessage
	for cur, ok := t.byID[head]; ok && len(out) <= len(t.byID); cur, ok = t.byID[cur.ReplyID] {
		out = append(out, cur)
		if cur.ReplyID == "" {
			break
		}
	}
	return out, true
}

// awaitingReply reports whether the thread ends in a message that expects a
// reply and has none.
func awaitingReply(chain []domain.MailMessage) bool {
	if len(chain) == 0 {
		return false
	}
	last := chain[len(chain)-1]
	return last.AwaitingReply()
}

type mailRow struct {
	Href    string
	Subject string
	Sender  string
	Age     string
	Unread  bool
	Expects bool
	Current bool
}

type mailAtt = mediaView

type mailItem struct {
	ID          string
	Subject     string
	Sender      senderView
	Age         string
	Body        string
	Attachments []mailAtt
}

type mailDetail struct {
	// Live is the thread fragment's URL and Rev names what the thread holds
	// (its message ids and whether it awaits a reply): the page swaps the
	// thread in only when Rev differs from the one on screen, so playing
	// media and scroll position are left alone when nothing changed.
	Live         string
	Rev          string
	AgentMail    bool
	HeadID       string
	TailID       string
	Subject      string
	Items        []mailItem
	Expects      bool
	UnreadAction string
	DeleteAction string
	ReplyAction  string
	Confirm      string
}

type mailboxPage struct {
	Title         string
	HeaderPickers bool
	Name          string
	Addresses     string
	Type          string
	CanReply      bool
	Rows          []mailRow
	Live          string // the list fragment's URL
	Open          string // the open message's id, for the list's live refresh
	Detail        *mailDetail
	Error         string
	ReplyBody     string
	NotFound      bool
}

func attachmentSize(n int64) string {
	switch {
	case n < 1024:
		return fmt.Sprintf("%d B", n)
	case n < 1<<20:
		return fmt.Sprintf("%d KB", (n+1023)/1024)
	}
	return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
}

// mailLiveThreadHref is where an open thread's fragment is served.
func mailLiveThreadHref(name, id string) string {
	return "/mail-live/" + url.PathEscape(name) + "/thread/" + url.PathEscape(id)
}

func buildMailRows(name string, th mailThreads, now time.Time, current string) []mailRow {
	agent := agentMail(name)
	var rows []mailRow
	for i := len(th.heads) - 1; i >= 0; i-- { // newest first
		head := th.byID[th.heads[i]]
		chain, _ := th.chain(head.ID)
		row := mailRow{
			Href: mailboxHref(name) + "/" + url.PathEscape(head.ID), Subject: head.Subject,
			Sender: buildSenderView(head.Sender).Text(), Age: mailAge(now, head.SentAt),
			Expects: awaitingReply(chain),
		}
		for _, m := range chain {
			if m.ID == current {
				row.Current = true
			}
			if !m.Read() && !agent {
				row.Unread = true
			}
		}
		rows = append(rows, row)
	}
	return rows
}

func buildMailDetail(name string, chain []domain.MailMessage, now time.Time) *mailDetail {
	head, tail := chain[0], chain[len(chain)-1]
	base := mailboxHref(name) + "/"
	d := &mailDetail{
		HeadID: head.ID, TailID: tail.ID, Subject: head.Subject, Expects: awaitingReply(chain),
		UnreadAction: base + url.PathEscape(head.ID) + "/unread",
		DeleteAction: base + url.PathEscape(head.ID) + "/delete",
		ReplyAction:  base + url.PathEscape(tail.ID) + "/reply",
		Confirm:      deleteConfirm(head.Subject),
		Live:         mailLiveThreadHref(name, head.ID),
		AgentMail:    agentMail(name),
	}
	rev := make([]string, 0, len(chain)+1)
	for _, m := range chain {
		rev = append(rev, m.ID)
	}
	d.Rev = strings.Join(append(rev, strconv.FormatBool(d.Expects)), " ")
	for _, m := range chain {
		it := mailItem{ID: m.ID, Subject: m.Subject, Sender: buildSenderView(m.Sender), Age: mailAge(now, m.SentAt), Body: m.Body}
		for i, a := range m.Attachments {
			mv := newMediaView(m.ID, a)
			mv.Download = base + url.PathEscape(m.ID) + "/attachments/" + strconv.Itoa(i)
			it.Attachments = append(it.Attachments, mv)
		}
		d.Items = append(d.Items, it)
	}
	return d
}

// findMailbox returns the named mailbox and its messages.
func (h *Handler) findMailbox(ctx context.Context, name string) (domain.Mailbox, []domain.MailMessage, int) {
	if h.mail == nil {
		return domain.Mailbox{}, nil, http.StatusNotFound
	}
	boxes, err := h.mail.ListMailboxes(ctx)
	if err != nil {
		log.Printf("web: mailbox %q: %v", name, err)
		return domain.Mailbox{}, nil, http.StatusInternalServerError
	}
	for _, mb := range boxes {
		if mb.Name != name {
			continue
		}
		msgs, err := h.mail.ListMessages(ctx, name)
		if err != nil {
			log.Printf("web: mailbox %q: %v", name, err)
			return mb, nil, http.StatusInternalServerError
		}
		return mb, msgs, http.StatusOK
	}
	return domain.Mailbox{}, nil, http.StatusNotFound
}

// mailView says how to draw the mailbox page.
type mailView struct {
	open   string // message to show; "" = none
	mark   bool   // opening marks the thread read
	status int
	err    string
	body   string // reply text to keep in the box
}

func (h *Handler) renderMailbox(w http.ResponseWriter, r *http.Request, name string, v mailView) {
	ctx := r.Context()
	mb, msgs, status := h.findMailbox(ctx, name)
	data := mailboxPage{Title: "Mail", Name: name, Live: mailLiveListHref(name), Error: v.err, ReplyBody: v.body}
	code := http.StatusOK
	switch {
	case status == http.StatusNotFound:
		data.NotFound, data.Error, code = true, "No such mailbox.", http.StatusNotFound
	case status != http.StatusOK:
		data.Error, code = "Could not read the mailbox.", status
	default:
		data.Addresses, data.Type = strings.Join(mb.Addresses, ", "), mailTypeLabel(mb.Type)
		data.CanReply = mb.Type == domain.MailboxGeneral
		th := newMailThreads(msgs)
		if v.open != "" {
			chain, ok := th.chain(v.open)
			switch {
			case !ok:
				data.Error, code = "No such message.", http.StatusNotFound
			default:
				if v.mark && !agentMail(name) {
					for _, m := range chain {
						if m.Read() {
							continue
						}
						if err := h.mail.MarkRead(ctx, m.ID); err != nil {
							log.Printf("web: mark %q read: %v", m.ID, err)
						}
					}
					// Read again so the page shows what is stored.
					if _, msgs, status = h.findMailbox(ctx, name); status == http.StatusOK {
						th = newMailThreads(msgs)
						chain, _ = th.chain(v.open)
					}
				}
				data.Detail = buildMailDetail(name, chain, h.trendsNow())
			}
		}
		data.Rows = buildMailRows(name, th, h.trendsNow(), v.open)
		data.Open = v.open
	}
	if v.status != 0 {
		code = v.status
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(code)
	if err := h.page(r, "mailbox").ExecuteTemplate(w, "layout", data); err != nil {
		log.Printf("web: render mailbox: %v", err)
	}
}

// handleMailbox draws the list. ?show= selects a message without marking it
// read: it is where a mark-unread or a reply lands.
func (h *Handler) handleMailbox(w http.ResponseWriter, r *http.Request) {
	h.renderMailbox(w, r, r.PathValue("name"), mailView{open: r.URL.Query().Get("show")})
}

// handleMailOpen opens a message and marks it read (D14), except in the
// agents mailbox, whose read state belongs to the steps (agentMail).
func (h *Handler) handleMailOpen(w http.ResponseWriter, r *http.Request) {
	h.renderMailbox(w, r, r.PathValue("name"), mailView{open: r.PathValue("id"), mark: true})
}

func showHref(name, id string) string {
	return mailboxHref(name) + "?show=" + url.QueryEscape(id)
}

// inMailbox checks the message is one of the mailbox's.
func (h *Handler) inMailbox(w http.ResponseWriter, r *http.Request) (name, id string, mb domain.Mailbox, msgs []domain.MailMessage, ok bool) {
	name, id = r.PathValue("name"), r.PathValue("id")
	mb, msgs, status := h.findMailbox(r.Context(), name)
	if status != http.StatusOK {
		http.Error(w, "no such mailbox", status)
		return
	}
	if _, found := newMailThreads(msgs).byID[id]; !found {
		http.Error(w, "no such message", http.StatusNotFound)
		return
	}
	return name, id, mb, msgs, true
}

func (h *Handler) handleMailMarkUnread(w http.ResponseWriter, r *http.Request) {
	name, id, _, _, ok := h.inMailbox(w, r)
	if !ok {
		return
	}
	if err := h.mail.MarkUnread(r.Context(), id); err != nil {
		log.Printf("web: mark %q unread: %v", id, err)
		http.Error(w, "could not mark the message unread", http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, showHref(name, id), http.StatusSeeOther)
}

func (h *Handler) handleMailDelete(w http.ResponseWriter, r *http.Request) {
	name, id, _, msgs, ok := h.inMailbox(w, r)
	if !ok {
		return
	}
	if err := h.mail.DeleteMessage(r.Context(), id); err != nil {
		log.Printf("web: delete %q: %v", id, err)
		http.Error(w, "could not delete the message", http.StatusInternalServerError)
		return
	}
	if h.mailAttachDir != "" {
		for _, m := range msgs {
			if m.ID == id {
				mailfiles.Remove(h.mailAttachDir, m.Attachments)
			}
		}
	}
	http.Redirect(w, r, mailboxHref(name), http.StatusSeeOther)
}

// mailHuman is who a reply from the web is recorded as.
func mailHuman() string {
	if u, err := user.Current(); err == nil && u.Username != "" {
		return u.Username
	}
	return "web"
}

func (h *Handler) handleMailReply(w http.ResponseWriter, r *http.Request) {
	name, id, mb, msgs, ok := h.inMailbox(w, r)
	if !ok {
		return
	}
	if mb.Type != domain.MailboxGeneral {
		http.Error(w, "this mailbox does not take replies", http.StatusConflict)
		return
	}
	body := r.PostFormValue("body")
	if strings.TrimSpace(body) == "" {
		h.renderMailbox(w, r, name, mailView{open: id, status: http.StatusUnprocessableEntity, err: "Write a reply before sending."})
		return
	}
	orig := newMailThreads(msgs).byID[id]
	reply, err := h.mail.ReplyToMessage(r.Context(), id, domain.Sender{Human: mailHuman()}, replySubject(orig.Subject), body, false)
	if err != nil {
		v := mailView{open: id, body: body, status: http.StatusInternalServerError, err: "Could not send the reply."}
		switch {
		case errors.Is(err, ports.ErrMailAlreadyReplied):
			v.status, v.err = http.StatusConflict, "This message already has a reply."
		case errors.Is(err, ports.ErrMailInvalid):
			v.status, v.err = http.StatusUnprocessableEntity, "The reply was refused: "+err.Error()
		default:
			log.Printf("web: reply to %q: %v", id, err)
		}
		h.renderMailbox(w, r, name, v)
		return
	}
	// The human wrote it, so it is not new mail to them. In the agents
	// mailbox it is new mail to the step it is addressed to: left unread.
	if !agentMail(name) {
		if err := h.mail.MarkRead(r.Context(), reply.ID); err != nil {
			log.Printf("web: mark own reply %q read: %v", reply.ID, err)
		}
	}
	http.Redirect(w, r, showHref(name, id), http.StatusSeeOther)
}

// handleMailAttachment serves attachment n of a message of this mailbox. The
// file is found through the message's own record, never from a client path.
func (h *Handler) handleMailAttachment(w http.ResponseWriter, r *http.Request) {
	_, id, _, msgs, ok := h.inMailbox(w, r)
	if !ok {
		return
	}
	n, err := strconv.Atoi(r.PathValue("n"))
	var msg domain.MailMessage
	for _, m := range msgs {
		if m.ID == id {
			msg = m
		}
	}
	if err != nil || n < 0 || n >= len(msg.Attachments) || h.mailAttachDir == "" {
		http.NotFound(w, r)
		return
	}
	a := msg.Attachments[n]
	f, err := mailfiles.Open(h.mailAttachDir, a)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": a.Name}))
	http.ServeContent(w, r, a.Name, time.Time{}, f)
}

type deleteMailboxPage struct {
	Title         string
	HeaderPickers bool
	Name          string
	Addresses     string
	Messages      int
	Action, Back  string
	Error         string
	NotFound      bool
}

func (h *Handler) renderDeleteMailbox(w http.ResponseWriter, r *http.Request, name, errMsg string, code int) {
	data := deleteMailboxPage{Title: "Delete mailbox", Name: name, Error: errMsg,
		Action: mailboxHref(name) + "/delete", Back: mailboxHref(name)}
	mb, msgs, status := h.findMailbox(r.Context(), name)
	switch {
	case status == http.StatusNotFound:
		data.NotFound, data.Error, code = true, "No such mailbox.", http.StatusNotFound
		data.Back = "/mail"
	case status != http.StatusOK:
		data.NotFound, data.Error, code = true, "Could not read the mailbox.", status
	default:
		data.Addresses, data.Messages = strings.Join(mb.Addresses, ", "), len(msgs)
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(code)
	if err := h.page(r, "mail_delete_mailbox").ExecuteTemplate(w, "layout", data); err != nil {
		log.Printf("web: render delete mailbox: %v", err)
	}
}

// handleDeleteMailboxPage is the confirmation: it names the mailbox and its
// message count, and a mailbox with messages needs the explicit checkbox.
func (h *Handler) handleDeleteMailboxPage(w http.ResponseWriter, r *http.Request) {
	h.renderDeleteMailbox(w, r, r.PathValue("name"), "", http.StatusOK)
}

func (h *Handler) handleDeleteMailbox(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if h.mail == nil {
		http.Error(w, "no such mailbox", http.StatusNotFound)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	res, err := h.mail.DeleteMailbox(r.Context(), name, r.PostForm.Get("with_messages") != "")
	var notEmpty *ports.MailboxNotEmptyError
	switch {
	case errors.As(err, &notEmpty):
		h.renderDeleteMailbox(w, r, name, fmt.Sprintf("Mailbox %q holds %d message(s) and was not deleted. Tick the box to delete it together with them.", name, notEmpty.Messages), http.StatusConflict)
		return
	case errors.Is(err, ports.ErrMailNotFound):
		h.renderDeleteMailbox(w, r, name, "", http.StatusNotFound)
		return
	case err != nil:
		log.Printf("web: delete mailbox %q: %v", name, err)
		http.Error(w, "could not delete the mailbox", http.StatusInternalServerError)
		return
	}
	if h.mailAttachDir != "" {
		mailfiles.Remove(h.mailAttachDir, res.Attachments)
	}
	http.Redirect(w, r, "/mail", http.StatusSeeOther)
}

// handleMailboxList serves a general mailbox's message list alone. ?open=
// names the message to mark as current; nothing is marked read.
// handleMailThread serves the open thread of a general mailbox alone: its
// messages, without the reply box or the actions, so a reply that arrives
// while the thread is on screen shows without a reload. {id} is any message
// of the thread. It reads only: nothing is marked read (D14).
func (h *Handler) handleMailThread(w http.ResponseWriter, r *http.Request) {
	name, id := r.PathValue("name"), r.PathValue("id")
	_, msgs, status := h.findMailbox(r.Context(), name)
	if status != http.StatusOK {
		http.Error(w, "no such mailbox", status)
		return
	}
	chain, ok := newMailThreads(msgs).chain(id)
	if !ok {
		http.Error(w, "no such message", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := h.page(r, "mailbox").ExecuteTemplate(w, "mail_thread", buildMailDetail(name, chain, h.trendsNow())); err != nil {
		log.Printf("web: mail thread: %v", err)
	}
}

func (h *Handler) handleMailboxList(w http.ResponseWriter, r *http.Request) {
	name, open := r.PathValue("name"), r.URL.Query().Get("open")
	_, msgs, status := h.findMailbox(r.Context(), name)
	if status != http.StatusOK {
		http.Error(w, "no such mailbox", status)
		return
	}
	data := mailboxPage{Title: "Mail", Name: name, Live: mailLiveListHref(name), Open: open,
		Rows: buildMailRows(name, newMailThreads(msgs), h.trendsNow(), open)}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := h.page(r, "mailbox").ExecuteTemplate(w, "mailbox_list", data); err != nil {
		log.Printf("web: mailbox list: %v", err)
	}
}
