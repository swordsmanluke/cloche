package web

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// writeExportingModule vendors a module of interface qa with a runnable workflow
// per export.
func writeExportingModule(t *testing.T, dir, name string, exports ...string) {
	t.Helper()
	root := filepath.Join(dir, ".cloche", "modules", name)
	writeModule(t, root, fmt.Sprintf("name = %q\ninterface = \"qa\"\nexports = [\"%s\"]\n", name, strings.Join(exports, `", "`)))
	for _, wf := range exports {
		src := fmt.Sprintf("workflow %s {\n  host {}\n  step work {\n    run = \"true\"\n    results = [success]\n  }\n  work:success -> done\n}\n", wf)
		require.NoError(t, os.WriteFile(filepath.Join(root, wf+".cloche"), []byte(src), 0o644))
	}
}

func TestProjectModules_BoundCountsWhatTheProjectsBindsResolveTo(t *testing.T) {
	// caller declares one workflow with the given workflow and step binds.
	caller := func(file, workflow, step string) string {
		return fmt.Sprintf("%sworkflow caller {\n  host {}\n  %s\n  step call {\n    workflow_name = \"ask\"\n    %s\n  }\n  call:success -> done\n  call:fail -> abort\n}\n", file, workflow, step)
	}
	for name, tc := range map[string]struct {
		files       map[string]string // under .cloche/
		saga, other int               // exports of each module counted as bound
	}{
		"no binds":                 {},
		"project.cloche":           {files: map[string]string{"project.cloche": "bind ask = saga\n"}, saga: 1},
		"file scope":               {files: map[string]string{"a.cloche": caller("bind ask = saga\n", "", "")}, saga: 1},
		"workflow scope":           {files: map[string]string{"a.cloche": caller("", "bind ask = saga", "")}, saga: 1},
		"step scope":               {files: map[string]string{"a.cloche": caller("", "", "bind ask = saga")}, saga: 1},
		"interface bind":           {files: map[string]string{"project.cloche": "bind qa = saga\n"}, saga: 3},
		"interface bind in a step": {files: map[string]string{"a.cloche": caller("", "", "bind qa = saga")}, saga: 3},
		"module:workflow under another slot": {
			files: map[string]string{"project.cloche": "bind review = other:ask\n"}, other: 1},
		"per-slot bind beats the interface bind": {
			files: map[string]string{"project.cloche": "bind qa = saga\nbind ask = other:ask\n"}, saga: 2, other: 1},
		"two places bind one export once": {
			files: map[string]string{"project.cloche": "bind ask = saga\n", "a.cloche": caller("", "", "bind ask = saga")}, saga: 1},
		"two scopes bind different modules": {
			files: map[string]string{"project.cloche": "bind ask = saga\n", "a.cloche": caller("", "", "bind ask = other")}, saga: 1, other: 1},
		"bind! overrides an inner bind": {
			files: map[string]string{"project.cloche": "bind! ask = saga\n", "a.cloche": caller("", "", "bind ask = other")}, saga: 1},
		"unresolvable binds": {
			files: map[string]string{"project.cloche": "bind ask = missing\nbind nope = saga\n"}},
		"project workflow target": {
			files: map[string]string{"project.cloche": "bind ask = caller\n", "a.cloche": caller("", "", "")}},
	} {
		t.Run(name, func(t *testing.T) {
			_, dir := modulesProject(t)
			for _, mod := range []string{"other", "saga"} {
				writeExportingModule(t, dir, mod, "ask", "await-answer", "read-answer")
			}
			for file, content := range tc.files {
				require.NoError(t, os.WriteFile(filepath.Join(dir, ".cloche", file), []byte(content), 0o644))
			}

			rows, err := projectModules(dir, "myproj")
			require.NoError(t, err)
			require.Len(t, rows, 2)
			assert.Equal(t, [2]int{tc.other, tc.saga}, [2]int{rows[0].Bound, rows[1].Bound}, "other, saga")
		})
	}
}

func TestProjectModules_PageShowsTheBoundPill(t *testing.T) {
	h, dir := modulesProject(t)
	writeExportingModule(t, dir, "saga", "ask")
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".cloche", "project.cloche"), []byte("bind ask = saga\n"), 0o644))

	code, body := getPage(t, h, "/myproj/modules")
	require.Equal(t, http.StatusOK, code)
	assert.Contains(t, body, `<span class="pill pm-bound p-ok">All 1 bound</span>`)
}
