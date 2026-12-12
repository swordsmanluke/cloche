package features_test

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"

	"github.com/cucumber/godog"

	"github.com/swordsmanluke/cloche/internal/adapters/docker/fakedocker"
)

func init() { registerScenarios(initNetworkAllowDocsScenarios) }

type networkAllowWorld struct {
	text    string // the doc text under review
	dir     string
	output  string
	exitErr error
}

func (w *networkAllowWorld) cleanup() {
	if w.dir != "" {
		os.RemoveAll(w.dir)
	}
	*w = networkAllowWorld{}
}

func naDoc(name string) (string, error) {
	_, thisFile, _, _ := runtime.Caller(0)
	b, err := os.ReadFile(filepath.Join(filepath.Dir(filepath.Dir(thisFile)), "docs", name))
	return string(b), err
}

// section returns the text from the line containing start up to the next heading.
func naSection(text, start string) (string, error) {
	i := strings.Index(text, start)
	if i < 0 {
		return "", fmt.Errorf("%q not found", start)
	}
	rest := text[i:]
	if j := strings.Index(rest[len(start):], "\n#"); j >= 0 {
		rest = rest[:len(start)+j]
	}
	return rest, nil
}

// naUnenforcedClaims returns each paragraph (blank-line separated) of text that
// says network_allow is not enforced.
func naUnenforcedClaims(text string) []string {
	claim := regexp.MustCompile(`(?is)network_allow.{0,200}?(not (yet )?enforced|no effect|documentation only)|(not (yet )?enforced|documentation only).{0,100}?network_allow`)
	var out []string
	for _, p := range regexp.MustCompile(`\n\s*\n`).Split(text, -1) {
		if claim.MatchString(p) {
			out = append(out, p)
		}
	}
	return out
}

// claimsQualified requires every unenforced network_allow claim in w.text to
// contain q, ignoring backticks and markdown line continuations.
func (w *networkAllowWorld) claimsQualified(q string) error {
	claims := naUnenforcedClaims(w.text)
	if len(claims) == 0 {
		return fmt.Errorf("no unenforced network_allow claim found")
	}
	flatten := strings.NewReplacer("`", "", "\n> ", " ", "\n  ", " ")
	for _, c := range claims {
		if !strings.Contains(strings.ToLower(flatten.Replace(c)), q) {
			return fmt.Errorf("claim lacks %q:\n%s", q, c)
		}
	}
	return nil
}

func (w *networkAllowWorld) writeWorkflow(body string) error {
	dir, err := os.MkdirTemp("", "na-docs-")
	if err != nil {
		return err
	}
	w.dir = dir
	if err := os.MkdirAll(filepath.Join(w.dir, ".cloche"), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(w.dir, ".cloche", "config.toml"), []byte("active = true\n"), 0o644); err != nil {
		return err
	}
	wf := "workflow develop {\n  container {\n" + body + "  }\n" + removalStep + "}\n"
	return os.WriteFile(filepath.Join(w.dir, ".cloche", "develop.cloche"), []byte(wf), 0o644)
}

func (w *networkAllowWorld) validate() error {
	bin, err := questionsBinary()
	if err != nil {
		return err
	}
	fake, err := fakedocker.Install(w.dir)
	if err != nil {
		return err
	}
	cmd := exec.Command(bin, "validate")
	cmd.Dir = w.dir
	cmd.Env = append(os.Environ(), "HOME="+w.dir, "CLOCHE_ADDR=127.0.0.1:1",
		"PATH="+fake.BinDir()+string(os.PathListSeparator)+os.Getenv("PATH"))
	out, err := cmd.CombinedOutput()
	w.output, w.exitErr = string(out), err
	return nil
}

