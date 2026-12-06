package features_test

import "github.com/cucumber/godog"

// Step definitions for clocheinclude.feature. Every step is pending until the
// layer named in its comment implements it: L1 covers the validate/doctor
// surface, L2 covers copy-in, the overrides manifest and result dropping.

func init() { registerScenarios(initClocheIncludeScenarios) }

func initClocheIncludeScenarios(ctx *godog.ScenarioContext) {
	ctx.Step(`^a project whose git does not track "([^"]*)"$`, clocheIncludeStep0)
	ctx.Step(`^"([^"]*)" contains "([^"]*)"$`, clocheIncludeStep1)
	ctx.Step(`^a run starts$`, clocheIncludeStep2)
	ctx.Step(`^"([^"]*)" exists in the container workspace with its host content$`, clocheIncludeStep3)
	ctx.Step(`^"([^"]*)" is owned by the agent user$`, clocheIncludeStep4)
	ctx.Step(`^a project whose .gitignore ignores "([^"]*)"$`, clocheIncludeStep5)
	ctx.Step(`^"([^"]*)" exists in the container workspace$`, clocheIncludeStep6)
	ctx.Step(`^a project with an untracked file "([^"]*)" that "([^"]*)" does not name$`, clocheIncludeStep7)
	ctx.Step(`^a run starts from a clean snapshot$`, clocheIncludeStep8)
	ctx.Step(`^"([^"]*)" does not exist in the container workspace$`, clocheIncludeStep9)
	ctx.Step(`^untracked files "([^"]*)" and "([^"]*)"$`, clocheIncludeStep10)
	ctx.Step(`^"([^"]*)" contains "([^"]*)" and "([^"]*)"$`, clocheIncludeStep11)
	ctx.Step(`^an untracked file "([^"]*)" named in "([^"]*)"$`, clocheIncludeStep12)
	ctx.Step(`^a run finishes without modifying "([^"]*)"$`, clocheIncludeStep13)
	ctx.Step(`^the result branch does not contain "([^"]*)"$`, clocheIncludeStep14)
	ctx.Step(`^a run modifies "([^"]*)" and finishes$`, clocheIncludeStep15)
	ctx.Step(`^the host copy of "([^"]*)" is byte-for-byte unchanged$`, clocheIncludeStep16)
	ctx.Step(`^the project directory has no new files from the run$`, clocheIncludeStep17)
	ctx.Step(`^a tracked file "([^"]*)" that "([^"]*)" also names$`, clocheIncludeStep18)
	ctx.Step(`^"([^"]*)" in the container is the committed version$`, clocheIncludeStep19)
	ctx.Step(`^the result branch shows no change to "([^"]*)"$`, clocheIncludeStep20)
	ctx.Step(`^"([^"]*)" names an untracked symlink "([^"]*)" pointing outside the project$`, clocheIncludeStep21)
	ctx.Step(`^no file from outside the project directory is present in the container workspace$`, clocheIncludeStep22)
	ctx.Step(`^a multi-repo project with repository path "([^"]*)"$`, clocheIncludeStep23)
	ctx.Step(`^"([^"]*)" is untracked in that repository$`, clocheIncludeStep24)
	ctx.Step(`^a project whose "([^"]*)" has one pattern matching no file and one naming a tracked path$`, clocheIncludeStep25)
	ctx.Step(`^the user runs "([^"]*)"$`, clocheIncludeStep26)
	ctx.Step(`^the output warns that the first pattern matches nothing$`, clocheIncludeStep27)
	ctx.Step(`^the output warns that the second pattern names a tracked path$`, clocheIncludeStep28)
	ctx.Step(`^a project whose "([^"]*)" names only existing untracked files$`, clocheIncludeStep29)
	ctx.Step(`^the output contains no "([^"]*)" warnings$`, clocheIncludeStep30)
}

func clocheIncludeStep0(a0 string) error {
	return godog.ErrPending // pending: L2
}

func clocheIncludeStep1(a0 string, a1 string) error {
	return godog.ErrPending // pending: L2
}

func clocheIncludeStep2() error {
	return godog.ErrPending // pending: L2
}

func clocheIncludeStep3(a0 string) error {
	return godog.ErrPending // pending: L2
}

func clocheIncludeStep4(a0 string) error {
	return godog.ErrPending // pending: L2
}

func clocheIncludeStep5(a0 string) error {
	return godog.ErrPending // pending: L2
}

func clocheIncludeStep6(a0 string) error {
	return godog.ErrPending // pending: L2
}

func clocheIncludeStep7(a0 string, a1 string) error {
	return godog.ErrPending // pending: L2
}

func clocheIncludeStep8() error {
	return godog.ErrPending // pending: L2
}

func clocheIncludeStep9(a0 string) error {
	return godog.ErrPending // pending: L2
}

func clocheIncludeStep10(a0 string, a1 string) error {
	return godog.ErrPending // pending: L2
}

func clocheIncludeStep11(a0 string, a1 string, a2 string) error {
	return godog.ErrPending // pending: L2
}

func clocheIncludeStep12(a0 string, a1 string) error {
	return godog.ErrPending // pending: L2
}

func clocheIncludeStep13(a0 string) error {
	return godog.ErrPending // pending: L2
}

func clocheIncludeStep14(a0 string) error {
	return godog.ErrPending // pending: L2
}

func clocheIncludeStep15(a0 string) error {
	return godog.ErrPending // pending: L2
}

func clocheIncludeStep16(a0 string) error {
	return godog.ErrPending // pending: L2
}

func clocheIncludeStep17() error {
	return godog.ErrPending // pending: L2
}

func clocheIncludeStep18(a0 string, a1 string) error {
	return godog.ErrPending // pending: L2
}

func clocheIncludeStep19(a0 string) error {
	return godog.ErrPending // pending: L2
}

func clocheIncludeStep20(a0 string) error {
	return godog.ErrPending // pending: L2
}

func clocheIncludeStep21(a0 string, a1 string) error {
	return godog.ErrPending // pending: L2
}

func clocheIncludeStep22() error {
	return godog.ErrPending // pending: L2
}

func clocheIncludeStep23(a0 string) error {
	return godog.ErrPending // pending: L2
}

func clocheIncludeStep24(a0 string) error {
	return godog.ErrPending // pending: L2
}

func clocheIncludeStep25(a0 string) error {
	return godog.ErrPending // pending: L1
}

func clocheIncludeStep26(a0 string) error {
	return godog.ErrPending // pending: L1
}

func clocheIncludeStep27() error {
	return godog.ErrPending // pending: L1
}

func clocheIncludeStep28() error {
	return godog.ErrPending // pending: L1
}

func clocheIncludeStep29(a0 string) error {
	return godog.ErrPending // pending: L1
}

func clocheIncludeStep30(a0 string) error {
	return godog.ErrPending // pending: L1
}
