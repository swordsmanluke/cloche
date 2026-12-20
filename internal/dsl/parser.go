package dsl

import (
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/swordsmanluke/cloche/internal/domain"
)

type Parser struct {
	lexer      *Lexer
	current    Token
	peek       Token
	location   domain.WorkflowLocation
	source     string
	allowEmpty bool
}

// ParseOption configures the parser.
type ParseOption func(*Parser)

// WithLocation sets the workflow location, enabling location-based validation.
func WithLocation(loc domain.WorkflowLocation) ParseOption {
	return func(p *Parser) {
		p.location = loc
	}
}

// WithAllowEmpty lets ParseFile accept a file with no workflows, such as a
// project.cloche that holds only root-scope binds.
func WithAllowEmpty() ParseOption {
	return func(p *Parser) {
		p.allowEmpty = true
	}
}

// WithSourceFile records the path of the file being parsed on each workflow.
func WithSourceFile(path string) ParseOption {
	return func(p *Parser) {
		p.source = path
	}
}

func Parse(input string, opts ...ParseOption) (*domain.Workflow, error) {
	p := &Parser{lexer: NewLexer(input)}
	for _, opt := range opts {
		opt(p)
	}
	p.advance() // load current
	p.advance() // load peek
	return p.parseWorkflow()
}

// ParseForHost parses a host.cloche file containing a single workflow.
func ParseForHost(input string) (*domain.Workflow, error) {
	return Parse(input, WithLocation(domain.LocationHost))
}

// ParseAllForHost parses a host.cloche file that may contain multiple workflows.
// Returns a map of workflow name to workflow definition.
func ParseAllForHost(input string) (map[string]*domain.Workflow, error) {
	p := &Parser{lexer: NewLexer(input), location: domain.LocationHost}
	p.advance() // load current
	p.advance() // load peek

	workflows := make(map[string]*domain.Workflow)
	for p.current.Type != TokenEOF {
		wf, err := p.parseWorkflow()
		if err != nil {
			return nil, err
		}
		if _, exists := workflows[wf.Name]; exists {
			return nil, fmt.Errorf("duplicate workflow name %q", wf.Name)
		}
		workflows[wf.Name] = wf
	}

	if len(workflows) == 0 {
		return nil, fmt.Errorf("no workflows found in host.cloche")
	}

	return workflows, nil
}

// ParseForContainer parses a container workflow file.
func ParseForContainer(input string) (*domain.Workflow, error) {
	return Parse(input, WithLocation(domain.LocationContainer))
}

// AgentCommandForStep parses a container workflow file and returns the
// resolved agent command for stepName (from an explicit agent_command, or
// via an `agent = <alias>` reference into an `agents { }` block). Returns ""
// if the file can't be parsed, the step doesn't exist, or no agent command
// is configured for it.
func AgentCommandForStep(data []byte, stepName string) string {
	return AgentCommandsForWorkflow(data)[stepName]
}

// AgentCommandsForWorkflow parses a container workflow file and returns the
// resolved agent command for every step (from an explicit agent_command, or
// via an `agent = <alias>` reference into an `agents { }` block). Steps with
// no agent command configured are omitted. Returns an empty map if the file
// can't be parsed.
func AgentCommandsForWorkflow(data []byte) map[string]string {
	commands := map[string]string{}
	wf, err := ParseForContainer(string(data))
	if err != nil {
		return commands
	}
	wf.ResolveAgents()
	for name, step := range wf.Steps {
		if cmd := step.Config["agent_command"]; cmd != "" {
			commands[name] = cmd
		}
	}
	return commands
}

// ParseAll parses a .cloche file that may contain multiple workflows.
// Workflows default to LocationContainer but a "host { }" block overrides
// the location to LocationHost, so any .cloche file can define host workflows.
func ParseAll(input string, opts ...ParseOption) (map[string]*domain.Workflow, error) {
	f, err := ParseFile(input, opts...)
	if err != nil {
		return nil, err
	}
	return f.Workflows, nil
}

// File is a parsed .cloche file: its workflows plus any file-level binds
// (top-level `bind` statements, which scope over every workflow in the file),
// `image` blocks and `module` blocks, in declaration order.
type File struct {
	Workflows map[string]*domain.Workflow
	Binds     []domain.Bind
	Images    []domain.Image
	Modules   []domain.ModuleBlock // only ever set for project.cloche
}

// ParseFile parses a .cloche file, returning its workflows and file-level
// binds. Like ParseAll, workflows default to LocationContainer.
func ParseFile(input string, opts ...ParseOption) (*File, error) {
	p := &Parser{lexer: NewLexer(input), location: domain.LocationContainer}
	for _, opt := range opts {
		opt(p)
	}
	p.advance() // load current
	p.advance() // load peek

	f := &File{Workflows: make(map[string]*domain.Workflow)}
	for p.current.Type != TokenEOF {
		if p.atBind() {
			binds, err := p.parseBind()
			if err != nil {
				return nil, err
			}
			f.Binds = append(f.Binds, binds...)
			continue
		}
		if p.atImage() {
			img, err := p.parseImage()
			if err != nil {
				return nil, err
			}
			f.Images = append(f.Images, img)
			continue
		}
		if p.atModuleBlock() {
			if !p.inProjectFile() {
				return nil, p.misplacedModuleBlock()
			}
			line, col := p.current.Line, p.current.Col
			block, err := p.parseModuleBlock()
			if err != nil {
				return nil, err
			}
			for _, prev := range f.Modules {
				if prev.Name == block.Name {
					return nil, fmt.Errorf("line %d col %d: more than one module block for %q", line, col, block.Name)
				}
			}
			f.Modules = append(f.Modules, block)
			continue
		}
		wf, err := p.parseWorkflow()
		if err != nil {
			return nil, err
		}
		if _, exists := f.Workflows[wf.Name]; exists {
			return nil, fmt.Errorf("duplicate workflow name %q", wf.Name)
		}
		f.Workflows[wf.Name] = wf
	}

	// A file of image blocks alone is valid: images may live in any file.
	if len(f.Workflows) == 0 && len(f.Images) == 0 && !p.allowEmpty {
		return nil, fmt.Errorf("no workflows found")
	}

	return f, nil
}

