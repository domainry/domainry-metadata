package metadata

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/domainry/domainry-metadata/internal/monitoringmodel"
	"github.com/domainry/domainry-orm/query"
)

const (
	definitionTable        = "_definitions"
	definitionVersionTable = "_definition_versions"
)

func (s DefinitionStore) MetadataMonitoringSnapshot(ctx context.Context, _ time.Time) (monitoringmodel.PersistenceSnapshot, error) {
	if err := s.validate(); err != nil {
		return monitoringmodel.PersistenceSnapshot{}, err
	}
	currentVersionMatch := query.And(
		query.EqualExpressions(query.QualifiedColumn("d", "current_version_id"), query.QualifiedColumn("v", "version_id")),
		query.EqualExpressions(query.QualifiedColumn("d", "installation_id"), query.QualifiedColumn("v", "installation_id")),
		query.EqualExpressions(query.QualifiedColumn("d", "owner"), query.QualifiedColumn("v", "owner")),
		query.EqualExpressions(query.QualifiedColumn("d", "kind"), query.QualifiedColumn("v", "kind")),
		query.EqualExpressions(query.QualifiedColumn("d", "definition_key"), query.QualifiedColumn("v", "definition_key")),
		query.EqualExpressions(query.QualifiedColumn("d", "schema_version"), query.QualifiedColumn("v", "schema_version")),
		query.EqualExpressions(query.QualifiedColumn("d", "schema_hash"), query.QualifiedColumn("v", "schema_hash")),
		query.EqualExpressions(query.QualifiedColumn("d", "payload_json"), query.QualifiedColumn("v", "payload_json")),
	)
	one, zero := int64(1), int64(0)
	drifted := query.IsNullExpression(query.QualifiedColumn("v", "version_id"))
	statement, args, err := query.NewSelectBuilder(s.dialect, definitionTable).Alias("d").Projections(
		query.Project(query.Count(query.QualifiedColumn("d", "id"))),
		query.Project(query.Coalesce(query.Sum(query.CaseWhen(drifted, one).Else(zero)), query.Value(zero))),
	).Join(query.LeftJoin(definitionVersionTable, "v", currentVersionMatch)).Where(
		query.EqualValue(query.QualifiedColumn("d", "installation_id"), s.installationID),
	).Build()
	if err != nil {
		return monitoringmodel.PersistenceSnapshot{}, err
	}
	var snapshot monitoringmodel.PersistenceSnapshot
	if err := s.database.QueryRowContext(ctx, statement, args...).Scan(&snapshot.CatalogRows, &snapshot.DriftRows); err != nil {
		return monitoringmodel.PersistenceSnapshot{}, fmt.Errorf("aggregate Metadata projection integrity: %w", err)
	}
	versionIdentity := query.And(
		query.EqualExpressions(query.QualifiedColumn("d", "installation_id"), query.QualifiedColumn("v", "installation_id")),
		query.EqualExpressions(query.QualifiedColumn("d", "owner"), query.QualifiedColumn("v", "owner")),
		query.EqualExpressions(query.QualifiedColumn("d", "kind"), query.QualifiedColumn("v", "kind")),
		query.EqualExpressions(query.QualifiedColumn("d", "definition_key"), query.QualifiedColumn("v", "definition_key")),
	)
	lagging := query.NewSelectBuilder(s.dialect, definitionTable).Alias("d").Projections(
		query.ProjectAs(query.QualifiedColumn("d", "id"), "definition_id"),
		query.ProjectAs(query.Min(query.QualifiedColumn("v", "created_at")), "lag_started_at"),
	).Join(query.InnerJoin(definitionVersionTable, "v", versionIdentity)).Where(query.And(
		query.EqualValue(query.QualifiedColumn("d", "installation_id"), s.installationID),
		query.EqualValue(query.QualifiedColumn("d", "status"), "active"),
		query.GreaterThanExpressions(query.QualifiedColumn("v", "created_at"), query.QualifiedColumn("d", "updated_at")),
	)).GroupBy(query.QualifiedColumn("d", "id"))
	lagStatement, lagArgs, err := query.NewSelectFromSubquery(s.dialect, lagging, "lag").Projections(
		query.Project(query.CountAll()), query.Project(query.Min(query.QualifiedColumn("lag", "lag_started_at"))),
	).Build()
	if err != nil {
		return monitoringmodel.PersistenceSnapshot{}, err
	}
	var oldest sql.NullInt64
	if err := s.database.QueryRowContext(ctx, lagStatement, lagArgs...).Scan(&snapshot.LaggedRows, &oldest); err != nil {
		return monitoringmodel.PersistenceSnapshot{}, fmt.Errorf("aggregate Metadata projection lag: %w", err)
	}
	if oldest.Valid {
		snapshot.OldestLagAt = time.UnixMilli(oldest.Int64).UTC()
	}
	return snapshot, nil
}
