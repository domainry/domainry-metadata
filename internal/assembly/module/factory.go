// Package moduleassembly composes the in-process Metadata module over the
// database, SQL dialect and migration registrar supplied by its host.
package moduleassembly

import (
	"context"
	"fmt"
	"time"

	shareddefinition "github.com/domainry/domainry-foundation/definition"
	"github.com/domainry/domainry-foundation/modulehttp"
	"github.com/domainry/domainry-foundation/schemaownership"
	metadatasdk "github.com/domainry/domainry-metadata-sdk"
	"github.com/domainry/domainry-metadata-sdk/modulehost"
	metadatasdkadapter "github.com/domainry/domainry-metadata/internal/adapter/metadatasdk"
	metadataapplication "github.com/domainry/domainry-metadata/internal/application/metadata"
	metadatadomain "github.com/domainry/domainry-metadata/internal/domain/metadata/service"
	metadatastore "github.com/domainry/domainry-metadata/internal/infrastructure/persistence/database/metadata"
	metadatamonitoring "github.com/domainry/domainry-metadata/internal/monitoring"
	"github.com/domainry/domainry-metadata/internal/monitoringmodel"
	modulehttptransport "github.com/domainry/domainry-metadata/internal/transport/http/module"
)

type Factory struct{}

func NewFactory() *Factory { return &Factory{} }

func OwnedTables() []string {
	return metadatastore.OwnedTables()
}

func SchemaOwnership() []schemaownership.Table { return metadatastore.SchemaOwnership() }

// OpenDefinitionStore composes Foundation's shared Definition kernel with
// Metadata's private localization store. Other modules open the Foundation
// kernel directly and do not depend on Metadata for persistence.
func OpenDefinitionStore(ctx context.Context, application metadatasdk.ApplicationRef, host modulehost.Host) (metadatasdk.DefinitionStore, error) {
	return openDefinitionStore(ctx, application, host)
}

func openDefinitionStore(ctx context.Context, application metadatasdk.ApplicationRef, host modulehost.Host, observers ...monitoringmodel.ProjectionObserver) (metadatastore.DefinitionStore, error) {
	if err := application.Validate(); err != nil {
		return metadatastore.DefinitionStore{}, err
	}
	if host == nil || host.Database() == nil || host.Dialect() == nil || host.Migrations() == nil {
		return metadatastore.DefinitionStore{}, fmt.Errorf("Metadata Module persistence host is incomplete")
	}
	shared, err := shareddefinition.Open(ctx, application.InstallationID, host.Database(), host.Dialect(), host.Migrations())
	if err != nil {
		return metadatastore.DefinitionStore{}, err
	}
	migrations, err := metadatastore.SchemaMigrationsForDialect(host.Dialect(), host.Migrations().Driver())
	if err != nil {
		return metadatastore.DefinitionStore{}, err
	}
	if err := host.Migrations().ApplyOwnedMigrations(ctx, metadatastore.MigrationOwner, migrations); err != nil {
		return metadatastore.DefinitionStore{}, fmt.Errorf("apply Metadata Module migrations: %w", err)
	}
	store := metadatastore.NewDefinitionStoreWithShared(host.Database(), host.Dialect(), shared, application.InstallationID, observers...)
	return store, nil
}

func (*Factory) OpenModule(ctx context.Context, application metadatasdk.ApplicationRef, host modulehost.Host) (metadatasdk.Binding, error) {
	runtimeState := metadatamonitoring.NewRuntimeState()
	store, err := openDefinitionStore(ctx, application, host, runtimeState)
	if err != nil {
		return nil, err
	}
	definitions := metadataapplication.NewDefinitionApplicationService(store)
	localization := metadataapplication.NewLocalizationApplicationService(store, definitions)
	dictionaries := metadatadomain.NewDictionaryService(definitions, localization)
	provider, err := metadatamonitoring.NewProvider(metadatamonitoring.Sources{
		Persistence: store,
		Runtime: func() monitoringmodel.RuntimeSnapshot {
			return runtimeState.Snapshot(time.Now().UTC())
		},
	})
	if err != nil {
		return nil, err
	}
	binding, err := metadatasdkadapter.NewBinding(definitions, localization, dictionaries, definitions, provider)
	if err != nil {
		return nil, err
	}
	adapter, err := modulehttptransport.NewAdapter(binding)
	if err != nil {
		return nil, err
	}
	binding.SetHTTPAdapters([]modulehttp.Adapter{adapter})
	if err := binding.Descriptor().Validate(); err != nil {
		return nil, err
	}
	return binding, nil
}
