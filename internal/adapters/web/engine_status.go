package web

import (
	"context"
	"fmt"
	"strings"
)

// EngineStatus is the view-model of the Status page's engine strip
// (docs/design/web-redesign.md, Status page item 1).
type EngineStatus struct {
	Warnings       int
	LoopsRunning   int
	LoopsTotal     int
	SlotsBusy      int
	SlotsTotal     int
	Queued         int
	BurnPerHour    []int // sparkline samples, tokens an hour, oldest first
	BurnNow        int   // tokens an hour now
	TodayPassed    int
	TodayFailed    int
	Today          []bool // one entry per finished run today; true = passed
	DiskPercent    int    // DiskUnknown when the host cannot report it
	DiskAlertAbove int    // Disk is warn when DiskPercent is above this
	CPUPercent     int
	MemPercent     int
	Version        string
	Projects       []string // names for the Project picker
}

// maxTodayBars caps the Today widget's run history bars. The strip's CSS also
// clips the bars to the room the widget has, so a narrow screen shows fewer.
const maxTodayBars = 60

// DiskUnknown is the DiskPercent of a host that cannot measure disk usage.
const DiskUnknown = -1

// EngineStatusSource supplies the engine strip's data. project is the Project
// picker's value, "" for all projects.
type EngineStatusSource interface {
	EngineStatus(ctx context.Context, project string) EngineStatus
}

// WithEngineStatusSource sets where the Status page's engine strip gets its data.
func WithEngineStatusSource(s EngineStatusSource) HandlerOption {
	return func(h *Handler) { h.engineStatus = s }
}

// stripWidget is one link in the strip, ready for the template.
type stripWidget struct {
	Key   string // data-widget value
	Href  string
	Label string // aria-label: the whole fact
	Text  string
	Warn  bool
	// Graphics for the widget; each is drawn with role=img.
	Dots   []bool     // Loops: filled = running
	Bars   []stripBar // Slots, Today
	Spark  string     // Burn: SVG polyline points in a 48x14 box
	Meter  int        // Disk, CPU, Mem: percent filled; -1 when none
	HasGfx bool
}

type stripBar struct {
	On   bool // Slots: busy. Today: passed.
	Fail bool // Today only
}

type stripView struct {
	Widgets []stripWidget
}

func plural(n int, one, many string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, one)
	}
	return fmt.Sprintf("%d %s", n, many)
}

func formatK(n int) string {
	if n < 1000 {
		return fmt.Sprintf("%d", n)
	}
	return fmt.Sprintf("%.1fk", float64(n)/1000)
}

func sparkPoints(v []int) string {
	if len(v) == 0 {
		return ""
	}
	max := 1
	for _, x := range v {
		if x > max {
			max = x
		}
	}
	var pts []string
	for i, x := range v {
		px := 0.0
		if len(v) > 1 {
			px = 48 * float64(i) / float64(len(v)-1)
		}
		py := 13 - 12*float64(x)/float64(max)
		pts = append(pts, fmt.Sprintf("%.1f,%.1f", px, py))
	}
	return strings.Join(pts, " ")
}

func clampPct(p int) int {
	if p < 0 {
		return 0
	}
	if p > 100 {
		return 100
	}
	return p
}

func meterWidget(key, name string, pct int, warn bool, label string) stripWidget {
	pct = clampPct(pct)
	return stripWidget{Key: key, Href: "/system#host", Label: label, Text: fmt.Sprintf("%s %d%%", name, pct),
		Warn: warn, Meter: pct, HasGfx: true}
}

// buildStrip turns the engine status into the strip's widgets, in display order.
func buildStrip(s EngineStatus) stripView {
	var ws []stripWidget

	warnLabel := "No engine warnings"
	if s.Warnings > 0 {
		warnLabel = plural(s.Warnings, "engine warning", "engine warnings")
	}
	ws = append(ws, stripWidget{Key: "warnings", Href: "/system", Label: warnLabel,
		Text: plural(s.Warnings, "warning", "warnings"), Warn: s.Warnings > 0})

	loops := stripWidget{Key: "loops", Href: "/system", HasGfx: true,
		Label: fmt.Sprintf("%d of %d loops running", s.LoopsRunning, s.LoopsTotal),
		Text:  fmt.Sprintf("%d/%d", s.LoopsRunning, s.LoopsTotal)}
	for i := 0; i < s.LoopsTotal; i++ {
		loops.Dots = append(loops.Dots, i < s.LoopsRunning)
	}
	ws = append(ws, loops)

	slotsLabel := fmt.Sprintf("%d of %d slots busy", s.SlotsBusy, s.SlotsTotal)
	slotsText := fmt.Sprintf("%d/%d", s.SlotsBusy, s.SlotsTotal)
	if s.Queued > 0 {
		slotsLabel += fmt.Sprintf(", %d queued", s.Queued)
		slotsText += fmt.Sprintf(" +%d queued", s.Queued)
	}
	slots := stripWidget{Key: "slots", Href: "/#running", Label: slotsLabel, Text: slotsText, HasGfx: true}
	for i := 0; i < s.SlotsTotal; i++ {
		slots.Bars = append(slots.Bars, stripBar{On: i < s.SlotsBusy})
	}
	ws = append(ws, slots)

	ws = append(ws, stripWidget{Key: "burn", Href: "/trends",
		Label: fmt.Sprintf("Token burn %s tokens an hour", formatK(s.BurnNow)),
		Text:  formatK(s.BurnNow) + "/h", Spark: sparkPoints(s.BurnPerHour), HasGfx: true})

	finished := s.TodayPassed + s.TodayFailed
	today := stripWidget{Key: "today", Href: "/trends", HasGfx: true,
		Label: fmt.Sprintf("%d of %d runs passed", s.TodayPassed, finished),
		Text:  fmt.Sprintf("%d/%d", s.TodayPassed, finished)}
	// Only the most recent runs get a bar (Today is oldest first); the label and
	// text above still count every run.
	recent := s.Today
	if len(recent) > maxTodayBars {
		recent = recent[len(recent)-maxTodayBars:]
	}
	for _, ok := range recent {
		today.Bars = append(today.Bars, stripBar{On: ok, Fail: !ok})
	}
	ws = append(ws, today)

	if s.DiskPercent == DiskUnknown {
		ws = append(ws, stripWidget{Key: "disk", Href: "/system#host", Label: "Disk usage unknown", Text: "Disk unknown", Meter: 0, HasGfx: true})
	} else {
		diskWarn := s.DiskPercent > s.DiskAlertAbove
		diskLabel := fmt.Sprintf("Disk %d%% used", s.DiskPercent)
		if diskWarn {
			diskLabel += ", above the alert threshold"
		}
		ws = append(ws, meterWidget("disk", "Disk", s.DiskPercent, diskWarn, diskLabel))
	}
	ws = append(ws, meterWidget("cpu", "CPU", s.CPUPercent, false, fmt.Sprintf("CPU %d%% used", s.CPUPercent)))
	ws = append(ws, meterWidget("mem", "Mem", s.MemPercent, false, fmt.Sprintf("Memory %d%% used", s.MemPercent)))

	ws = append(ws, stripWidget{Key: "version", Href: "/system", Label: "Daemon version " + s.Version, Text: s.Version})
	return stripView{Widgets: ws}
}
