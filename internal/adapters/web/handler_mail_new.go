package web

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/user"
	"path/filepath"
	"sort"
	"strings"

	"github.com/swordsmanluke/cloche/internal/adapters/mailfiles"
	"github.com/swordsmanluke/cloche/internal/config"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/dsl"
	"github.com/swordsmanluke/cloche/internal/ports"
)

// mailUploadLimit bounds one New mail request: the files are read into memory
// before they are stored. Larger files go by `cloche mail send --attach`.
const mailUploadLimit = 64 << 20

// MailUpload is a file chosen on the New mail page.
type MailUpload struct {
	Name string
	Data []byte
}

// MailSender sends the mail the New mail page writes. It is the one place the
// page stores anything, and it does what `cloche mail send` does.
type MailSender interface {
	SendMail(ctx context.Context, address string, sender domain.Sender, subject, body string, files []MailUpload) (domain.MailMessage, error)
}

// WithMailSender sets how the New mail page sends. Without one the page says
// sending is unavailable.
func WithMailSender(s MailSender) HandlerOption {
	return func(h *Handler) { h.mailSender = s }
}

// MailTaskResolver finds the task a person means by an alias ("@task (6gom)")
// or a task id. An alias matching more than one task is an error that lists
// the candidates; found is false when it names no task.
type MailTaskResolver interface {
	ResolveMailTask(ctx context.Context, input string) (task domain.MailTask, found bool, err error)
}

// WithMailTaskResolver lets the New mail page address a task.
func WithMailTaskResolver(r MailTaskResolver) HandlerOption {
	return func(h *Handler) { h.mailTasks = r }
}

// MailReaders says which projects' agents read each mailbox: mailbox name to
// project names.
type MailReaders interface {
	MailReaders(ctx context.Context) map[string][]string
}

// WithMailReaders sets where the mailbox picker learns who reads a mailbox.
func WithMailReaders(r MailReaders) HandlerOption {
	return func(h *Handler) { h.mailReaders = r }
}

// webHumanName is the sender recorded for mail written on the page.
func webHumanName() string {
	if u, err := user.Current(); err == nil && u.Username != "" {
		return u.Username
	}
	return "web"
}

// humanMailSender is a sender that is a person and nothing else.
func humanMailSender(name string) domain.Sender {
	if name == "" {
		name = "web"
	}
	return domain.Sender{Human: name}
}

// choosableMailboxes keeps the general mailboxes; a Q&A mailbox takes only
// question batches, so mail cannot be written to it.
func choosableMailboxes(boxes []domain.Mailbox) []domain.Mailbox {
	var out []domain.Mailbox
	for _, mb := range boxes {
		// agents holds task mail: it is written to by naming a task, not a mailbox.
		if mb.Type == domain.MailboxGeneral && !domain.IsAgentsMailbox(mb.Name) {
			out = append(out, mb)
		}
	}
	return out
}

// readersLabel names the projects whose agents read a mailbox; empty when none do.
func readersLabel(mailbox string, readers map[string][]string) string {
	ps := readers[mailbox]
	if len(ps) == 0 {
		return ""
	}
	return "agents in " + strings.Join(ps, ", ") + " read it"
}

type mailOption struct {
	Name     string
	Label    string // readers, or empty
	Selected bool
}

type mailNewPage struct {
	Title         string
	HeaderPickers bool
	Options       []mailOption
	Subject, Body string
	Task          string // an alias or task id; sends to that task instead of a mailbox
	Error         string
}

func mailOptions(boxes []domain.Mailbox, readers map[string][]string, selected string) []mailOption {
	var out []mailOption
	for _, mb := range choosableMailboxes(boxes) {
		out = append(out, mailOption{Name: mb.Name, Label: readersLabel(mb.Name, readers), Selected: mb.Name == selected})
	}
	return out
}

