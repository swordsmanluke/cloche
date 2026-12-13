package features_test

import (
	"context"
	"fmt"
	"regexp"
	"strings"

	"github.com/cucumber/godog"
	"github.com/swordsmanluke/cloche/internal/domain"
)

func init() { registerScenarios(initAttemptsStatusColumnScenarios) }

var (
	attHeadRe = regexp.MustCompile(`(?s)<div class="row (?:task-att|run-att) (?:task-att|run-att)-head"[^>]*>(.*?)</div>`)
	spanRe    = regexp.MustCompile(`(?s)<span[^>]*>(.*?)</span>`)
)

// attemptsHeadings returns the headings of the attempts table on page.
func attemptsHeadings(page string) ([]string, error) {
	m := attHeadRe.FindStringSubmatch(page)
	if m == nil {
		return nil, fmt.Errorf("page has no attempts table heading row")
	}
	var out []string
	for _, s := range spanRe.FindAllStringSubmatch(m[1], -1) {
		out = append(out, strings.TrimSpace(s[1]))
	}
	return out, nil
}

func initAttemptsStatusColumnScenarios(ctx *godog.ScenarioContext) {
	tw := &taskPageWorld{}
	rw := &runPageWorld{}
	var page string

	ctx.After(func(c context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		tw.rd.close()
		rw.close()
		*tw, *rw, page = taskPageWorld{}, runPageWorld{}, ""
		return c, nil
	})

	headingsAre := func(want string) error {
		got, err := attemptsHeadings(page)
		if err != nil {
			return err
		}
		if strings.Join(got, ", ") != want {
			return fmt.Errorf("attempts table headings are %q, want %q", strings.Join(got, ", "), want)
		}
		return nil
	}
	// cell returns the markup of the nth (0-based) cell of the first attempt row.
	cell := func(rowRe string, n int) (string, error) {
		m := regexp.MustCompile(`(?s)<div class="row ` + rowRe + `[^"]*" data-attempt="\d+"[^>]*>(.*?)\n\s*</div>`).FindStringSubmatch(page)
		if m == nil {
			return "", fmt.Errorf("no attempt row on the page")
		}
		cells, err := topSpans(m[1])
		if err != nil {
			return "", err
		}
		if n >= len(cells) {
			return "", fmt.Errorf("row has %d cells, want cell %d", len(cells), n+1)
		}
		return cells[n], nil
	}

	// Task page
	ctx.Step(`^a task with one attempt that has finished$`, func() error {
		tw.project, tw.task = "cloche", "ck-42"
		tw.spec = taskSpec{states: failed(1), failStep: "develop > test", claimed: true}
		return nil
	})
	ctx.Step(`^the user opens the Task page$`, func() error {
		if err := tw.seed(); err != nil {
			return err
		}
		if err := tw.expectOK(tw.load(tw.task)); err != nil {
			return err
		}
		page = tw.rd.page
		return nil
	})
	ctx.Step(`^the attempts table headings are Attempt,\ Run,\ Started,\ Status,\ Duration,\ Tokens$`, func() error {
		return headingsAre("Attempt, Run, Started, Status, Duration, Tokens")
	})
	ctx.Step(`^the Status cell of the attempt shows the same pill and note as the Outcome cell did$`, func() error {
		c, err := cell("task-att", 3)
		if err != nil {
			return err
		}
		if !strings.Contains(c, `<span class="pill p-bad">Failed</span>`) || !strings.Contains(c, `<span class="task-note mono">`) ||
			!strings.Contains(taskText(c), "develop > test") {
			return fmt.Errorf("Status cell lacks the Failed pill and note: %s", c)
		}
		return nil
	})

	// Run page
	ctx.Step(`^a run that belongs to an attempt with a failed step$`, func() error {
		_, err := rw.seed(domain.RunStateFailed, true)
		return err
	})
	ctx.Step(`^the user opens the Run page$`, func() error {
		if err := rw.openAttempt(len(rw.runIDs)); err != nil {
			return err
		}
		page = rw.page
		return nil
	})
	ctx.Step(`^the attempts table headings are Attempt,\ Status,\ First\ error,\ Duration,\ Tokens,\ Prompt\ used$`, func() error {
		return headingsAre("Attempt, Status, First error, Duration, Tokens, Prompt used")
	})
	ctx.Step(`^the Status cell of the attempt shows the same pill and failed step as the Stopped at cell did$`, func() error {
		c, err := cell("run-att", 1)
		if err != nil {
			return err
		}
		if !strings.Contains(c, `p-bad">Failed</span> <span class="mono">develop &gt; test</span>`) {
			return fmt.Errorf("Status cell lacks the Failed pill and failed step: %s", c)
		}
		return nil
	})

	// Docs and tests (tracked files only, via git grep)
}

// topSpans splits markup into its top-level <span>...</span> elements.
func topSpans(m string) ([]string, error) {
	var out []string
	rest := strings.TrimSpace(m)
	for rest != "" {
		if !strings.HasPrefix(rest, "<span") {
			// a link or other element: take up to its closing tag
			end := strings.Index(rest, "</a>")
			if !strings.HasPrefix(rest, "<a") || end < 0 {
				return nil, fmt.Errorf("unexpected markup in row: %.60s", rest)
			}
			out = append(out, rest[:end+4])
			rest = strings.TrimSpace(rest[end+4:])
			continue
		}
		depth, i := 0, 0
		for i < len(rest) {
			switch {
			case strings.HasPrefix(rest[i:], "<span"):
				depth++
				i += 5
			case strings.HasPrefix(rest[i:], "</span>"):
				depth--
				i += 7
				if depth == 0 {
					goto done
				}
			default:
				i++
			}
		}
		return nil, fmt.Errorf("unclosed span in row")
	done:
		out = append(out, rest[:i])
		rest = strings.TrimSpace(rest[i:])
	}
	return out, nil
}
