package monitoring

import (
	"sync"
	"time"

	"github.com/domainry/domainry-metadata/internal/monitoringmodel"
)

type projectionBucket struct {
	minute       int64
	total        int64
	failures     int64
	latencyNanos int64
}

// RuntimeState records actual synchronous source-snapshot and localized-text
// projection calls. Buckets are bounded and intentionally carry no owner,
// source, workspace, or resource dimensions.
type RuntimeState struct {
	mu      sync.Mutex
	buckets [6]projectionBucket
}

func NewRuntimeState() *RuntimeState { return &RuntimeState{} }

func (state *RuntimeState) RecordProjection(duration time.Duration, err error) {
	if state == nil {
		return
	}
	now := time.Now().UTC()
	minute := now.Unix() / 60
	index := int(minute % int64(len(state.buckets)))
	state.mu.Lock()
	bucket := &state.buckets[index]
	if bucket.minute != minute {
		*bucket = projectionBucket{minute: minute}
	}
	bucket.total++
	bucket.latencyNanos += duration.Nanoseconds()
	if err != nil {
		bucket.failures++
	}
	state.mu.Unlock()
}

func (state *RuntimeState) Snapshot(now time.Time) monitoringmodel.RuntimeSnapshot {
	if state == nil {
		return monitoringmodel.RuntimeSnapshot{}
	}
	cutoffMinute := now.UTC().Add(-monitoringmodel.ObservationWindow).Unix() / 60
	state.mu.Lock()
	defer state.mu.Unlock()
	out := monitoringmodel.RuntimeSnapshot{Projection: monitoringmodel.ProjectionSnapshot{Window: monitoringmodel.ObservationWindow}}
	for _, bucket := range state.buckets {
		if bucket.minute < cutoffMinute {
			continue
		}
		out.Projection.Total += bucket.total
		out.Projection.Failures += bucket.failures
		out.Projection.LatencyTotal += time.Duration(bucket.latencyNanos)
	}
	return out
}

var _ monitoringmodel.ProjectionObserver = (*RuntimeState)(nil)
