package metadata

import (
	"context"
	"database/sql"
	"sort"
	"strings"
	"time"

	metadatasdk "github.com/domainry/domainry-metadata-sdk"
	"github.com/domainry/domainry-metadata-sdk/modulehost"
	"github.com/domainry/domainry-orm/query"
)

func (s DefinitionStore) ReplaceResource(ctx context.Context, snapshot metadatasdk.LocalizedTextResourceSnapshot) (resultErr error) {
	startedAt := time.Now()
	defer func() { s.recordProjection(startedAt, resultErr) }()
	if err := s.validate(); err != nil {
		return err
	}
	snapshot.TenantID = strings.TrimSpace(snapshot.TenantID)
	snapshot.EntityType = strings.TrimSpace(snapshot.EntityType)
	snapshot.EntityKey = strings.TrimSpace(snapshot.EntityKey)
	snapshot.SourceKind = strings.TrimSpace(snapshot.SourceKind)
	snapshot.SourceID = strings.TrimSpace(snapshot.SourceID)
	if snapshot.TenantID == "" || snapshot.EntityType == "" || snapshot.EntityKey == "" || snapshot.SourceKind == "" || snapshot.SourceID == "" {
		return &metadatasdk.Error{Kind: metadatasdk.ErrorKindBadRequest, Code: "metadata.localized_text_projection_identity_required"}
	}
	values := make([]metadatasdk.LocalizedText, 0, len(snapshot.Values))
	for _, value := range snapshot.Values {
		value = normalizeLocalizedText(value)
		value.TenantID = snapshot.TenantID
		value.EntityType = snapshot.EntityType
		value.EntityKey = snapshot.EntityKey
		value.SourceKind = snapshot.SourceKind
		value.SourceID = snapshot.SourceID
		if value.Property == "" || value.Locale == "" || value.Text == "" {
			return &metadatasdk.Error{Kind: metadatasdk.ErrorKindBadRequest, Code: "metadata.localized_text_invalid"}
		}
		values = append(values, value)
	}
	replace := func(executor modulehost.DBTX) error {
		return s.replaceLocalizedTextResource(ctx, executor, snapshot, values, time.Now().UTC().UnixMilli())
	}
	if executor := modulehost.ExecutorFromContext(ctx, nil); executor != nil {
		return replace(executor)
	}
	tx, err := s.database.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := replace(tx); err != nil {
		return err
	}
	return tx.Commit()
}

func (s DefinitionStore) replaceLocalizedTextResource(ctx context.Context, executor modulehost.DBTX, snapshot metadatasdk.LocalizedTextResourceSnapshot, values []metadatasdk.LocalizedText, now int64) error {
	remove, args, err := query.NewTenantDeleteBuilder(s.dialect, LocalizedTextTableName, snapshot.TenantID).Where(query.And(
		query.Equal("entity_type", snapshot.EntityType), query.Equal("entity_key", snapshot.EntityKey), query.Equal("source_kind", snapshot.SourceKind),
	)).Build()
	if err != nil {
		return err
	}
	if _, err := executor.ExecContext(ctx, remove, args...); err != nil {
		return err
	}
	for _, value := range values {
		identity := localizedTextIdentity(value)
		lookup, lookupArgs, err := query.NewTenantSelectBuilder(s.dialect, LocalizedTextTableName, snapshot.TenantID).Columns("entity_type").Where(identity).Build()
		if err != nil {
			return err
		}
		var existingEntityType string
		lookupErr := executor.QueryRowContext(ctx, lookup, lookupArgs...).Scan(&existingEntityType)
		if lookupErr != nil && lookupErr != sql.ErrNoRows {
			return lookupErr
		}
		if lookupErr == nil {
			update, updateArgs, err := query.NewTenantUpdateBuilder(s.dialect, LocalizedTextTableName, snapshot.TenantID).
				Set("text", value.Text).Set("source_kind", snapshot.SourceKind).Set("source_id", snapshot.SourceID).Set("updated_at", now).
				Where(identity).Build()
			if err != nil {
				return err
			}
			if _, err := executor.ExecContext(ctx, update, updateArgs...); err != nil {
				return err
			}
			continue
		}
		insert, insertArgs, err := query.NewTenantInsertBuilder(s.dialect, LocalizedTextTableName, snapshot.TenantID).Columns(
			"entity_type", "entity_key", "property", "locale", "text", "source_kind", "source_id", "created_at", "updated_at",
		).Values(value.EntityType, value.EntityKey, value.Property, value.Locale, value.Text, snapshot.SourceKind, snapshot.SourceID, now, now).Build()
		if err != nil {
			return err
		}
		if _, err := executor.ExecContext(ctx, insert, insertArgs...); err != nil {
			return err
		}
	}
	return nil
}

