package web

// Fake data behind the System page's Host section. Nothing here touches Docker
// or the host.
//
// TODO(wrapped_cloche-gta): replace fakeHostResources with real host readings
// (a later layer).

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

// sampleHostResources is the design's sample host.
func sampleHostResources() HostResources {
	return HostResources{
		DiskUsedBytes: fakeSizeGB(466), DiskTotalBytes: fakeSizeGB(512), DiskPercent: 91,
		ImagesBytes: fakeSizeGB(61), ContainersBytes: fakeSizeGB(38), RunLogsBytes: fakeSizeGB(9.2), DatabaseBytes: fakeSizeGB(2),
		CPUPercent: 34, MemoryUsedBytes: fakeSizeGB(19.5), MemoryTotalBytes: fakeSizeGB(32),
		Load1: 2.4, Load5: 2.1, Load15: 1.9,
	}
}
