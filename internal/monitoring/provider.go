package monitoring

import (
	"context"
	"fmt"
	"math"
	"time"

	"github.com/domainry/domainry-metadata/internal/monitoringmodel"
	monitoringcontract "github.com/domainry/domainry-monitoring-sdk/contract"
	monitoringmodulehost "github.com/domainry/domainry-monitoring-sdk/modulehost"
)

const (
	ownerMetadata                       = "metadata"
	queueProjectionLag                  = "metadata.projection_lag"
	dependencyPersistence               = "metadata.persistence"
	dependencyProjectionIntegrity       = "metadata.projection_integrity"
	sloProjectionSuccess                = "metadata.projection_success"
	freshnessSeconds              int64 = 30
)

type PersistenceSource interface {
	MetadataMonitoringSnapshot(context.Context, time.Time) (monitoringmodel.PersistenceSnapshot, error)
}

type TraceDetailSource interface {
	MetadataTraceDetail(context.Context, monitoringcontract.TraceDetailRequest, monitoringcontract.TraceDetailPrincipal) (monitoringcontract.TraceDetail, error)
}

type Sources struct {
	Persistence PersistenceSource
	Runtime     func() monitoringmodel.RuntimeSnapshot
}

type Provider struct {
	sources    Sources
	descriptor monitoringcontract.OwnerDescriptor
	now        func() time.Time
}

func NewProvider(sources Sources) (*Provider, error) {
	if sources.Persistence == nil {
		return nil, fmt.Errorf("Metadata monitoring persistence source is required")
	}
	descriptor := monitoringcontract.SealOwnerDescriptor(monitoringcontract.OwnerDescriptor{
		Owner: ownerMetadata, Module: ownerMetadata, Service: "domainry-metadata", Topology: "module", FreshnessSeconds: freshnessSeconds,
		QueueKeys: []string{queueProjectionLag}, DependencyKeys: []string{dependencyPersistence, dependencyProjectionIntegrity}, SLOKeys: []string{sloProjectionSuccess},
	})
	return &Provider{sources: sources, descriptor: descriptor, now: func() time.Time { return time.Now().UTC() }}, nil
}

func (provider *Provider) Descriptor() monitoringcontract.OwnerDescriptor { return provider.descriptor }

func (provider *Provider) ResolveTraceDetail(ctx context.Context, request monitoringcontract.TraceDetailRequest, principal monitoringcontract.TraceDetailPrincipal) (monitoringcontract.TraceDetail, error) {
	if err := request.Validate(); err != nil || request.Owner != ownerMetadata {
		return monitoringcontract.TraceDetail{}, monitoringcontract.NewTraceDetailError(monitoringcontract.TraceDetailErrorInvalid, err)
	}
	if err := principal.Validate(); err != nil {
		return monitoringcontract.TraceDetail{}, monitoringcontract.NewTraceDetailError(monitoringcontract.TraceDetailErrorDenied, err)
	}
	source, ok := provider.sources.Persistence.(TraceDetailSource)
	if !ok || source == nil {
		return monitoringcontract.TraceDetail{}, monitoringcontract.NewTraceDetailError(monitoringcontract.TraceDetailErrorUnavailable, nil)
	}
	detail, err := source.MetadataTraceDetail(ctx, request, principal)
	if err != nil {
		return monitoringcontract.TraceDetail{}, err
	}
	if err := detail.ValidateFor(request); err != nil {
		return monitoringcontract.TraceDetail{}, monitoringcontract.NewTraceDetailError(monitoringcontract.TraceDetailErrorUnavailable, err)
	}
	return detail, nil
}

func (provider *Provider) Observe(ctx context.Context) (monitoringcontract.OwnerObservation, error) {
	observedAt := provider.now().UTC()
	persistence, err := provider.sources.Persistence.MetadataMonitoringSnapshot(ctx, observedAt)
	if err != nil {
		return monitoringcontract.OwnerObservation{}, err
	}
	runtime := monitoringmodel.RuntimeSnapshot{}
	if provider.sources.Runtime != nil {
		runtime = provider.sources.Runtime()
	}
	observation := monitoringcontract.OwnerObservation{
		Descriptor: provider.descriptor, ObservedAt: observedAt,
		Queues:       []monitoringcontract.QueueObservation{projectionLagQueue(persistence, observedAt)},
		Dependencies: []monitoringcontract.DependencyObservation{persistenceDependency(runtime, observedAt), projectionIntegrityDependency(persistence, observedAt)},
		SLOInputs:    []monitoringcontract.SLOInput{projectionSuccessSLO(runtime, observedAt)},
	}
	observation.Status = metadataStatus(observation)
	return observation.Normalize(), nil
}

