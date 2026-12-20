package grpc

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	pb "github.com/swordsmanluke/cloche/api/clochepb"
	"github.com/swordsmanluke/cloche/internal/domain"
	"google.golang.org/grpc/codes"
)

// newRunAttachServer is an agent mail server whose run-1 lives in a real
// project directory; it returns the server and the run's directory.
func newRunAttachServer(t *testing.T) (*ClocheServer, string) {
	t.Helper()
	srv := newAgentMailServer(t)
	srv.SetMailAttachmentDir(filepath.Join(t.TempDir(), "store"))
	proj := t.TempDir()
	err := srv.store.CreateRun(context.Background(), &domain.Run{ID: "run-att", WorkflowName: "dev", State: domain.RunStateRunning,
		ActiveSteps: []string{"build"}, ProjectDir: proj, TaskID: "task-9"})
	if err != nil {
		t.Fatal(err)
	}
	runDir := mountedRunDir(proj, "run-att") // runtime.go layout: runs/<run.ID>, not runs/<TaskID>
	if err := os.MkdirAll(runDir, 0o755); err != nil {
		t.Fatal(err)
	}
	return srv, runDir
}

func sendAttach(srv *ClocheServer, paths ...string) (*pb.MailMessageInfo, error) {
	return srv.SendMail(agentCtx("run-att"), &pb.SendMailRequest{Address: "@alerts", Subject: "s", AttachPaths: paths})
}

func assertNothingStored(t *testing.T, srv *ClocheServer) {
	t.Helper()
	if entries, _ := os.ReadDir(srv.mailAttachDir); len(entries) != 0 {
		t.Errorf("attachment store not empty: %v", entries)
	}
	resp, err := srv.ReadMailbox(context.Background(), &pb.ReadMailboxRequest{Mailbox: "alerts"})
	if err != nil || len(resp.Messages) != 0 {
		t.Errorf("message stored: %v, %v", resp, err)
	}
}

func TestMailGRPC_ContainerAttachOutsideRunRefused(t *testing.T) {
	srv, runDir := newRunAttachServer(t)
	secret := filepath.Join(t.TempDir(), "id_rsa")
	os.WriteFile(secret, []byte("key"), 0o600)
	missing := filepath.Join(t.TempDir(), "nope")
	var msgs []string
	for _, p := range []string{secret, missing, "../../../" + secret, "../" + filepath.Base(runDir) + "/../../x"} {
		_, err := sendAttach(srv, p)
		wantCode(t, err, codes.InvalidArgument)
		msgs = append(msgs, strings.ReplaceAll(err.Error(), p, "P"))
	}
	if msgs[0] != msgs[1] {
		t.Errorf("error differs for existing and missing outside paths:\n%s\n%s", msgs[0], msgs[1])
	}
	assertNothingStored(t, srv)

	// A symlinked parent that leads out is an escape too.
	outside := t.TempDir()
	os.WriteFile(filepath.Join(outside, "f.txt"), []byte("x"), 0o600)
	os.Symlink(outside, filepath.Join(runDir, "linkdir"))
	_, err := sendAttach(srv, "linkdir/f.txt")
	wantCode(t, err, codes.InvalidArgument)
	assertNothingStored(t, srv)
}

func TestMailGRPC_ContainerAttachSurvivesRunDir(t *testing.T) {
	srv, runDir := newRunAttachServer(t)
	os.MkdirAll(filepath.Join(runDir, "out"), 0o755)
	os.WriteFile(filepath.Join(runDir, "out", "report.txt"), []byte("hello"), 0o644)
	sent, err := sendAttach(srv, "out/report.txt")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(runDir); err != nil {
		t.Fatal(err)
	}
	cs := &chunkStream{ctx: context.Background()}
	if err := srv.GetMailAttachment(&pb.GetMailAttachmentRequest{Id: sent.Id, Name: "report.txt"}, cs); err != nil || string(cs.data) != "hello" {
		t.Fatalf("GetMailAttachment = %q, %v", cs.data, err)
	}
	// An absolute path inside the run dir works too.
	os.MkdirAll(runDir, 0o755)
	os.WriteFile(filepath.Join(runDir, "a.txt"), []byte("a"), 0o644)
	if _, err := sendAttach(srv, filepath.Join(runDir, "a.txt")); err != nil {
		t.Fatal(err)
	}
}

