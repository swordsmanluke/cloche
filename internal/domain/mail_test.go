package domain

import (
	"strings"
	"testing"
)

func TestMailboxType_Parse(t *testing.T) {
	for _, ok := range []string{"general", "qa"} {
		if got, err := ParseMailboxType(ok); err != nil || string(got) != ok {
			t.Errorf("ParseMailboxType(%q) = %q, %v", ok, got, err)
		}
	}
	for _, bad := range []string{"", "General", "QA", "other", " qa"} {
		if _, err := ParseMailboxType(bad); err == nil {
			t.Errorf("ParseMailboxType(%q) accepted", bad)
		}
	}
}

func TestSender_Validate(t *testing.T) {
	good := []Sender{
		{Human: "lucas"},
		{Project: "p", Task: "t", Run: "r", Step: "s"},
		{Project: "p", Run: "r", Step: "s"},
	}
	for _, s := range good {
		if err := s.Validate(); err != nil {
			t.Errorf("%+v refused: %v", s, err)
		}
	}
	bad := []Sender{
		{},
		{Human: "lucas", Project: "p", Task: "t", Run: "r", Step: "s"},
		{Human: "lucas", Step: "s"},
		{Project: "p", Run: "r"},
	}
	for _, s := range bad {
		if err := s.Validate(); err == nil {
			t.Errorf("%+v accepted", s)
		}
	}
}

func TestMailAccess(t *testing.T) {
	cfg := MailConfig{Send: []string{"@alerts", "@other-project"}, Read: []string{"dev-notes"}}
	cases := []struct {
		name   string
		cfg    MailConfig
		action MailAction
		target string
		ok     bool
	}{
		{"read project mailbox, empty block", MailConfig{}, MailRead, "proj", true},
		{"read listed", cfg, MailRead, "dev-notes", true},
		{"read unlisted", cfg, MailRead, "secret", false},
		{"send-only address not readable", cfg, MailRead, "@alerts", false},
		{"send listed", cfg, MailSend, "@alerts", true},
		{"send to another project's mailbox when listed", cfg, MailSend, "@other-project", true},
		{"send unlisted", cfg, MailSend, "@nope", false},
		{"own mailbox not sendable unless listed", cfg, MailSend, "@proj", false},
		{"read-only address not sendable", cfg, MailSend, "dev-notes", false},
		{"@ is optional on both sides", MailConfig{Send: []string{"alerts"}, Read: []string{"@dev-notes"}}, MailSend, "@alerts", true},
		{"@ is optional on read", MailConfig{Read: []string{"@dev-notes"}}, MailRead, "dev-notes", true},
		{"project mailbox by address", MailConfig{}, MailRead, "@proj", true},
		{"unknown action", cfg, MailAction(0), "proj", false},
	}
	for _, c := range cases {
		err := MailAccess("dev", c.cfg, "proj", c.action, c.target)
		if (err == nil) != c.ok {
			t.Errorf("%s: err = %v, want ok=%v", c.name, err, c.ok)
		}
	}
	for _, a := range []MailAction{MailSend, MailRead} {
		err := MailAccess("dev", cfg, "proj", a, "zzz")
		if err == nil || !strings.Contains(err.Error(), `"dev"`) || !strings.Contains(err.Error(), "mail block") || !strings.Contains(err.Error(), "zzz") {
			t.Errorf("%v refusal = %v", a, err)
		}
	}
}