func (s DefinitionStore) syncLocalizedTextRows(ctx context.Context, executor modulehost.DBTX, sourceKind, sourceID string, values []metadatasdk.LocalizedText, now int64) error {
	sourceKind, sourceID = strings.TrimSpace(sourceKind), strings.TrimSpace(sourceID)
	byTenant := map[string][]metadatasdk.LocalizedText{}
	for _, value := range values {
		value = normalizeLocalizedText(value)
		if value.TenantID == "" || value.EntityType == "" || value.EntityKey == "" || value.Property == "" || value.Locale == "" || value.Text == "" {
			return &metadatasdk.Error{Kind: metadatasdk.ErrorKindBadRequest, Code: "metadata.localized_text_invalid"}
		}
		value.SourceKind, value.SourceID = sourceKind, sourceID
		byTenant[value.TenantID] = append(byTenant[value.TenantID], value)
	}
	tenants := make([]string, 0, len(byTenant))
	for tenantID := range byTenant {
		tenants = append(tenants, tenantID)
	}
	sort.Strings(tenants)
	for _, tenantID := range tenants {
		remove, args, err := query.NewTenantDeleteBuilder(s.dialect, LocalizedTextTableName, tenantID).Where(query.And(
			query.Equal("source_kind", sourceKind), query.Equal("source_id", sourceID),
		)).Build()
		if err != nil {
			return err
		}
		if _, err := executor.ExecContext(ctx, remove, args...); err != nil {
			return err
		}
		for _, value := range byTenant[tenantID] {
			predicates := localizedTextIdentity(value)
			lookup, lookupArgs, err := query.NewTenantSelectBuilder(s.dialect, LocalizedTextTableName, tenantID).Columns("source_kind", "source_id").Where(predicates).Build()
			if err != nil {
				return err
			}
			var existingKind, existingID string
			lookupErr := executor.QueryRowContext(ctx, lookup, lookupArgs...).Scan(&existingKind, &existingID)
			if lookupErr != nil && lookupErr != sql.ErrNoRows {
				return lookupErr
			}
			if lookupErr == nil && (existingKind != sourceKind || existingID != sourceID) {
				continue
			}
			if lookupErr == nil {
				update, updateArgs, err := query.NewTenantUpdateBuilder(s.dialect, LocalizedTextTableName, tenantID).
					Set("text", value.Text).Set("source_kind", sourceKind).Set("source_id", sourceID).Set("updated_at", now).
					Where(predicates).Build()
				if err != nil {
					return err
				}
				if _, err := executor.ExecContext(ctx, update, updateArgs...); err != nil {
					return err
				}
				continue
			}
			insert, insertArgs, err := query.NewTenantInsertBuilder(s.dialect, LocalizedTextTableName, tenantID).Columns(
				"entity_type", "entity_key", "property", "locale", "text", "source_kind", "source_id", "created_at", "updated_at",
			).Values(value.EntityType, value.EntityKey, value.Property, value.Locale, value.Text, sourceKind, sourceID, now, now).Build()
			if err != nil {
				return err
			}
			if _, err := executor.ExecContext(ctx, insert, insertArgs...); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s DefinitionStore) ListLocalizedTexts(ctx context.Context, queryValue metadatasdk.LocalizedTextQuery) ([]metadatasdk.LocalizedText, error) {
	if err := s.validate(); err != nil {
		return nil, err
	}
	statement, args, err := s.localizedTextListStatement(queryValue)
	if err != nil {
		return nil, err
	}
	rows, err := modulehost.ExecutorFromContext(ctx, s.database).QueryContext(ctx, statement, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	values := []metadatasdk.LocalizedText{}
	for rows.Next() {
		var value metadatasdk.LocalizedText
		var createdAt, updatedAt int64
		if err := rows.Scan(&value.TenantID, &value.EntityType, &value.EntityKey, &value.Property, &value.Locale, &value.Text, &value.SourceKind, &value.SourceID, &createdAt, &updatedAt); err != nil {
			return nil, err
		}
		value.CreatedAt = time.UnixMilli(createdAt).UTC().Format(time.RFC3339Nano)
		value.UpdatedAt = time.UnixMilli(updatedAt).UTC().Format(time.RFC3339Nano)
		values = append(values, value)
	}
	return values, rows.Err()
}

func (s DefinitionStore) localizedTextListStatement(queryValue metadatasdk.LocalizedTextQuery) (string, []any, error) {
	queryValue.TenantID = strings.TrimSpace(queryValue.TenantID)
	if queryValue.TenantID == "" {
		return "", nil, &metadatasdk.Error{Kind: metadatasdk.ErrorKindBadRequest, Code: "metadata.tenant_required"}
	}
	predicates := []query.Predicate{}
	add := func(column, value string) {
		if value = strings.TrimSpace(value); value != "" {
			predicates = append(predicates, query.Equal(column, value))
		}
	}
	add("entity_type", queryValue.EntityType)
	add("entity_key", queryValue.EntityKey)
	add("property", queryValue.Property)
	add("locale", queryValue.Locale)
	builder := query.NewTenantSelectBuilder(s.dialect, LocalizedTextTableName, queryValue.TenantID).Columns(
		"tenant_id", "entity_type", "entity_key", "property", "locale", "text", "source_kind", "source_id", "created_at", "updated_at",
	)
	if len(predicates) > 0 {
		builder.Where(query.And(predicates...))
	}
	return builder.OrderBy(query.Ascending("entity_type"), query.Ascending("entity_key"), query.Ascending("property"), query.Ascending("locale")).Build()
}

func normalizeLocalizedText(value metadatasdk.LocalizedText) metadatasdk.LocalizedText {
	value.TenantID = strings.TrimSpace(value.TenantID)
	value.EntityType = strings.TrimSpace(value.EntityType)
	value.EntityKey = strings.TrimSpace(value.EntityKey)
	value.Property = strings.TrimSpace(value.Property)
	value.Locale = strings.TrimSpace(value.Locale)
	value.Text = strings.TrimSpace(value.Text)
	value.SourceKind = strings.TrimSpace(value.SourceKind)
	value.SourceID = strings.TrimSpace(value.SourceID)
	return value
}

func localizedTextIdentity(value metadatasdk.LocalizedText) query.Predicate {
	return query.And(query.Equal("entity_type", value.EntityType), query.Equal("entity_key", value.EntityKey), query.Equal("property", value.Property), query.Equal("locale", value.Locale))
}
