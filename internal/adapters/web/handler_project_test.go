package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/swordsmanluke/cloche/internal/domain"
)

func getPage(t *testing.T, h *Handler, path string) (int, string) {
	t.Helper()
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
	return w.Code, w.Body.String()
}

func TestProjectTabs_URLsAndCurrentMarker(t *testing.T) {
	h, store := setupHandler(t)
	seedRunWithProject(t, store, "pt-1", "develop", domain.RunStateSucceeded, "/home/user/myproj")

	for path, current := range map[string]string{
		"/myproj": "Tasks", "/myproj/task-abc": "Tasks", "/myproj/workflows": "Workflows", "/myproj/modules": "Modules",
	} {
		code, body := getPage(t, h, path)
		require.Equal(t, http.StatusOK, code, path)
		assert.Contains(t, body, `aria-current="page">`+current+` <span class="pp-count"`, path)
		assert.Equal(t, current == "Tasks", strings.Contains(body, `id="console-app"`), path)
		assert.Contains(t, body, `id="pp-remove"`, path)
	}
	code, _ := getPage(t, h, "/nope/workflows")
	assert.Equal(t, http.StatusNotFound, code)
}

func TestProjectPage_SystemPseudoProjectHasNoLoopTabsOrRemoval(t *testing.T) {
	h, _ := setupHandler(t)
	// "workflows" is a task id there, not a tab.
	for _, path := range []string{"/_system", "/_system/workflows"} {
		code, body := getPage(t, h, path)
		require.Equal(t, http.StatusOK, code, path)
		assert.Contains(t, body, `id="console-app"`, path)
		for _, absent := range []string{"pp-loop-form", "pp-remove", "pp-tabs"} {
			assert.NotContains(t, body, absent, path)
		}
	}
}

// The no-JavaScript form of the header's loop button.
func TestProjectLoopForm_ReturnsToTheProjectTab(t *testing.T) {
	h, store := setupHandler(t)
	seedRunWithProject(t, store, "pl-1", "develop", domain.RunStateSucceeded, "/home/user/myproj")
	post := func(form url.Values) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", "/system/projects/myproj/loop", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w
	}

	// No loop control configured: the error is shown on the project page.
	w := post(url.Values{"action": {"start"}, "return": {"project"}, "tab": {"modules"}})
	assert.Equal(t, http.StatusNotImplemented, w.Code)
	assert.Contains(t, w.Body.String(), `<h1>myproj</h1>`)
	assert.Contains(t, w.Body.String(), "Loop control is not available here")

	h, err := NewHandler(store, store, loopControlOptions()...)
	require.NoError(t, err)
	for tab, want := range map[string]string{"workflows": "/myproj/workflows", "tasks": "/myproj", "//evil.example": "/myproj"} {
		w = post(url.Values{"action": {"stop"}, "return": {"project"}, "tab": {tab}})
		assert.Equal(t, http.StatusSeeOther, w.Code, tab)
		assert.Equal(t, want, w.Header().Get("Location"), tab)
	}
}

func loopControlOptions() []HandlerOption {
	return []HandlerOption{
		WithOrchestrateFunc(func(context.Context, string) (int, error) { return 0, nil }),
		WithStopLoopFunc(func(context.Context, string) error { return nil }),
		WithLoopStatusFunc(func(string) bool { return false }),
	}
}
