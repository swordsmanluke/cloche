package module

import (
	"fmt"
	"path/filepath"

	"github.com/swordsmanluke/cloche/internal/domain"
)

const (
	// MailModule is the name of the module that implements the qa interface
	// over mail.
	MailModule = "mail"
	// QAMailboxEnv is the env value that names the Q&A mailbox of a
	// `bind qa = mail`; a step's `with` may override it. The scripts of the
	// module read the same name.
	QAMailboxEnv = "QA_MAILBOX"
)

// MailboxLookup reports a mailbox by name: its kind ("general" or "qa") and
// whether it exists. An error means the answer is unknown. A nil lookup means
// mailboxes cannot be checked (no daemon).
type MailboxLookup func(name string) (kind string, exists bool, err error)

// CheckWithMailboxes is Check plus the Q&A mailbox of every `bind qa = mail`:
// it must be named, exist and be a qa mailbox. Without a lookup the existence
// check is skipped, with a warning.
func CheckWithMailboxes(projectDir string, project map[string]*domain.Workflow, builtin func(string) (*domain.Workflow, bool), lookup MailboxLookup) *Report {
	rep := Check(projectDir, project, builtin)
	if reg, err := Load(projectDir); err == nil {
		checkQAMailboxes(reg, project, lookup, rep)
		rep.sorted()
	}
	return rep
}

func checkQAMailboxes(reg *Registry, project map[string]*domain.Workflow, lookup MailboxLookup, rep *Report) {
	if reg.Modules[MailModule] == nil {
		return
	}
	block := map[string]string{}
	for _, b := range reg.Blocks {
		if b.Name == MailModule {
			block = b.Env
		}
	}
	checked := map[string]bool{} // mailbox names already looked up
	skipped := false
	checkName := func(where, name string) {
		if lookup == nil {
			skipped = true
			return
		}
		kind, exists, err := lookup(name)
		switch {
		case err != nil:
			rep.warnf("%s: cannot check mailbox %q: %v", where, name, err)
		case !exists:
			rep.errorf("%s: mailbox %q does not exist: create it with `cloche mail create %s --type qa`, or name another qa mailbox in env.%s", where, name, name, QAMailboxEnv)
		case kind != string(domain.MailboxQA):
			rep.errorf("%s: mailbox %q is a %s mailbox, not a qa mailbox: create a qa mailbox with `cloche mail create <name> --type qa` and name it in env.%s", where, name, kind, QAMailboxEnv)
		}
	}
	bound := false
	checkBind := func(where string, b domain.Bind) {
		if b.Target != MailModule {
			return
		}
		bound = true
		name := b.Env[QAMailboxEnv]
		if name == "" {
			name = block[QAMailboxEnv]
		}
		where = fmt.Sprintf("%s: bind %s = %s", where, b.Slot, b.Target)
		if name == "" {
			rep.errorf("%s: no qa mailbox is named, so ask cannot post: use `bind %s = %s { env.%s = \"<mailbox>\" }`", where, b.Slot, b.Target, QAMailboxEnv)
			return
		}
		if !checked[name] {
			checked[name] = true
			checkName(where, name)
		}
	}
	for _, b := range reg.Root {
		checkBind(ProjectFile, b)
	}
	for _, path := range sortedKeys(reg.FileBinds) {
		for _, b := range reg.FileBinds[path] {
			checkBind(filepath.Base(path), b)
		}
	}
	for _, name := range sortedKeys(project) {
		wf := project[name]
		for _, b := range wf.Binds {
			checkBind(fmt.Sprintf("workflow %q", name), b)
		}
		for _, sn := range sortedKeys(wf.Steps) {
			for _, b := range wf.Steps[sn].Binds {
				checkBind(fmt.Sprintf("workflow %q step %q", name, sn), b)
			}
		}
	}
	if !bound {
		return
	}
	// A step's `with` may name another mailbox for its call.
	for _, name := range sortedKeys(project) {
		wf := project[name]
		for _, sn := range sortedKeys(wf.Steps) {
			for _, w := range wf.Steps[sn].With {
				if w.Env && w.Key == QAMailboxEnv && w.Source == domain.WithLiteral && !checked[w.Value] {
					checked[w.Value] = true
					checkName(fmt.Sprintf("workflow %q step %q: with env.%s", name, sn, QAMailboxEnv), w.Value)
				}
			}
		}
	}
	if skipped {
		rep.warnf("the qa mailbox cannot be checked: the daemon is not reachable")
	}
}
