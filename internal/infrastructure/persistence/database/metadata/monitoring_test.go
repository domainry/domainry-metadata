package metadata

import (
	"encoding/json"
	"testing"
	"time"

	metadatasdk "github.com/domainry/domainry-metadata-sdk"
	"github.com/domainry/domainry-orm/query"
)

func TestMetadataMonitoringSnapshotFindsActualVersionLagAndCatalogDrift(t *testing.T) {
	database, store := localizedTextTestStore(t)
	projection := metadatasdk.ProjectionSnapshot{
		Owner: metadatasdk.DefinitionOwnerIdentity, SchemaVersion: "1", SourceKind: "project_model", SourceID: "project",
		Definitions: []metadatasdk.Definition{
			{ResourceType: "identity_profile_binding", ResourceKey: "lagged", Payload: json.RawMessage(`{"key":"lagged"}`)},
			{ResourceType: "identity_profile_binding", ResourceKey: "drifted", Payload: json.RawMessage(`{"key":"drifted"}`)},
		},
	}
	if err := store.SyncProjection(t.Context(), projection); err != nil {
		t.Fatal(err)
	}
	lagStartedAt := time.Now().UTC().Add(time.Minute).Truncate(time.Millisecond)
	insert, args, err := query.NewInsertBuilder(store.dialect, definitionVersionTable).Columns(
		"version_id", "installation_id", "owner", "kind", "definition_key", "schema_version", "schema_hash", "payload_json", "created_at",
	).Values(
		"defver-lagged-v2", "test-installation", metadatasdk.DefinitionOwnerIdentity, "identity_profile_binding", "lagged", "2", "lagged-v2-hash", `{"key":"lagged","version":2}`, lagStartedAt.UnixMilli(),
	).Build()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := database.ExecContext(t.Context(), insert, args...); err != nil {
		t.Fatal(err)
	}
	update, args, err := query.NewUpdateBuilder(store.dialect, definitionTable).Set("current_version_id", "missing-version").Where(query.And(
		query.Equal("installation_id", "test-installation"), query.Equal("owner", metadatasdk.DefinitionOwnerIdentity), query.Equal("definition_key", "drifted"),
	)).Build()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := database.ExecContext(t.Context(), update, args...); err != nil {
		t.Fatal(err)
	}
	snapshot, err := store.MetadataMonitoringSnapshot(t.Context(), lagStartedAt.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.CatalogRows != 2 || snapshot.DriftRows != 1 || snapshot.LaggedRows != 1 || !snapshot.OldestLagAt.Equal(lagStartedAt) {
		t.Fatalf("snapshot=%+v", snapshot)
	}
}
