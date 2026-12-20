package main

import (
	"bytes"
	"context"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	pb "github.com/swordsmanluke/cloche/api/clochepb"
	grpcadapter "github.com/swordsmanluke/cloche/internal/adapters/grpc"
	"github.com/swordsmanluke/cloche/internal/adapters/sqlite"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/test/bufconn"
)

// newMailDaemon runs a real gRPC server over the real sqlite store, in process.
func newMailDaemon(t *testing.T) pb.ClocheServiceClient {
	t.Helper()
	store, err := sqlite.NewStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	srv := grpcadapter.NewClocheServer(store, nil)
	srv.SetMailStore(store)
	srv.SetMailAttachmentDir(filepath.Join(t.TempDir(), "mail-attachments"))

	lis := bufconn.Listen(1 << 20)
	gs := grpc.NewServer()
	pb.RegisterClocheServiceServer(gs, srv)
	go gs.Serve(lis)
	t.Cleanup(gs.Stop)

	conn, err := grpc.NewClient("passthrough:///bufnet",
		grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return lis.Dial() }),
		grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	return pb.NewClocheServiceClient(conn)
}

func mail(t *testing.T, c pb.ClocheServiceClient, args ...string) string {
	t.Helper()
	var out strings.Builder
	if err := mailCommand(context.Background(), c, args, strings.NewReader(""), &out, "lucas"); err != nil {
		t.Fatalf("mail %v: %v", args, err)
	}
	return out.String()
}

func mustContain(t *testing.T, step, out string, wants ...string) {
	t.Helper()
	for _, w := range wants {
		if !strings.Contains(out, w) {
			t.Errorf("%s: output missing %q:\n%s", step, w, out)
		}
	}
}

func TestMailAgainstDaemon_Sequence(t *testing.T) {
	c := newMailDaemon(t)

	mustContain(t, "create", mail(t, c, "create", "ops", "--address", "@ops", "--address", "@oncall"), "ops")
	mustContain(t, "boxes", mail(t, c, "boxes"), "ops", "general", "@ops", "@oncall")
	mustContain(t, "empty list", mail(t, c, "list", "ops"), "no messages")

	mail(t, c, "send", "@ops", "--subject", "first", "--body", "body one")
	mail(t, c, "send", "@oncall", "--subject", "second", "--body", "body two", "--expects-reply")
	list := mail(t, c, "list", "ops")
	mustContain(t, "list", list, "first", "second", "lucas", "unread")

	// list did not mark anything read: check still returns both.
	check1 := mail(t, c, "check", "ops")
	mustContain(t, "check 1", check1, "first", "body one", "second", "body two")
	if strings.Index(check1, "first") > strings.Index(check1, "second") {
		t.Errorf("check not oldest first:\n%s", check1)
	}

	// Twice in a row returns the messages once.
	check2 := mail(t, c, "check", "ops")
	mustContain(t, "check 2", check2, "no new mail")
	if strings.Contains(check2, "body one") || strings.Contains(check2, "first") {
		t.Errorf("second check repeated messages:\n%s", check2)
	}
	mustContain(t, "list after check", mail(t, c, "list", "ops"), "read")

	id := firstID(t, mail(t, c, "list", "ops"))
	mustContain(t, "show", mail(t, c, "show", id), "first", "body one", "lucas")

	mustContain(t, "reply", mail(t, c, "reply", id, "--body", "answer"), "sent")
	mustContain(t, "show replied", mail(t, c, "show", id), "Reply:")

	// unread puts a message back.
	mustContain(t, "unread", mail(t, c, "unread", id), id)
	check3 := mail(t, c, "check", "ops")
	mustContain(t, "check 3", check3, "first", "body one")
	if strings.Contains(check3, "body two") {
		t.Errorf("check 3 repeated another message:\n%s", check3)
	}

	mustContain(t, "delete", mail(t, c, "delete", id), id)
	var out strings.Builder
	if err := mailCommand(context.Background(), c, []string{"show", id}, strings.NewReader(""), &out, "lucas"); err == nil {
		t.Error("show after delete: no error")
	}
}

// firstID returns the id in the first row of a "list" output.
func firstID(t *testing.T, list string) string {
	t.Helper()
	lines := strings.Split(strings.TrimSpace(list), "\n")
	if len(lines) < 2 {
		t.Fatalf("list has no rows:\n%s", list)
	}
	return strings.Fields(lines[1])[0]
}

func TestMailAgainstDaemon_AttachmentOutlivesRunDir(t *testing.T) {
	c := newMailDaemon(t)
	mail(t, c, "create", "ops", "--address", "@ops")

	run := t.TempDir()
	payload := bytes.Repeat([]byte("log line\n"), 1<<19) // ~4.5 MB: more than one gRPC message default
	os.WriteFile(filepath.Join(run, "result.log"), payload, 0o644)
	out := mail(t, c, "send", "@ops", "--subject", "done", "--body", "see log", "--attach", filepath.Join(run, "result.log"))
	id := strings.Fields(out)[1]
	if err := os.RemoveAll(run); err != nil {
		t.Fatal(err)
	}

	mustContain(t, "show", mail(t, c, "show", id), "result.log", "bytes")
	dst := filepath.Join(t.TempDir(), "copy.log")
	mail(t, c, "show", id, "--attachment", "result.log", "--out", dst)
	if got, _ := os.ReadFile(dst); !bytes.Equal(got, payload) {
		t.Errorf("retrieved %d bytes, want %d identical", len(got), len(payload))
	}
}

func TestMailAgainstDaemon_UnsafeAttachmentRefused(t *testing.T) {
	c := newMailDaemon(t)
	mail(t, c, "create", "ops", "--address", "@ops")
	run := t.TempDir()
	target := filepath.Join(run, "real.txt")
	os.WriteFile(target, []byte("x"), 0o644)
	link := filepath.Join(run, "sneaky.txt")
	if err := os.Symlink(target, link); err != nil {
		t.Skip(err)
	}
	var out strings.Builder
	err := mailCommand(context.Background(), c, []string{"send", "@ops", "--subject", "s", "--body", "b", "--attach", target, "--attach", link},
		strings.NewReader(""), &out, "lucas")
	if err == nil || !strings.Contains(err.Error(), "sneaky.txt") {
		t.Fatalf("want an error naming sneaky.txt, got %v", err)
	}
	mustContain(t, "list", mail(t, c, "list", "ops"), "no messages")
}
