package web

import (
	"context"
	"errors"
	"fmt"
	"html/template"
	"io"
	"log"
	"mime"
	"net/http"
	"net/url"
	"path"
	"sort"
	"strings"
	"time"

	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/ports"
)

// MailAnswerer is what the mailbox page writes: opening a batch marks it
// read, Mark unread puts it back, and Submit answers stores the answers. It
// is kept apart from the read-only MailSource so that drawing the Mail page
// can never change read state. *sqlite.Store implements it.
type MailAnswerer interface {
	GetMessage(ctx context.Context, id string) (domain.MailMessage, error)
	MarkRead(ctx context.Context, id string) error
	MarkUnread(ctx context.Context, id string) error
	AnswerMessage(ctx context.Context, id string, answers []domain.Answer) (domain.MailMessage, error)
}

// MailFileOpener opens the daemon's stored copy of an attachment.
type MailFileOpener func(a domain.MailAttachment) (io.ReadSeekCloser, error)

// WithMailAnswerer lets the mailbox page mark mail read or unread and submit
// answers. Without one the page is read-only.
func WithMailAnswerer(a MailAnswerer) HandlerOption {
	return func(h *Handler) { h.mailWrite = a }
}

// WithMailFiles sets how stored mail attachments are opened.
func WithMailFiles(open MailFileOpener) HandlerOption {
	return func(h *Handler) { h.mailFiles = open }
}

// qaAnswerAuthor is the author string of an answer given in the web UI.
const qaAnswerAuthor = "human"

// mailFileURL is where an attachment of a message is served.
func mailFileURL(msgID, name string) string {
	return "/mail-files/" + url.PathEscape(msgID) + "/" + url.PathEscape(name)
}

// attachmentKind is how an attachment is shown and served, decided from its
// file name extension alone.
type attachmentKind int

const (
	kindOther attachmentKind = iota
	kindImage
	kindVideo
	kindAudio
	kindHTML
)

func attachmentKindOf(name string) attachmentKind {
	switch strings.ToLower(path.Ext(name)) {
	case ".png", ".jpg", ".jpeg", ".gif", ".webp":
		return kindImage
	case ".mp4", ".webm":
		return kindVideo
	case ".mp3", ".wav":
		return kindAudio
	case ".html", ".htm":
		return kindHTML
	}
	return kindOther
}

// mediaTypes are the types served for video and audio; fixed so the result
// does not depend on the host's mime tables.
var mediaTypes = map[string]string{
	".mp4": "video/mp4", ".webm": "video/webm", ".mp3": "audio/mpeg", ".wav": "audio/wav",
}

// mailFileHeaders picks the response headers for an attachment by its name.
// HTML is served as a document that can run nothing and fetch nothing; every
// other type is served as a download-safe type, never as html.
func mailFileHeaders(name string) http.Header {
	h := http.Header{}
	h.Set("X-Content-Type-Options", "nosniff")
	ext := strings.ToLower(path.Ext(name))
	switch attachmentKindOf(name) {
	case kindHTML:
		h.Set("Content-Type", "text/html; charset=utf-8")
		h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; img-src data:; sandbox; form-action 'none'; frame-ancestors 'self'")
	case kindImage:
		h.Set("Content-Type", mime.TypeByExtension(ext))
		h.Set("Content-Security-Policy", "default-src 'none'; style-src 'none'")
	case kindVideo, kindAudio:
		h.Set("Content-Type", mediaTypes[ext])
		h.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	default:
		// Anything else, SVG included, is shown as text and cannot run.
		h.Set("Content-Type", "text/plain; charset=utf-8")
		h.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	}
	return h
}

// ---- view model ----

type qaBatchRow struct {
	Href, Title, Meta, Age    string
	Unread, Answered, Current bool
}

type qaOption struct {
	Label       string
	Description template.HTML
	Recommended bool
	Checked     bool
}

// mediaView is an attached file as the pages draw it: inline by kind, or a
// download link. URL is where it is served inline (/mail-files/...); Download
// is the link for a kind that is not shown inline.
type mediaView struct {
	Name, URL, Download, Size string
	Kind                      attachmentKind
}

func (m mediaView) IsImage() bool { return m.Kind == kindImage }
func (m mediaView) IsVideo() bool { return m.Kind == kindVideo }
func (m mediaView) IsAudio() bool { return m.Kind == kindAudio }
func (m mediaView) IsHTML() bool  { return m.Kind == kindHTML }

