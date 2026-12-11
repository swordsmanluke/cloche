package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/swordsmanluke/cloche/internal/domain"
)

func TestConsoleShell_RendersWithProjectSlugAndTaskID(t *testing.T) {
	h, store := setupHandler(t)
	seedRunWithProject(t, store, "cs-1", "develop", domain.RunStateSucceeded, "/home/user/myproj")

	req := httptest.NewRequest("GET", "/myproj/task-abc", nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Header().Get("Content-Type"), "text/html")
	body := w.Body.String()
	assert.Contains(t, body, `data-project-slug="myproj"`)
	assert.Contains(t, body, `data-task-id="task-abc"`)
	assert.Contains(t, body, `id="console-app"`)
	assert.Contains(t, body, `id="console-tabbar"`)
	assert.Contains(t, body, `id="console-stack"`)
	assert.Contains(t, body, `id="console-centre"`)
	assert.Contains(t, body, `id="console-footbar"`)
	assert.Contains(t, body, `/static/console.js`)
}

func TestConsoleShell_NoTaskID(t *testing.T) {
	h, store := setupHandler(t)
	seedRunWithProject(t, store, "cs-2", "develop", domain.RunStateSucceeded, "/home/user/myproj")

	req := httptest.NewRequest("GET", "/myproj", nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code)
	body := w.Body.String()
	assert.Contains(t, body, `data-project-slug="myproj"`)
	assert.Contains(t, body, `data-task-id=""`)
}

func TestConsoleShell_UnknownProject_NotFound(t *testing.T) {
	h, _ := setupHandler(t)

	req := httptest.NewRequest("GET", "/nonexistent-project", nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)

	assert.Equal(t, http.StatusNotFound, w.Code)
}

func TestConsoleStatic_ServesConsoleJS(t *testing.T) {
	h, _ := setupHandler(t)

	req := httptest.NewRequest("GET", "/static/console.js", nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Body.String(), "console-project-tabs")
}

func TestRedesignPages_CurrentNavItem(t *testing.T) {
	h, store := setupHandler(t)
	// A registered project must not turn "/" back into a console.
	seedRunWithProject(t, store, "rd-1", "develop", domain.RunStateSucceeded, "/home/user/alpha")

	for path, title := range map[string]string{"/trends": "Trends", "/system": "System"} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		body := w.Body.String()

		assert.Equal(t, http.StatusOK, w.Code, path)
		if title == "Status" || title == "Trends" {
			// Built in UI refactors 4 and 13; System is still a placeholder.
			assert.Contains(t, body, "<h1>"+title+"</h1>", path)
		} else {
			assert.Contains(t, body, "The "+title+" page is not built yet.", path)
		}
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
	assert.NotContains(t, body, "The Status page is not built yet.")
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
	assert.Equal(t, "/myproj", w.Header().Get("Location"))
}

func TestLegacyFailedTasksRedirect(t *testing.T) {
	h, _ := setupHandler(t)

	req := httptest.NewRequest("GET", "/failed-tasks", nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	assert.Equal(t, http.StatusFound, w.Code)
	assert.Equal(t, "/", w.Header().Get("Location"))
}
