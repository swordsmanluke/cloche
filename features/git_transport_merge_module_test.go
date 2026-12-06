package features_test

import "github.com/cucumber/godog"

func init() { registerScenarios(initGitTransportMergeScenarios) }

func gtmPendingL1() error { return godog.ErrPending } // pending: L1
func gtmPendingL2() error { return godog.ErrPending } // pending: L2

func gtmPendingL1Arg(string) error { return godog.ErrPending } // pending: L1

func initGitTransportMergeScenarios(ctx *godog.ScenarioContext) {
	// L1: clean squash landing, host wiring, init scaffold.
	l1 := []string{
		`^a project whose base branch has one commit$`,
		`^a run branch with three commits touching different files$`,
		`^a run branch with a commit$`,
		`^the host workflow calls merge-result$`,
		`^the base branch gains exactly one new commit containing all the run's changes$`,
		`^merge-result outputs the landed commit SHA as merged_sha$`,
		`^the run branch no longer exists$`,
		`^no worktree was created$`,
		`^the base branch advances while merge-result is running$`,
		`^the base branch contains both the new base commit and one squashed commit for the run$`,
		`^no run changes are lost$`,
		`^a project with two extracted repos$`,
		`^each repo has a run branch with a commit$`,
		`^each repo's base branch gains exactly one squashed commit for the run$`,
		`^the base branch gains exactly one squashed commit$`,
		`^no run worktree remains$`,
		`^an empty directory$`,
		`^the user runs "cloche init"$`,
		`^the host workflow calls merge-result and discard-result from the merge module$`,
		`^the merge module is vendored under \.cloche/modules/merge$`,
		`^no scaffolded merge\.py, cleanup\.py or fix-merge\.md is created$`,
		`^the container wrote a symlink to a host file where merge-result expects a file$`,
		`^merge-result fails$`,
		`^the host file is not published or copied$`,
		`^the base branch is unchanged$`,
	}
	for _, re := range l1 {
		ctx.Step(re, gtmPendingL1)
	}
	ctx.Step(`^a daemon-created run worktree is (present|absent)$`, gtmPendingL1Arg)

	// L2: conflict worktree, fix-merge, discard-result, doctor.
	l2 := []string{
		`^a run branch that conflicts with the base branch$`,
		`^a worktree is created at the base tip with the conflict left in files$`,
		`^the fix-merge step resolves the conflict$`,
		`^the base branch gains exactly one squashed commit containing the resolution$`,
		`^the worktree is removed$`,
		`^the fix-merge step fails to resolve the conflict$`,
		`^one repo's run branch conflicts with its base branch$`,
		`^the clean repo lands as one squashed commit without a worktree$`,
		`^the conflicting repo lands as one squashed commit after fix-merge$`,
		`^the module has created a conflict worktree for it$`,
		`^the host workflow calls discard-result$`,
		`^the host git version is 2\.37$`,
		`^the user runs "cloche doctor"$`,
		`^the doctor reports a git version failure mentioning 2\.38$`,
	}
	for _, re := range l2 {
		ctx.Step(re, gtmPendingL2)
	}
}
