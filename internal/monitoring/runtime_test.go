package monitoring

import (
	"errors"
	"testing"
	"time"
)

func TestRuntimeStateKeepsBoundedProjectionCallOutcomes(t *testing.T) {
	state := NewRuntimeState()
	state.RecordProjection(2*time.Second, nil)
	state.RecordProjection(time.Second, errors.New("projection failed"))
	snapshot := state.Snapshot(time.Now().UTC())
	if snapshot.Projection.Total != 2 || snapshot.Projection.Failures != 1 || snapshot.Projection.LatencyTotal != 3*time.Second || snapshot.Projection.Window != 5*time.Minute {
		t.Fatalf("snapshot=%+v", snapshot)
	}
}
