package metadata

import (
	"encoding/json"
	"strings"
	"testing"

	metadatasdk "github.com/domainry/domainry-metadata-sdk"
	"github.com/domainry/domainry-metadata/internal/monitoringmodel"
	monitoringcontract "github.com/domainry/domainry-monitoring-sdk/contract"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
)

func TestProjectionTraceAndDetailUseOpaqueInstallationScopedSelector(t *testing.T) {
	database, store := localizedTextTestStore(t)
	recorder := metadataTraceRecorder(t)
	traceID, _ := trace.TraceIDFromHex("4bf92f3577b34da6a3ce929d0e0e4736")
	spanID, _ := trace.SpanIDFromHex("00f067aa0ba902b7")
	parent := trace.ContextWithSpanContext(t.Context(), trace.NewSpanContext(trace.SpanContextConfig{TraceID: traceID, SpanID: spanID, TraceFlags: trace.FlagsSampled}))
	projection := metadatasdk.ProjectionSnapshot{
		Owner: metadatasdk.DefinitionOwnerIdentity, SchemaVersion: "1", SourceKind: "project_model", SourceID: "private-source-id",
		Definitions: []metadatasdk.Definition{{
			ResourceType: "identity_profile_binding", ResourceKey: "private-definition-key", Name: "Private definition name",
			Payload: json.RawMessage(`{"credential":"private-payload"}`),
		}},
	}
	if err := store.SyncProjection(parent, projection); err != nil {
		t.Fatal(err)
	}
	executionID := monitoringmodel.ProjectionExecutionID("test-installation", projection.Owner, projection.SourceKind, projection.SourceID)
	ended := recorder.Ended()
	if len(ended) != 1 || ended[0].Name() != monitoringmodel.MetadataProjectionSyncOperation || ended[0].SpanKind() != trace.SpanKindInternal || ended[0].Parent().TraceID() != traceID || ended[0].Parent().SpanID() != spanID {
		t.Fatalf("spans=%+v", ended)
	}
	attributes := metadataTraceAttributes(ended[0].Attributes())
	if attributes["domainry.execution_id"] != executionID || attributes["domainry.content.reference"] != monitoringmodel.ProjectionContentReference(executionID) || attributes["domainry.outcome"] != "synchronized" {
		t.Fatalf("attributes=%v", attributes)
	}
	for _, forbidden := range []string{projection.SourceID, "private-definition-key", "Private definition name", "private-payload", "test-installation"} {
		for key, value := range attributes {
			if strings.Contains(key, forbidden) || strings.Contains(value, forbidden) {
				t.Fatalf("private value %q escaped into span: %v", forbidden, attributes)
			}
		}
	}

	request := monitoringcontract.TraceDetailRequest{
		ContractVersion: monitoringcontract.TraceDetailContractVersion, Owner: metadataTraceDetailOwner,
		OwnerExecutionID: executionID, ContentReference: monitoringmodel.ProjectionContentReference(executionID),
		SpanKind: metadataTraceDetailSpanKind, OperationKey: monitoringmodel.MetadataProjectionSyncOperation,
	}
	principal := monitoringcontract.TraceDetailPrincipal{WorkspaceID: "workspace-a", SubjectID: "operator-a", RequestID: "0123456789abcdef0123456789abcdef"}
	detail, err := store.MetadataTraceDetail(t.Context(), request, principal)
	if err != nil || detail.ValidateFor(request) != nil {
		t.Fatalf("detail=%+v err=%v", detail, err)
	}
	encoded, _ := json.Marshal(detail)
	text := string(encoded)
	for _, forbidden := range []string{projection.SourceID, projection.SourceKind, "private-definition-key", "Private definition name", "private-payload", "test-installation", principal.WorkspaceID, principal.SubjectID} {
		if strings.Contains(text, forbidden) {
			t.Fatalf("private/internal value %q escaped into detail: %s", forbidden, text)
		}
	}
	for _, required := range []string{"scope_kind", "installation", "workspace_content_included", "projected_definition_count", "status_counts", "resource_kind_counts"} {
		if !strings.Contains(text, required) {
			t.Fatalf("authorized evidence %q missing: %s", required, text)
		}
	}

	otherInstallation := NewDefinitionStore(database, store.dialect, "other-installation")
	if _, err = otherInstallation.MetadataTraceDetail(t.Context(), request, principal); monitoringcontract.TraceDetailErrorCodeOf(err) != monitoringcontract.TraceDetailErrorNotFound {
		t.Fatalf("cross-installation lookup err=%v", err)
	}
	request.ContentReference = monitoringmodel.ProjectionContentReference("invented")
	if _, err = store.MetadataTraceDetail(t.Context(), request, principal); monitoringcontract.TraceDetailErrorCodeOf(err) != monitoringcontract.TraceDetailErrorNotFound {
		t.Fatalf("forged reference err=%v", err)
	}
}

func TestProjectionTraceSelectorUpdatesInPlaceAndSectionsAreBounded(t *testing.T) {
	database, store := localizedTextTestStore(t)
	projection := metadatasdk.ProjectionSnapshot{Owner: metadatasdk.DefinitionOwnerIdentity, SchemaVersion: "1", SourceKind: "project_model", SourceID: "project"}
	if err := store.SyncProjection(t.Context(), projection); err != nil {
		t.Fatal(err)
	}
	projection.SchemaVersion = "2"
	if err := store.SyncProjection(t.Context(), projection); err != nil {
		t.Fatal(err)
	}
	var count int
	var schemaVersion string
	if err := database.QueryRowContext(t.Context(), `SELECT COUNT(*), MAX(schema_version) FROM _metadata_trace_executions`).Scan(&count, &schemaVersion); err != nil || count != 1 || schemaVersion != "2" {
		t.Fatalf("trace selectors=%d schema=%q err=%v", count, schemaVersion, err)
	}
	section, err := metadataTraceDetailSection("catalog", "Catalog", map[string]any{"value": strings.Repeat("x", monitoringcontract.TraceDetailMaxSectionBytes+1)})
	if err != nil || !section.Truncated || section.Validate() != nil {
		t.Fatalf("bounded section=%+v err=%v", section, err)
	}
}

func metadataTraceRecorder(t *testing.T) *tracetest.SpanRecorder {
	t.Helper()
	previous := otel.GetTracerProvider()
	recorder := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	otel.SetTracerProvider(provider)
	t.Cleanup(func() {
		_ = provider.Shutdown(t.Context())
		otel.SetTracerProvider(previous)
	})
	return recorder
}

func metadataTraceAttributes(values []attribute.KeyValue) map[string]string {
	out := make(map[string]string, len(values))
	for _, value := range values {
		out[string(value.Key)] = value.Value.AsString()
	}
	return out
}
