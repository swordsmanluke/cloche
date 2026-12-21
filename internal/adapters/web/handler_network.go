package web

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/swordsmanluke/cloche/internal/disclosure"
	"github.com/swordsmanluke/cloche/internal/netinfo"
)

// NetworkSource is where the pages read a run's network sidecar record from.
// The default reads the run records under the project's .cloche/logs/network.
type NetworkSource interface {
	// Run returns the record of the run or attempt id, nil when it had no sidecar.
	Run(projectDir, id string) (*netinfo.Info, error)
	// Project summarises every sidecar the project's runs had.
	Project(projectDir string) (netinfo.ProjectSummary, bool)
}

type fileNetworkSource struct{}

func (fileNetworkSource) Run(dir, id string) (*netinfo.Info, error) { return netinfo.Find(dir, id) }
func (fileNetworkSource) Project(dir string) (netinfo.ProjectSummary, bool) {
	return netinfo.Summarise(dir)
}

// WithNetworkSource replaces where the network panel reads from (tests).
func WithNetworkSource(s NetworkSource) HandlerOption {
	return func(h *Handler) { h.network = s }
}

func (h *Handler) networkSource() NetworkSource {
	if h.network != nil {
		return h.network
	}
	return fileNetworkSource{}
}

type networkRow struct {
	Host, Port                string
	Requested, Allowed, Block int
	First, Last               string
}

type networkCustom struct{ Kind, Detail, Source string }

type networkChecksum struct{ Path, Sum string }

// networkView is the run page's network panel.
type networkView struct {
	Present     bool
	NoneLine    string
	Marker      string
	Anchor      string
	Requested   int
	Allowed     int
	Blocked     int
	Rows        []networkRow
	Log         []string
	Disclosures []string
	ImageTag    string
	ImageID     string
	Args        string
	Check       string
	Checksums   []networkChecksum
	Customs     []networkCustom
}

func clock(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format("15:04:05")
}

// buildNetworkView turns a run's record into the panel's data. A nil record
// is a run with no sidecar: the panel is the one line.
func buildNetworkView(info *netinfo.Info) networkView {
	if info == nil || info.Sidecar == nil {
		return networkView{NoneLine: netinfo.NoSidecarLine}
	}
	s := info.Sidecar
	v := networkView{Present: true, Marker: s.Marker, Anchor: disclosure.Anchor,
		ImageTag: s.ImageTag, ImageID: s.ImageID, Args: strings.Join(s.Args, " "), Check: s.Check}
	rows, tot := netinfo.Summarize(info.Decisions)
	v.Requested, v.Allowed, v.Blocked = tot.Requested, tot.Allowed, tot.Refused
	for _, r := range rows {
		v.Rows = append(v.Rows, networkRow{Host: r.Host, Port: r.Port, Requested: r.Requested,
			Allowed: r.Allowed, Block: r.Refused, First: clock(r.First), Last: clock(r.Last)})
	}
	v.Log = append(v.Log, info.Log...)
	for _, d := range info.Decisions {
		v.Log = append(v.Log, fmt.Sprintf("%s %s %s:%s", clock(d.Time), d.Decision, d.Host, d.Port))
	}
	for _, it := range s.Disclosures {
		v.Disclosures = append(v.Disclosures, it.Lines...)
	}
	paths := make([]string, 0, len(s.Checksums))
	for p := range s.Checksums {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	for _, p := range paths {
		v.Checksums = append(v.Checksums, networkChecksum{p, s.Checksums[p]})
	}
	for _, c := range s.Customisations {
		v.Customs = append(v.Customs, networkCustom{c.Kind, c.Detail, c.Source})
	}
	return v
}

// networkSummaryView is the project page's one-paragraph summary.
type networkSummaryView struct {
	Present     bool
	Marker      string
	Runs        int
	Requested   int
	Allowed     int
	Blocked     int
	Disclosures []string
	Customs     []networkCustom
	Anchor      string
}

func buildNetworkSummary(s netinfo.ProjectSummary, present bool) networkSummaryView {
	if !present {
		return networkSummaryView{}
	}
	v := networkSummaryView{Present: true, Marker: s.Marker, Runs: s.Runs, Requested: s.Totals.Requested,
		Allowed: s.Totals.Allowed, Blocked: s.Totals.Refused, Anchor: disclosure.Anchor}
	for _, it := range s.Disclosures {
		v.Disclosures = append(v.Disclosures, it.Lines...)
	}
	for _, c := range s.Customisations {
		v.Customs = append(v.Customs, networkCustom{c.Kind, c.Detail, c.Source})
	}
	return v
}