// atBind reports whether the parser is positioned at a bind statement:
// `bind slot = target`, `bind { ... }`, or either with `bind!`.
func (p *Parser) atBind() bool {
	if p.current.Type != TokenIdent || p.current.Literal != "bind" {
		return false
	}
	return p.peek.Type == TokenLBrace || p.peek.Type == TokenIdent ||
		(p.peek.Type == TokenIllegal && p.peek.Literal == "!")
}

// parseBind parses one bind statement and returns the binds it declares.
func (p *Parser) parseBind() ([]domain.Bind, error) {
	p.advance() // consume "bind"
	force := false
	if p.current.Type == TokenIllegal && p.current.Literal == "!" {
		force = true
		p.advance()
	}

	if p.current.Type != TokenLBrace {
		b, err := p.parseBindEntry(force)
		if err != nil {
			return nil, err
		}
		return []domain.Bind{b}, nil
	}

	p.advance() // consume {
	var binds []domain.Bind
	for p.current.Type != TokenRBrace && p.current.Type != TokenEOF {
		b, err := p.parseBindEntry(force)
		if err != nil {
			return nil, err
		}
		binds = append(binds, b)
	}
	if _, err := p.expect(TokenRBrace); err != nil {
		return nil, err
	}
	return binds, nil
}

// atModuleBlock reports whether the parser is positioned at `module <name>`
// (or a nameless `module {`, so the error names the missing module name).
func (p *Parser) atModuleBlock() bool {
	return p.current.Type == TokenIdent && p.current.Literal == "module" &&
		(p.peek.Type == TokenIdent || p.peek.Type == TokenLBrace)
}

// inProjectFile reports whether the source may hold module blocks: it is
// .cloche/project.cloche, or the caller named no source file.
func (p *Parser) inProjectFile() bool {
	return p.source == "" || (filepath.Base(p.source) == "project.cloche" &&
		filepath.Base(filepath.Dir(p.source)) == ".cloche")
}

func (p *Parser) misplacedModuleBlock() error {
	return fmt.Errorf("line %d col %d: a module block is only allowed at the top level of .cloche/project.cloche", p.current.Line, p.current.Col)
}

// parseModuleBlock parses `module <name> { env.X = "literal" ... }`.
func (p *Parser) parseModuleBlock() (domain.ModuleBlock, error) {
	p.advance() // consume "module"
	name, err := p.expect(TokenIdent)
	if err != nil {
		return domain.ModuleBlock{}, fmt.Errorf("expected module name: %w", err)
	}
	if p.current.Type != TokenLBrace {
		return domain.ModuleBlock{}, fmt.Errorf("line %d col %d: module %q: expected \"{\"", p.current.Line, p.current.Col, name.Literal)
	}
	var description string
	env, err := p.parseEnvSettings(fmt.Sprintf("module %q", name.Literal), &description)
	if err != nil {
		return domain.ModuleBlock{}, err
	}
	return domain.ModuleBlock{Name: name.Literal, Env: env, Description: description}, nil
}

// atImage reports whether the parser is positioned at `image <name>` (or a
// nameless `image {`, so the error names the missing image name).
func (p *Parser) atImage() bool {
	return p.current.Type == TokenIdent && p.current.Literal == "image" &&
		(p.peek.Type == TokenIdent || p.peek.Type == TokenLBrace)
}

// parseImage parses a top-level `image <name> { ... }` block. Keys are
// dockerfile, context, args.NAME (all quoted strings) and prewarm (an
// integer, which may be negative here: validate rejects it with the file and
// image named). Context defaults to "." (the project root). Name rules
// (reserved `default`, duplicates) and a missing dockerfile are left to
// `cloche validate`, which can name the file and compare across files.
func (p *Parser) parseImage() (domain.Image, error) {
	p.advance() // consume "image"
	nameTok, err := p.expect(TokenIdent)
	if err != nil {
		return domain.Image{}, fmt.Errorf("expected image name: %w", err)
	}
	img := domain.Image{Name: nameTok.Literal, Context: ".", SourceFile: p.source}
	if _, err := p.expect(TokenLBrace); err != nil {
		return domain.Image{}, fmt.Errorf("image %q: %w", img.Name, err)
	}
	seen := map[string]bool{}
	for p.current.Type != TokenRBrace && p.current.Type != TokenEOF {
		keyTok, err := p.expect(TokenIdent)
		if err != nil {
			return domain.Image{}, fmt.Errorf("image %q: expected dockerfile, context, args.NAME or prewarm: %w", img.Name, err)
		}
		key := keyTok.Literal
		if key == "args" {
			if _, err := p.expect(TokenDot); err != nil {
				return domain.Image{}, fmt.Errorf("image %q: expected \".\" after args: %w", img.Name, err)
			}
			argTok, err := p.expect(TokenIdent)
			if err != nil {
				return domain.Image{}, fmt.Errorf("image %q: expected build arg name after args.: %w", img.Name, err)
			}
			key = "args." + argTok.Literal
		}
		if seen[key] {
			return domain.Image{}, fmt.Errorf("line %d col %d: image %q sets %s more than once", keyTok.Line, keyTok.Col, img.Name, key)
		}
		seen[key] = true
		if _, err := p.expect(TokenEquals); err != nil {
			return domain.Image{}, fmt.Errorf("image %q: %w", img.Name, err)
		}

		if key == "prewarm" {
			n, err := p.parseImageInt(img.Name)
			if err != nil {
				return domain.Image{}, err
			}
			img.Prewarm = n
			continue
		}

		switch {
		case key == "dockerfile", key == "context", strings.HasPrefix(key, "args."):
		default:
			return domain.Image{}, fmt.Errorf("line %d col %d: image %q: unknown key %q (expected dockerfile, context, args.NAME or prewarm)", keyTok.Line, keyTok.Col, img.Name, key)
		}
		val, err := p.expect(TokenString)
		if err != nil {
			return domain.Image{}, fmt.Errorf("image %q: %s must be a quoted string: %w", img.Name, key, err)
		}
		switch key {
		case "dockerfile":
			img.Dockerfile = val.Literal
		case "context":
			img.Context = val.Literal
		default:
			if img.Args == nil {
				img.Args = map[string]string{}
			}
			img.Args[strings.TrimPrefix(key, "args.")] = val.Literal
		}
	}
	if _, err := p.expect(TokenRBrace); err != nil {
		return domain.Image{}, fmt.Errorf("image %q: %w", img.Name, err)
	}
	return img, nil
}