func newMediaView(msgID string, a domain.MailAttachment) mediaView {
	u := mailFileURL(msgID, a.Name)
	return mediaView{Name: a.Name, URL: u, Download: u, Size: attachmentSize(a.Size), Kind: attachmentKindOf(a.Name)}
}

type qaAttachment = mediaView

type qaQuestion struct {
	N       int
	ID      string
	Prompt  string
	Detail  template.HTML
	Options []qaOption
	Docs    []string
	Attach  []qaAttachment // the question's files, in the order it names them
	Other   string
	// OtherPicked marks the Other choice as selected when a refused form is
	// drawn again.
	OtherPicked bool
	Answered    bool
	Done        bool   // has a selected option or a non-blank note
	Chosen      string // the selected labels, for the read-only view
	Note        string // the Other text, line breaks kept
}

// HasMedia is true when the question has at least one attachment and so gets
// two columns.
func (q qaQuestion) HasMedia() bool { return len(q.Attach) > 0 }

// qaQuestionDone is the one rule for "answered" while a form is filled: an
// option is selected, or the note is not blank. The Other choice is not an
// option: with it, the question is answered once the note is written. static/mail-qa-progress.js
// applies the same rule.
func qaQuestionDone(selected []string, note string) bool {
	return len(selected) > 0 || strings.TrimSpace(note) != ""
}

// qaOpenText says which questions are still open, e.g. "questions 2 and 4 are
// open". static/mail-qa-progress.js builds the same text.
func qaOpenText(open []int) string {
	nums := make([]string, len(open))
	for i, n := range open {
		nums[i] = fmt.Sprint(n)
	}
	switch len(nums) {
	case 0:
		return "all answered"
	case 1:
		return "question " + nums[0] + " is open"
	}
	return "questions " + strings.Join(nums[:len(nums)-1], ", ") + " and " + nums[len(nums)-1] + " are open"
}

type qaBatchView struct {
	ID, Title, SenderText, SenderHref, Sent string
	Context                                 template.HTML
	Docs                                    []string
	Questions                               []qaQuestion
	Answered                                bool
	Error                                   string
	Action, UnreadAction                    string
	// Href is the batch's page and StateLive its state fragment: the page of
	// an open batch asks there whether it has been answered meanwhile.
	Href, StateLive string
	Files           []qaAttachment
}

// DoneCount is how many questions are answered.
func (b qaBatchView) DoneCount() int {
	n := 0
	for _, q := range b.Questions {
		if q.Done {
			n++
		}
	}
	return n
}

// Total is the number of questions.
func (b qaBatchView) Total() int { return len(b.Questions) }

// AllDone is true when every question is answered.
func (b qaBatchView) AllDone() bool { return b.DoneCount() == b.Total() }

// CountText is "N of M answered", the pill's and the bar's text.
func (b qaBatchView) CountText() string {
	return fmt.Sprintf("%d of %d answered", b.DoneCount(), b.Total())
}

// OpenText names the questions still open.
func (b qaBatchView) OpenText() string {
	var open []int
	for _, q := range b.Questions {
		if !q.Done {
			open = append(open, q.N)
		}
	}
	return qaOpenText(open)
}

type qaMailboxPage struct {
	Title         string
	HeaderPickers bool
	Name, Type    string
	Href          string // the mailbox page
	Addresses     string
	Rows          []qaBatchRow
	Live          string // the list fragment's URL
	Open          string // the open batch's id, for the list's live refresh
	Batch         *qaBatchView
	Error         string
	CanWrite      bool
}

func qaSenderView(s domain.Sender) (text, href string) {
	if s.Human != "" {
		return s.Human, ""
	}
	parts := []string{s.Project}
	if s.Task != "" {
		parts = append(parts, s.Task)
	}
	parts = append(parts, "run "+s.Run, "step "+s.Step)
	text = strings.Join(parts, " · ")
	switch {
	case s.Project == "" || s.Run == "":
	case s.Task != "":
		href = "/" + url.PathEscape(s.Project) + "/tasks/" + url.PathEscape(s.Task) + "/runs/" + url.PathEscape(s.Run)
	default:
		href = "/" + url.PathEscape(s.Project) + "/runs/" + url.PathEscape(s.Run)
	}
	return text, href
}

// qaSentText words the batch's age: "just now" inside a minute, else "<age> ago".
func qaSentText(now, t time.Time) string {
	if now.Sub(t) < time.Minute {
		return "just now"
	}
	return qaMailAge(now, t) + " ago"
}

