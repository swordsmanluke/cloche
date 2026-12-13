package web

import (
	"context"
	"time"
)

// taskPageData is the view model of templates/task.html (the Task page).
type taskPageData struct {
	Title         string // page <title>; also picks the (absent) nav item
	HeaderPickers bool   // read by templates/header.html; always false here
	Project       string
	TaskID        string
	TaskTitle     string
	BannerPill    string
	BannerCls     string
	BannerText    string
	Facts         []taskFact
	Description   []string // paragraphs of tracker text
	Attempts      []taskAttemptRow
	LogsURL       string // Logs tab of the latest attempt; empty when there is none
	CompareURL    string // the console's compare view; empty disables the link
	CompareNote   string // why Compare attempts is disabled
	AttemptsEmpty string
	RelatedEmpty  string
	HistoryEmpty  string
	DescEmpty     bool
	NotFound      bool
	Related       []taskRelatedGroup
	History       []taskHistoryEvent
	Actions       []taskAction
	TrackerURL    string
	StatusURL     string
	ProjectStatus string
}

type taskFact struct {
	Label string
	Value string
	Mono  bool
	Href  string // optional link text target (tracker)
	Link  string // link label when Href is set
}

type taskAttemptRow struct {
	Num      int
	RunID    string
	RunURL   string // /{project}/tasks/{task}/runs/{runId} (CLOCHE-Q323)
	Started  string
	Pill     string
	PillCls  string
	Note     string
	Duration string
	Tokens   string
}

type taskRelatedGroup struct {
	Name  string // Parent / Blocks / Same parent
	Tasks []taskRelated
}

type taskRelated struct {
	ID      string
	Title   string
	URL     string
	Pill    string
	PillCls string
}

type taskHistoryEvent struct {
	At   time.Time // sort key; not rendered
	Time string
	Text string
	Bad  bool
}

// taskAction is a button in the page header. Note, when set, renders the
// button disabled with that reason. Key names the daemon call the button
// makes (run-once, release, close); Confirm, when set, is asked before it.
type taskAction struct {
	Label    string
	Key      string
	Confirm  string
	Workflow string // default workflow for run-once
	Note     string
	StopURL  string // when set, the button POSTs here (the run stop endpoint the Tasks table Cancel uses)
}

// taskHistorySource supplies the claim events (claimed, released, closed) of
// a task.
type taskHistorySource interface {
	ClaimEvents(ctx context.Context, projectDir, taskID string) []taskHistoryEvent
}
