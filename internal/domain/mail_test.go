package domain

import "testing"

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
