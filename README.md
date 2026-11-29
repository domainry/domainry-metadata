# domainry-metadata

Agent-facing question index and source-owned guides: [`capability/agent/index.json`](capability/agent/index.json).

Source-owned Metadata implementation for Domainry. The repository currently
ships an embedded Module topology; Runtime provides its database, SQL dialect
and migration registrar. Metadata owns its transactions, tables, DML and HTTP
Adapter behind the SDK Binding.

## Layout

- `internal/domain/metadata`: dictionary resolution and localization rules.
- `internal/application/metadata`: definition, localization and projection use cases.
- `internal/adapter/metadatasdk`: adapter from application services to the public SDK.
- `internal/assembly/module`: embedded Module composition root.
- `internal/assembly/saas`: reserved standalone composition boundary; not supported by the current SDK.
- `internal/infrastructure/persistence`: Domainry ORM-backed persistence and dialect profiles.
- `internal/transport/http/module`: Metadata-owned definition, localization and dictionary product HTTP Adapter.
- `module`: thin public facade consumed by Runtime and generated projects.
- `cmd/metadata-server`: reserved standalone entry point; exits unsupported until a SaaS SDK contract exists.

Metadata initializes only its current source-owned catalog, definition-version,
localization and projection tables. The project has not shipped, so no legacy
table import or compatibility migration is retained. The SDK exposes business
ports only; no consumer can type-assert a Metadata persistence repository.
Within one resource identity, a published schema version is immutable: replaying
the same content is idempotent, while reusing that version for a different
schema hash returns `backend.metadata.definition_version_conflict`.

Definition, localization-administration and export HTTP Actions are tenant-admin
operations. Each requires its exact Permission and a same-key canonical
`data_scope=all` policy; Metadata has no user/organization record scope. Catalog,
version and projection identity are installation-scoped by the embedding host,
while localized-text SQL always carries `workspace_id`. The authenticated
dictionary-items route remains the deliberate public product-read exception.

## Monitoring ownership

Metadata contributes a typed monitoring provider to the host Runtime. It
reports only evidence the current persistence model can prove: active catalog
rows lagging a newer immutable definition version, current catalog rows whose
version identity/schema/hash/payload no longer matches immutable history, and
five-minute success/latency outcomes from real source-snapshot or localized-text
projection calls.

The age of an unchanged definition is deliberately not called lag. Static
code-owned definitions can remain correct indefinitely, and the current SDK
does not publish an external expected revision before sync. A failed startup
sync that terminates Runtime is therefore also covered by target/process-down;
Metadata never invents an expected revision or a background projection queue.

## Verification

```sh
go test ./...
```

CI runs the suite with `GOWORK=off` so the pinned module dependency graph is
verified independently of a developer's workspace. Private Domainry modules
can be fetched with the read-only `DOMAINRY_REPOSITORY_TOKEN` repository secret.