// parseImageInt parses an optionally negative integer for an image's prewarm.
func (p *Parser) parseImageInt(image string) (int, error) {
	line, col := p.current.Line, p.current.Col
	neg := false
	if p.current.Type == TokenIllegal && p.current.Literal == "-" {
		neg = true
		p.advance()
	}
	tok := p.current
	if tok.Type != TokenInt || p.peek.Type == TokenDot {
		return 0, fmt.Errorf("line %d col %d: image %q: prewarm must be a non-negative integer, got %q", line, col, image, tok.Literal)
	}
	p.advance()
	n, err := strconv.Atoi(tok.Literal)
	if err != nil {
		return 0, fmt.Errorf("line %d col %d: image %q: prewarm must be a non-negative integer: %v", line, col, image, err)
	}
	if neg {
		n = -n
	}
	return n, nil
}

// parseBindEntry parses `slot = target`, where target is `name`,
// `module::name` or the older `module:name`.
func (p *Parser) parseBindEntry(force bool) (domain.Bind, error) {
	slot, err := p.expect(TokenIdent)
	if err != nil {
		return domain.Bind{}, fmt.Errorf("expected slot name in bind: %w", err)
	}
	if _, err := p.expect(TokenEquals); err != nil {
		return domain.Bind{}, err
	}
	target, err := p.expect(TokenIdent)
	if err != nil {
		return domain.Bind{}, fmt.Errorf("expected bind target for slot %q: %w", slot.Literal, err)
	}
	t := target.Literal
	if p.current.Type == TokenColon || p.current.Type == TokenDoubleColon {
		sep := p.current.Literal
		p.advance()
		wfTok, err := p.expect(TokenIdent)
		if err != nil {
			return domain.Bind{}, fmt.Errorf("expected workflow name after %q in bind: %w", t+sep, err)
		}
		t += sep + wfTok.Literal
	}
	b := domain.Bind{Slot: slot.Literal, Target: t, Force: force}
	if p.current.Type == TokenLBrace {
		env, err := p.parseEnvSettings(fmt.Sprintf("bind %q", slot.Literal), nil)
		if err != nil {
			return domain.Bind{}, err
		}
		b.Env = env
	}
	return b, nil
}

// parseEnvSettings parses the `{ env.X = "literal" ... }` block of a bind or
// module statement, named by what in errors. Only literal string values are
// accepted.
//
// When description is non-nil, a `description = "..."` entry is also accepted
// and stored there.
func (p *Parser) parseEnvSettings(what string, description *string) (map[string]string, error) {
	p.advance() // consume {
	env := map[string]string{}
	for p.current.Type != TokenRBrace && p.current.Type != TokenEOF {
		if description != nil && p.current.Type == TokenIdent && p.current.Literal == "description" {
			if err := p.parseDescription(description); err != nil {
				return nil, err
			}
			continue
		}
		if p.current.Type != TokenIdent || p.current.Literal != "env" {
			return nil, fmt.Errorf("line %d col %d: %s settings must be env.NAME = \"value\", got %q", p.current.Line, p.current.Col, what, p.current.Literal)
		}
		p.advance() // consume "env"
		if _, err := p.expect(TokenDot); err != nil {
			return nil, fmt.Errorf("%s settings: expected \".\" after env: %w", what, err)
		}
		name, err := p.expect(TokenIdent)
		if err != nil {
			return nil, fmt.Errorf("%s settings: expected env var name: %w", what, err)
		}
		if _, err := p.expect(TokenEquals); err != nil {
			return nil, err
		}
		val, err := p.expect(TokenString)
		if err != nil {
			return nil, fmt.Errorf("%s settings: env.%s must be a quoted literal: %w", what, name.Literal, err)
		}
		env[name.Literal] = val.Literal
	}
	if _, err := p.expect(TokenRBrace); err != nil {
		return nil, err
	}
	return env, nil
}

// parseDescription parses `description = "..."` with the parser on the
// `description` key, storing the text in *dst. The value must be a quoted
// string and the field may appear only once per block (an empty first value
// counts as unset).
func (p *Parser) parseDescription(dst *string) error {
	keyTok := p.current
	if *dst != "" {
		return fmt.Errorf("line %d col %d: duplicate description field", keyTok.Line, keyTok.Col)
	}
	p.advance() // consume "description"
	if _, err := p.expect(TokenEquals); err != nil {
		return err
	}
	return p.parseDescriptionValue(dst)
}

// parseDescriptionValue parses the quoted string after `description =`.
func (p *Parser) parseDescriptionValue(dst *string) error {
	if p.current.Type != TokenString {
		return fmt.Errorf("line %d col %d: description must be a quoted string, got %q", p.current.Line, p.current.Col, p.current.Literal)
	}
	*dst = p.current.Literal
	p.advance()
	return nil
}

// parseContract parses `contract { kv: a  env: B  out: c }`.
func (p *Parser) parseContract(wf *domain.Workflow) error {
	line, col := p.current.Line, p.current.Col
	if wf.Contract != nil {
		return fmt.Errorf("line %d col %d: workflow %q has more than one contract block", line, col, wf.Name)
	}
	p.advance() // consume "contract"
	if _, err := p.expect(TokenLBrace); err != nil {
		return err
	}
	c := &domain.Contract{}
	for p.current.Type != TokenRBrace && p.current.Type != TokenEOF {
		kind, err := p.expect(TokenIdent)
		if err != nil {
			return fmt.Errorf("expected contract field (kv, env or out): %w", err)
		}
		if _, err := p.expect(TokenColon); err != nil {
			return err
		}
		name, err := p.expect(TokenIdent)
		if err != nil {
			return fmt.Errorf("expected name after %s: in contract: %w", kind.Literal, err)
		}
		switch kind.Literal {
		case "kv":
			c.KV = append(c.KV, name.Literal)
		case "env":
			c.Env = append(c.Env, name.Literal)
		case "out":
			c.Out = append(c.Out, name.Literal)
		default:
			return fmt.Errorf("line %d col %d: unknown contract field %q (expected kv, env or out)",
				kind.Line, kind.Col, kind.Literal)
		}
	}
	if _, err := p.expect(TokenRBrace); err != nil {
		return err
	}
	wf.Contract = c
	return nil
}

