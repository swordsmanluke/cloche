// Package netinfo is what the daemon records about a run's network sidecar and
// what the web UI and `cloche network show` read back: one struct, one
// rendering of the data, so the two never differ.
package netinfo

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/swordsmanluke/cloche/internal/adapters/egress"
	"github.com/swordsmanluke/cloche/internal/disclosure"
)

// Customisation is something attached to the sidecar beyond its defaults.
type Customisation struct {
	Kind   string `json:"kind"`   // "ca"
	Detail string `json:"detail"` // e.g. the mounted path and mode
	Source string `json:"source"` // the config file it came from
}

// Sidecar is the daemon's record of one run's sidecar, written when it starts.
type Sidecar struct {
	Run            string            `json:"run"`
	Attempt        string            `json:"attempt,omitempty"`
	Marker         string            `json:"marker"` // the plain marker shown by status and the web pages
	Container      string            `json:"container"`
	Network        string            `json:"network"`
	ImageTag       string            `json:"image_tag"`
	ImageID        string            `json:"image_id"`
	Args           []string          `json:"args"`
	Checksums      map[string]string `json:"checksums"`
	Check          string            `json:"check"` // "ok": inputs and image matched the compiled-in checksums
	Customisations []Customisation   `json:"customisations,omitempty"`
	Disclosures    []disclosure.Item `json:"disclosures"`
	Started        time.Time         `json:"started"`
}

// Info is everything shown about a run's network.
type Info struct {
	Run       string
	Sidecar   *Sidecar
	Decisions []egress.Decision
	Log       []string // the sidecar's own lines that are not decisions
}

// Dir is where the record of run runID lives under projectDir.
func Dir(projectDir, runID string) string {
	return filepath.Join(projectDir, ".cloche", "logs", "network", runID)
}

const (
	sidecarFile   = "sidecar.json"
	decisionsFile = "decisions.jsonl"
	logFile       = "sidecar.log"
)

// SaveSidecar writes the sidecar record of a run.
func SaveSidecar(projectDir, runID string, s *Sidecar) error {
	dir := Dir(projectDir, runID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, sidecarFile), data, 0o644)
}

// AppendDecision adds a decision to the run's record.
func AppendDecision(projectDir, runID string, d egress.Decision) error {
	return appendTo(filepath.Join(Dir(projectDir, runID), decisionsFile), mustJSON(d))
}

// AppendLog adds one of the sidecar's own lines to the run's record.
func AppendLog(projectDir, runID, line string) error {
	return appendTo(filepath.Join(Dir(projectDir, runID), logFile), line)
}

func mustJSON(v any) string { b, _ := json.Marshal(v); return string(b) }

func appendTo(path, line string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.WriteString(line + "\n")
	return err
}

// Load reads a run's record. It returns nil when the run had no sidecar.
func Load(projectDir, runID string) (*Info, error) {
	dir := Dir(projectDir, runID)
	data, err := os.ReadFile(filepath.Join(dir, sidecarFile))
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	info := &Info{Run: runID, Sidecar: &Sidecar{}}
	if err := json.Unmarshal(data, info.Sidecar); err != nil {
		return nil, fmt.Errorf("%s: %w", filepath.Join(dir, sidecarFile), err)
	}
	if f, err := os.Open(filepath.Join(dir, decisionsFile)); err == nil {
		_ = egress.Relay(f, func(d egress.Decision) { info.Decisions = append(info.Decisions, d) }, nil)
		f.Close()
	}
	if data, err := os.ReadFile(filepath.Join(dir, logFile)); err == nil {
		for _, l := range strings.Split(strings.TrimSpace(string(data)), "\n") {
			if l != "" {
				info.Log = append(info.Log, l)
			}
		}
	}
	return info, nil
}

// Find loads the record of id, which is a run id or an attempt id. Nil when
// that run or attempt had no sidecar. When an attempt had several sidecars (one
// per container run) the latest one is returned.
func Find(projectDir, id string) (*Info, error) {
	if id == "" {
		return nil, nil
	}
	if info, err := Load(projectDir, id); err != nil || info != nil {
		return info, err
	}
	entries, err := os.ReadDir(filepath.Join(projectDir, ".cloche", "logs", "network"))
	if err != nil {
		return nil, nil
	}
	var best *Info
	for _, e := range entries {
		info, err := Load(projectDir, e.Name())
		if err != nil || info == nil || info.Sidecar.Attempt != id {
			continue
		}
		if best == nil || info.Sidecar.Started.After(best.Sidecar.Started) {
			best = info
		}
	}
	return best, nil
}

// NoSidecarLine is the one line shown for a run without a sidecar.
const NoSidecarLine = "No network sidecar: this run has no network_allow and its project does not record domains, so nothing was set up."

// DomainRow is one destination in the summary.
type DomainRow struct {
	Host      string
	Port      string
	Requested int
	Allowed   int
	Refused   int
	First     time.Time
	Last      time.Time
}

