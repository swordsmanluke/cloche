package qaconformance

import "embed"

// legacyStubModuleFS is the stub with the contracts the removed `cloche questions`
// called: a non-blocking ask, and read-answer from one question_id to
// a text answer_path. It does not pass the conformance suite; it exists for the
// host question-phase tests.
//
// TODO(wrapped_cloche-d6l): remove with host.RunQuestionPhase, which nothing reaches since `cloche questions` was removed.
//
//go:embed legacystubmodule
var legacyStubModuleFS embed.FS

// InstallLegacyStubModule is InstallStubModule for the old contracts.
func InstallLegacyStubModule(dir string) (string, error) {
	return installModule(legacyStubModuleFS, "legacystubmodule", dir)
}