// parseMail parses `mail { send = ["a"]  read = ["b"] }`. Both keys take a
// list of strings, each may appear once, and the block may appear once.
func (p *Parser) parseMail(wf *domain.Workflow) error {
	line, col := p.current.Line, p.current.Col
	if wf.Mail.Declared {
		return fmt.Errorf("line %d col %d: workflow %q has more than one mail block", line, col, wf.Name)
	}
	wf.Mail.Declared = true
	p.advance() // consume "mail"
	if _, err := p.expect(TokenLBrace); err != nil {
		return err
	}
	seen := map[string]bool{}
	for p.current.Type != TokenRBrace && p.current.Type != TokenEOF {
		key, err := p.expect(TokenIdent)
		if err != nil {
			return fmt.Errorf("expected mail field (send or read): %w", err)
		}
		if key.Literal != "send" && key.Literal != "read" {
			return fmt.Errorf("line %d col %d: unknown mail field %q (expected send or read)", key.Line, key.Col, key.Literal)
		}
		if seen[key.Literal] {
			return fmt.Errorf("line %d col %d: mail block sets %s more than once", key.Line, key.Col, key.Literal)
		}
		seen[key.Literal] = true
		if _, err := p.expect(TokenEquals); err != nil {
			return err
		}
		if p.current.Type != TokenLBracket {
			return fmt.Errorf("line %d col %d: mail %s must be a list of strings, such as %s = [\"alerts\"]", p.current.Line, p.current.Col, key.Literal, key.Literal)
		}
		values, err := p.parseStringList()
		if err != nil {
			return fmt.Errorf("mail %s: %w", key.Literal, err)
		}
		if key.Literal == "send" {
			wf.Mail.Send = values
		} else {
			wf.Mail.Read = values
		}
	}
	_, err := p.expect(TokenRBrace)
	return err
}

// parseWith parses a step's `with { }` block.
func (p *Parser) parseWith(step *domain.Step) error {
	p.advance() // consume "with"
	if _, err := p.expect(TokenLBrace); err != nil {
		return err
	}
	for p.current.Type != TokenRBrace && p.current.Type != TokenEOF {
		e, err := p.parseWithEntry()
		if err != nil {
			return err
		}
		step.With = append(step.With, e)
	}
	_, err := p.expect(TokenRBrace)
	return err
}

func (p *Parser) parseWithEntry() (domain.WithEntry, error) {
	keyTok, err := p.expect(TokenIdent)
	if err != nil {
		return domain.WithEntry{}, fmt.Errorf("expected key in with block: %w", err)
	}
	e := domain.WithEntry{Key: keyTok.Literal}
	if e.Key == "env" && p.current.Type == TokenDot {
		p.advance()
		name, err := p.expect(TokenIdent)
		if err != nil {
			return domain.WithEntry{}, fmt.Errorf("expected env var name after \"env.\": %w", err)
		}
		e.Key, e.Env = name.Literal, true
	}

	switch {
	case p.current.Type == TokenEquals:
		p.advance()
		if p.current.Type != TokenString {
			return domain.WithEntry{}, fmt.Errorf("line %d col %d: with %q: expected a quoted literal, got %q",
				p.current.Line, p.current.Col, e.Key, p.current.Literal)
		}
		e.Source, e.Value = domain.WithLiteral, p.current.Literal
		p.advance()
	case p.current.Type == TokenIdent && p.current.Literal == "from":
		p.advance()
		src, err := p.expect(TokenIdent)
		if err != nil {
			return domain.WithEntry{}, fmt.Errorf("expected source after \"from\" for %q: %w", e.Key, err)
		}
		e.Source, e.Value = domain.WithKV, src.Literal
		if src.Literal == "out" && p.current.Type == TokenDot {
			if e.Env {
				return domain.WithEntry{}, fmt.Errorf("line %d col %d: with env.%s: outputs cannot be remapped into env vars",
					src.Line, src.Col, e.Key)
			}
			p.advance()
			outKey, err := p.expect(TokenIdent)
			if err != nil {
				return domain.WithEntry{}, fmt.Errorf("expected output key after \"out.\": %w", err)
			}
			e.Source, e.Value = domain.WithOut, outKey.Literal
		}
	default:
		return domain.WithEntry{}, fmt.Errorf("line %d col %d: with %q: expected \"from\" or \"=\", got %q",
			p.current.Line, p.current.Col, e.Key, p.current.Literal)
	}
	return e, nil
}

func (p *Parser) advance() {
	p.current = p.peek
	p.peek = p.lexer.NextToken()
}

func (p *Parser) expect(typ TokenType) (Token, error) {
	if p.current.Type != typ {
		return p.current, fmt.Errorf("line %d col %d: expected %v, got %v (%q)",
			p.current.Line, p.current.Col, typ, p.current.Type, p.current.Literal)
	}
	tok := p.current
	p.advance()
	return tok, nil
}

func (p *Parser) expectIdent(value string) (Token, error) {
	if p.current.Type != TokenIdent || p.current.Literal != value {
		return p.current, fmt.Errorf("line %d col %d: expected %q, got %q",
			p.current.Line, p.current.Col, value, p.current.Literal)
	}
	tok := p.current
	p.advance()
	return tok, nil
}

