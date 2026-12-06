package features_test

import "github.com/cucumber/godog"

func init() { registerScenarios(initSeedImagePerBaseScenarios) }

// Every step is pending until the layer named in its comment implements it.
func initSeedImagePerBaseScenarios(ctx *godog.ScenarioContext) {
	ctx.Step(`^a\ DRA\ container\ starts$`, func() error { return godog.ErrPending })                                                                                    // pending: L2
	ctx.Step(`^a\ first\ run\ starts\ and\ finishes$`, func() error { return godog.ErrPending })                                                                         // pending: L1
	ctx.Step(`^a\ new\ seed\ image\ is\ built\ for\ the\ new\ base\ commit$`, func() error { return godog.ErrPending })                                                  // pending: L1
	ctx.Step(`^a\ project\ whose\ base\ commit\ has\ no\ seed\ image\ yet$`, func() error { return godog.ErrPending })                                                   // pending: L1
	ctx.Step(`^a\ project\ whose\ clean\ snapshot\ cannot\ be\ taken\ so\ the\ live\ tree\ is\ used$`, func() error { return godog.ErrPending })                         // pending: L1
	ctx.Step(`^a\ project\ whose\ seed\ image\ build\ fails$`, func() error { return godog.ErrPending })                                                                 // pending: L1
	ctx.Step(`^a\ project\ with\ a\ seed\ image\ for\ a\ DRA\ container$`, func() error { return godog.ErrPending })                                                     // pending: L2
	ctx.Step(`^a\ project\ with\ a\ seed\ image\ for\ its\ base\ commit$`, func() error { return godog.ErrPending })                                                     // pending: L1
	ctx.Step(`^a\ run\ starts$`, func() error { return godog.ErrPending })                                                                                               // pending: L1
	ctx.Step(`^a\ run\ starts\ and\ the\ workspace\ is\ inspected$`, func() error { return godog.ErrPending })                                                           // pending: L2
	ctx.Step(`^a\ run\ starts\ with\ a\ different\ (.+)$`, func(string) error { return godog.ErrPending })                                                               // pending: L1
	ctx.Step(`^a\ second\ run\ starts\ at\ the\ same\ base\ commit$`, func() error { return godog.ErrPending })                                                          // pending: L1
	ctx.Step(`^both\ runs\ copy\ the\ repository\ as\ they\ do\ today$`, func() error { return godog.ErrPending })                                                       // pending: L1
	ctx.Step(`^extraction\ after\ the\ run\ edits,\ adds\ and\ deletes\ files\ yields\ the\ same\ result\ as\ before$`, func() error { return godog.ErrPending })        // pending: L2
	ctx.Step(`^file\ contents,\ modes\ and\ agent\ ownership\ equal\ those\ of\ an\ unseeded\ start$`, func() error { return godog.ErrPending })                         // pending: L2
	ctx.Step(`^no\ new\ seed\ image\ was\ built\ for\ the\ second\ run$`, func() error { return godog.ErrPending })                                                      // pending: L1
	ctx.Step(`^no\ repository\ files\ are\ copied\ in$`, func() error { return godog.ErrPending })                                                                       // pending: L1
	ctx.Step(`^no\ seed\ image\ is\ stored$`, func() error { return godog.ErrPending })                                                                                  // pending: L1
	ctx.Step(`^no\ stray\ seed\ image\ or\ container\ is\ left\ behind$`, func() error { return godog.ErrPending })                                                      // pending: L2
	ctx.Step(`^only\ notes\.md\ is\ writable\ by\ the\ agent$`, func() error { return godog.ErrPending })                                                                // pending: L2
	ctx.Step(`^seed\ garbage\ collection\ runs$`, func() error { return godog.ErrPending })                                                                              // pending: L2
	ctx.Step(`^seed\ images\ for\ a\ live\ base,\ a\ stale\ base,\ and\ a\ base\ whose\ seed\ is\ in\ use\ by\ a\ container$`, func() error { return godog.ErrPending }) // pending: L2
	ctx.Step(`^the\ base\ commit\ changes\ and\ a\ run\ starts$`, func() error { return godog.ErrPending })                                                              // pending: L1
	ctx.Step(`^the\ container\ is\ created\ from\ the\ seed\ image$`, func() error { return godog.ErrPending })                                                          // pending: L1
	ctx.Step(`^the\ container\ start\ does\ not\ chown\ the\ whole\ /workspace\ tree$`, func() error { return godog.ErrPending })                                        // pending: L1
	ctx.Step(`^the\ files\ copied\ in\ are\ only\ overrides,\ manifest,\ prompt,\ external\-module\ dirs\ and\ auth$`, func() error { return godog.ErrPending })         // pending: L1
	ctx.Step(`^the\ in\-use\ seed\ is\ kept$`, func() error { return godog.ErrPending })                                                                                 // pending: L2
	ctx.Step(`^the\ live\ seed\ is\ kept$`, func() error { return godog.ErrPending })                                                                                    // pending: L2
	ctx.Step(`^the\ old\ base\ commit's\ seed\ is\ still\ available$`, func() error { return godog.ErrPending })                                                         // pending: L1
	ctx.Step(`^the\ run\ does\ not\ reuse\ the\ existing\ seed$`, func() error { return godog.ErrPending })                                                              // pending: L1
	ctx.Step(`^the\ run\ starts\ and\ copies\ the\ repository\ as\ it\ does\ today$`, func() error { return godog.ErrPending })                                          // pending: L1
	ctx.Step(`^the\ second\ run's\ start\ timings\ show\ the\ repository\ copy\ was\ skipped$`, func() error { return godog.ErrPending })                                // pending: L1
	ctx.Step(`^the\ seed\ image's\ history\ and\ metadata\ are\ inspected$`, func() error { return godog.ErrPending })                                                   // pending: L2
	ctx.Step(`^the\ stale\ seed\ is\ removed$`, func() error { return godog.ErrPending })                                                                                // pending: L2
	ctx.Step(`^the\ start\ does\ not\ copy\ up\ the\ workspace\ to\ lock\ it\ down$`, func() error { return godog.ErrPending })                                          // pending: L1
	ctx.Step(`^the\ workspace\ is\ root\-owned$`, func() error { return godog.ErrPending })                                                                              // pending: L2
	ctx.Step(`^they\ contain\ no\ auth\ files\ or\ credentials$`, func() error { return godog.ErrPending })                                                              // pending: L2
	ctx.Step(`^two\ runs\ start\ in\ a\ row$`, func() error { return godog.ErrPending })                                                                                 // pending: L1
}