func qaMailAge(now, t time.Time) string {
	d := now.Sub(t)
	switch {
	case d < time.Minute:
		return "now"
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	}
	return fmt.Sprintf("%dd", int(d.Hours()/24))
}

func qaCount(n int, one string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, one)
	}
	return fmt.Sprintf("%d %ss", n, one)
}

// buildQARows is the list of batches: the unanswered ones first, and newest
// first within each group. A batch is unread until it is answered, whatever
// its stored read state, so the ones still waiting stand out.
func buildQARows(mailbox string, msgs []domain.MailMessage, current string, now time.Time) []qaBatchRow {
	sorted := append([]domain.MailMessage(nil), msgs...)
	sort.SliceStable(sorted, func(i, j int) bool {
		if a, b := sorted[i].Answered(), sorted[j].Answered(); a != b {
			return b
		}
		return sorted[i].SentAt.After(sorted[j].SentAt)
	})
	rows := make([]qaBatchRow, 0, len(sorted))
	for _, m := range sorted {
		if m.Questions == nil {
			continue
		}
		who, _ := qaSenderView(m.Sender)
		state := qaCount(len(m.Questions.Questions), "question")
		rows = append(rows, qaBatchRow{
			Href: mailboxHref(mailbox) + "/" + url.PathEscape(m.ID), Title: m.Subject,
			Meta: who + " · " + state, Age: qaMailAge(now, m.SentAt),
			Unread: !m.Read() || !m.Answered(), Answered: m.Answered(), Current: m.ID == current,
		})
	}
	return rows
}

// attachmentFor finds the stored file a question or markdown names. The
// daemon keeps files under their base names.
func attachmentFor(m domain.MailMessage, name string) (domain.MailAttachment, bool) {
	base := path.Base(strings.ReplaceAll(name, "\\", "/"))
	for _, a := range m.Attachments {
		if a.Name == name || a.Name == base {
			return a, true
		}
	}
	return domain.MailAttachment{}, false
}

// buildBatchView makes the page's batch from a message. form, when not nil,
// refills what the person typed after a refused submit.
func buildBatchView(mailbox string, m domain.MailMessage, form *qaForm, now time.Time) qaBatchView {
	b := m.Questions
	resolve := func(name string) (string, bool) {
		a, ok := attachmentFor(m, name)
		if !ok || attachmentKindOf(a.Name) != kindImage {
			return "", false
		}
		return mailFileURL(m.ID, a.Name), true
	}
	v := qaBatchView{ID: m.ID, Title: b.Title, Answered: m.Answered()}
	v.SenderText, v.SenderHref = qaSenderView(m.Sender)
	v.Sent = qaSentText(now, m.SentAt) + " · " + qaCount(len(b.Questions), "question")
	v.Context = renderMarkdown(b.Context, resolve)
	v.Docs = b.Docs
	base := mailboxHref(mailbox) + "/" + url.PathEscape(m.ID)
	v.Href, v.StateLive = base, mailLiveStateHref(mailbox, m.ID)
	v.Action, v.UnreadAction = base+"/answer", base+"/unread"
	given := map[string]domain.Answer{}
	for _, a := range m.Answers {
		given[a.ID] = a
	}
	used := map[string]bool{}
	for i, q := range b.Questions {
		qv := qaQuestion{N: i + 1, ID: q.ID, Prompt: q.Prompt, Detail: renderMarkdown(q.Detail, resolve), Docs: q.Docs}
		var sel []string
		if v.Answered {
			a := given[q.ID]
			sel, qv.Other = a.Selected, a.Other
			qv.Answered = len(sel) > 0 || a.Other != ""
			qv.Chosen, qv.Note = strings.Join(sel, "; "), a.Other
		} else if form != nil {
			sel, qv.Other = form.selected[q.ID], form.other[q.ID]
			qv.OtherPicked = form.otherPicked[q.ID] && len(sel) == 0
		}
		qv.Done = qaQuestionDone(sel, qv.Other)
		for _, o := range q.Options {
			ov := qaOption{Label: o.Label, Description: renderMarkdown(o.Description, resolve), Recommended: o.Recommended}
			for _, s := range sel {
				if s == o.Label {
					ov.Checked = true
				}
			}
			qv.Options = append(qv.Options, ov)
		}
		shown := map[string]bool{} // a file named twice by one question is shown once
		for _, name := range q.Attach {
			if a, ok := attachmentFor(m, name); ok && !shown[a.Name] {
				used[a.Name], shown[a.Name] = true, true
				qv.Attach = append(qv.Attach, newMediaView(m.ID, a))
			}
		}
		v.Questions = append(v.Questions, qv)
	}
	for _, a := range m.Attachments {
		if !used[a.Name] {
			v.Files = append(v.Files, newMediaView(m.ID, a))
		}
	}
	return v
}

