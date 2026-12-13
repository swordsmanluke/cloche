package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/swordsmanluke/cloche/internal/domain"
)

func TestConsoleShell_NoTaskID(t *testing.T) {
	h, store := setupHandler(t)
	seedRunWithProject(t, store, "cs-2", "develop", domain.RunStateSucceeded, "/home/user/myproj")

	req := httptest.NewRequest("GET", "/myproj", nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code)
	body := w.Body.String()
	// The Tasks tab is the Status page's task sections, not the console.
	assert.Contains(t, body, `data-recent-project="myproj"`)
	assert.Contains(t, body, `id="running-title"`)
	assert.NotContains(t, body, `id="console-app"`)
}

func TestConsoleShell_UnknownProject_NotFound(t *testing.T) {
	h, _ := setupHandler(t)

	req := httptest.NewRequest("GET", "/nonexistent-project", nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)

	assert.Equal(t, http.StatusNotFound, w.Code)
}

func TestRedesignPages_CurrentNavItem(t *testing.T) {
	h, store := setupHandler(t)
	// A registered project must not turn "/" back into a console.
	seedRunWithProject(t, store, "rd-1", "develop", domain.RunStateSucceeded, "/home/user/alpha")

	for path, title := range map[string]string{"/": "Status", "/trends": "Trends", "/system": "System"} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		body := w.Body.String()

		assert.Equal(t, http.StatusOK, w.Code, path)
		assert.Contains(t, body, "<h1>"+title+"</h1>", path)
		assert.Contains(t, body, `aria-current="page">`+title+`</a>`, path)
		assert.Equal(t, 1, strings.Count(body, `aria-current=`), path)
		assert.NotContains(t, body, `id="console-app"`, path)
	}
}

func TestStatusPage_RecentPanelMarkup(t *testing.T) {
	h, _ := setupHandler(t)

	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/", nil))
	body := w.Body.String()

	assert.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, body, `id="recent-title"`)
	for _, col := range []string{"Task", "Workflow", "Outcome", "Attempts", "Duration", "Tokens", "Finished"} {
		assert.Contains(t, body, `role="columnheader"`+classAttr(col)+`>`+col+`</span>`, col)
	}
	assert.Contains(t, body, `id="recent-filter-all" aria-pressed="true"`)
	assert.Contains(t, body, `id="recent-filter-failed" aria-pressed="false"`)
	assert.Contains(t, body, `id="recent-load-earlier"`)
	for _, js := range []string{"status-recent.js", "status-recent-boot.js"} {
		assert.Contains(t, body, `/static/`+js)
		sw := httptest.NewRecorder()
		h.ServeHTTP(sw, httptest.NewRequest("GET", "/static/"+js, nil))
		assert.Equal(t, http.StatusOK, sw.Code, js)
	}
}

// classAttr is the class attribute the template puts on a column header:
// numeric columns are right-aligned.
func classAttr(col string) string {
	switch col {
	case "Attempts", "Duration", "Tokens", "Finished":
		return ` class="num"`
	}
	return ""
}

func TestLegacyProjectRedirect(t *testing.T) {
	h, store := setupHandler(t)
	seedRunWithProject(t, store, "lp-1", "develop", domain.RunStateSucceeded, "/home/user/myproj")

	req := httptest.NewRequest("GET", "/projects/myproj", nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	assert.Equal(t, http.StatusFound, w.Code)
	assert.Equal(t, "/myproj", w.Header().Get("Location"))

	req = httptest.NewRequest("GET", "/projects/myproj/runs", nil)
	w = httptest.NewRecorder()
	h.ServeHTTP(w, req)
	assert.Equal(t, http.StatusFound, w.Code)
	assert.Equal(t, "/myproj", w.Header().Get("Location"))
}

func TestTaskLessRunPage_UnknownRunIs404(t *testing.T) {
	h, store := setupHandler(t)
	seedRunWithProject(t, store, "run-no-task", "develop", domain.RunStateSucceeded, "/home/user/myproj")

	req := httptest.NewRequest("GET", "/myproj/runs/nope", nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	assert.Equal(t, http.StatusNotFound, w.Code)

	// A run of another project is not shown under this one.
	seedRunWithProject(t, store, "run-other", "develop", domain.RunStateSucceeded, "/home/user/other")
	req = httptest.NewRequest("GET", "/myproj/runs/run-other", nil)
	w = httptest.NewRecorder()
	h.ServeHTTP(w, req)
	assert.Equal(t, http.StatusNotFound, w.Code)
}

func TestLegacyProjectRedirect_NotFound(t *testing.T) {
	h, _ := setupHandler(t)

	req := httptest.NewRequest("GET", "/projects/nonexistent", nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	assert.Equal(t, http.StatusNotFound, w.Code)
}

func TestLegacyRunsRedirect(t *testing.T) {
	h, _ := setupHandler(t)

	req := httptest.NewRequest("GET", "/runs", nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	assert.Equal(t, http.StatusFound, w.Code)
	assert.Equal(t, "/", w.Header().Get("Location"))
}

func TestLegacyRunRedirect_WithTaskID(t *testing.T) {
	h, store := setupHandler(t)
	seedRunWithProject(t, store, "run-with-task", "develop", domain.RunStateSucceeded, "/home/user/myproj")
	run, err := store.GetRun(t.Context(), "run-with-task")
	assert.NoError(t, err)
	run.TaskID = "task-xyz"
	assert.NoError(t, store.UpdateRun(t.Context(), run))

	req := httptest.NewRequest("GET", "/runs/run-with-task", nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	assert.Equal(t, http.StatusFound, w.Code)
	assert.Equal(t, "/myproj/task-xyz", w.Header().Get("Location"))
}

func TestLegacyRunRedirect_WithoutTaskID(t *testing.T) {
	h, store := setupHandler(t)
	seedRunWithProject(t, store, "run-no-task", "develop", domain.RunStateSucceeded, "/home/user/myproj")

	req := httptest.NewRequest("GET", "/runs/run-no-task", nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	assert.Equal(t, http.StatusFound, w.Code)
	assert.Equal(t, "/myproj/runs/run-no-task", w.Header().Get("Location"))

	// Following the redirect lands on a page that shows the run, not the
	// project's Tasks page.
	req = httptest.NewRequest("GET", w.Header().Get("Location"), nil)
	w = httptest.NewRecorder()
	h.ServeHTTP(w, req)
	assert.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Body.String(), "run-no-task")
}

func TestLegacyFailedTasksRedirect(t *testing.T) {
	h, _ := setupHandler(t)

	req := httptest.NewRequest("GET", "/failed-tasks", nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	assert.Equal(t, http.StatusFound, w.Code)
	assert.Equal(t, "/", w.Header().Get("Location"))
}

func TestLegacyTaskRedirect(t *testing.T) {
	h, store := setupHandler(t)
	seedRunWithProject(t, store, "run-t", "develop", domain.RunStateSucceeded, "/home/user/myproj")
	run, err := store.GetRun(t.Context(), "run-t")
	assert.NoError(t, err)
	run.TaskID = "task-xyz"
	assert.NoError(t, store.UpdateRun(t.Context(), run))

	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/tasks/task-xyz", nil))
	assert.Equal(t, http.StatusFound, w.Code)
	assert.Equal(t, "/myproj/task-xyz", w.Header().Get("Location"))

	w = httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/tasks/none", nil))
	assert.Equal(t, http.StatusNotFound, w.Code)
}
