package module

import (
	"errors"
	"fmt"
	"strings"

	"github.com/swordsmanluke/cloche/internal/domain"
)

// CheckDRAAsk returns the errors of the rule for projects with DRAs (design
// §6): a bare "ask" must resolve at the project root, through a bind in
// project.cloche or a project workflow (a module that is merely loaded does not
// count), must need no kv: beyond questions_file, and must write answers_path,
// which the wake-up prompts rely on. dras holds the DRA names; with none, the
// project is unaffected.
func CheckDRAAsk(projectDir string, project map[string]*domain.Workflow, dras []string) []string {
	if len(dras) == 0 {
		return nil
	}
	reg, err := Load(projectDir)
	if err != nil {
		return nil // Check reports it
	}
	rs := &Resolver{Registry: reg, Project: project}
	res, err := rs.ResolveSlot(nil, "ask")
	if err != nil {
		// A failing bind is reported by Check; a missing ask is ours.
		if !errors.Is(err, ErrSlotNotFound) {
			return nil
		}
		return []string{fmt.Sprintf("error: DRAs are defined (.cloche/dras/%s) but no \"ask\" workflow is: add `bind qa = <module>` to .cloche/project.cloche", dras[0])}
	}
	ask := res.Workflow
	var errs []string
	if ask.Contract == nil {
		return []string{fmt.Sprintf("error: the \"ask\" workflow (%s) declares no contract: DRAs need kv:questions_file and out:answers_path", res.Source)}
	}
	var extra []string
	for _, k := range ask.Contract.KV {
		if k != "questions_file" && !seededKeys[k] && !strings.HasPrefix(k, "cloche.") {
			extra = append(extra, k)
		}
	}
	if len(extra) > 0 {
		errs = append(errs, fmt.Sprintf("error: the \"ask\" workflow (%s) needs kv:%s, but a DRA's wake-up supplies only questions_file", res.Source, strings.Join(extra, ", kv:")))
	}
	if !contains(ask.Contract.Out, "answers_path") {
		errs = append(errs, fmt.Sprintf("error: the \"ask\" workflow (%s) does not write answers_path (declare out:answers_path): the wake-up prompts tell a DRA to read it", res.Source))
	}
	return errs
}