// ---- the form ----

// qaForm is what a person submitted: the labels chosen and the "other" text
// per question id.
type qaForm struct {
	selected    map[string][]string // the option labels picked, without the Other choice
	other       map[string]string
	otherPicked map[string]bool // the Other choice (qaOtherValue) was picked
}

// qaOtherValue is the form value of the "Other" choice offered after a
// question's options. It selects no option: the answer is the text. No option
// can have it, as an option needs a label.
const qaOtherValue = ""

// normalizeNote keeps a note's inner line breaks, as \n, and trims its ends.
func normalizeNote(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	return strings.TrimSpace(s)
}

func readQAForm(b domain.QuestionBatch, vals url.Values) *qaForm {
	f := &qaForm{selected: map[string][]string{}, other: map[string]string{}, otherPicked: map[string]bool{}}
	for _, q := range b.Questions {
		for _, s := range vals["sel-"+q.ID] {
			if s == qaOtherValue {
				f.otherPicked[q.ID] = true
			} else {
				f.selected[q.ID] = append(f.selected[q.ID], s)
			}
		}
		f.other[q.ID] = normalizeNote(vals.Get("other-" + q.ID))
	}
	return f
}

// parseAnswers turns the form into answers in the answers-file shape, checked
// by the same domain code `ask` and `read-answer` use. Every question needs an
// answer (a selection or other text): the qa interface has `ask` wait until
// every question is answered. The Other choice selects no option, so its
// answer is the text alone, which must then be written.
// A selection must name one of the question's options.
func parseAnswers(b domain.QuestionBatch, vals url.Values) ([]domain.Answer, error) {
	f := readQAForm(b, vals)
	var out []domain.Answer
	for _, q := range b.Questions {
		labels := map[string]bool{}
		for _, o := range q.Options {
			labels[o.Label] = true
		}
		sel := []string{}
		for _, s := range f.selected[q.ID] {
			if !labels[s] {
				return nil, fmt.Errorf("question %q: %q is not one of its options", q.Prompt, s)
			}
			sel = append(sel, s)
		}
		if len(sel) == 0 && f.other[q.ID] == "" && f.otherPicked[q.ID] {
			return nil, fmt.Errorf("question %q: Other is selected, so write your answer in its box", q.Prompt)
		}
		if len(sel) == 0 && f.other[q.ID] == "" {
			return nil, fmt.Errorf("question %q is not answered: pick an option or write an answer", q.Prompt)
		}
		out = append(out, domain.Answer{ID: q.ID, Prompt: q.Prompt, Selected: sel, Other: f.other[q.ID], Author: qaAnswerAuthor})
	}
	return domain.ValidateAnswers(b, out)
}

// ---- handlers ----

func (h *Handler) qaMailbox(w http.ResponseWriter, r *http.Request) (domain.Mailbox, bool) {
	name := r.PathValue("name")
	if h.mail != nil {
		boxes, err := h.mail.ListMailboxes(r.Context())
		if err != nil {
			log.Printf("web: mailbox page: %v", err)
			http.Error(w, "Could not read the mailboxes.", http.StatusInternalServerError)
			return domain.Mailbox{}, false
		}
		for _, mb := range boxes {
			if mb.Name == name && mb.Type == domain.MailboxQA {
				return mb, true
			}
		}
	}
	http.NotFound(w, r)
	return domain.Mailbox{}, false
}

func (h *Handler) now() time.Time {
	if h.clock != nil {
		return h.clock()
	}
	return time.Now()
}

