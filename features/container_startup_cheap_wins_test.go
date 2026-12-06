package features_test

import "github.com/cucumber/godog"

func init() { registerScenarios(initContainerStartupScenarios) }

// Steps are pending: L1 covers the single archive and host symlink refusal;
// L2 covers the freshness cache, running check and parallel DRA egress.

func initContainerStartupScenarios(ctx *godog.ScenarioContext) {
	ctx.Step(`^a\ project\ with\ overrides,\ a\ prompt,\ an\ external\ module\ directory\ and\ credentials$`, func() error {
		return godog.ErrPending // pending: L1
	})
	ctx.Step(`^a\ normal\ workflow\ container\ is\ started$`, func() error {
		return godog.ErrPending // pending: L1
	})
	ctx.Step(`^exactly\ one\ copy\ into\ the\ container\ is\ issued$`, func() error {
		return godog.ErrPending // pending: L1
	})
	ctx.Step(`^the\ container\ holds\ the\ overrides,\ manifest,\ prompt,\ module\ directories,\ credentials\ and\ project$`, func() error {
		return godog.ErrPending // pending: L1
	})
	ctx.Step(`^every\ file\ in\ the\ container\ has\ the\ owner\ and\ mode\ it\ had\ before\ this\ change$`, func() error {
		return godog.ErrPending // pending: L1
	})
	ctx.Step(`^the\ credentials\ are\ copies\ inside\ the\ container\ and\ not\ bind\ mounts$`, func() error {
		return godog.ErrPending // pending: L1
	})
	ctx.Step(`^a\ finished\ container\ that\ wrote\ a\ symlink\ where\ the\ host\ expects\ a\ regular\ file$`, func() error {
		return godog.ErrPending // pending: L1
	})
	ctx.Step(`^the\ host\ copies\ or\ publishes\ that\ file$`, func() error {
		return godog.ErrPending // pending: L1
	})
	ctx.Step(`^the\ host\ refuses\ it\ and\ nothing\ outside\ the\ run\ directory\ is\ read$`, func() error {
		return godog.ErrPending // pending: L1
	})
	ctx.Step(`^a\ Dockerfile\ and\ base\ image\ that\ were\ already\ checked\ on\ this\ daemon$`, func() error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^another\ container\ is\ started\ from\ them$`, func() error {
		return godog.ErrPending // pending: L1
	})
	ctx.Step(`^no\ image\ freshness\ inspect\ checks\ run$`, func() error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^the\ Dockerfile\ changes\ or\ the\ base\ image\ is\ replaced$`, func() error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^a\ container\ is\ started$`, func() error {
		return godog.ErrPending // pending: L1
	})
	ctx.Step(`^the\ image\ freshness\ checks\ run\ again$`, func() error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^a\ normal\ workflow\ container\ that\ is\ running$`, func() error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^the\ start\-up\ waits\ for\ it\ to\ be\ running$`, func() error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^the\ wait\ ends\ well\ before\ the\ full\ settle\ window$`, func() error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^a\ locked\ DRA\ container\ that\ is\ running$`, func() error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^the\ full\ settle\ window\ is\ observed\ before\ the\ start\ succeeds$`, func() error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^a\ locked\ DRA\ with\ an\ egress\ allowlist$`, func() error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^the\ DRA\ container\ is\ started$`, func() error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^the\ egress\ sidecar\ and\ internal\ network\ are\ created\ while\ the\ files\ are\ being\ copied$`, func() error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^the\ DRA\ starts\ with\ egress\ limited\ to\ the\ allowlist$`, func() error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^the\ egress\ sidecar\ cannot\ be\ created$`, func() error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^the\ start\ fails\ and\ no\ agent\ runs$`, func() error {
		return godog.ErrPending // pending: L1
	})
	ctx.Step(`^no\ container\ is\ left\ running\ without\ enforced\ egress$`, func() error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^the\ internal\ network\ cannot\ be\ created$`, func() error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^two\ locked\ DRAs\ starting\ at\ the\ same\ time$`, func() error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^both\ containers\ are\ started$`, func() error {
		return godog.ErrPending // pending: L1
	})
	ctx.Step(`^each\ DRA\ has\ its\ own\ egress\ sidecar\ and\ its\ own\ internal\ network$`, func() error {
		return godog.ErrPending // pending: L2
	})
}
