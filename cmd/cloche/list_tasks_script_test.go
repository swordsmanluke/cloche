package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"

	"github.com/swordsmanluke/cloche/internal/host"
)

func bdStubTask(id, status, issueType string, labels ...string) map[string]any {
	return map[string]any{
		"id": id, "title": "Work " + id, "description": "d", "priority": 2,
		"status": status, "issue_type": issueType, "labels": labels,
	}
}

// Both shipped list-tasks scripts, run over a stub bd, hand a bd base:<branch>
// label to the daemon as base_branch and offer only the tasks that are ready.
func TestShippedListTasksScripts_CarryTheBaseBranchLabel(t *testing.T) {
	for _, tc := range []struct {
		name string
		// run lists the tasks in project and returns the JSONL it printed.
		run func(t *testing.T, project string, env []string) string
	}{
		{"cloche init scaffold", func(t *testing.T, project string, env []string) string {
			script := filepath.Join(t.TempDir(), "get-tasks.py")
			if err := os.WriteFile(script, []byte(getTasksPyScript), 0o755); err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command("python3", script)
			cmd.Dir, cmd.Env = project, env
			out, err := cmd.Output()
			if err != nil {
				t.Fatalf("get-tasks.py: %v", err)
			}
			return string(out)
		}},
		{"beads-tasks module", func(t *testing.T, project string, env []string) string {
			script, err := filepath.Abs("../../.cloche/modules/beads-tasks/scripts/list.sh")
			if err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command("bash", script)
			cmd.Dir, cmd.Env = project, env
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("list.sh: %v\n%s", err, out)
			}
			out, err := os.ReadFile(filepath.Join(project, ".cloche", "runs", "list-tasks.jsonl"))
			if err != nil {
				t.Fatal(err)
			}
			return string(out)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stubs, project := t.TempDir(), t.TempDir()
			// Ready: labelled, unlabelled, "waiting" (a closed dependency with
			// no succeeded run), an in-progress task and an epic.
			ready, err := json.Marshal([]map[string]any{
				bdStubTask("labelled", "open", "task", "ready", "base:release/1.x"),
				bdStubTask("plain", "open", "task", "ready"),
				bdStubTask("waiting", "open", "task", "ready", "base:release/1.x"),
				bdStubTask("claimed", "in_progress", "task", "ready"),
				bdStubTask("epic", "open", "epic", "ready"),
			})
			if err != nil {
				t.Fatal(err)
			}
			bd := `#!/bin/sh
case "$1 $2" in
  "ready --json") cat "$(dirname "$0")/ready.json" ;;
  "show waiting") echo '[{"dependencies":[{"id":"unlanded","status":"closed"}]}]' ;;
  show*) echo '[{}]' ;;
esac
`
			for name, content := range map[string]string{"ready.json": string(ready), "bd": bd, "cloche": "#!/bin/sh\n"} {
				if err := os.WriteFile(filepath.Join(stubs, name), []byte(content), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			env := append(os.Environ(), "HOME="+project, "PATH="+stubs+string(os.PathListSeparator)+os.Getenv("PATH"))

			tasks, err := host.ParseTasksJSONL(tc.run(t, project, env))
			if err != nil {
				t.Fatal(err)
			}
			var ids []string
			base := map[string]string{}
			for _, task := range tasks {
				ids = append(ids, task.ID)
				base[task.ID] = task.BaseBranch
			}
			if want := []string{"labelled", "plain"}; !slices.Equal(ids, want) {
				t.Fatalf("listed %v, want %v", ids, want)
			}
			if base["labelled"] != "release/1.x" {
				t.Errorf("labelled task base_branch = %q, want release/1.x", base["labelled"])
			}
			if base["plain"] != "" {
				t.Errorf("unlabelled task base_branch = %q, want none", base["plain"])
			}
		})
	}
}