func TestMailGRPC_ContainerAttachUnsafeFilesRefusedByName(t *testing.T) {
	srv, runDir := newRunAttachServer(t)
	outside := filepath.Join(t.TempDir(), "secret")
	os.WriteFile(outside, []byte("x"), 0o600)
	os.WriteFile(filepath.Join(runDir, "real.txt"), []byte("x"), 0o644)
	os.Symlink("real.txt", filepath.Join(runDir, "inlink"))
	os.Symlink(outside, filepath.Join(runDir, "outlink"))
	os.Mkdir(filepath.Join(runDir, "adir"), 0o755)
	if err := syscall.Mkfifo(filepath.Join(runDir, "afifo"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"inlink", "outlink", "adir", "afifo"} {
		_, err := sendAttach(srv, "real.txt", name)
		wantCode(t, err, codes.InvalidArgument)
		if !strings.Contains(err.Error(), name) {
			t.Errorf("%s: error does not name the file: %v", name, err)
		}
	}
	assertNothingStored(t, srv)
}

func TestResolveRunAttachments(t *testing.T) {
	runDir := t.TempDir()
	os.MkdirAll(filepath.Join(runDir, "d"), 0o755)
	real, _ := filepath.EvalSymlinks(runDir)
	ok := map[string]string{
		"a.txt":                        filepath.Join(real, "a.txt"),
		"d/../d/b.txt":                 filepath.Join(real, "d", "b.txt"),
		filepath.Join(runDir, "c.txt"): filepath.Join(real, "c.txt"),
	}
	for in, want := range ok {
		got, err := resolveRunAttachments(runDir, []string{in})
		if err != nil || len(got) != 1 || got[0] != want {
			t.Errorf("%q = %v, %v; want %s", in, got, err, want)
		}
	}
	for _, in := range []string{"", "../x", "d/../../x", "/etc/passwd", runDir, ".", "missingdir/x"} {
		if got, err := resolveRunAttachments(runDir, []string{in}); err == nil {
			t.Errorf("%q accepted: %v", in, got)
		}
	}
}

func TestMailGRPC_ContainerAttachUsesRunIDNotTaskID(t *testing.T) {
	srv, runDir := newRunAttachServer(t)
	if filepath.Base(runDir) != "run-att" {
		t.Fatalf("runDir = %s", runDir)
	}
	os.MkdirAll(filepath.Join(runDir, "out"), 0o755)
	os.WriteFile(filepath.Join(runDir, "out", "a.txt"), []byte("hi"), 0o644)
	// The task-id dir holds a file too: it must not be accepted.
	taskDir := filepath.Join(filepath.Dir(runDir), "task-9")
	os.MkdirAll(taskDir, 0o755)
	os.WriteFile(filepath.Join(taskDir, "old.txt"), []byte("old"), 0o644)
	os.WriteFile(filepath.Join(taskDir, "x"), []byte("old"), 0o644)

	for _, p := range []string{"old.txt", "../task-9/x", filepath.Join(taskDir, "x"), "/etc/passwd"} {
		_, err := sendAttach(srv, p)
		wantCode(t, err, codes.InvalidArgument)
	}
	assertNothingStored(t, srv)

	sent, err := sendAttach(srv, "out/a.txt")
	if err != nil {
		t.Fatal(err)
	}
	cs := &chunkStream{ctx: context.Background()}
	if err := srv.GetMailAttachment(&pb.GetMailAttachmentRequest{Id: sent.Id, Name: "a.txt"}, cs); err != nil || string(cs.data) != "hi" {
		t.Fatalf("GetMailAttachment = %q, %v", cs.data, err)
	}
}