// Totals are the counts over all rows.
type Totals struct{ Requested, Allowed, Refused, Domains int }

// Summarize groups decisions by host and port, ordered by host then port.
func Summarize(ds []egress.Decision) ([]DomainRow, Totals) {
	idx := map[string]*DomainRow{}
	var t Totals
	for _, d := range ds {
		k := d.Host + ":" + d.Port
		r := idx[k]
		if r == nil {
			r = &DomainRow{Host: d.Host, Port: d.Port, First: d.Time, Last: d.Time}
			idx[k] = r
			t.Domains++
		}
		r.Requested++
		t.Requested++
		if d.Decision == egress.DecisionAllowed {
			r.Allowed++
			t.Allowed++
		} else {
			r.Refused++
			t.Refused++
		}
		if d.Time.Before(r.First) {
			r.First = d.Time
		}
		if d.Time.After(r.Last) {
			r.Last = d.Time
		}
	}
	rows := make([]DomainRow, 0, len(idx))
	for _, r := range idx {
		rows = append(rows, *r)
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].Host != rows[j].Host {
			return rows[i].Host < rows[j].Host
		}
		return rows[i].Port < rows[j].Port
	})
	return rows, t
}

// Text renders info for the terminal: the same sections as the web panel.
func (i *Info) Text() string {
	if i == nil || i.Sidecar == nil {
		return NoSidecarLine + "\n"
	}
	s := i.Sidecar
	var b strings.Builder
	rows, tot := Summarize(i.Decisions)
	fmt.Fprintf(&b, "Network sidecar for run %s\n\n", i.Run)
	fmt.Fprintf(&b, "Domains: %d requested, %d allowed, %d blocked (%d destinations)\n", tot.Requested, tot.Allowed, tot.Refused, tot.Domains)
	for _, r := range rows {
		fmt.Fprintf(&b, "  %-40s requested %d  allowed %d  blocked %d  first %s  last %s\n",
			r.Host+":"+r.Port, r.Requested, r.Allowed, r.Refused, r.First.Format("15:04:05"), r.Last.Format("15:04:05"))
	}
	b.WriteString("\nDisclosures in force:\n")
	for _, it := range s.Disclosures {
		for _, l := range it.Lines {
			fmt.Fprintf(&b, "  - %s\n", l)
		}
	}
	fmt.Fprintf(&b, "  More: %s\n", disclosure.Anchor)
	fmt.Fprintf(&b, "\nImage: %s (%s)\nContainer: %s on network %s\nArguments: %s\n", s.ImageTag, s.ImageID, s.Container, s.Network, strings.Join(s.Args, " "))
	fmt.Fprintf(&b, "Checksum check: %s\n", s.Check)
	paths := make([]string, 0, len(s.Checksums))
	for p := range s.Checksums {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	for _, p := range paths {
		fmt.Fprintf(&b, "  %s  %s\n", s.Checksums[p], p)
	}
	b.WriteString("\nCustomisations:\n")
	if len(s.Customisations) == 0 {
		b.WriteString("  none\n")
	}
	for _, c := range s.Customisations {
		fmt.Fprintf(&b, "  %s: %s (from %s)\n", c.Kind, c.Detail, c.Source)
	}
	b.WriteString("\nSidecar log:\n")
	if len(i.Log) == 0 && len(i.Decisions) == 0 {
		b.WriteString("  (empty)\n")
	}
	for _, l := range i.Log {
		fmt.Fprintf(&b, "  %s\n", l)
	}
	for _, d := range i.Decisions {
		fmt.Fprintf(&b, "  %s %s %s:%s\n", d.Time.Format("15:04:05"), d.Decision, d.Host, d.Port)
	}
	return b.String()
}

// ProjectSummary is the project page's view of the sidecars its runs had.
type ProjectSummary struct {
	Runs           int // runs that had a sidecar
	Totals         Totals
	Marker         string
	Disclosures    []disclosure.Item // those of the latest sidecar
	Customisations []Customisation   // those of the latest sidecar
}

// Summarise reads every sidecar record under projectDir. Present reports
// whether any run ever had one.
func Summarise(projectDir string) (s ProjectSummary, present bool) {
	entries, err := os.ReadDir(filepath.Join(projectDir, ".cloche", "logs", "network"))
	if err != nil {
		return s, false
	}
	var latest *Sidecar
	var all []egress.Decision
	for _, e := range entries {
		info, err := Load(projectDir, e.Name())
		if err != nil || info == nil {
			continue
		}
		s.Runs++
		all = append(all, info.Decisions...)
		if latest == nil || info.Sidecar.Started.After(latest.Started) {
			latest = info.Sidecar
		}
	}
	if latest == nil {
		return s, false
	}
	_, s.Totals = Summarize(all)
	s.Marker, s.Disclosures, s.Customisations = latest.Marker, latest.Disclosures, latest.Customisations
	return s, true
}