func (h *Handler) mailNewData(ctx context.Context, selected string) (mailNewPage, []domain.Mailbox) {
	data := mailNewPage{Title: "New mail"}
	var boxes []domain.Mailbox
	if h.mail != nil {
		var err error
		if boxes, err = h.mail.ListMailboxes(ctx); err != nil {
			log.Printf("web: new mail: %v", err)
			data.Error = "Could not read the mailboxes. Reload the page; if it persists, check that the daemon is running."
		}
	}
	var readers map[string][]string
	if h.mailReaders != nil {
		readers = h.mailReaders.MailReaders(ctx)
	}
	data.Options = mailOptions(boxes, readers, selected)
	return data, boxes
}

func (h *Handler) renderMailNew(w http.ResponseWriter, r *http.Request, status int, data mailNewPage) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	if err := h.page(r, "mail_new").ExecuteTemplate(w, "layout", data); err != nil {
		log.Printf("web: render new mail: %v", err)
	}
}

func (h *Handler) handleMailNew(w http.ResponseWriter, r *http.Request) {
	data, _ := h.mailNewData(r.Context(), r.URL.Query().Get("mailbox"))
	h.renderMailNew(w, r, http.StatusOK, data)
}

// readUploads returns the files of the form's "files" field.
func readUploads(r *http.Request) ([]MailUpload, error) {
	if r.MultipartForm == nil {
		return nil, nil
	}
	var out []MailUpload
	for _, fh := range r.MultipartForm.File["files"] {
		if fh.Filename == "" {
			continue // an empty file input
		}
		f, err := fh.Open()
		if err != nil {
			return nil, fmt.Errorf("%s: %w", fh.Filename, err)
		}
		b, err := io.ReadAll(f)
		f.Close()
		if err != nil {
			return nil, fmt.Errorf("%s: %w", fh.Filename, err)
		}
		out = append(out, MailUpload{Name: fh.Filename, Data: b})
	}
	return out, nil
}

func (h *Handler) handleMailNewSend(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, mailUploadLimit)
	if err := r.ParseMultipartForm(8 << 20); err != nil {
		var tooBig *http.MaxBytesError
		data, _ := h.mailNewData(r.Context(), "")
		status := http.StatusBadRequest
		data.Error = "The form could not be read. Reload the page and try again."
		if errors.As(err, &tooBig) {
			status = http.StatusRequestEntityTooLarge
			data.Error = "The files are too big for this page (64 MB in all). Attach fewer or smaller files, or send them with `cloche mail send --attach`."
		}
		h.renderMailNew(w, r, status, data)
		return
	}
	mailbox := r.FormValue("mailbox")
	data, boxes := h.mailNewData(r.Context(), mailbox)
	data.Subject, data.Body = r.FormValue("subject"), r.FormValue("body")
	data.Task = strings.TrimSpace(r.FormValue("task"))

	fail := func(status int, msg string) {
		data.Error = msg
		h.renderMailNew(w, r, status, data)
	}
	var target *domain.Mailbox
	for _, mb := range choosableMailboxes(boxes) {
		if mb.Name == mailbox {
			mb := mb
			target = &mb
		}
	}
	taskAddress := ""
	if data.Task != "" {
		if h.mailTasks == nil {
			fail(http.StatusServiceUnavailable, "Addressing a task is not available on this daemon. Use `cloche mail send` instead.")
			return
		}
		t, found, err := h.mailTasks.ResolveMailTask(r.Context(), data.Task)
		switch {
		case err != nil:
			fail(http.StatusBadRequest, err.Error())
			return
		case !found:
			fail(http.StatusBadRequest, fmt.Sprintf("No task matches %q. Write a task id, or an alias such as @task-1 (6gom).", data.Task))
			return
		}
		taskAddress = string(t.Address)
	}
	switch {
	case taskAddress != "":
		// the task chosen above stands in for the mailbox
	case mailbox == "":
		fail(http.StatusBadRequest, "Choose a mailbox, or name a task, to send to.")
		return
	case target == nil:
		fail(http.StatusBadRequest, fmt.Sprintf("%q is not a mailbox you can write to. Choose one of the general mailboxes in the list.", mailbox))
		return
	case strings.TrimSpace(data.Subject) == "":
		fail(http.StatusBadRequest, "Add a subject, then send again.")
		return
	case strings.TrimSpace(data.Body) == "":
		fail(http.StatusBadRequest, "Write a message, then send again.")
		return
	case h.mailSender == nil:
		fail(http.StatusServiceUnavailable, "Sending mail is not available on this daemon. Use `cloche mail send` instead.")
		return
	}
	files, err := readUploads(r)
	if err != nil {
		fail(http.StatusBadRequest, "A file could not be read ("+err.Error()+"). Choose it again and send.")
		return
	}
	address := taskAddress
	if address == "" {
		address = "@" + target.Name
		if len(target.Addresses) > 0 {
			address = target.Addresses[0]
		}
	}
	if _, err := h.mailSender.SendMail(r.Context(), address, humanMailSender(webHumanName()), data.Subject, data.Body, files); err != nil {
		log.Printf("web: send mail: %v", err)
		fail(http.StatusInternalServerError, "The mail was not sent: "+err.Error()+". Your subject and message are kept below. Send again, or check that the daemon is running; attach the files again too.")
		return
	}
	if taskAddress != "" {
		http.Redirect(w, r, "/mail", http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, mailboxHref(target.Name), http.StatusSeeOther)
}

