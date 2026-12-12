package generic

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/swordsmanluke/cloche/internal/adapters/agents/spill"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/module"
	"github.com/swordsmanluke/cloche/internal/protocol"
)

type Adapter struct {
	StatusWriter *protocol.StatusWriter                       // optional: streams live output lines
	RunID        string                                       // optional: passed as CLOCHE_RUN_ID to child processes
	OutputDir    string                                       // directory for step output logs and history; empty = <workDir>/.cloche/output (the container workspace layout, isolated per run). Host callers must set a per-attempt dir so concurrent runs don't share files.
	OnInput      func(stepName, command string, env []string) // optional: receives the command and the environment it will run with, just before execution (see domain.StepInput)
}

func New() *Adapter {
	return &Adapter{}
}

func (a *Adapter) Name() string {
	return "generic"
}

func (a *Adapter) Execute(ctx context.Context, step *domain.Step, workDir string) (domain.StepResult, error) {
	cmdStr := step.Config["run"]
	cmd := exec.CommandContext(ctx, "sh", "-c", cmdStr)
	cmd.Dir = workDir
	// Run in its own process group and kill the whole group on cancel, so
	// children of sh (e.g. sleep) don't outlive a cancelled/parked step and
	// keep the output pipe open.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
	cmd.WaitDelay = 2 * time.Second

	// Pass run context env vars so script steps can use "cloche get/set"
	if a.RunID != "" {
		cmd.Env = append(os.Environ(),
			"CLOCHE_RUN_ID="+a.RunID,
			"CLOCHE_PROJECT_DIR="+workDir,
		)
	}

	// Per-step env handed down by the daemon (module `with` env.X inputs and
	// CLOCHE_MODULE_DIR) arrives as "env.NAME" config entries.
	for k, v := range step.Config {
		if name, ok := strings.CutPrefix(k, module.StepEnvPrefix); ok && name != "" {
			if cmd.Env == nil {
				cmd.Env = os.Environ()
			}
			cmd.Env = append(cmd.Env, name+"="+v)
		}
	}

	if a.OnInput != nil {
		env := cmd.Env
		if env == nil {
			env = os.Environ()
		}
		a.OnInput(step.Name, cmdStr, env)
	}

	var output []byte
	var err error

	if a.StatusWriter != nil {
		spillDir := a.OutputDir
		if spillDir == "" {
			spillDir = filepath.Join(workDir, ".cloche", "output")
		}
		output, err = a.executeStreaming(cmd, step.Name, filepath.Join(spillDir, "large"))
	} else {
		output, err = cmd.CombinedOutput()
	}

	// Extract result marker before writing logs
	markerResult, cleanOutput, found := protocol.ExtractResult(output)

	// Append cleaned output to log file, preserving history across loop iterations.
	legacyDir := filepath.Join(workDir, ".cloche", "output")
	outputDir := a.OutputDir
	if outputDir == "" {
		outputDir = legacyDir
	}
	if mkErr := os.MkdirAll(outputDir, 0755); mkErr == nil {
		appendStepLog(filepath.Join(outputDir, step.Name+".log"), cleanOutput)
	}

	isAgent := step.Type == domain.StepTypeAgent

	appendHistory := func(result string) {
		if outputDir == legacyDir {
			protocol.AppendHistory(workDir, step.Name, result, isAgent, cleanOutput)
		} else {
			protocol.AppendHistoryTo(filepath.Join(outputDir, "history.log"), step.Name, result, isAgent, cleanOutput)
		}
	}

	if err != nil {
		if _, ok := err.(*exec.ExitError); ok {
			result := "fail"
			if found {
				result = markerResult
			}
			appendHistory(result)
			return domain.StepResult{Result: result}, nil
		}
		return domain.StepResult{}, err
	}

	result := "success"
	if found {
		result = markerResult
	}
	appendHistory(result)
	return domain.StepResult{Result: result}, nil
}

// appendStepLog appends data to the step log file, preserving prior invocations.
func appendStepLog(path string, data []byte) {
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
	if err != nil {
		return
	}
	_, _ = f.Write(data)
	_ = f.Close()
}

// executeStreaming runs the command and streams output lines through StatusWriter
// in real-time. Returns the full accumulated output.
func (a *Adapter) executeStreaming(cmd *exec.Cmd, stepName, spillDir string) ([]byte, error) {
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	cmd.Stderr = cmd.Stdout // merge stderr into stdout pipe

	if err := cmd.Start(); err != nil {
		return nil, err
	}

	var buf bytes.Buffer
	// A line over the limit goes to a file in spillDir; the output carries
	// its path. Reading never stops, so the command can't block on the pipe.
	_ = spill.Lines(pipe, spill.DefaultLimit, spillDir, stepName, func(line []byte) {
		buf.Write(line)
		buf.WriteByte('\n')
		a.StatusWriter.Log(stepName, string(line))
	})

	waitErr := cmd.Wait()
	return buf.Bytes(), waitErr
}
