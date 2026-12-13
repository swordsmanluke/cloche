package web

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"strings"

	"github.com/swordsmanluke/cloche/internal/sweeper"
)

// WithCleanupSettings sets where the System page's container cleanup settings
// are kept. The daemon's sweeper reads the same store before every sweep.
func WithCleanupSettings(s sweeper.SettingsStore) HandlerOption {
	return func(h *Handler) { h.cleanup = s }
}

// cleanupFormValues are the form's fields as typed.
type cleanupFormValues struct{ KeepDays, DiskPercent, FullDiskHours, Error string }

// cleanupView is the "Container cleanup" section.
type cleanupView struct {
	Available bool
	cleanupFormValues
}

func (h *Handler) cleanupView(ctx context.Context, typed *cleanupFormValues) cleanupView {
	if h.cleanup == nil {
		return cleanupView{}
	}
	set, err := sweeper.Load(ctx, h.cleanup)
	v := cleanupView{Available: true, cleanupFormValues: cleanupFormValues{
		KeepDays: strconv.Itoa(set.KeepFailedDays), DiskPercent: strconv.Itoa(set.DiskThresholdPercent), FullDiskHours: strconv.Itoa(set.FullDiskAgeHours)}}
	if err != nil {
		log.Printf("web: system page: %v", err)
		v.Error = "Could not read the cleanup settings: " + err.Error() + ". The defaults are shown; reload the page to try again."
	}
	if typed != nil {
		v.cleanupFormValues = *typed // what was typed, and why it was refused
	}
	return v
}

// handleSystemCleanup saves the cleanup settings from the System page's form
// and redirects back to it; invalid values show the page again with the
// reason and what was typed. Nothing is saved unless all three are valid.
func (h *Handler) handleSystemCleanup(w http.ResponseWriter, r *http.Request) {
	if h.cleanup == nil {
		http.Error(w, "Cleanup settings are not available here.", http.StatusNotImplemented)
		return
	}
	typed := cleanupFormValues{
		KeepDays:      strings.TrimSpace(r.FormValue("keep_days")),
		DiskPercent:   strings.TrimSpace(r.FormValue("disk_percent")),
		FullDiskHours: strings.TrimSpace(r.FormValue("full_disk_hours")),
	}
	var set sweeper.Settings
	var err error
	for _, f := range []struct {
		dst  *int
		raw  string
		name string
	}{{&set.KeepFailedDays, typed.KeepDays, "days to keep failed containers"}, {&set.DiskThresholdPercent, typed.DiskPercent, "disk fullness threshold"}, {&set.FullDiskAgeHours, typed.FullDiskHours, "full-disk container age"}} {
		if *f.dst, err = strconv.Atoi(f.raw); err != nil {
			h.cleanupFailed(w, r, http.StatusBadRequest, typed, fmt.Sprintf("The %s must be a whole number. Correct it and save again.", f.name))
			return
		}
	}
	if err := set.Validate(); err != nil {
		h.cleanupFailed(w, r, http.StatusBadRequest, typed, "Nothing was saved: "+err.Error()+".")
		return
	}
	if err := sweeper.Save(r.Context(), h.cleanup, set); err != nil {
		log.Printf("web: system page: %v", err)
		h.cleanupFailed(w, r, http.StatusInternalServerError, typed, "Could not save the cleanup settings: "+err.Error()+". Try again.")
		return
	}
	http.Redirect(w, r, "/system#cleanup", http.StatusSeeOther)
}

// cleanupFailed renders the System page with the form as typed and the reason.
func (h *Handler) cleanupFailed(w http.ResponseWriter, r *http.Request, status int, typed cleanupFormValues, msg string) {
	typed.Error = msg
	h.renderSystemWith(w, r, status, "", &typed)
}
