package persistence

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"valluvapp/core"
	"valluvapp/dmodelcore"
	"valluvapp/dmodels/coremodel"
)

func (e *RepositoryEngine) BuildExecutionPlan(
	ctx context.Context,
	schema *dmodelcore.Schema,
	entities []any,
	tracker *dmodelcore.Tracker,
) (*ExecutionPlan, error) {
	plan := &ExecutionPlan{}
	for _, entity := range entities {
		if entity == nil {
			continue
		}
		if active, ok := entity.(dmodelcore.IsDeletable); ok && !active.IsActive() {
			continue
		}
		etype := core.GetUnderlyingType(entity)
		table := schema.GetTableForType(ctx, etype)
		if table == nil {
			return nil, core.AsErr(ErrNoSchemaFound, fmt.Sprintf("no schema found for entity type %T", etype))
		}

		isUpdate := tracker != nil && tracker.HasSnapshot(entity)
		if isUpdate {
			if _, ok := entity.(dmodelcore.IsUpdatable); !ok {
				return nil, core.AsErr(ErrNotUpdatable, fmt.Sprintf("entity %T modified but does not implement IsUpdatable", entity))
			}
			query, args, err := e.BuildUpdateQuery(ctx, schema, entity, tracker)
			if err != nil {
				return nil, err
			}
			if query != "" {
				plan.Operations = append(plan.Operations, SQLOperation{
					TableName: table.FullTableName(),
					Query:     query,
					Args:      args,
					Model:     entity, // CRITICAL: Propagate model reference
				})
			}
		} else {
			query, args, err := e.BuildInsertQuery(ctx, schema, entity)
			if err != nil {
				return nil, err
			}
			plan.Operations = append(plan.Operations, SQLOperation{
				TableName: table.FullTableName(),
				Query:     query,
				Args:      args,
				Model:     entity, // CRITICAL: Propagate model reference
			})
		}
	}
	return plan, nil
}

func (e *RepositoryEngine) BuildInsertQuery(ctx context.Context, schema *dmodelcore.Schema, entity any) (string, []any, error) {
	table := schema.GetTableForType(ctx, core.GetUnderlyingType(entity))
	if table == nil {
		return "", nil, core.AsErr(ErrNoSchemaFound, fmt.Sprintf("no schema found for %T", entity))
	}
	v := reflect.ValueOf(entity)
	if v.Kind() == reflect.Pointer {
		v = v.Elem()
	}

	var colNames []string
	var placeholders []string
	var args []any

	for _, col := range table.Columns {
		val, err := e.resolveValue(ctx, schema, v, col, table)
		if err != nil {
			return "", nil, err
		}

		// Skip auto-increment PK if unassigned (0)
		if col.IsPK {
			if pkInt, ok := val.(uint64); ok && pkInt == 0 {
				continue
			}
		}

		colNames = append(colNames, col.ColumnName)
		placeholders = append(placeholders, e.dialect.Placeholder(len(colNames)))
		if related, isRelated := val.(core.EntityType); col.IsFK && isRelated {
			args = append(args, related.GetId())
		} else {
			args = append(args, val)
		}
	}

	query := e.dialect.BuildInsert(table.FullTableName(), colNames, placeholders)
	query = e.dialect.EnhanceInsert(query)
	return query, args, nil
}

