package metadata

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"strings"
	"time"

	"github.com/domainry/domainry-metadata/internal/monitoringmodel"
	monitoringcontract "github.com/domainry/domainry-monitoring-sdk/contract"
	"github.com/domainry/domainry-orm/query"
)

const (
	metadataTraceDetailOwner          = "metadata"
	metadataTraceDetailSpanKind       = "metadata"
	metadataTraceDetailMaxCountGroups = 64
)

type metadataProjectionTrace struct {
	Owner                    string
	SourceKind               string
	SourceID                 string
	SchemaVersion            string
	ProjectedDefinitionCount int64
	SynchronizedAt           int64
}

type metadataTraceDetailCount struct {
	Key   string `json:"key"`
	Count int64  `json:"count"`
}

func (s DefinitionStore) MetadataTraceDetail(ctx context.Context, request monitoringcontract.TraceDetailRequest, principal monitoringcontract.TraceDetailPrincipal) (monitoringcontract.TraceDetail, error) {
	if err := s.validate(); err != nil {
		return monitoringcontract.TraceDetail{}, metadataTraceDetailError(monitoringcontract.TraceDetailErrorUnavailable, err)
	}
	if err := request.Validate(); err != nil || request.Owner != metadataTraceDetailOwner || request.SpanKind != metadataTraceDetailSpanKind || request.OperationKey != monitoringmodel.MetadataProjectionSyncOperation || strings.TrimSpace(request.OwnerExecutionID) == "" || request.Attempt != nil || request.Step != nil {
		return monitoringcontract.TraceDetail{}, metadataTraceDetailError(monitoringcontract.TraceDetailErrorInvalid, err)
	}
	if err := principal.Validate(); err != nil {
		return monitoringcontract.TraceDetail{}, metadataTraceDetailError(monitoringcontract.TraceDetailErrorDenied, err)
	}
	// Metadata definitions are installation-scoped rather than workspace rows.
	// Runtime binds this store/resolver to one installation; the authenticated
	// workspace principal is validated here, while no workspace content or
	// identity is selected or returned by this projection detail.
	if request.ContentReference != monitoringmodel.ProjectionContentReference(request.OwnerExecutionID) {
		return monitoringcontract.TraceDetail{}, metadataTraceDetailError(monitoringcontract.TraceDetailErrorNotFound, nil)
	}
	projection, err := s.metadataProjectionTrace(ctx, request.OwnerExecutionID)
	if err == sql.ErrNoRows {
		return monitoringcontract.TraceDetail{}, metadataTraceDetailError(monitoringcontract.TraceDetailErrorNotFound, nil)
	}
	if err != nil {
		return monitoringcontract.TraceDetail{}, metadataTraceDetailError(monitoringcontract.TraceDetailErrorUnavailable, err)
	}
	if request.OwnerExecutionID != monitoringmodel.ProjectionExecutionID(s.installationID, projection.Owner, projection.SourceKind, projection.SourceID) {
		return monitoringcontract.TraceDetail{}, metadataTraceDetailError(monitoringcontract.TraceDetailErrorNotFound, nil)
	}
	statistics, err := s.metadataDefinitionTraceStatistics(ctx, projection)
	if err != nil {
		return monitoringcontract.TraceDetail{}, metadataTraceDetailError(monitoringcontract.TraceDetailErrorUnavailable, err)
	}
	projectionSection, err := metadataTraceDetailSection("projection", "Projection execution", map[string]any{
		"scope_kind": "installation", "workspace_content_included": false,
		"definition_owner": projection.Owner, "schema_version": projection.SchemaVersion,
		"projected_definition_count": projection.ProjectedDefinitionCount,
		"synchronized_at":            time.UnixMilli(projection.SynchronizedAt).UTC(),
	})
	if err != nil {
		return monitoringcontract.TraceDetail{}, metadataTraceDetailError(monitoringcontract.TraceDetailErrorUnavailable, err)
	}
	catalogSection, err := metadataTraceDetailSection("catalog", "Current definition catalog", statistics)
	if err != nil {
		return monitoringcontract.TraceDetail{}, metadataTraceDetailError(monitoringcontract.TraceDetailErrorUnavailable, err)
	}
	return monitoringcontract.TraceDetail{
		ContractVersion: monitoringcontract.TraceDetailContractVersion,
		Owner:           request.Owner, OwnerExecutionID: request.OwnerExecutionID, ContentReference: request.ContentReference,
		SpanKind: request.SpanKind, Title: "Metadata projection", Sections: []monitoringcontract.TraceDetailSection{projectionSection, catalogSection},
		Redacted: true, RetrievedAt: time.Now().UTC(),
	}, nil
}

