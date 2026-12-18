package web

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
)

// retainedShown is how many retained containers are listed before "Show N more".
const retainedShown = 4

// WithRetainedScanTimeout sets how long one retained container scan may run
// before it is given up on.
func WithRetainedScanTimeout(d time.Duration) HandlerOption {
	return func(h *Handler) { h.retainedScanTimeout = d }
}

// RetainedContainer is a container Cloche has kept after its run ended.
type RetainedContainer struct {
	ContainerID string
	Project     string // project slug, as the Projects table names it
	TaskID      string
	RunID       string
	KeptBecause string // "failed", "cancelled" or "--keep-container"
	KeptSince   time.Time
}

// RetainedContainerSource lists and deletes retained containers. Containers of
// parked runs are never listed, so they are never deleted either.
type RetainedContainerSource interface {
	RetainedContainers(ctx context.Context) ([]RetainedContainer, error)
	// DeleteRetainedContainer removes one listed container. A container that
	// is no longer listed is not an error.
	DeleteRetainedContainer(ctx context.Context, containerID string) (DeleteOutcome, error)
	// DeleteProjectContainers removes every listed container of the project.
	DeleteProjectContainers(ctx context.Context, project string) (DeleteOutcome, error)
}

// DeleteOutcome is what a delete did: containers removed, and containers it
// tried to remove and could not.
type DeleteOutcome struct {
	Removed, Failed int
}

// HostResources is the machine's state for the System page Host panel.
type HostResources struct {
	DiskUsedBytes  int64
	DiskTotalBytes int64
	DiskPercent    int // as df reports it, like the Status page's Disk
	// What Cloche's share of the disk is made of.
	RunLogsBytes  int64
	DatabaseBytes int64 // cloche.db

	CPUPercent       int
	MemoryUsedBytes  int64
	MemoryTotalBytes int64
	Load1            float64
	Load5            float64
	Load15           float64

	// Set when a reading could not be taken; the matching figures are then
	// meaningless zeros and the panel shows "unknown".
	DiskBytesUnknown bool
	MemoryUnknown    bool
	LoadUnknown      bool
}

// HostResourcesSource reads the host figures.
type HostResourcesSource interface {
	HostResources(ctx context.Context) (HostResources, error)
}

// WithRetainedContainerSource sets where the System page's retained containers
// come from.
func WithRetainedContainerSource(s RetainedContainerSource) HandlerOption {
	return func(h *Handler) { h.retained = s }
}

// WithHostResourcesSource sets where the System page's Host figures come from.
func WithHostResourcesSource(s HostResourcesSource) HandlerOption {
	return func(h *Handler) { h.hostResources = s }
}

type retainedRowView struct {
	ContainerID, Name, Project, TaskID, RunID, KeptBecause, Age string
	Hidden                                                      bool
}

type retainedProjectView struct {
	Name    string
	Confirm string
}

// retainedView is the "Retained containers" section.
type retainedView struct {
	Count     int
	Rows      []retainedRowView
	Projects  []retainedProjectView // those with containers, for "Delete all"
	More      int                   // rows behind "Show N more"
	ShowMore  bool
	ShowIdle  bool // carried through the "Show N more" form
	Error     string
	ScanError string // the latest scan failed; Rows are from the last good one
	Loading   bool   // no scan has finished yet
}

// shortContainerID names a container as `docker ps` does: a full 64-character
// id is cut to 12, anything else is kept.
func shortContainerID(id string) string {
	if len(id) == 64 {
		return id[:12]
	}
	return id
}

// sortRetained orders containers oldest first (longest kept), ties by id.
func sortRetained(list []RetainedContainer) []RetainedContainer {
	sorted := append([]RetainedContainer(nil), list...)
	sort.Slice(sorted, func(i, j int) bool {
		if !sorted[i].KeptSince.Equal(sorted[j].KeptSince) {
			return sorted[i].KeptSince.Before(sorted[j].KeptSince)
		}
		return sorted[i].ContainerID < sorted[j].ContainerID
	})
	return sorted
}

func newRetainedView(list []RetainedContainer, showMore bool, now time.Time) retainedView {
	sorted := sortRetained(list)
	v := retainedView{Count: len(sorted), More: max(len(sorted)-retainedShown, 0), ShowMore: showMore}
	count := map[string]int{}
	for i, c := range sorted {
		count[c.Project]++
		v.Rows = append(v.Rows, retainedRowView{
			ContainerID: c.ContainerID, Name: shortContainerID(c.ContainerID), Project: c.Project, TaskID: c.TaskID, RunID: c.RunID,
			KeptBecause: c.KeptBecause, Age: containerAge(c.KeptSince, now),
			Hidden: i >= retainedShown && !showMore,
		})
	}
	for name, n := range count {
		v.Projects = append(v.Projects, retainedProjectView{Name: name, Confirm: fmt.Sprintf(
			"Delete all retained containers for %s? This removes %s and cannot be undone.",
			name, plural(n, "container", "containers"))})
	}
	sort.Slice(v.Projects, func(i, j int) bool { return v.Projects[i].Name < v.Projects[j].Name })
	return v
}

// hostView is the Host panel.
type hostView struct {
	Error     string
	Disk      string
	DiskPct   int
	DiskWarn  bool
	DiskAlert int
	DiskLabel string // the meter's text alternative
	Breakdown string
	CPU       string
	Memory    string
	Load      string
}

