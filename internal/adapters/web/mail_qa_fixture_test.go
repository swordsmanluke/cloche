package web

import (
	"bytes"
	"fmt"
	"image"
	"image/png"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/swordsmanluke/cloche/internal/domain"
)

// TestMailQAFixtureServer serves the real mailbox handler over a fake mail
// source for the browser tests (mail-qa-answer.test.js and
// mail-mailbox-qa-layout.test.js). It does nothing unless
// CLOCHE_MAIL_QA_FIXTURE is set ("answer" or "layout"); it prints
// "FIXTURE_URL <url>" and serves until its stdin closes.
func TestMailQAFixtureServer(t *testing.T) {
	kind := os.Getenv("CLOCHE_MAIL_QA_FIXTURE")
	if kind == "" {
		t.Skip("browser-test fixture; set CLOCHE_MAIL_QA_FIXTURE")
	}
	m := qaBatchMsg()
	files := map[string]string{"b/mock.html": "<html><body style=\"min-width:700px\"><form style=\"display:inline-block;min-width:320px\"></form><form style=\"display:inline-block;min-width:320px\"></form><p>mock</p><script>document.title='ran'</script></body></html>"}
	if kind == "layout" {
		m.Subject = "Averyveryveryverylongsubjectwithoutanyspaces" + strings.Repeat("x", 80)
		m.Questions.Title = m.Subject
		m.Questions.Context = strings.Repeat("unbreakablecontextword", 12)
		m.Questions.Questions[0].Detail = "![wide](shot.png)\n\n```\n" + strings.Repeat("wide code line ", 30) + "\n```\n\n" + strings.Repeat("longworddetail", 20)
		m.Questions.Questions[0].Options[0].Label = strings.Repeat("longlabel", 15)
		m.Sender = domain.Sender{Project: "proj", Task: strings.Repeat("task", 30), Run: "r1", Step: "plan"}
		var buf bytes.Buffer
		_ = png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 2400, 300)))
		files["a/shot.png"] = buf.String()
	} else {
		files["a/shot.png"] = "x"
	}
	if kind == "layout" {
		// An image question, an options-only question (no attachment) and a free-text one.
		m.Questions.Questions[1].Prompt = "Options and no attachment?"
		m.Questions.Questions = append(m.Questions.Questions,
			domain.Question{ID: "m-1.3", Prompt: "Image question?", Attach: domain.QuestionAttachments{"pic.png"}, Options: []domain.QuestionOption{{Label: "Yes"}, {Label: "No", Description: "It is cropped."}}},
			domain.Question{ID: "m-1.4", Prompt: "Free text?"})
		m.Attachments = append(m.Attachments, domain.MailAttachment{Name: "pic.png", Ref: "a/pic.png"})
		files["a/pic.png"] = files["a/shot.png"]
	}
	f := &qaFake{
		boxes: []domain.Mailbox{{Name: "cloche questions", Type: domain.MailboxQA, Addresses: []string{"@cloche-questions"}}},
		msgs:  []domain.MailMessage{m},
		files: files,
	}
	h, _ := setupHandler(t)
	WithMailSource(f)(h)
	WithMailAnswerer(f)(h)
	WithMailFiles(func(a domain.MailAttachment) (io.ReadSeekCloser, error) {
		return nopSeekCloser{strings.NewReader(f.files[a.Ref])}, nil
	})(h)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: h, ReadHeaderTimeout: 10 * time.Second}
	go srv.Serve(ln)
	defer srv.Close()
	fmt.Printf("FIXTURE_URL http://%s\n", ln.Addr())
	_, _ = io.Copy(io.Discard, os.Stdin)
}