func (h *Handler) renderQAMailbox(w http.ResponseWriter, r *http.Request, status int, mb domain.Mailbox, current string, view func(msgs []domain.MailMessage) *qaBatchView) {
	page := qaMailboxPage{Title: "Mail", Name: mb.Name, Href: mailboxHref(mb.Name), Live: mailLiveListHref(mb.Name), Type: mailTypeLabel(mb.Type), Addresses: strings.Join(mb.Addresses, ", "), CanWrite: h.mailWrite != nil}
	msgs, err := h.mail.ListMessages(context.Background(), mb.Name)
	if err != nil {
		log.Printf("web: mailbox messages: %v", err)
		page.Error = "Could not read the mailbox."
	}
	if view != nil {
		page.Batch = view(msgs)
	}
	page.Rows = buildQARows(mb.Name, msgs, current, h.now())
	page.Open = current
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	if err := h.page(r, "mail_qa").ExecuteTemplate(w, "layout", page); err != nil {
		log.Printf("web: render mailbox: %v", err)
	}
}

// handleQAMailbox lists a Q&A mailbox's batches. It opens none, so it changes
// no read state.
func (h *Handler) handleQAMailbox(w http.ResponseWriter, r *http.Request) {
	mb, ok := h.qaMailbox(w, r)
	if !ok {
		return
	}
	h.renderQAMailbox(w, r, http.StatusOK, mb, "", nil)
}

// batchOf finds the batch message of this mailbox, so one mailbox's URL can
// never open or answer another's mail.
func (h *Handler) batchOf(w http.ResponseWriter, r *http.Request, mb domain.Mailbox) (domain.MailMessage, bool) {
	msgs, err := h.mail.ListMessages(r.Context(), mb.Name)
	if err != nil {
		log.Printf("web: mailbox messages: %v", err)
		http.Error(w, "Could not read the mailbox.", http.StatusInternalServerError)
		return domain.MailMessage{}, false
	}
	id := r.PathValue("id")
	for _, m := range msgs {
		if m.ID == id && m.Questions != nil {
			return m, true
		}
	}
	http.NotFound(w, r)
	return domain.MailMessage{}, false
}

// handleQABatch shows one batch whole. Only an answered batch is marked read:
// an unanswered one stays unread until its answers are stored.
func (h *Handler) handleQABatch(w http.ResponseWriter, r *http.Request) {
	mb, ok := h.qaMailbox(w, r)
	if !ok {
		return
	}
	m, ok := h.batchOf(w, r, mb)
	if !ok {
		return
	}
	if h.mailWrite != nil && m.Answered() && !m.Read() {
		if err := h.mailWrite.MarkRead(r.Context(), m.ID); err != nil {
			log.Printf("web: mark read %s: %v", m.ID, err)
		} else {
			m.ReadAt = h.now()
		}
	}
	h.renderQAMailbox(w, r, http.StatusOK, mb, m.ID, func([]domain.MailMessage) *qaBatchView {
		v := buildBatchView(mb.Name, m, nil, h.now())
		return &v
	})
}

// handleQAAnswer stores a submitted batch.
func (h *Handler) handleQAAnswer(w http.ResponseWriter, r *http.Request) {
	mb, ok := h.qaMailbox(w, r)
	if !ok {
		return
	}
	m, ok := h.batchOf(w, r, mb)
	if !ok {
		return
	}
	if h.mailWrite == nil {
		http.Error(w, "Answering is not available.", http.StatusServiceUnavailable)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Bad form.", http.StatusBadRequest)
		return
	}
	refuse := func(status int, msg string, form *qaForm) {
		h.renderQAMailbox(w, r, status, mb, m.ID, func([]domain.MailMessage) *qaBatchView {
			v := buildBatchView(mb.Name, m, form, h.now())
			v.Error = msg
			return &v
		})
	}
	if m.Answered() {
		refuse(http.StatusConflict, "This batch is already answered.", nil)
		return
	}
	answers, err := parseAnswers(*m.Questions, r.PostForm)
	if err != nil {
		refuse(http.StatusUnprocessableEntity, err.Error(), readQAForm(*m.Questions, r.PostForm))
		return
	}
	if _, err := h.mailWrite.AnswerMessage(r.Context(), m.ID, answers); err != nil {
		switch {
		case errors.Is(err, ports.ErrMailExists):
			refuse(http.StatusConflict, "This batch is already answered.", nil)
		case errors.Is(err, ports.ErrMailInvalid):
			refuse(http.StatusUnprocessableEntity, err.Error(), readQAForm(*m.Questions, r.PostForm))
		default:
			log.Printf("web: answer %s: %v", m.ID, err)
			refuse(http.StatusInternalServerError, "Could not store the answers.", readQAForm(*m.Questions, r.PostForm))
		}
		return
	}
	// Answering is what reads a batch: it stayed unread until now.
	if err := h.mailWrite.MarkRead(r.Context(), m.ID); err != nil {
		log.Printf("web: mark read %s: %v", m.ID, err)
	}
	http.Redirect(w, r, mailboxHref(mb.Name)+"/"+url.PathEscape(m.ID), http.StatusSeeOther)
}