func (p *Parser) parseWorkflow() (*domain.Workflow, error) {
	if _, err := p.expectIdent("workflow"); err != nil {
		return nil, err
	}

	nameTok, err := p.expect(TokenIdent)
	if err != nil {
		return nil, fmt.Errorf("expected workflow name: %w", err)
	}

	if _, err := p.expect(TokenLBrace); err != nil {
		return nil, err
	}

	wf := &domain.Workflow{
		Name:       nameTok.Literal,
		Location:   p.location,
		SourceFile: p.source,
		Steps:      make(map[string]*domain.Step),
		Agents:     make(map[string]*domain.Agent),
		Config:     make(map[string]string),
	}

	for p.current.Type != TokenRBrace && p.current.Type != TokenEOF {
		if p.current.Type == TokenIdent && p.current.Literal == "contract" && p.peek.Type == TokenLBrace {
			if err := p.parseContract(wf); err != nil {
				return nil, err
			}
		} else if p.atModuleBlock() {
			return nil, p.misplacedModuleBlock()
		} else if p.atBind() {
			binds, err := p.parseBind()
			if err != nil {
				return nil, err
			}
			wf.Binds = append(wf.Binds, binds...)
		} else if p.current.Type == TokenIdent && p.current.Literal == "agent" && p.peek.Type == TokenIdent {
			agent, err := p.parseAgent()
			if err != nil {
				return nil, err
			}
			if _, exists := wf.Agents[agent.Name]; exists {
				return nil, fmt.Errorf("line %d: duplicate agent declaration %q", p.current.Line, agent.Name)
			}
			wf.Agents[agent.Name] = agent
		} else if p.current.Type == TokenIdent && p.current.Literal == "step" {
			step, err := p.parseStep()
			if err != nil {
				return nil, err
			}
			wf.Steps[step.Name] = step
			if wf.EntryStep == "" {
				wf.EntryStep = step.Name
			}
		} else if p.current.Type == TokenIdent && p.current.Literal == "collect" && p.peek.Type != TokenColon {
			collect, err := p.parseCollect()
			if err != nil {
				return nil, err
			}
			wf.Collects = append(wf.Collects, collect)
		} else if p.atService() {
			svc, err := p.parseService()
			if err != nil {
				return nil, err
			}
			wf.Services = append(wf.Services, svc)
		} else if p.current.Type == TokenIdent && p.current.Literal == "mail" && p.peek.Type == TokenLBrace {
			if err := p.parseMail(wf); err != nil {
				return nil, err
			}
		} else if p.current.Type == TokenIdent && p.peek.Type == TokenLBrace {
			if err := p.parseWorkflowConfig(wf); err != nil {
				return nil, err
			}
		} else if p.current.Type == TokenIdent && p.peek.Type == TokenEquals {
			if err := p.parseWorkflowField(wf); err != nil {
				return nil, err
			}
		} else if p.current.Type == TokenIdent && p.peek.Type == TokenColon {
			wire, err := p.parseWire()
			if err != nil {
				return nil, err
			}
			wf.Wiring = append(wf.Wiring, wire)
		} else if p.current.Type == TokenIdent && p.peek.Type == TokenArrow {
			result, target, err := p.parseGlobalWire()
			if err != nil {
				return nil, err
			}
			wf.Config["_wire."+result] = target
		} else {
			return nil, fmt.Errorf("line %d col %d: unexpected token %q", p.current.Line, p.current.Col, p.current.Literal)
		}
	}

	if _, err := p.expect(TokenRBrace); err != nil {
		return nil, err
	}

	if wf.Location != "" {
		if err := wf.ValidateLocation(); err != nil {
			return nil, err
		}
	}

	// Post-parse fixup: ensure every step has a "timeout" result and wire.
	// If no timeout wire is declared, add an implicit wire to abort.
	for name, step := range wf.Steps {
		// Ensure "timeout" is declared in Results.
		hasTimeoutResult := false
		for _, r := range step.Results {
			if r == "timeout" {
				hasTimeoutResult = true
				break
			}
		}
		if !hasTimeoutResult {
			step.Results = append(step.Results, "timeout")
		}
		// Add implicit abort wire if no timeout wire is declared.
		hasTimeoutWire := false
		for _, w := range wf.Wiring {
			if w.From == name && w.Result == "timeout" {
				hasTimeoutWire = true
				break
			}
		}
		if !hasTimeoutWire {
			wf.Wiring = append(wf.Wiring, domain.Wire{
				From:     name,
				Result:   "timeout",
				To:       domain.StepAbort,
				Implicit: true,
			})
		}
	}

	// Post-parse fixup: ensure every step has a "token-limit" result and wire.
	// A global wire directive "token-limit -> <step>" overrides the default abort target.
	tokenLimitTarget := domain.StepAbort
	if override, ok := wf.Config["_wire.token-limit"]; ok {
		tokenLimitTarget = override
	}
	for name, step := range wf.Steps {
		hasResult := false
		for _, r := range step.Results {
			if r == "token-limit" {
				hasResult = true
				break
			}
		}
		if !hasResult {
			step.Results = append(step.Results, "token-limit")
		}
		hasWire := false
		for _, w := range wf.Wiring {
			if w.From == name && w.Result == "token-limit" {
				hasWire = true
				break
			}
		}
		if !hasWire {
			wf.Wiring = append(wf.Wiring, domain.Wire{
				From:     name,
				Result:   "token-limit",
				To:       tokenLimitTarget,
				Implicit: true,
			})
		}
	}

	return wf, nil
}

// parseWorkflowField handles top-level `key = value` assignments inside a
// workflow block: `repos = [...]` is accepted and ignored apart from a
// deprecation warning, `token-limit = N` overrides the per-step
// token-limit result's default budget. A leftover `intent_tracking` (the
// removed Intent Continuity feature) is accepted and ignored.
func (p *Parser) parseWorkflowField(wf *domain.Workflow) error {
	keyTok, err := p.expect(TokenIdent)
	if err != nil {
		return fmt.Errorf("expected field name: %w", err)
	}
	if _, err := p.expect(TokenEquals); err != nil {
		return err
	}

	switch keyTok.Literal {
	case "description":
		if wf.Description != "" {
			return fmt.Errorf("line %d col %d: duplicate description field", keyTok.Line, keyTok.Col)
		}
		return p.parseDescriptionValue(&wf.Description)
	case "repos":
		if _, err := p.parseStringList(); err != nil {
			return err
		}
		wf.DeclaresRepos = true
		return nil
	case "token-limit":
		negative := false
		if p.current.Type == TokenIllegal && p.current.Literal == "-" {
			negative = true
			p.advance()
		}
		if p.current.Type != TokenInt {
			return fmt.Errorf("line %d col %d: token-limit must be an integer, got %q",
				p.current.Line, p.current.Col, p.current.Literal)
		}
		numStr := p.current.Literal
		p.advance()
		if negative {
			numStr = "-" + numStr
		}
		n, err := strconv.ParseInt(numStr, 10, 64)
		if err != nil || n < -1 {
			return fmt.Errorf("line %d col %d: token-limit must be -1 or greater, got %q",
				keyTok.Line, keyTok.Col, numStr)
		}
		wf.Config["token-limit"] = numStr
		return nil
	case "intent_tracking":
		// Removed feature: parse the value and discard it, so existing
		// workflows keep loading.
		_, err := p.parseValue()
		return err
	default:
		return fmt.Errorf("line %d col %d: unknown workflow field %q", keyTok.Line, keyTok.Col, keyTok.Literal)
	}
}

