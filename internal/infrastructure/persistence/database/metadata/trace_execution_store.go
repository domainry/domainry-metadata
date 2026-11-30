package metadata

import (
	"context"
	"database/sql"

	metadatasdk "github.com/domainry/domainry-metadata-sdk"
	"github.com/domainry/domainry-metadata-sdk/modulehost"
	"github.com/domainry/domainry-orm/query"
)

func (s DefinitionStore) recordProjectionTrace(ctx context.Context, executor modulehost.DBTX, snapshot metadatasdk.ProjectionSnapshot, executionID string, synchronizedAt int64) error {
	identity := query.And(
		query.Equal("installation_id", s.installationID),
		query.Equal("trace_execution_id", executionID),
	)
	lookup, args, err := query.NewSelectBuilder(s.dialect, TraceExecutionTableName).Columns("id").Where(identity).Limit(1).Build()
	if err != nil {
		return err
	}
	var id int64
	lookupErr := executor.QueryRowContext(ctx, lookup, args...).Scan(&id)
	if lookupErr != nil && lookupErr != sql.ErrNoRows {
		return lookupErr
	}
	if lookupErr == nil {
		update, updateArgs, err := query.NewUpdateBuilder(s.dialect, TraceExecutionTableName).
			Set("definition_owner", snapshot.Owner).
			Set("source_kind", snapshot.SourceKind).
			Set("source_id", snapshot.SourceID).
			Set("schema_version", snapshot.SchemaVersion).
			Set("projected_definition_count", int64(len(snapshot.Definitions))).
			Set("synchronized_at", synchronizedAt).
			Where(identity).Build()
		if err != nil {
			return err
		}
		_, err = executor.ExecContext(ctx, update, updateArgs...)
		return err
	}
	insert, insertArgs, err := query.NewInsertBuilder(s.dialect, TraceExecutionTableName).Columns(
		"installation_id", "trace_execution_id", "definition_owner", "source_kind", "source_id", "schema_version", "projected_definition_count", "synchronized_at",
	).Values(
		s.installationID, executionID, snapshot.Owner, snapshot.SourceKind, snapshot.SourceID, snapshot.SchemaVersion, int64(len(snapshot.Definitions)), synchronizedAt,
	).Build()
	if err != nil {
		return err
	}
	_, err = executor.ExecContext(ctx, insert, insertArgs...)
	return err
}
