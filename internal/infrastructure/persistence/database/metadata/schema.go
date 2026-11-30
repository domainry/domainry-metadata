package metadata

import (
	"fmt"

	"github.com/domainry/domainry-metadata/internal/infrastructure/persistence"

	"github.com/domainry/domainry-foundation/schemaownership"
	"github.com/domainry/domainry-metadata-sdk/modulehost"
	ormdialect "github.com/domainry/domainry-orm/dialect"
	ormschema "github.com/domainry/domainry-orm/schema"
)

const (
	MigrationOwner          = "metadata"
	LocalizedTextTableName  = "_metadata_localized_texts"
	TraceExecutionTableName = "_metadata_trace_executions"
)

func SchemaMigrations(driver, schema string) ([]modulehost.SchemaMigration, error) {
	parsed, err := ormdialect.Parse(driver)
	if err != nil {
		return nil, fmt.Errorf("Metadata database driver %q is unsupported: %w", driver, err)
	}
	dialect, err := ormdialect.New(parsed.Name())
	if err != nil {
		return nil, err
	}
	return SchemaMigrationsForDialect(dialect.WithSchema(schema), driver)
}

// SchemaMigrationsForDialect owns Metadata localization and the private,
// installation-scoped projection selector map. The shared Definition tables
// are installed by foundation/definition under their own migration owner.
func SchemaMigrationsForDialect(renderer modulehost.Dialect, driver string) ([]modulehost.SchemaMigration, error) {
	localized, _, err := ormschema.NewTableWithRequiredColumns(renderer, LocalizedTextTableName, physicalID()).IfNotExists().Columns(
		required("workspace_id", ormschema.TextKey(255)),
		required("entity_type", ormschema.TextKey(255)), required("entity_key", ormschema.TextKey(255)),
		required("property", ormschema.TextKey(255)), required("locale", ormschema.TextKey(255)),
		required("text", ormschema.LongText()), required("source_kind", ormschema.TextKey(255)),
		required("source_id", ormschema.TextKey(255)), required("created_at", ormschema.BigInt()),
		required("updated_at", ormschema.BigInt()),
	).PrimaryKey("id").Unique("workspace_id", "entity_type", "entity_key", "property", "locale").Build()
	if err != nil {
		return nil, fmt.Errorf("build %s: %w", LocalizedTextTableName, err)
	}
	localized, err = persistence.LocalizedTable(driver, renderer, localized)
	if err != nil {
		return nil, err
	}
	traceExecutions, _, err := ormschema.NewTableWithRequiredColumns(renderer, TraceExecutionTableName, physicalID()).IfNotExists().Columns(
		required("installation_id", ormschema.TextKey(255)), required("trace_execution_id", ormschema.TextKey(96)),
		required("definition_owner", ormschema.TextKey(64)), required("source_kind", ormschema.TextKey(255)),
		required("source_id", ormschema.TextKey(255)), required("schema_version", ormschema.TextKey(255)),
		required("projected_definition_count", ormschema.BigInt()), required("synchronized_at", ormschema.BigInt()),
	).PrimaryKey("id").Unique("installation_id", "trace_execution_id").Build()
	if err != nil {
		return nil, fmt.Errorf("build %s: %w", TraceExecutionTableName, err)
	}
	return []modulehost.SchemaMigration{{Version: 1, Name: "metadata_state", Statements: []string{localized, traceExecutions}}}, nil
}

func SchemaOwnership() []schemaownership.Table {
	return []schemaownership.Table{
		{
			Name: LocalizedTextTableName, Owner: MigrationOwner, Kind: schemaownership.KindDependent, WorkspaceScope: schemaownership.ScopeWorkspace,
			RetentionClass: schemaownership.RetentionProduct, PrimaryKey: []string{"id"},
			BoundedQueryPath: "workspace plus semantic localization identity; resource and projection reads may further constrain entity, property and locale",
			DeletionPolicy:   "authoritative source or resource replacement physically deletes stale localized rows in the same workspace and transaction",
		},
		{
			Name: TraceExecutionTableName, Owner: MigrationOwner, Kind: schemaownership.KindState, WorkspaceScope: schemaownership.ScopeInstallation,
			RetentionClass: schemaownership.RetentionInstallation, PrimaryKey: []string{"id"},
			BoundedQueryPath: "installation plus exact opaque trace execution identity",
			DeletionPolicy:   "one current selector per projection source; projection synchronization updates the existing selector and installation deletion removes it",
		},
	}
}

func required(name string, kind ormschema.ColumnType) ormschema.ColumnDefinition {
	return ormschema.Column(name, kind).NotNull()
}

func physicalID() ormschema.ColumnDefinition {
	return ormschema.Column("id", ormschema.BigInt()).NotNull().AutoIncrement()
}

func OwnedTables() []string { return schemaownership.Names(SchemaOwnership()) }
