package web

// A fake source for the System page's Host section, for tests.

import "context"

// fakeSizeGB converts GB for the sample data.
func fakeSizeGB(gb float64) int64 { return int64(gb * (1 << 30)) }

// fakeHostResources returns fixed host figures.
type fakeHostResources struct {
	res HostResources
	err error
}

// NewFakeHostResources is a source that always returns res and err.
func NewFakeHostResources(res HostResources, err error) HostResourcesSource {
	return fakeHostResources{res: res, err: err}
}

func (f fakeHostResources) HostResources(context.Context) (HostResources, error) {
	return f.res, f.err
}
