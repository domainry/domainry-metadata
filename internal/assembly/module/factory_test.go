package moduleassembly

import (
	"context"
	"database/sql"
	"testing"

	actioncontract "github.com/domainry/domainry-foundation/action"
	"github.com/domainry/domainry-foundation/modulehttp"
	metadatasdk "github.com/domainry/domainry-metadata-sdk"
	"github.com/domainry/domainry-metadata-sdk/modulehost"
	monitoringmodulehost "github.com/domainry/domainry-monitoring-sdk/modulehost"
	_ "modernc.org/sqlite"
)

type testHost struct {
	database  *sql.DB
	dialect   modulehost.Dialect
	registrar *testRegistrar
}

func (h testHost) Database() modulehost.Database             { return h.database }
func (h testHost) Dialect() modulehost.Dialect               { return h.dialect }
func (h testHost) Migrations() modulehost.MigrationRegistrar { return h.registrar }

type testRegistrar struct {
	database *sql.DB
	owner    string
}

func (*testRegistrar) Driver() string { return "sqlite" }
func (*testRegistrar) Schema() string { return "" }
func (r *testRegistrar) ApplyOwnedMigrations(ctx context.Context, owner string, migrations []modulehost.SchemaMigration) error {
	r.owner = owner
	for _, migration := range migrations {
		for _, statement := range migration.Statements {
			if _, err := r.database.ExecContext(ctx, statement); err != nil {
				return err
			}
		}
	}
	return nil
}

func TestFactoryComposesLayeredModuleAndUsesHostMigrationRegistrar(t *testing.T) {
	database, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	dialect, err := dialectForTest()
	if err != nil {
		t.Fatal(err)
	}
	registrar := &testRegistrar{database: database}
	binding, err := NewFactory().OpenModule(t.Context(), metadatasdk.ApplicationRef{InstallationID: "installation"}, testHost{database: database, dialect: dialect, registrar: registrar})
	if err != nil {
		t.Fatal(err)
	}
	if registrar.owner != "metadata" {
		t.Fatalf("migration owner=%q", registrar.owner)
	}
	if descriptor := binding.Descriptor(); descriptor.ProtocolVersion != metadatasdk.ProtocolVersionV1 || descriptor.Mode != "module" {
		t.Fatalf("descriptor=%+v", descriptor)
	}
	if err := binding.Descriptor().Validate(); err != nil {
		t.Fatal(err)
	}
	if binding.Definitions() == nil || binding.Localization() == nil || binding.Dictionaries() == nil || binding.Projection() == nil {
		t.Fatal("Metadata Binding business ports are incomplete")
	}
	monitoringBridge, ok := binding.(interface {
		MonitoringProvider() monitoringmodulehost.Provider
	})
	if !ok || monitoringBridge.MonitoringProvider() == nil {
		t.Fatal("Metadata Binding monitoring provider is unavailable")
	}
	if _, ok := monitoringBridge.MonitoringProvider().(monitoringmodulehost.TraceDetailResolver); !ok {
		t.Fatal("Metadata Binding monitoring bridge does not expose source-owned Trace details")
	}
	if err := binding.Projection().Sync(t.Context(), metadatasdk.ProjectionSnapshot{Owner: metadatasdk.DefinitionOwnerIdentity, SchemaVersion: "1", SourceKind: "test", SourceID: "test"}); err != nil {
		t.Fatal(err)
	}
	observation, err := monitoringBridge.MonitoringProvider().Observe(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err := observation.Validate(); err != nil {
		t.Fatal(err)
	}
	if len(observation.SLOInputs) != 1 || observation.SLOInputs[0].Total == nil || *observation.SLOInputs[0].Total != 1 {
		t.Fatalf("Metadata projection monitoring=%+v", observation)
	}
	provider, ok := binding.(interface{ HTTPAdapters() []modulehttp.Adapter })
	if !ok || len(provider.HTTPAdapters()) != 1 {
		t.Fatal("Metadata Binding HTTP Adapter is unavailable")
	}
	actionProvider, ok := binding.(actioncontract.Provider)
	if !ok {
		t.Fatal("Metadata Binding Action manifest is unavailable")
	}
	actions, err := actionProvider.AuthorizationActions()
	if err != nil || len(actions) != 7 {
		t.Fatalf("Metadata Actions=%d err=%v", len(actions), err)
	}
	if err := binding.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
}
