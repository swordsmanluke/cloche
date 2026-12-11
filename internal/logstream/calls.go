package logstream

import (
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"strings"

	"github.com/swordsmanluke/cloche/internal/domain"
)

// Calls that share a container write the same <step>.log and full.log, so the
// in-container agent also keeps each call's share of them under
// <output>/calls/<calling steps...>/, where the daemon reads it from.

// pendingPrefix names the marker, in a call's directory, of a step still
// running there: it holds how long each log was when the step started.
const pendingPrefix = ".pending-"

// StartCallLogs notes how long step's logs are before it runs. The returned
// function appends what the step added to its call's tree. It does nothing
// when config names no call (an older daemon).
func StartCallLogs(outputDir string, config map[string]string, step string) func() {
	joined, ok := config[domain.StepCallPathKey]
	if !ok {
		return func() {}
	}
	calls := []string{domain.RootCallDir}
	if joined != "" {
		calls = strings.Split(joined, domain.CallPathSep)
	}
	before := map[string]int64{}
	for _, name := range callLogFiles(step) {
		if info, err := os.Stat(filepath.Join(outputDir, name)); err == nil {
			before[name] = info.Size()
		}
	}
	callDir := filepath.Join(append([]string{outputDir, domain.CallLogsDir}, calls...)...)
	marker := filepath.Join(callDir, pendingPrefix+step)
	data, err := json.Marshal(before)
	if err == nil {
		err = os.MkdirAll(callDir, 0o755)
	}
	if err == nil {
		err = os.WriteFile(marker, data, 0o644)
	}
	if err != nil {
		log.Printf("call logs: noting the start of step %q: %v", step, err)
	}
	return func() {
		keepCallShare(outputDir, calls, step, before)
		if err := os.Remove(marker); err != nil && !errors.Is(err, fs.ErrNotExist) {
			log.Printf("call logs: step %q: %v", step, err)
		}
	}
}

// FinishPendingCallLogs does, on a copied-out output directory, what the agent
// had not yet done for steps still running when it was copied (a timed-out or
// killed step). outputDir must hold only regular files and directories.
func FinishPendingCallLogs(outputDir string) error {
	root := filepath.Join(outputDir, domain.CallLogsDir)
	err := filepath.WalkDir(root, func(path string, e fs.DirEntry, err error) error {
		if err != nil || e.IsDir() {
			return err
		}
		step, ok := strings.CutPrefix(e.Name(), pendingPrefix)
		if !ok {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		var before map[string]int64
		if err := json.Unmarshal(data, &before); err != nil {
			log.Printf("call logs: unreadable marker for step %q: %v", step, err)
		} else {
			rel, err := filepath.Rel(root, filepath.Dir(path))
			if err != nil {
				return err
			}
			keepCallShare(outputDir, strings.Split(filepath.ToSlash(rel), "/"), step, before)
		}
		return os.Remove(path)
	})
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

func callLogFiles(step string) []string {
	return []string{step + ".log", "llm-" + step + ".log", step + ".skip.log", "full.log"}
}

// keepCallShare appends to the call's tree what step's logs gained since they
// were before long.
func keepCallShare(outputDir string, calls []string, step string, before map[string]int64) {
	dirFor := func(depth int) string {
		return filepath.Join(append([]string{outputDir, domain.CallLogsDir}, calls[:depth]...)...)
	}
	for _, name := range callLogFiles(step) {
		dirs := []string{dirFor(len(calls))}
		// A call's full.log includes what it called.
		if name == "full.log" {
			for depth := 1; depth < len(calls); depth++ {
				dirs = append(dirs, dirFor(depth))
			}
		}
		for _, dir := range dirs {
			if err := appendFrom(filepath.Join(outputDir, name), before[name], filepath.Join(dir, name)); err != nil {
				log.Printf("call logs: keeping the call's copy of %s: %v", name, err)
			}
		}
	}
}

// appendFrom appends src's bytes past offset to dst. A missing src, or one
// with nothing new, writes nothing; a src now shorter than offset was
// rewritten and is taken whole.
func appendFrom(src string, offset int64, dst string) (err error) {
	in, err := os.Open(src)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer in.Close()
	info, err := in.Stat()
	if err != nil {
		return err
	}
	if offset < 0 || info.Size() < offset {
		offset = 0
	}
	if info.Size() == offset {
		return nil
	}
	if _, err := in.Seek(offset, io.SeekStart); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	out, err := os.OpenFile(dst, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer func() {
		if cerr := out.Close(); err == nil {
			err = cerr
		}
	}()
	_, err = io.Copy(out, in)
	return err
}
