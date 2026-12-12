package grpc

import (
	"fmt"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestClaimLane_OverlappingCallsGetDistinctLanes_SequentialReuseLaneZero(t *testing.T) {
	d := &DaemonExecutor{}
	a, relA := d.claimLane("dream")
	b, relB := d.claimLane("dream")
	other, relO := d.claimLane("other")
	assert.Equal(t, 0, a)
	assert.Equal(t, 1, b)
	assert.Equal(t, 0, other, "lanes are per workflow")
	relA()
	relB()
	relO()
	c, relC := d.claimLane("dream")
	defer relC()
	assert.Equal(t, 0, c, "a call after the others finished reuses the first container")
}

func TestTrackPoolKey_Concurrent(t *testing.T) {
	d := &DaemonExecutor{}
	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			d.trackPoolKey(fmt.Sprintf("att:box%d:img", i))
			d.containerPoolKeys("box1")
		}()
	}
	wg.Wait()
	assert.Len(t, d.trackedPoolKeys(), 50)
}