// handleQAUnread puts a batch back to unread and returns to the mailbox.
func (h *Handler) handleQAUnread(w http.ResponseWriter, r *http.Request) {
	mb, ok := h.qaMailbox(w, r)
	if !ok {
		return
	}
	m, ok := h.batchOf(w, r, mb)
	if !ok {
		return
	}
	if h.mailWrite == nil {
		http.Error(w, "Not available.", http.StatusServiceUnavailable)
		return
	}
	if err := h.mailWrite.MarkUnread(r.Context(), m.ID); err != nil {
		log.Printf("web: mark unread %s: %v", m.ID, err)
		http.Error(w, "Could not mark the batch unread.", http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, mailboxHref(mb.Name), http.StatusSeeOther)
}

// handleMailFile serves the stored copy of an attachment with headers that
// let it run nothing and fetch nothing.
func (h *Handler) handleMailFile(w http.ResponseWriter, r *http.Request) {
	if h.mailWrite == nil || h.mailFiles == nil {
		http.NotFound(w, r)
		return
	}
	m, err := h.mailWrite.GetMessage(r.Context(), r.PathValue("id"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	a, ok := attachmentFor(m, r.PathValue("name"))
	if !ok || a.Name != r.PathValue("name") {
		http.NotFound(w, r)
		return
	}
	f, err := h.mailFiles(a)
	if err != nil {
		log.Printf("web: open attachment %s/%s: %v", m.ID, a.Name, err)
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	for k, v := range mailFileHeaders(a.Name) {
		w.Header()[k] = v
	}
	// ServeContent answers Range requests so video and audio can seek.
	http.ServeContent(w, r, a.Name, time.Time{}, f)
}

// byMailboxType serves a mailbox URL with the general handler, or the Q&A one
// when the mailbox is a Q&A mailbox.
func (h *Handler) byMailboxType(general, qa http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if h.mail != nil {
			if boxes, err := h.mail.ListMailboxes(r.Context()); err == nil {
				for _, mb := range boxes {
					if mb.Name == r.PathValue("name") && mb.Type == domain.MailboxQA {
						qa(w, r)
						return
					}
				}
			}
		}
		general(w, r)
	}
}

// mailLiveStateHref is where an open batch's state fragment is served.
func mailLiveStateHref(name, id string) string {
	return "/mail-live/" + url.PathEscape(name) + "/state/" + url.PathEscape(id)
}

// handleQAState serves the state line of an open batch: empty while the batch
// is unanswered, and a notice with a link once it has been answered somewhere
// else. The answer form on screen is never replaced, so what is typed in it
// stays. It reads only.
func (h *Handler) handleQAState(w http.ResponseWriter, r *http.Request) {
	mb, ok := h.qaMailbox(w, r)
	if !ok {
		return
	}
	m, ok := h.batchOf(w, r, mb)
	if !ok {
		return
	}
	v := buildBatchView(mb.Name, m, nil, h.now())
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := h.page(r, "mail_qa").ExecuteTemplate(w, "qa_state", v); err != nil {
		log.Printf("web: qa state: %v", err)
	}
}

// handleQAList serves a Q&A mailbox's batch list alone. ?open= names the
// batch to mark as current; nothing is marked read.
func (h *Handler) handleQAList(w http.ResponseWriter, r *http.Request) {
	mb, ok := h.qaMailbox(w, r)
	if !ok {
		return
	}
	open := r.URL.Query().Get("open")
	msgs, err := h.mail.ListMessages(r.Context(), mb.Name)
	if err != nil {
		log.Printf("web: mailbox messages: %v", err)
		http.Error(w, "Could not read the mailbox.", http.StatusInternalServerError)
		return
	}
	page := qaMailboxPage{Title: "Mail", Name: mb.Name, Live: mailLiveListHref(mb.Name), Open: open, Rows: buildQARows(mb.Name, msgs, open, h.now())}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := h.page(r, "mail_qa").ExecuteTemplate(w, "qa_list", page); err != nil {
		log.Printf("web: qa list: %v", err)
	}
}
