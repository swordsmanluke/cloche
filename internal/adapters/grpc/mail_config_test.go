package grpc

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	pb "github.com/swordsmanluke/cloche/api/clochepb"
	"github.com/swordsmanluke/cloche/internal/domain"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const brokenCloche = "workflow dev {\n  this is not valid {{{\n"

func writeCloche(t *testing.T, dir, name, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(dir, ".cloche"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".cloche", name), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// Rule: an unparsable file is an error unless another file declares the
// workflow; a good match elsewhere wins over a broken unrelated file.
func TestScanWorkflowMail_UnparsableBlockReturnsError(t *testing.T) {
	dir := t.TempDir()
	writeCloche(t, dir, "x.cloche", brokenCloche)
	_, err := scanWorkflowMail(dir, "dev")
	if err == nil {
		t.Fatal("want an error for an unparsable .cloche file, got nil")
	}
	if !strings.Contains(err.Error(), "x.cloche") {
		t.Errorf("error does not name the file: %v", err)
	}
}

func TestScanWorkflowMail_GoodMatchBeatsUnrelatedBrokenFile(t *testing.T) {
	dir := t.TempDir()
	writeCloche(t, dir, "a.cloche", brokenCloche)
	writeCloche(t, dir, "b.cloche", "workflow dev {\n  mail {\n    send = [\"alerts\"]\n  }\n  step build {\n    run = \"true\"\n    results = [done]\n  }\n  build:done -> done\n}\n")
	cfg, err := scanWorkflowMail(dir, "dev")
	if err != nil {
		t.Fatalf("good match elsewhere must win: %v", err)
	}
	if len(cfg.Send) != 1 || cfg.Send[0] != "alerts" {
		t.Fatalf("cfg = %+v", cfg)
	}
}

func TestScanWorkflowMail_NoFilesIsEmpty(t *testing.T) {
	cfg, err := scanWorkflowMail(t.TempDir(), "dev")
	if err != nil || len(cfg.Send) != 0 {
		t.Fatalf("cfg=%+v err=%v", cfg, err)
	}
}

func TestWorkflowMailConfig_UnparsableBlockReturnsError(t *testing.T) {
	dir := t.TempDir()
	writeCloche(t, dir, "dev.cloche", brokenCloche)
	_, err := workflowMailConfig(dir, "dev")
	if err == nil || !strings.Contains(err.Error(), "dev.cloche") {
		t.Fatalf("want error naming dev.cloche, got %v", err)
	}
}

func TestMailAgent_SendUnparsableBlockRefusedWithParseError(t *testing.T) {
	srv := newAgentMailServer(t)
	dir := t.TempDir()
	writeCloche(t, dir, "dev.cloche", brokenCloche)
	err := srv.store.CreateRun(context.Background(), &domain.Run{ID: "run-2", WorkflowName: "dev", State: domain.RunStateRunning,
		ActiveSteps: []string{"build"}, ProjectDir: dir, TaskID: "t"})
	if err != nil {
		t.Fatal(err)
	}
	srv.SetMailAccessSources(workflowMailConfig, func(string) string { return "proj" })
	_, err = srv.SendMail(agentCtx("run-2"), &pb.SendMailRequest{Address: "@alerts", Subject: "s"})
	if err == nil {
		t.Fatal("send must be refused")
	}
	if status.Code(err) == codes.PermissionDenied || strings.Contains(err.Error(), "not listed") {
		t.Fatalf("refused as not-listed, hiding the parse error: %v", err)
	}
	if !strings.Contains(err.Error(), "dev.cloche") {
		t.Errorf("message lacks the parse error: %v", err)
	}
}