func (e *RepositoryEngine) BuildUpdateQuery(ctx context.Context, schema *dmodelcore.Schema, current any, tracker *dmodelcore.Tracker) (string, []any, error) {
	if _, ok := current.(dmodelcore.IsUpdatable); !ok {
		return "", nil, core.AsErr(ErrNotUpdatable, fmt.Sprintf("model %T does not implement IsUpdatable", current))
	}
	diff := tracker.Diff(ctx, schema, current)
	if len(diff) == 0 {
		return "", nil, nil
	}

	table := schema.GetTableForType(ctx, core.GetUnderlyingType(current))
	if table == nil {
		return "", nil, core.AsErr(ErrNoSchemaFound, fmt.Sprintf("no schema found for %T", current))
	}
	v := reflect.ValueOf(current)
	if v.Kind() == reflect.Pointer {
		v = v.Elem()
	}

	// Resolve the optimistic-locking version column, if any, up front so the diff-driven
	// SET loop below can skip it. The version column is ALWAYS written procedurally, via
	// "version = version + 1" further down - never via a diffed value. Without this
	// exclusion, a diff entry for "version" (e.g. a freshly JSON-hydrated payload's zero
	// Version field differing from the row's real, non-zero version) adds a SECOND,
	// competing "version = ?" assignment into the same SET clause, ahead of the real
	// increment.
	versioned, isVersioned := current.(dmodelcore.IsVersioned)
	var verCol string
	if isVersioned {
		verCol = dmodelcore.ToSnakeCase(versioned.GetVersionAttrName())
	}

	var sets []string
	var args []any
	argIdx := 1
	for colName, newVal := range diff {
		if dmodelcore.IsInsertableOnlyColumn(colName) {
			continue
		}
		if isVersioned && colName == verCol {
			continue
		}
		// Normalize parameter value (nullable zero-check, DateOnly string conversion)
		for _, col := range table.Columns {
			if col.ColumnName == colName {
				newVal = formatParamValue(newVal, col)
				break
			}
		}
		sets = append(sets, fmt.Sprintf("%s = %s", e.dialect.QuoteIdentifier(colName), e.dialect.Placeholder(argIdx)))
		args = append(args, newVal)
		argIdx++
	}
	if len(sets) == 0 && !isVersioned {
		// Every diffed column turned out to be immutable/version-only - nothing left to
		// write. (Defensive backstop for any caller of this method that doesn't already
		// pre-filter via a genuine-change check the way modules/base/basep.go's
		// persistSingleEntity does.)
		return "", nil, nil
	}

	// Resolve PK
	var pkCol dmodelcore.Column
	foundPK := false
	for _, col := range table.Columns {
		if col.IsPK {
			pkCol = col
			foundPK = true
			break
		}
	}
	if !foundPK {
		return "", nil, core.AsErr(ErrNoPrimaryKey, fmt.Sprintf("model %T has no primary key defined", current))
	}
	pkVal, err := e.resolveValue(ctx, schema, v, pkCol, table)
	if err != nil {
		return "", nil, err
	}
	whereClause := fmt.Sprintf("%s = %s", e.dialect.QuoteIdentifier(pkCol.ColumnName), e.dialect.Placeholder(argIdx))
	args = append(args, pkVal)
	argIdx++

	// Tenant boundary check for tenanted tables
	if table.IsTenanted() {
		if tenant, tok := core.GetValue(ctx, coremodel.TenantKey); tok && tenant.GetId() > 0 {
			tenantColName := dmodelcore.GetTenantColName()
			whereClause += fmt.Sprintf(" AND %s = %s", e.dialect.QuoteIdentifier(tenantColName), e.dialect.Placeholder(argIdx))
			args = append(args, tenant.GetId())
			argIdx++
		}
	}

	// Versioning / Optimistic Locking check. The SET half increments the column in place
	// (a pure column-to-column expression - no placeholder needed). The WHERE half MUST
	// bind against the version value the caller actually read, versioned.GetVersion(), via
	// a placeholder: "verCol = verCol" is a tautology that is always true, silently
	// disabling optimistic locking and letting a stale write clobber a concurrent one -
	// while also leaving args with one more bound value than the query has placeholders
	// for.
	if isVersioned {
		sets = append(sets, fmt.Sprintf("%s = %s + 1", e.dialect.QuoteIdentifier(verCol), e.dialect.QuoteIdentifier(verCol)))
		whereClause += fmt.Sprintf(" AND %s = %s", e.dialect.QuoteIdentifier(verCol), e.dialect.Placeholder(argIdx))
		args = append(args, versioned.GetVersion())
		argIdx++
	}

	query := fmt.Sprintf("UPDATE %s SET %s WHERE %s", table.FullTableName(), strings.Join(sets, ", "), whereClause)
	return query, args, nil
}