func (p *Parser) parseWorkflowConfig(wf *domain.Workflow) error {
	prefix := p.current.Literal // e.g. "host", "container"
	line, col := p.current.Line, p.current.Col
	p.advance() // consume prefix ident

	// Reject conflicting location blocks.
	if prefix == "host" && wf.Config["_location_block"] == "container" {
		return fmt.Errorf("line %d col %d: workflow %q has both \"host\" and \"container\" blocks", line, col, wf.Name)
	}
	if prefix == "container" && wf.Config["_location_block"] == "host" {
		return fmt.Errorf("line %d col %d: workflow %q has both \"host\" and \"container\" blocks", line, col, wf.Name)
	}

	// A "host { ... }" block marks this workflow as a host workflow.
	if prefix == "host" {
		wf.Location = domain.LocationHost
	}
	if prefix == "host" || prefix == "container" {
		wf.Config["_location_block"] = prefix
	}

	if _, err := p.expect(TokenLBrace); err != nil {
		return err
	}

	for p.current.Type != TokenRBrace && p.current.Type != TokenEOF {
		keyTok, err := p.expect(TokenIdent)
		if err != nil {
			return fmt.Errorf("expected field name: %w", err)
		}

		if _, err := p.expect(TokenEquals); err != nil {
			return err
		}

		// A string list (network_allow = ["a", "b"]) is stored comma-joined,
		// as in a step's container block.
		if p.current.Type == TokenLBracket {
			values, err := p.parseStringList()
			if err != nil {
				return err
			}
			wf.Config[prefix+"."+keyTok.Literal] = strings.Join(values, ",")
			continue
		}

		val, err := p.parseValue()
		if err != nil {
			return err
		}

		wf.Config[prefix+"."+keyTok.Literal] = val
	}

	if _, err := p.expect(TokenRBrace); err != nil {
		return err
	}

	return nil
}

// atService reports whether the parser is positioned at `service <name>` in
// a workflow body (or a nameless `service {`, so the error names the missing
// service name instead of treating it as a config block).
func (p *Parser) atService() bool {
	return p.current.Type == TokenIdent && p.current.Literal == "service" &&
		(p.peek.Type == TokenIdent || p.peek.Type == TokenLBrace)
}

// parseService parses a workflow-body `service <name> { ... }` block. Keys
// are image, ready, ready_timeout and env.NAME, all quoted strings, each set
// at most once. ready_timeout must be a positive Go duration ("90s", "2m")
// and defaults to domain.DefaultServiceReadyTimeout. A missing image,
// duplicate service names and the locked-container rule are left to `cloche validate`
// (domain.Workflow.ValidateServices).
func (p *Parser) parseService() (domain.Service, error) {
	p.advance() // consume "service"
	nameTok, err := p.expect(TokenIdent)
	if err != nil {
		return domain.Service{}, fmt.Errorf("expected service name: %w", err)
	}
	svc := domain.Service{Name: nameTok.Literal, ReadyTimeout: domain.DefaultServiceReadyTimeout}
	if _, err := p.expect(TokenLBrace); err != nil {
		return domain.Service{}, fmt.Errorf("service %q: %w", svc.Name, err)
	}
	const expected = "image, env.NAME, ready or ready_timeout"
	seen := map[string]bool{}
	for p.current.Type != TokenRBrace && p.current.Type != TokenEOF {
		keyTok, err := p.expect(TokenIdent)
		if err != nil {
			return domain.Service{}, fmt.Errorf("service %q: expected %s: %w", svc.Name, expected, err)
		}
		key := keyTok.Literal
		if key == "env" {
			if _, err := p.expect(TokenDot); err != nil {
				return domain.Service{}, fmt.Errorf("service %q: expected \".\" after env: %w", svc.Name, err)
			}
			nameTok, err := p.expect(TokenIdent)
			if err != nil {
				return domain.Service{}, fmt.Errorf("service %q: expected env var name after env.: %w", svc.Name, err)
			}
			key = "env." + nameTok.Literal
		}
		switch {
		case key == "image", key == "ready", key == "ready_timeout", strings.HasPrefix(key, "env."):
		default:
			return domain.Service{}, fmt.Errorf("line %d col %d: service %q: unknown key %q (expected %s)", keyTok.Line, keyTok.Col, svc.Name, key, expected)
		}
		if seen[key] {
			return domain.Service{}, fmt.Errorf("line %d col %d: service %q sets %s more than once", keyTok.Line, keyTok.Col, svc.Name, key)
		}
		seen[key] = true
		if _, err := p.expect(TokenEquals); err != nil {
			return domain.Service{}, fmt.Errorf("service %q: %w", svc.Name, err)
		}
		val, err := p.expect(TokenString)
		if err != nil {
			return domain.Service{}, fmt.Errorf("service %q: %s must be a quoted string: %w", svc.Name, key, err)
		}
		switch key {
		case "image":
			svc.Image = val.Literal
		case "ready":
			svc.Ready = val.Literal
		case "ready_timeout":
			d, err := time.ParseDuration(val.Literal)
			if err != nil || d <= 0 {
				return domain.Service{}, fmt.Errorf("line %d col %d: service %q: ready_timeout must be a positive duration such as \"60s\" or \"2m\", got %q", val.Line, val.Col, svc.Name, val.Literal)
			}
			svc.ReadyTimeout = d
		default:
			if svc.Env == nil {
				svc.Env = map[string]string{}
			}
			svc.Env[strings.TrimPrefix(key, "env.")] = val.Literal
		}
	}
	if _, err := p.expect(TokenRBrace); err != nil {
		return domain.Service{}, fmt.Errorf("service %q: %w", svc.Name, err)
	}
	return svc, nil
}