func newHostView(r HostResources, diskAlert int) hostView {
	if diskAlert <= 0 {
		diskAlert = defaultDiskAlert
	}
	const gb = float64(1 << 30)
	memPct := 0
	if r.MemoryTotalBytes > 0 {
		memPct = int(float64(r.MemoryUsedBytes)*100/float64(r.MemoryTotalBytes) + 0.5)
	}
	v := hostView{
		Disk:    fmt.Sprintf("%.0f of %.0f GB · %d%%", float64(r.DiskUsedBytes)/gb, float64(r.DiskTotalBytes)/gb, r.DiskPercent),
		DiskPct: clampPct(r.DiskPercent), DiskWarn: r.DiskPercent > diskAlert, DiskAlert: diskAlert,
		DiskLabel: fmt.Sprintf("Disk %d%% used", r.DiskPercent),
		Breakdown: fmt.Sprintf("Run logs %s · cloche.db %s",
			formatSize(r.RunLogsBytes), formatSize(r.DatabaseBytes)),
		CPU:    fmt.Sprintf("%d%%", r.CPUPercent),
		Memory: fmt.Sprintf("%.1f of %.0f GB · %d%%", float64(r.MemoryUsedBytes)/gb, float64(r.MemoryTotalBytes)/gb, memPct),
		Load:   fmt.Sprintf("%.1f · %.1f · %.1f", r.Load1, r.Load5, r.Load15),
	}
	if r.DiskBytesUnknown {
		v.Disk = fmt.Sprintf("unknown · %d%%", r.DiskPercent)
	}
	if r.MemoryUnknown {
		v.Memory = "unknown"
	}
	if r.LoadUnknown {
		v.Load = "unknown"
	}
	if r.DiskPercent == DiskUnknown {
		v.Disk, v.DiskPct, v.DiskWarn, v.DiskLabel = "unknown", 0, false, "Disk usage unknown"
	}
	if v.DiskWarn {
		v.DiskLabel += ", above the alert threshold"
	}
	return v
}

func (h *Handler) hostSection(ctx context.Context) hostView {
	r, err := h.hostResources.HostResources(ctx)
	if err != nil {
		log.Printf("web: system page: reading host figures: %v", err)
		return hostView{Error: err.Error()}
	}
	return newHostView(r, h.engineCfg.DiskAlertPercent)
}

// formatSize renders bytes as the design does: formatBytes, but without the
// decimal from 10 up ("61 GB", "9.2 GB").
func formatSize(n int64) string {
	if n >= 1024 {
		if v, unit := scaleBytes(n); v >= 10 {
			return fmt.Sprintf("%.0f %cB", v, unit)
		}
	}
	return formatBytes(n)
}

// containerAge is the Age cell: "22m", "3h" or "18 days".
func containerAge(since, now time.Time) string {
	return strings.TrimSuffix(formatAge(since, now), " ago")
}

// handleSystemDeleteContainer deletes one retained container and replies with
// the redrawn section.
func (h *Handler) handleSystemDeleteContainer(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("container")
	out, err := h.retained.DeleteRetainedContainer(r.Context(), id)
	h.systemDelete(w, r, "container "+shortContainerID(id), out, err)
}

// handleSystemRetained serves the Retained containers section as of the latest
// background scan, for the page to swap in once the scan has finished. It
// never scans.
func (h *Handler) handleSystemRetained(w http.ResponseWriter, r *http.Request) {
	view := h.retainedSection(r.URL.Query().Get("more") == "1")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := h.pages["system"].ExecuteTemplate(w, "retained", view); err != nil {
		log.Printf("web: system page: %v", err)
	}
}

// handleSystemRetainedRefresh scans now, waits for the result and serves the
// redrawn Retained containers section.
func (h *Handler) handleSystemRetainedRefresh(w http.ResponseWriter, r *http.Request) {
	h.RescanRetained(r.Context())
	h.handleSystemRetained(w, r)
}

// handleSystemDeleteProjectContainers deletes a project's retained containers.
func (h *Handler) handleSystemDeleteProjectContainers(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	out, err := h.retained.DeleteProjectContainers(r.Context(), slug)
	h.systemDelete(w, r, "the containers of "+slug, out, err)
}

// systemDelete replies to a delete with the redrawn section (?more=1 keeps the
// whole list open): the "retained" template on success, else
// {"error": ..., "removed": n, "failed": n, "section": ...}, since a failed "Delete all" may have removed
// some containers.
func (h *Handler) systemDelete(w http.ResponseWriter, r *http.Request, target string, out DeleteOutcome, err error) {
	// A delete changed what is retained. The rescan outlives the request: if
	// the browser disconnects the scan still finishes and is stored.
	h.scanner.Refresh(r.Context())
	view := h.retainedSection(r.URL.Query().Get("more") == "1")
	var section bytes.Buffer
	if terr := h.pages["system"].ExecuteTemplate(&section, "retained", view); terr != nil {
		log.Printf("web: system page: %v", terr)
	}
	if err != nil {
		log.Printf("web: system page: deleting %s: %v", target, err)
		reply := map[string]any{"error": fmt.Sprintf(
			"Could not delete %s: %v. Check Docker with `cloche doctor`, then try again.", target, err),
			"removed": out.Removed, "failed": out.Failed}
		if view.Error == "" {
			reply["section"] = section.String()
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		json.NewEncoder(w).Encode(reply)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("X-Removed-Count", strconv.Itoa(out.Removed))
	w.Write(section.Bytes())
}
