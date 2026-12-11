package qaconformance

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/dsl"
	"github.com/swordsmanluke/cloche/internal/engine"
	"github.com/swordsmanluke/cloche/internal/protocol"
)

// Runner drives a module's four qa workflows without a daemon: the engine walks
// the wiring in the module's qa.cloche, `run` and `poll` steps execute their
// real commands, and agent steps are taken to succeed. The scripts must find a
// `cloche get|set` stand-in on PATH that keeps its keys as files in $KV_DIR.
//
// Embedding a Runner gives a Backend everything but Answer.
type Runner struct {
	ModuleDir  string   // the module under test
	ProjectDir string   // a scratch project; holds the run's temp_file_dir
	KVDir      string   // the stand-in kv, replaced for every workflow
	Env        []string // added to the environment: PATH, module settings

	runs int
}

// maxChecks bounds a poll step: the waiting callback answers after the first.
const maxChecks = 3

// run executes the module workflow with the kv inputs and returns the kv. A
// workflow that does not succeed is an error. waiting is called once, with the
// kv, when a poll step first finds nothing to do.
func (r *Runner) run(name string, in map[string]string, waiting func(kv map[string]string) error) (map[string]string, error) {
	data, err := os.ReadFile(filepath.Join(r.ModuleDir, "qa.cloche"))
	if err != nil {
		return nil, err
	}
	workflows, err := dsl.ParseAll(string(data))
	if err != nil {
		return nil, fmt.Errorf("parsing qa.cloche: %w", err)
	}
	wf := workflows[name]
	if wf == nil {
		return nil, fmt.Errorf("qa.cloche has no workflow %q", name)
	}

	r.runs++
	runID := fmt.Sprintf("conformance-%d", r.runs)
	tempDir := filepath.Join(".cloche", "runs", runID)
	if err := os.MkdirAll(filepath.Join(r.ProjectDir, tempDir), 0o755); err != nil {
		return nil, err
	}
	if err := os.RemoveAll(r.KVDir); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(r.KVDir, 0o755); err != nil {
		return nil, err
	}
	kv := map[string]string{"temp_file_dir": tempDir}
	for k, v := range in {
		kv[k] = v
	}
	// The question file goes where a caller would put it.
	if file := kv["questions_file"]; file != "" {
		body, err := os.ReadFile(file)
		if err != nil {
			return nil, err
		}
		kv["questions_file"] = filepath.Join(tempDir, "questions.json")
		if err := os.WriteFile(filepath.Join(r.ProjectDir, kv["questions_file"]), body, 0o644); err != nil {
			return nil, err
		}
	}
	for k, v := range kv {
		if err := os.WriteFile(filepath.Join(r.KVDir, k), []byte(v), 0o644); err != nil {
			return nil, err
		}
	}

	exe := &moduleExecutor{r: r, runID: runID, waiting: waiting}
	result, err := engine.New(exe).Run(context.Background(), wf)
	if exe.err != nil {
		return nil, exe.err
	}
	if err != nil {
		return nil, err
	}
	if result.State != domain.RunStateSucceeded {
		return nil, fmt.Errorf("workflow %q %s: %s", name, result.State, strings.TrimSpace(exe.output))
	}
	return r.kv()
}

func (r *Runner) kv() (map[string]string, error) {
	entries, err := os.ReadDir(r.KVDir)
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, e := range entries {
		b, err := os.ReadFile(filepath.Join(r.KVDir, e.Name()))
		if err != nil {
			return nil, err
		}
		out[e.Name()] = string(b)
	}
	return out, nil
}

type moduleExecutor struct {
	r       *Runner
	runID   string
	waiting func(map[string]string) error
	output  string // the last command's
	err     error
}

func (m *moduleExecutor) Execute(ctx context.Context, step *domain.Step) (domain.StepResult, error) {
	switch step.Type {
	case domain.StepTypeScript:
		result, failed := m.command(ctx, step.Config["run"])
		if result == "" {
			result = "success"
			if failed {
				result = "fail"
			}
		}
		return domain.StepResult{Result: result}, nil
	case domain.StepTypePoll:
		for check := 0; check < maxChecks; check++ {
			result, failed := m.command(ctx, step.Config["poll"])
			if result != "" {
				return domain.StepResult{Result: result}, nil
			}
			if failed {
				return domain.StepResult{Result: "fail"}, nil
			}
			if check == 0 && m.waiting != nil {
				kv, err := m.r.kv()
				if err == nil {
					err = m.waiting(kv)
				}
				if err != nil {
					m.err = err
					return domain.StepResult{Result: "fail"}, nil
				}
			}
			time.Sleep(10 * time.Millisecond)
		}
		m.err = fmt.Errorf("step %q was still waiting after %d checks: %s", step.Name, maxChecks, m.output)
		return domain.StepResult{Result: "fail"}, nil
	default:
		return domain.StepResult{Result: "success"}, nil
	}
}

// command runs one step command and returns its result marker, if any, and
// whether it exited non-zero.
func (m *moduleExecutor) command(ctx context.Context, script string) (string, bool) {
	cmd := exec.CommandContext(ctx, "sh", "-c", script)
	cmd.Dir = m.r.ProjectDir
	cmd.Env = append(os.Environ(), m.r.Env...)
	cmd.Env = append(cmd.Env, "CLOCHE_MODULE_DIR="+m.r.ModuleDir, "CLOCHE_PROJECT_DIR="+m.r.ProjectDir,
		"CLOCHE_RUN_ID="+m.runID, "KV_DIR="+m.r.KVDir)
	out, err := cmd.CombinedOutput()
	result, clean, _ := protocol.ExtractResult(out)
	m.output = string(clean)
	if err != nil {
		m.output += "\n" + err.Error()
	}
	return result, err != nil
}

// Ask runs the blocking ask. See Backend.
func (r *Runner) Ask(file string, waiting func(ids []string) error) ([]string, []Answer, error) {
	waited := false
	kv, err := r.run("ask", map[string]string{"questions_file": file}, func(kv map[string]string) error {
		waited = true
		return waiting(strings.Fields(kv["question_ids"]))
	})
	if err != nil {
		return nil, nil, err
	}
	if !waited {
		return nil, nil, fmt.Errorf("ask returned without waiting for an answer")
	}
	answers, err := r.answers(kv)
	return strings.Fields(kv["question_ids"]), answers, err
}

// AskAsync runs ask-async. See Backend.
func (r *Runner) AskAsync(file string) ([]string, error) {
	kv, err := r.run("ask-async", map[string]string{"questions_file": file}, nil)
	if err != nil {
		return nil, err
	}
	return strings.Fields(kv["question_ids"]), nil
}

// Open runs await-answer. See Backend.
func (r *Runner) Open(ids []string) ([]string, error) {
	kv, err := r.run("await-answer", map[string]string{"question_ids": strings.Join(ids, "\n")}, nil)
	if err != nil {
		return nil, err
	}
	return strings.Fields(kv["questions_open"]), nil
}

// Read runs read-answer. See Backend.
func (r *Runner) Read(ids []string) ([]Answer, error) {
	kv, err := r.run("read-answer", map[string]string{"question_ids": strings.Join(ids, "\n")}, nil)
	if err != nil {
		return nil, err
	}
	return r.answers(kv)
}

// answers reads the file at kv answers_path.
func (r *Runner) answers(kv map[string]string) ([]Answer, error) {
	path := kv["answers_path"]
	if path == "" {
		return nil, fmt.Errorf("answers_path was not set")
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(r.ProjectDir, path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var out []Answer
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, fmt.Errorf("answers file: %w: %s", err, data)
	}
	return out, nil
}
