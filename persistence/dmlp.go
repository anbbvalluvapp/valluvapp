package persistence

import (
	"context"
	"reflect"
	"strings"
	"time"
	"valluvapp/core"
	"valluvapp/dmodelcore"
	"valluvapp/dmodels/coremodel"
)

func (e *RepositoryEngine) resolveValue(ctx context.Context, schema *dmodelcore.Schema, v reflect.Value, col dmodelcore.Column, table *dmodelcore.Table) (any, error) {
	// Enforce authenticated tenant context on tenanted tables for tenant_id column
	if table.IsTenanted() && strings.EqualFold(col.ColumnName, dmodelcore.GetTenantColName()) {
		if tenant, tok := core.GetValue(ctx, coremodel.TenantKey); tok && tenant.GetId() > 0 {
			return tenant.GetId(), nil
		}
	}

	var val reflect.Value

	if len(col.FieldIndex) > 0 {
		val = v.FieldByIndex(col.FieldIndex)
		if col.IsFK {
			if fkVal, ok := dmodelcore.ExtractFKValue(val, col.Nullable); ok {
				return fkVal, nil
			}
		}
	} else if col.IsFK {
		for _, rel := range table.Relations {
			if rel.ForeignKey != col.ColumnName {
				continue
			}
			if fkVal, ok := dmodelcore.ExtractFKValue(v.FieldByName(rel.FieldName), col.Nullable); ok {
				return fkVal, nil
			}
			break
		}
	}

	if !val.IsValid() {
		return nil, nil
	}

	return formatParamValue(val.Interface(), col), nil
}

// formatParamValue normalizes a column value for SQL parameter binding:
// - Nullable zero-values become nil (SQL NULL)
// - Date-only temporality columns format as ISO "YYYY-MM-DD" strings to prevent driver timezone shifts
func formatParamValue(val any, col dmodelcore.Column) any {
	if val == nil {
		return nil
	}
	if col.Nullable && reflect.ValueOf(val).IsZero() {
		return nil
	}
	raw := dmodelcore.ConvertIfTemporal(val, col.Temporality)
	if col.Temporality == dmodelcore.Date {
		if t, ok := raw.(time.Time); ok && !t.IsZero() {
			return t.Format(time.DateOnly)
		}
	}
	return raw
}