func persistenceDependency(runtime monitoringmodel.RuntimeSnapshot, observedAt time.Time) monitoringcontract.DependencyObservation {
	window := runtime.Projection.Window
	if window <= 0 {
		window = monitoringmodel.ObservationWindow
	}
	out := monitoringcontract.DependencyObservation{
		Key: dependencyPersistence, Owner: ownerMetadata, Kind: "database_projection", Required: true,
		Meta: monitoringcontract.AvailableMeta(observedAt, "metadata_projection_calls", "state", int64(window.Seconds())), State: monitoringcontract.DependencyAvailable,
	}
	if runtime.Projection.Total > 0 {
		ratio := float64(runtime.Projection.Failures) / float64(runtime.Projection.Total)
		out.ErrorRatio = monitoringcontract.Number(ratio)
		out.LatencySeconds = monitoringcontract.Number(runtime.Projection.LatencyTotal.Seconds() / float64(runtime.Projection.Total))
		if ratio > .01 {
			out.State = monitoringcontract.DependencyDegraded
		}
	}
	return out
}

func projectionLagQueue(snapshot monitoringmodel.PersistenceSnapshot, observedAt time.Time) monitoringcontract.QueueObservation {
	state := monitoringcontract.QueueStateStable
	if snapshot.LaggedRows > 0 {
		state = monitoringcontract.QueueStateNotConverging
	}
	out := monitoringcontract.QueueObservation{
		Key: queueProjectionLag, Owner: ownerMetadata,
		Meta:  monitoringcontract.AvailableMeta(observedAt, "metadata_definition_versions", "definitions", 0),
		Depth: monitoringcontract.Number(float64(snapshot.LaggedRows)), State: state,
	}
	if !snapshot.OldestLagAt.IsZero() {
		out.OldestAgeSeconds = monitoringcontract.Number(math.Max(observedAt.Sub(snapshot.OldestLagAt).Seconds(), 0))
	}
	return out
}

func projectionIntegrityDependency(snapshot monitoringmodel.PersistenceSnapshot, observedAt time.Time) monitoringcontract.DependencyObservation {
	out := monitoringcontract.DependencyObservation{
		Key: dependencyProjectionIntegrity, Owner: ownerMetadata, Kind: "catalog_integrity", Required: true,
		Meta: monitoringcontract.AvailableMeta(observedAt, "metadata_definition_catalog", "state", 0), State: monitoringcontract.DependencyAvailable,
	}
	if snapshot.CatalogRows > 0 {
		out.ErrorRatio = monitoringcontract.Number(float64(snapshot.DriftRows) / float64(snapshot.CatalogRows))
	}
	if snapshot.DriftRows > 0 {
		out.State = monitoringcontract.DependencyDegraded
	}
	return out
}

func projectionSuccessSLO(runtime monitoringmodel.RuntimeSnapshot, observedAt time.Time) monitoringcontract.SLOInput {
	window := runtime.Projection.Window
	if window <= 0 {
		window = monitoringmodel.ObservationWindow
	}
	return monitoringcontract.SLOInput{
		Key: sloProjectionSuccess, Owner: ownerMetadata,
		Meta:      monitoringcontract.AvailableMeta(observedAt, "metadata_projection_calls", "projections", int64(window.Seconds())),
		Objective: monitoringcontract.Number(.99), Total: monitoringcontract.Number(float64(runtime.Projection.Total)),
		Good: monitoringcontract.Number(float64(runtime.Projection.Total - runtime.Projection.Failures)), Bad: monitoringcontract.Number(float64(runtime.Projection.Failures)),
	}
}

func metadataStatus(observation monitoringcontract.OwnerObservation) monitoringcontract.OwnerStatus {
	for _, dependency := range observation.Dependencies {
		if dependency.Required && dependency.State == monitoringcontract.DependencyUnavailable {
			return monitoringcontract.OwnerStatusUnavailable
		}
		if dependency.Required && dependency.State != monitoringcontract.DependencyAvailable {
			return monitoringcontract.OwnerStatusDegraded
		}
	}
	for _, queue := range observation.Queues {
		if queue.State == monitoringcontract.QueueStateNotConverging || queue.State == monitoringcontract.QueueStateGrowing {
			return monitoringcontract.OwnerStatusDegraded
		}
	}
	for _, slo := range observation.SLOInputs {
		if slo.Total != nil && slo.Bad != nil && *slo.Total > 0 && *slo.Bad / *slo.Total > .01 {
			return monitoringcontract.OwnerStatusDegraded
		}
	}
	return monitoringcontract.OwnerStatusHealthy
}

var _ monitoringmodulehost.Provider = (*Provider)(nil)
var _ monitoringmodulehost.TraceDetailResolver = (*Provider)(nil)