// StoreMailSender sends through the mail store, first copying files into the
// daemon's attachment directory as `cloche mail send --attach` does.
type StoreMailSender struct {
	Store     ports.MailStore
	AttachDir string
}

// SendMail implements MailSender.
func (s StoreMailSender) SendMail(ctx context.Context, address string, sender domain.Sender, subject, body string, files []MailUpload) (domain.MailMessage, error) {
	var atts []domain.MailAttachment
	var err error
	if len(files) > 0 {
		var tmp string
		tmp, err = os.MkdirTemp("", "mail-upload-")
		if err != nil {
			return domain.MailMessage{}, err
		}
		defer os.RemoveAll(tmp)
		var paths []string
		for i, f := range files {
			dir := filepath.Join(tmp, fmt.Sprint(i))
			if err := os.Mkdir(dir, 0o700); err != nil {
				return domain.MailMessage{}, err
			}
			name := filepath.Base(strings.ReplaceAll(f.Name, "\\", "/"))
			if name == "." || name == "/" || name == ".." {
				name = "attachment"
			}
			p := filepath.Join(dir, name)
			if err := os.WriteFile(p, f.Data, 0o600); err != nil {
				return domain.MailMessage{}, err
			}
			paths = append(paths, p)
		}
		if err := os.MkdirAll(s.AttachDir, 0o700); err != nil {
			return domain.MailMessage{}, err
		}
		if atts, err = mailfiles.Copy(paths, s.AttachDir, mailfiles.Hooks{}); err != nil {
			return domain.MailMessage{}, err
		}
	}
	m, err := s.Store.SendMessage(ctx, address, sender, subject, body, false, nil, atts...)
	if err != nil {
		mailfiles.Remove(s.AttachDir, atts)
		return domain.MailMessage{}, err
	}
	return m, nil
}

// ProjectMailReaders finds, from each project's workflow files, which
// projects' agents may read each mailbox.
type ProjectMailReaders struct {
	Projects func(ctx context.Context) ([]string, error) // project directories
}

// MailReaders implements MailReaders. A project it cannot read adds nothing.
func (p ProjectMailReaders) MailReaders(ctx context.Context) map[string][]string {
	dirs, err := p.Projects(ctx)
	if err != nil {
		log.Printf("web: mail readers: %v", err)
		return nil
	}
	out := map[string][]string{}
	for _, dir := range dirs {
		own := config.ProjectMailbox(dir)
		files, _ := filepath.Glob(filepath.Join(dir, ".cloche", "*.cloche"))
		names := map[string]bool{own: true}
		for _, f := range files {
			data, err := os.ReadFile(f)
			if err != nil {
				continue
			}
			wfs, err := dsl.ParseAll(string(data), dsl.WithSourceFile(f))
			if err != nil {
				continue
			}
			for _, wf := range wfs {
				for _, n := range domain.ReadableMailboxes(wf.Mail, own) {
					names[n] = true
				}
			}
		}
		for n := range names {
			out[n] = append(out[n], filepath.Base(dir))
		}
	}
	for n := range out {
		sort.Strings(out[n])
	}
	return out
}
