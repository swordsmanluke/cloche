package docker

import "testing"

// UseFakeSidecar lets the external test package replace the sidecar's image
// build and check with a fake.
func UseFakeSidecar(t *testing.T) { useFakeSidecar(t) }