func initNetworkAllowDocsScenarios(ctx *godog.ScenarioContext) {
	w := &networkAllowWorld{}
	ctx.After(func(c context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		w.cleanup()
		return c, nil
	})

	ctx.Step(`^the project documentation$`, func() error { return nil })
	ctx.Step(`^I read the network_allow and memory notes in docs/workflows\.md$`, func() (err error) {
		w.text, err = naDoc("workflows.md")
		return
	})
	ctx.Step(`^the unenforced claim for network_allow is qualified with "([^"]*)"$`, func(q string) error {
		return w.claimsQualified(q)
	})
	ctx.Step(`^the memory note still says memory has no effect$`, func() error {
		re := regexp.MustCompile(`(?s)` + "`memory`" + `.{0,120}no effect`)
		if !re.MatchString(strings.ReplaceAll(w.text, "\n> ", " ")) {
			return fmt.Errorf("memory note missing")
		}
		return nil
	})
	ctx.Step(`^I read the network_allow statements in docs/SAFETY\.md$`, func() (err error) {
		w.text, err = naDoc("SAFETY.md")
		return
	})
	ctx.Step(`^each statement that network_allow is not enforced is qualified with "([^"]*)"$`, func(q string) error {
		return w.claimsQualified(q)
	})
	ctx.Step(`^I read the Docker Network Isolation section of docs/SAFETY\.md$`, func() error {
		t, err := naDoc("SAFETY.md")
		if err != nil {
			return err
		}
		w.text, err = naSection(t, "### Docker Network Isolation")
		return err
	})
	ctx.Step(`^it names locked = true as the in-cloche mechanism for enforcing network_allow$`, func() error {
		if !strings.Contains(w.text, "locked = true") || !strings.Contains(w.text, "enforces `network_allow`") {
			return fmt.Errorf("section does not point at locked = true:\n%s", w.text)
		}
		return nil
	})

	ctx.Step(`^a workflow with container locked = true and network_allow = \["example\.com"\]$`, func() error {
		return w.writeWorkflow("    locked = true\n    network_allow = [\"example.com\"]\n")
	})
	ctx.Step(`^a workflow with container locked = (true|false)$`, func(v string) error {
		return w.writeWorkflow("    locked = " + v + "\n")
	})
	ctx.Step(`^a workflow with container locked = "([^"]*)"$`, func(v string) error {
		return w.writeWorkflow("    locked = \"" + v + "\"\n")
	})
	ctx.Step(`^a workflow with container locked = true and network_allow = \["\*"\]$`, func() error {
		return w.writeWorkflow("    locked = true\n    network_allow = [\"*\"]\n")
	})
	ctx.Step(`^a workflow with container network_allow = \["example\.com", "api\.example\.org"\]$`, func() error {
		return w.writeWorkflow("    network_allow = [\"example.com\", \"api.example.org\"]\n")
	})
	ctx.Step(`^I run "cloche validate"$`, w.validate)
	ctx.Step(`^validation succeeds without warnings about network_allow$`, func() error {
		if w.exitErr != nil || strings.Contains(w.output, "network_allow") {
			return fmt.Errorf("want clean success, got %v:\n%s", w.exitErr, w.output)
		}
		return nil
	})
	ctx.Step(`^the network_allow validation succeeds$`, func() error {
		if w.exitErr != nil {
			return fmt.Errorf("validate failed: %v\n%s", w.exitErr, w.output)
		}
		return nil
	})
	ctx.Step(`^the network_allow validation fails$`, func() error {
		if w.exitErr == nil {
			return fmt.Errorf("validate succeeded:\n%s", w.output)
		}
		return nil
	})
	ctx.Step(`^the error mentions "([^"]*)" and that it must be true or false$`, func(k string) error {
		if !strings.Contains(w.output, k) || !strings.Contains(w.output, "must be true or false") {
			return fmt.Errorf("unexpected output:\n%s", w.output)
		}
		return nil
	})
	ctx.Step(`^a warning says the "\*" entry in network_allow is ignored$`, func() error {
		if !strings.Contains(w.output, "network_allow") || !strings.Contains(w.output, "ignored") {
			return fmt.Errorf("no wildcard warning:\n%s", w.output)
		}
		return nil
	})
	ctx.Step(`^no warning mentions a wildcard$`, func() error {
		if strings.Contains(w.output, `"*"`) || strings.Contains(strings.ToLower(w.output), "wildcard") {
			return fmt.Errorf("unexpected wildcard warning:\n%s", w.output)
		}
		return nil
	})
}
