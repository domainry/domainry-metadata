package monitoring

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"testing"
	"time"

	"github.com/domainry/domainry-metadata/internal/monitoringmodel"
	monitoringcontract "github.com/domainry/domainry-monitoring-sdk/contract"
)

type persistenceSourceStub struct {
	snapshot monitoringmodel.PersistenceSnapshot
}

func (source persistenceSourceStub) MetadataMonitoringSnapshot(context.Context, time.Time) (monitoringmodel.PersistenceSnapshot, error) {
	return source.snapshot, nil
}

type traceDetailPersistenceStub struct {
	persistenceSourceStub
	request   monitoringcontract.TraceDetailRequest
	principal monitoringcontract.TraceDetailPrincipal
}

func (source *traceDetailPersistenceStub) MetadataTraceDetail(_ context.Context, request monitoringcontract.TraceDetailRequest, principal monitoringcontract.TraceDetailPrincipal) (monitoringcontract.TraceDetail, error) {
	source.request, source.principal = request, principal
	content := json.RawMessage(`{"scope_kind":"installation"}`)
	digest := sha256.Sum256(content)
	return monitoringcontract.TraceDetail{
		ContractVersion: monitoringcontract.TraceDetailContractVersion, Owner: request.Owner,
		OwnerExecutionID: request.OwnerExecutionID, ContentReference: request.ContentReference, SpanKind: request.SpanKind,
		Title: "Metadata projection", Redacted: true, RetrievedAt: time.Now().UTC(),
		Sections: []monitoringcontract.TraceDetailSection{{
			Key: "projection", Label: "Projection", MediaType: monitoringcontract.TraceDetailMediaTypeJSON, Content: content,
			PayloadSHA256: hex.EncodeToString(digest[:]), OriginalBytes: int64(len(content)),
		}},
	}, nil
}

func TestProviderPublishesOnlyEvidenceBackedProjectionLagDriftAndFailures(t *testing.T) {
	now := time.Date(2026, time.November, 30, 10, 0, 0, 0, time.UTC)
	provider, err := NewProvider(Sources{
		Persistence: persistenceSourceStub{snapshot: monitoringmodel.PersistenceSnapshot{CatalogRows: 10, DriftRows: 2, LaggedRows: 3, OldestLagAt: now.Add(-15 * time.Minute)}},
		Runtime: func() monitoringmodel.RuntimeSnapshot {
			return monitoringmodel.RuntimeSnapshot{Projection: monitoringmodel.ProjectionSnapshot{Window: monitoringmodel.ObservationWindow, Total: 20, Failures: 2, LatencyTotal: 10 * time.Second}}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	provider.now = func() time.Time { return now }
	observation, err := provider.Observe(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err := observation.Validate(); err != nil {
		t.Fatal(err)
	}
	queue := observation.Queues[0]
	if queue.Key != queueProjectionLag || monitoringValue(queue.Depth) != 3 || monitoringValue(queue.OldestAgeSeconds) != 900 || queue.State != monitoringcontract.QueueStateNotConverging {
		t.Fatalf("queue=%+v", queue)
	}
	if len(observation.Dependencies) != 2 || observation.Dependencies[0].Key != dependencyPersistence || observation.Dependencies[0].State != monitoringcontract.DependencyDegraded || monitoringValue(observation.Dependencies[0].ErrorRatio) != .1 || monitoringValue(observation.Dependencies[0].LatencySeconds) != .5 {
		t.Fatalf("persistence=%+v", observation.Dependencies)
	}
	if observation.Dependencies[1].Key != dependencyProjectionIntegrity || observation.Dependencies[1].State != monitoringcontract.DependencyDegraded || monitoringValue(observation.Dependencies[1].ErrorRatio) != .2 {
		t.Fatalf("integrity=%+v", observation.Dependencies[1])
	}
	if observation.SLOInputs[0].Key != sloProjectionSuccess || monitoringValue(observation.SLOInputs[0].Total) != 20 || monitoringValue(observation.SLOInputs[0].Good) != 18 || monitoringValue(observation.SLOInputs[0].Bad) != 2 {
		t.Fatalf("slo=%+v", observation.SLOInputs[0])
	}
	if observation.Status != monitoringcontract.OwnerStatusDegraded {
		t.Fatalf("status=%s", observation.Status)
	}
}

func TestProviderRoutesTraceDetailOnlyToMetadataSource(t *testing.T) {
	source := &traceDetailPersistenceStub{}
	provider, err := NewProvider(Sources{Persistence: source})
	if err != nil {
		t.Fatal(err)
	}
	executionID := monitoringmodel.ProjectionExecutionID("installation", "identity", "project_model", "project")
	request := monitoringcontract.TraceDetailRequest{
		ContractVersion: monitoringcontract.TraceDetailContractVersion, Owner: ownerMetadata,
		OwnerExecutionID: executionID, ContentReference: monitoringmodel.ProjectionContentReference(executionID),
		SpanKind: "metadata", OperationKey: monitoringmodel.MetadataProjectionSyncOperation,
	}
	principal := monitoringcontract.TraceDetailPrincipal{WorkspaceID: "workspace-a", SubjectID: "operator", RequestID: "0123456789abcdef0123456789abcdef"}
	detail, err := provider.ResolveTraceDetail(t.Context(), request, principal)
	if err != nil || detail.OwnerExecutionID != request.OwnerExecutionID {
		t.Fatalf("detail=%+v err=%v", detail, err)
	}
	if source.request != request || source.principal != principal {
		t.Fatalf("source request=%+v principal=%+v", source.request, source.principal)
	}
	request.Owner = "knowledge"
	if _, err = provider.ResolveTraceDetail(t.Context(), request, principal); monitoringcontract.TraceDetailErrorCodeOf(err) != monitoringcontract.TraceDetailErrorInvalid {
		t.Fatalf("foreign owner err=%v", err)
	}
}

func monitoringValue(number *float64) float64 {
	if number == nil {
		return -1
	}
	return *number
}