func (p *Parser) parseAgent() (*domain.Agent, error) {
	p.advance() // consume "agent"

	nameTok, err := p.expect(TokenIdent)
	if err != nil {
		return nil, fmt.Errorf("expected agent name: %w", err)
	}

	if _, err := p.expect(TokenLBrace); err != nil {
		return nil, err
	}

	agent := &domain.Agent{Name: nameTok.Literal}

	for p.current.Type != TokenRBrace && p.current.Type != TokenEOF {
		keyTok, err := p.expect(TokenIdent)
		if err != nil {
			return nil, fmt.Errorf("expected field name in agent block: %w", err)
		}

		if _, err := p.expect(TokenEquals); err != nil {
			return nil, err
		}

		val, err := p.parseValue()
		if err != nil {
			return nil, err
		}

		switch keyTok.Literal {
		case "command":
			agent.Command = val
		case "args":
			agent.Args = val
		default:
			return nil, fmt.Errorf("line %d col %d: unknown agent field %q (expected \"command\" or \"args\")",
				keyTok.Line, keyTok.Col, keyTok.Literal)
		}
	}

	if _, err := p.expect(TokenRBrace); err != nil {
		return nil, err
	}

	if agent.Command == "" {
		return nil, fmt.Errorf("agent %q: \"command\" is required", agent.Name)
	}

	return agent, nil
}

func (p *Parser) parseStep() (*domain.Step, error) {
	p.advance() // consume "step"

	nameTok, err := p.expect(TokenIdent)
	if err != nil {
		return nil, fmt.Errorf("expected step name: %w", err)
	}

	if _, err := p.expect(TokenLBrace); err != nil {
		return nil, err
	}

	step := &domain.Step{
		Name:   nameTok.Literal,
		Config: make(map[string]string),
	}

	for p.current.Type != TokenRBrace && p.current.Type != TokenEOF {
		if p.current.Type == TokenIdent && p.current.Literal == "with" && p.peek.Type == TokenLBrace {
			if err := p.parseWith(step); err != nil {
				return nil, err
			}
		} else if p.atModuleBlock() {
			return nil, p.misplacedModuleBlock()
		} else if p.atBind() {
			binds, err := p.parseBind()
			if err != nil {
				return nil, err
			}
			step.Binds = append(step.Binds, binds...)
		} else if err := p.parseStepField(step, ""); err != nil {
			return nil, err
		}
	}

	if _, err := p.expect(TokenRBrace); err != nil {
		return nil, err
	}

	// Infer step type from content
	_, hasPrompt := step.Config["prompt"]
	_, hasRun := step.Config["run"]
	_, hasWorkflowName := step.Config["workflow_name"]
	_, hasPoll := step.Config["poll"]

	count := 0
	if hasPrompt {
		count++
	}
	if hasRun {
		count++
	}
	if hasWorkflowName {
		count++
	}
	if hasPoll {
		count++
	}

	if count > 1 {
		return nil, fmt.Errorf("step %q has multiple of 'prompt', 'run', 'workflow_name', 'poll'; must have exactly one", step.Name)
	}

	switch {
	case hasPrompt:
		step.Type = domain.StepTypeAgent
	case hasRun:
		step.Type = domain.StepTypeScript
	case hasWorkflowName:
		step.Type = domain.StepTypeWorkflow
		if _, _, err := domain.SplitWorkflowRef(step.Config["workflow_name"]); err != nil {
			return nil, fmt.Errorf("step %q: %w", step.Name, err)
		}
	case hasPoll:
		// Poll step: requires interval.
		intervalStr := step.Config["interval"]
		if intervalStr == "" {
			return nil, fmt.Errorf("step %q: poll step requires an 'interval' field", step.Name)
		}
		if _, err := time.ParseDuration(intervalStr); err != nil {
			return nil, fmt.Errorf("step %q: invalid interval %q: %v", step.Name, intervalStr, err)
		}
		step.Type = domain.StepTypePoll
	default:
		return nil, fmt.Errorf("step %q has none of 'prompt', 'run', 'workflow_name', or 'poll'; must have exactly one", step.Name)
	}

	if err := checkStepRepos(step); err != nil {
		return nil, err
	}

	return step, nil
}

// checkStepRepos requires a workflow step's `repos` to be a non-empty list: an
// empty one would otherwise select every repository. Other step types have no
// `repos`, so theirs stays an ordinary config key, which validation reports as
// unrecognized.
func checkStepRepos(step *domain.Step) error {
	if step.Type != domain.StepTypeWorkflow {
		if step.Repos != nil {
			step.Config["repos"] = strings.Join(step.Repos, ",")
			step.Repos = nil
		}
		return nil
	}
	if _, scalar := step.Config["repos"]; scalar || (step.Repos != nil && len(step.Repos) == 0) {
		return fmt.Errorf("step %q: repos must be a non-empty list of names, such as repos = [\"billing\"]", step.Name)
	}
	return nil
}

func (p *Parser) parseStepField(step *domain.Step, prefix string) error {
	keyTok, err := p.expect(TokenIdent)
	if err != nil {
		return fmt.Errorf("expected field name: %w", err)
	}

	key := keyTok.Literal
	if prefix != "" {
		key = prefix + "." + key
	}

	// Sub-block (e.g., container { ... })
	if p.current.Type == TokenLBrace {
		p.advance() // consume {
		for p.current.Type != TokenRBrace && p.current.Type != TokenEOF {
			if err := p.parseStepField(step, key); err != nil {
				return err
			}
		}
		p.advance() // consume }
		return nil
	}

	if _, err := p.expect(TokenEquals); err != nil {
		return err
	}

	if key == "description" {
		if step.Description != "" {
			return fmt.Errorf("line %d col %d: step %q: duplicate description field", keyTok.Line, keyTok.Col, step.Name)
		}
		return p.parseDescriptionValue(&step.Description)
	}
	if key == "results" {
		results, err := p.parseIdentList()
		if err != nil {
			return err
		}
		step.Results = results
	} else if key == "repos" && p.current.Type == TokenLBracket {
		values, err := p.parseStringList()
		if err != nil {
			return err
		}
		step.Repos = append([]string{}, values...)
	} else if p.current.Type == TokenLBracket {
		values, err := p.parseStringList()
		if err != nil {
			return err
		}
		step.Config[key] = strings.Join(values, ",")
	} else if key == "token-limit" {
		negative := false
		if p.current.Type == TokenIllegal && p.current.Literal == "-" {
			negative = true
			p.advance()
		}
		if p.current.Type != TokenInt {
			return fmt.Errorf("line %d col %d: token-limit must be an integer, got %q",
				p.current.Line, p.current.Col, p.current.Literal)
		}
		numStr := p.current.Literal
		p.advance()
		if negative {
			numStr = "-" + numStr
		}
		n, err := strconv.ParseInt(numStr, 10, 64)
		if err != nil || n < -1 {
			return fmt.Errorf("token-limit must be -1 or greater, got %q", numStr)
		}
		step.Config[key] = numStr
	} else {
		if key == "max_attempts" && p.current.Type != TokenInt {
			return fmt.Errorf("max_attempts must be a numeric value, not a string (line %d, col %d)", p.current.Line, p.current.Col)
		}
		val, err := p.parseValue()
		if err != nil {
			return err
		}
		if key == "intent_tracking" {
			return nil // removed feature: accepted and ignored
		}
		if key == "git_history" && val != "shallow" && val != "full" {
			return fmt.Errorf("line %d col %d: step %q: git_history must be \"shallow\" or \"full\", got %q", keyTok.Line, keyTok.Col, step.Name, val)
		}
		step.Config[key] = val
	}

	return nil
}