func (s DefinitionStore) metadataProjectionTrace(ctx context.Context, executionID string) (metadataProjectionTrace, error) {
	statement, args, err := query.NewSelectBuilder(s.dialect, TraceExecutionTableName).Columns(
		"definition_owner", "source_kind", "source_id", "schema_version", "projected_definition_count", "synchronized_at",
	).Where(query.And(
		query.Equal("installation_id", s.installationID), query.Equal("trace_execution_id", executionID),
	)).Limit(1).Build()
	if err != nil {
		return metadataProjectionTrace{}, err
	}
	var value metadataProjectionTrace
	err = s.database.QueryRowContext(ctx, statement, args...).Scan(
		&value.Owner, &value.SourceKind, &value.SourceID, &value.SchemaVersion, &value.ProjectedDefinitionCount, &value.SynchronizedAt,
	)
	return value, err
}

func (s DefinitionStore) metadataDefinitionTraceStatistics(ctx context.Context, projection metadataProjectionTrace) (map[string]any, error) {
	identity := query.And(
		query.Equal("installation_id", s.installationID), query.Equal("owner", projection.Owner),
		query.Equal("source_kind", projection.SourceKind), query.Equal("source_id", projection.SourceID),
	)
	statement, args, err := query.NewSelectBuilder(s.dialect, definitionTable).Projections(
		query.Project(query.Count(query.Column("id"))), query.Project(query.Min(query.Column("created_at"))), query.Project(query.Max(query.Column("updated_at"))),
	).Where(identity).Build()
	if err != nil {
		return nil, err
	}
	var total int64
	var oldest, newest sql.NullInt64
	if err := s.database.QueryRowContext(ctx, statement, args...).Scan(&total, &oldest, &newest); err != nil {
		return nil, err
	}
	statusCounts, statusComplete, err := s.metadataDefinitionTraceCounts(ctx, identity, "status")
	if err != nil {
		return nil, err
	}
	kindCounts, kindComplete, err := s.metadataDefinitionTraceCounts(ctx, identity, "kind")
	if err != nil {
		return nil, err
	}
	statistics := map[string]any{
		"total_definitions": total, "status_counts": statusCounts, "status_counts_complete": statusComplete,
		"resource_kind_counts": kindCounts, "resource_kind_counts_complete": kindComplete,
	}
	if oldest.Valid {
		statistics["oldest_created_at"] = time.UnixMilli(oldest.Int64).UTC()
	}
	if newest.Valid {
		statistics["newest_updated_at"] = time.UnixMilli(newest.Int64).UTC()
	}
	return statistics, nil
}

func (s DefinitionStore) metadataDefinitionTraceCounts(ctx context.Context, identity query.Predicate, column string) ([]metadataTraceDetailCount, bool, error) {
	statement, args, err := query.NewSelectBuilder(s.dialect, definitionTable).Projections(
		query.Project(query.Column(column)), query.Project(query.Count(query.Column("id"))),
	).Where(identity).GroupBy(query.Column(column)).OrderBy(query.Ascending(column)).Limit(metadataTraceDetailMaxCountGroups + 1).Build()
	if err != nil {
		return nil, false, err
	}
	rows, err := s.database.QueryContext(ctx, statement, args...)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	values := make([]metadataTraceDetailCount, 0, metadataTraceDetailMaxCountGroups)
	complete := true
	for rows.Next() {
		var value metadataTraceDetailCount
		if err := rows.Scan(&value.Key, &value.Count); err != nil {
			return nil, false, err
		}
		if len(values) == metadataTraceDetailMaxCountGroups {
			complete = false
			continue
		}
		values = append(values, value)
	}
	return values, complete, rows.Err()
}

func metadataTraceDetailSection(key, label string, value any) (monitoringcontract.TraceDetailSection, error) {
	payload, err := json.Marshal(value)
	if err != nil {
		return monitoringcontract.TraceDetailSection{}, err
	}
	originalBytes, truncated := int64(len(payload)), false
	if len(payload) > monitoringcontract.TraceDetailMaxSectionBytes {
		digest := sha256.Sum256(payload)
		payload, err = json.Marshal(map[string]any{"truncated": true, "original_bytes": originalBytes, "content_sha256": hex.EncodeToString(digest[:])})
		if err != nil {
			return monitoringcontract.TraceDetailSection{}, err
		}
		truncated = true
	}
	digest := sha256.Sum256(payload)
	return monitoringcontract.TraceDetailSection{
		Key: key, Label: label, MediaType: monitoringcontract.TraceDetailMediaTypeJSON, Content: payload,
		PayloadSHA256: hex.EncodeToString(digest[:]), OriginalBytes: originalBytes, Truncated: truncated,
		RedactionLabels: []string{"source_identity", "definition_identity", "definition_name", "definition_payload", "localized_text", "workspace_identity", "actor_identity"},
	}, nil
}

func metadataTraceDetailError(code monitoringcontract.TraceDetailErrorCode, err error) error {
	return monitoringcontract.NewTraceDetailError(code, err)
}