func (e *RepositoryEngine) BuildDeleteQuery(ctx context.Context, schema *dmodelcore.Schema, entity any) (string, []any, error) {
	if _, ok := entity.(dmodelcore.IsDeletable); !ok {
		return "", nil, core.AsErr(ErrNotDeletable, fmt.Sprintf("model %T does not implement IsDeletable", core.GetUnderlyingType(entity)))
	}
	etype := core.GetUnderlyingType(entity)
	table := schema.GetTableForType(ctx, etype)
	if table == nil {
		return "", nil, core.AsErr(ErrNoSchemaFound, fmt.Sprintf("no schema found for %T", entity))
	}
	v := reflect.ValueOf(entity)
	if v.Kind() == reflect.Pointer {
		v = v.Elem()
	}

	var pkCol dmodelcore.Column
	foundPK := false
	for _, col := range table.Columns {
		if col.IsPK {
			pkCol = col
			foundPK = true
			break
		}
	}
	if !foundPK {
		return "", nil, core.AsErr(ErrNoPrimaryKey, fmt.Sprintf("model %T has no primary key defined for deletions", entity))
	}
	pkVal, err := e.resolveValue(ctx, schema, v, pkCol, table)
	if err != nil {
		return "", nil, err
	}

	deletable := entity.(dmodelcore.IsDeletable)
	activeCol := deletable.GetActiveAttrName()
	query := e.dialect.BuildSoftDelete(table.FullTableName(), activeCol, pkCol.ColumnName, e.dialect.Placeholder(1))
	args := []any{pkVal}

	if table.IsTenanted() {
		if tenant, tok := core.GetValue(ctx, coremodel.TenantKey); tok && tenant.GetId() > 0 {
			tenantColName := dmodelcore.GetTenantColName()
			query += fmt.Sprintf(" AND %s = %s", e.dialect.QuoteIdentifier(tenantColName), e.dialect.Placeholder(2))
			args = append(args, tenant.GetId())
		}
	}

	return query, args, nil
}

func (e *RepositoryEngine) BuildDeletePlan(
	ctx context.Context,
	schema *dmodelcore.Schema,
	entities []any,
) (*ExecutionPlan, error) {
	plan := &ExecutionPlan{}
	for _, entity := range entities {
		if entity == nil {
			continue
		}
		query, args, err := e.BuildDeleteQuery(ctx, schema, entity)
		if err != nil {
			return nil, err
		}
		etype := core.GetUnderlyingType(entity)
		table := schema.GetTableForType(ctx, etype)
		if table == nil {
			return nil, core.AsErr(ErrNoSchemaFound, fmt.Sprintf("no schema found for %T", entity))
		}
		plan.Operations = append(plan.Operations, SQLOperation{
			TableName: table.FullTableName(),
			Query:     query,
			Args:      args,
			Model:     entity,
		})
	}
	return plan, nil
}

// BuildExecutionPlanRecursive handles nested saves by performing a depth-first traversal of relations.
// It ensures that child entities are placed in the execution plan before their parents (topological order).
func (e *RepositoryEngine) BuildExecutionPlanRecursive(
	ctx context.Context,
	schema *dmodelcore.Schema,
	root any,
	tracker *dmodelcore.Tracker,
) (*ExecutionPlan, error) {
	plan := &ExecutionPlan{}
	visited := make(map[any]bool)

	var traverse func(entity any) error
	traverse = func(entity any) error {
		if entity == nil || visited[entity] {
			return nil
		}

		etype := core.GetUnderlyingType(entity)
		table := schema.GetTableForType(ctx, etype)
		if table == nil {
			return core.AsErr(dmodelcore.ErrSchemaNotFound, fmt.Sprintf("no schema found for recursive entity %T", entity))
		}

		// 1. Visit Children first (Depth First)
		for _, rel := range table.Relations {
			relValue := e.getRelationValue(entity, rel.FieldName)
			if relValue != nil {
				if err := traverse(relValue); err != nil {
					return err
				}
			}
		}

		// 2. Mark as visited and add to plan
		visited[entity] = true

		// Use existing logic to build the query for this specific entity
		isUpdate := tracker != nil && tracker.HasSnapshot(entity)
		var query string
		var args []any
		var err error

		if isUpdate {
			query, args, err = e.BuildUpdateQuery(ctx, schema, entity, tracker)
		} else {
			query, args, err = e.BuildInsertQuery(ctx, schema, entity)
		}

		if err != nil {
			return err
		}

		if query != "" {
			plan.Operations = append(plan.Operations, SQLOperation{
				TableName: table.FullTableName(),
				Query:     query,
				Args:      args,
				Model:     entity,
			})
		}
		return nil
	}

	if err := traverse(root); err != nil {
		return nil, err
	}

	return plan, nil
}

func (e *RepositoryEngine) getRelationValue(entity any, fieldName string) any {
	v := reflect.ValueOf(entity)
	if v.Kind() == reflect.Pointer {
		v = v.Elem()
	}
	if v.Kind() != reflect.Struct {
		return nil
	}
	field := v.FieldByName(fieldName)
	if !field.IsValid() {
		return nil
	}
	if (field.Kind() == reflect.Pointer || field.Kind() == reflect.Slice || field.Kind() == reflect.Array) && field.IsNil() {
		return nil
	}
	if field.Kind() == reflect.Slice && field.Len() == 0 {
		return nil
	}
	return field.Interface()
}
