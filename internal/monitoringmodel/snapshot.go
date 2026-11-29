package monitoringmodel

import "time"

const ObservationWindow = 5 * time.Minute

type PersistenceSnapshot struct {
	CatalogRows int64
	DriftRows   int64
	LaggedRows  int64
	OldestLagAt time.Time
}

type ProjectionSnapshot struct {
	Window       time.Duration
	Total        int64
	Failures     int64
	LatencyTotal time.Duration
}

type RuntimeSnapshot struct {
	Projection ProjectionSnapshot
}

type ProjectionObserver interface {
	RecordProjection(time.Duration, error)
}
