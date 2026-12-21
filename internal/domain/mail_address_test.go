package domain

import (
	"bytes"
	"strings"
	"testing"
)

func TestNewTaskAddress_IsAV4UUIDFromTheReaderAlone(t *testing.T) {
	r := bytes.NewReader(bytes.Repeat([]byte{0xab}, 32))
	a, err := NewTaskAddress(r)
	if err != nil {
		t.Fatal(err)
	}
	if got := string(a); got != "abababab-abab-4bab-abab-abababababab" {
		t.Errorf("address = %s, want a v4 UUID built from the reader's bytes only", got)
	}
	if !IsTaskAddress(string(a)) {
		t.Errorf("%s is not in task-address form", a)
	}
	if _, err := NewTaskAddress(bytes.NewReader([]byte{1, 2})); err == nil {
		t.Error("short reader: want an error")
	}
}

func TestParseTaskAddress(t *testing.T) {
	const u = "0a1b2c3d-4e5f-4a1b-8c2d-3e4f5a6b7c8d"
	for in, want := range map[string]bool{
		u: true, "@" + u: true, strings.ToUpper(u): true,
		"agents": false, "": false, u + "0": false, "0a1b2c3d-4e5f-4a1b-8c2d-3e4f5a6b7c8g": false,
		"0a1b2c3d4e5f4a1b8c2d3e4f5a6b7c8d": false,
	} {
		if got := IsTaskAddress(in); got != want {
			t.Errorf("IsTaskAddress(%q) = %v, want %v", in, got, want)
		}
	}
	if a, _ := ParseTaskAddress("@" + strings.ToUpper(u)); string(a) != u {
		t.Errorf("not normalised: %s", a)
	}
}

func TestMailbox_ValidateRefusesReservedNames(t *testing.T) {
	const u = "0a1b2c3d-4e5f-4a1b-8c2d-3e4f5a6b7c8d"
	for _, mb := range []Mailbox{
		{Name: "agents", Type: MailboxGeneral, Addresses: []string{"@agents"}},
		{Name: u, Type: MailboxGeneral, Addresses: []string{"@x"}},
		{Name: "ok", Type: MailboxGeneral, Addresses: []string{"@ok", "@" + u}},
	} {
		if err := mb.Validate(); err == nil {
			t.Errorf("%+v: want refused", mb)
		}
	}
}

func TestMailAccess_StepNeverSendsToATaskAddress(t *testing.T) {
	const u = "0a1b2c3d-4e5f-4a1b-8c2d-3e4f5a6b7c8d"
	cfg := MailConfig{Send: []string{u, "alerts"}, Declared: true}
	if err := MailAccess("wf", cfg, "proj", MailSend, u); err == nil {
		t.Error("send to a listed task address: want refused")
	}
	if err := MailAccess("wf", cfg, "proj", MailSend, "alerts"); err != nil {
		t.Errorf("send to alerts: %v", err)
	}
}

func TestWorkflowValidate_RefusesTaskAddressInMailBlock(t *testing.T) {
	const u = "0a1b2c3d-4e5f-4a1b-8c2d-3e4f5a6b7c8d"
	for _, m := range []MailConfig{{Send: []string{"@" + u}}, {Read: []string{u}}} {
		wf := &Workflow{Name: "w", EntryStep: "a", Steps: map[string]*Step{"a": {Name: "a"}}, Mail: m}
		err := wf.Validate()
		if err == nil || !strings.Contains(err.Error(), "task address") {
			t.Errorf("%+v: err = %v, want a task-address error", m, err)
		}
	}
}

func TestSender_AddressOnlyForARun(t *testing.T) {
	if err := (Sender{Human: "me", Address: "x"}).Validate(); err == nil {
		t.Error("human with an address: want refused")
	}
	if err := (Sender{Project: "p", Run: "r", Step: "s", Address: "x"}).Validate(); err != nil {
		t.Error(err)
	}
}

func TestNarrowAgentsTarget(t *testing.T) {
	const own = TaskAddress("0a1b2c3d-4e5f-4a1b-8c2d-3e4f5a6b7c8d")
	const other = "ffffffff-4e5f-4a1b-8c2d-3e4f5a6b7c8d"
	for _, in := range []string{"agents", "@agents", string(own), "@" + string(own)} {
		if got, err := NarrowAgentsTarget(in, own); err != nil || got != string(own) {
			t.Errorf("%q -> %q, %v; want own address", in, got, err)
		}
	}
	if _, err := NarrowAgentsTarget(other, own); err == nil {
		t.Error("another task's address: want refused")
	}
	if got, _ := NarrowAgentsTarget("alerts", own); got != "alerts" {
		t.Errorf("alerts -> %q", got)
	}
}

func TestTaskAliasAndResolve(t *testing.T) {
	if got := TaskAlias("wrapped_cloche-bzyq", "6gom"); got != "@wrapped_cloche-bzyq (6gom)" {
		t.Errorf("alias = %q", got)
	}
	tasks := []MailTask{
		{Address: "a1", ProjectDir: "/p1", TaskID: "t-1", LatestAttempt: "6gom"},
		{Address: "a2", ProjectDir: "/p2", TaskID: "t-1", LatestAttempt: "zzzz"},
		{Address: "a3", ProjectDir: "/p1", TaskID: "t-2", LatestAttempt: "abcd"},
	}
	for in, want := range map[string]TaskAddress{"@t-1 (6gom)": "a1", "t-1 (zzzz)": "a2", "t-2": "a3", "@t-2 (abcd)": "a3"} {
		got, ok, err := ResolveMailTask(in, tasks)
		if err != nil || !ok || got.Address != want {
			t.Errorf("%q -> %+v ok=%v err=%v, want %s", in, got, ok, err, want)
		}
	}
	_, ok, err := ResolveMailTask("t-1", tasks)
	if !ok || err == nil || !strings.Contains(err.Error(), "@t-1 (6gom)") || !strings.Contains(err.Error(), "@t-1 (zzzz)") {
		t.Errorf("ambiguous: ok=%v err=%v, want candidates listed", ok, err)
	}
	if _, ok, _ := ResolveMailTask("nope", tasks); ok {
		t.Error("unknown task resolved")
	}
	if _, ok, _ := ResolveMailTask("t-1 (nope)", tasks); ok {
		t.Error("unknown attempt resolved")
	}
}