func (p *Parser) parseIdentList() ([]string, error) {
	if _, err := p.expect(TokenLBracket); err != nil {
		return nil, err
	}

	var items []string
	for p.current.Type != TokenRBracket && p.current.Type != TokenEOF {
		tok, err := p.expect(TokenIdent)
		if err != nil {
			return nil, err
		}
		items = append(items, tok.Literal)
		if p.current.Type == TokenComma {
			p.advance()
		}
	}

	if _, err := p.expect(TokenRBracket); err != nil {
		return nil, err
	}

	return items, nil
}

func (p *Parser) parseStringList() ([]string, error) {
	if _, err := p.expect(TokenLBracket); err != nil {
		return nil, err
	}

	var items []string
	for p.current.Type != TokenRBracket && p.current.Type != TokenEOF {
		tok, err := p.expect(TokenString)
		if err != nil {
			return nil, err
		}
		items = append(items, tok.Literal)
		if p.current.Type == TokenComma {
			p.advance()
		}
	}

	if _, err := p.expect(TokenRBracket); err != nil {
		return nil, err
	}

	return items, nil
}

func (p *Parser) parseValue() (string, error) {
	if p.current.Type == TokenString {
		tok := p.current
		p.advance()
		return tok.Literal, nil
	}

	if p.current.Type == TokenInt {
		tok := p.current
		p.advance()
		return tok.Literal, nil
	}

	if p.current.Type == TokenIdent {
		var buf strings.Builder
		buf.WriteString(p.current.Literal)
		p.advance()

		// Function call: file("...")
		if p.current.Type == TokenLParen {
			buf.WriteRune('(')
			p.advance()
			for p.current.Type != TokenRParen && p.current.Type != TokenEOF {
				if p.current.Type == TokenString {
					buf.WriteRune('"')
					buf.WriteString(p.current.Literal)
					buf.WriteRune('"')
				} else {
					buf.WriteString(p.current.Literal)
				}
				p.advance()
			}
			buf.WriteRune(')')
			p.advance() // consume )
		}

		// Dotted path: step.code.output
		for p.current.Type == TokenDot {
			buf.WriteRune('.')
			p.advance()
			if p.current.Type == TokenIdent {
				buf.WriteString(p.current.Literal)
				p.advance()
			}
		}

		return buf.String(), nil
	}

	return "", fmt.Errorf("line %d col %d: expected value, got %q", p.current.Line, p.current.Col, p.current.Literal)
}

func (p *Parser) parseWire() (domain.Wire, error) {
	fromTok := p.current
	p.advance()

	if _, err := p.expect(TokenColon); err != nil {
		return domain.Wire{}, err
	}

	resultTok, err := p.expect(TokenIdent)
	if err != nil {
		return domain.Wire{}, err
	}

	if _, err := p.expect(TokenArrow); err != nil {
		return domain.Wire{}, err
	}

	toTok, err := p.expect(TokenIdent)
	if err != nil {
		return domain.Wire{}, err
	}

	return domain.Wire{
		From:   fromTok.Literal,
		Result: resultTok.Literal,
		To:     toTok.Literal,
	}, nil
}

// parseGlobalWire parses a "result -> target" directive at workflow level.
// This declares a default wire target for the named result across all steps.
func (p *Parser) parseGlobalWire() (result, target string, err error) {
	resultTok := p.current
	p.advance() // consume result ident

	if _, err := p.expect(TokenArrow); err != nil {
		return "", "", err
	}

	toTok, err := p.expect(TokenIdent)
	if err != nil {
		return "", "", fmt.Errorf("expected target step: %w", err)
	}

	return resultTok.Literal, toTok.Literal, nil
}

func (p *Parser) parseCollect() (domain.Collect, error) {
	p.advance() // consume "collect"

	modeTok, err := p.expect(TokenIdent)
	if err != nil {
		return domain.Collect{}, fmt.Errorf("expected 'all' or 'any': %w", err)
	}

	var mode domain.CollectMode
	switch modeTok.Literal {
	case "all":
		mode = domain.CollectAll
	case "any":
		mode = domain.CollectAny
	default:
		return domain.Collect{}, fmt.Errorf("line %d col %d: expected 'all' or 'any', got %q",
			modeTok.Line, modeTok.Col, modeTok.Literal)
	}

	if _, err := p.expect(TokenLParen); err != nil {
		return domain.Collect{}, err
	}

	var conditions []domain.WireCondition
	for p.current.Type != TokenRParen && p.current.Type != TokenEOF {
		stepTok, err := p.expect(TokenIdent)
		if err != nil {
			return domain.Collect{}, fmt.Errorf("expected step name in collect: %w", err)
		}
		if _, err := p.expect(TokenColon); err != nil {
			return domain.Collect{}, err
		}
		resultTok, err := p.expect(TokenIdent)
		if err != nil {
			return domain.Collect{}, fmt.Errorf("expected result name in collect: %w", err)
		}
		conditions = append(conditions, domain.WireCondition{Step: stepTok.Literal, Result: resultTok.Literal})
		if p.current.Type == TokenComma {
			p.advance()
		}
	}

	if _, err := p.expect(TokenRParen); err != nil {
		return domain.Collect{}, err
	}
	if _, err := p.expect(TokenArrow); err != nil {
		return domain.Collect{}, err
	}

	toTok, err := p.expect(TokenIdent)
	if err != nil {
		return domain.Collect{}, fmt.Errorf("expected target step: %w", err)
	}

	return domain.Collect{
		Mode:       mode,
		Conditions: conditions,
		To:         toTok.Literal,
	}, nil
}
