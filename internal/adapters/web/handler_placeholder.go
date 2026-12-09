package web

import "net/http"

// mockRedesignPage serves a redesign page with a static "not built yet" body
// under the shared header. title is the page's name and picks the current nav
// item in templates/header.html.
//
// TODO(redesign): replace each use with the real Status, Trends and System
// page handlers.
func (h *Handler) mockRedesignPage(title string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if err := h.pages["placeholder"].ExecuteTemplate(w, "layout", map[string]any{"Title": title}); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
		}
	}
}
