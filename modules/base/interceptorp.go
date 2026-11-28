package modbase

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"strconv"
	"strings"
	"time"
	"valluvapp/core"
	"valluvapp/dmodelcore"
	"valluvapp/dmodels/coremodel"
	"valluvapp/modules"
)

// --- ContextBindingInterceptor Implementation ---

// AfterParse intercepts right after path segments are resolved.
// For linked/polymorphic sub-resources (such as /sr/1/att), it reads the parent segment
// and infers the mandatory EntityTypeName, EntityTypeVersion, and EntityId onto the request body.
func (cbi *ContextBindingInterceptor) AfterParse(ctx context.Context, req *modules.Request, segments []Segment) core.Err {
	if req.Method != http.MethodPost || len(req.Body) == 0 || len(segments) < 2 {
		return nil
	}
	leaf := segments[len(segments)-1]
	if leaf.Relation == nil || leaf.Relation.RelType != dmodelcore.LinkedTo {
		return nil
	}

	parentSeg := segments[len(segments)-2]
	if parentSeg.Table == nil || strings.TrimSpace(parentSeg.Selector) == "" {
		return nil
	}

	var parentTypeName string
	if parentSeg.Table.Type != nil {
		_, _, parentTypeName = core.GetQualifiedName(parentSeg.Table.Type)
	}
	if parentTypeName == "" {
		parentTypeName = parentSeg.Table.TypeName
	}

	parentID, parseErr := strconv.ParseUint(strings.TrimSpace(parentSeg.Selector), 10, 64)
	if parseErr != nil || parentID == 0 {
		return nil
	}

	trimmed := bytes.TrimSpace(req.Body)
	if len(trimmed) == 0 || (trimmed[0] != '{' && trimmed[0] != '[') {
		return nil
	}

	var tenantObj any
	if t, ok := core.GetValue(ctx, coremodel.TenantKey); ok && t.Id > 0 {
		tenantObj = map[string]any{"Id": t.Id, "Mnemonic": t.Mnemonic}
	} else if cfg, ok := core.GetTenantConfig(ctx); ok && cfg.Mnemonic != "" {
		if t, found, _ := core.GetItemForName[coremodel.Tenant](core.PrefixString("vatenant", cfg.Mnemonic)); found && t != nil && t.Id > 0 {
			tenantObj = map[string]any{"Id": t.Id, "Mnemonic": t.Mnemonic}
		}
	}

	if trimmed[0] == '{' {
		var m map[string]any
		if err := json.Unmarshal(trimmed, &m); err != nil {
			return nil
		}
		if v, ok := m["EntityTypeName"]; !ok || v == nil || v == "" {
			m["EntityTypeName"] = parentTypeName
		}
		if v, ok := m["EntityTypeVersion"]; !ok || v == nil || v == float64(0) {
			m["EntityTypeVersion"] = 1
		}
		if v, ok := m["EntityId"]; !ok || v == nil || v == float64(0) {
			m["EntityId"] = parentID
		}
		if tenantObj != nil {
			if v, ok := m["Tenant"]; !ok || v == nil {
				m["Tenant"] = tenantObj
			}
		}
		if newBody, err := json.Marshal(m); err == nil {
			req.Body = newBody
		}
	} else if trimmed[0] == '[' {
		var arr []map[string]any
		if err := json.Unmarshal(trimmed, &arr); err != nil {
			return nil
		}
		for i := range arr {
			if v, ok := arr[i]["EntityTypeName"]; !ok || v == nil || v == "" {
				arr[i]["EntityTypeName"] = parentTypeName
			}
			if v, ok := arr[i]["EntityTypeVersion"]; !ok || v == nil || v == float64(0) {
				arr[i]["EntityTypeVersion"] = 1
			}
			if v, ok := arr[i]["EntityId"]; !ok || v == nil || v == float64(0) {
				arr[i]["EntityId"] = parentID
			}
			if tenantObj != nil {
				if v, ok := arr[i]["Tenant"]; !ok || v == nil {
					arr[i]["Tenant"] = tenantObj
				}
			}
		}
		if newBody, err := json.Marshal(arr); err == nil {
			req.Body = newBody
		}
	}

	return nil
}

// --- ValidationInterceptor Implementation ---

func (vi *ValidationInterceptor) BeforeParse(ctx context.Context, req *modules.Request) core.Err {
	return nil
}

func (vi *ValidationInterceptor) AfterParse(ctx context.Context, req *modules.Request, segments []Segment) core.Err {
	return nil
}

func (vi *ValidationInterceptor) AfterExecute(ctx context.Context, req *modules.Request, segments []Segment, result any, err core.Err) {
	// No-op for validation
}

func (vi *ValidationInterceptor) BeforeExecute(ctx context.Context, req *modules.Request, segments []Segment, payload any) core.Err {
	if payload == nil {
		return nil
	}

	// 1. Get the target table from the last segment
	leaf := segments[len(segments)-1]
	table := leaf.Table
	if table == nil {
		return nil // No metadata to validate against
	}

	// 2. Handle payload types (could be *T or []*T)
	v := reflect.ValueOf(payload)
	if v.Kind() == reflect.Pointer {
		v = v.Elem()
	}

	if v.Kind() == reflect.Slice {
		for i := 0; i < v.Len(); i++ {
			item := v.Index(i)
			if item.Kind() == reflect.Pointer {
				item = item.Elem()
			}
			if err := validateStruct(item, table, nil); err != nil {
				return core.AsErr(ErrPayloadDecodeFail, err)
			}
		}
	} else if v.Kind() == reflect.Struct {
		if err := validateStruct(v, table, nil); err != nil {
			return err
		}
	}

	return nil
}

func validateStruct(v reflect.Value, table *dmodelcore.Table, changedCols map[string]any) core.Err {
	fails := []string{}

	// Check if this is an existing entity (Id > 0)
	isExisting := false
	for _, col := range table.Columns {
		if col.IsPK {
			pkField := v.FieldByName(col.FieldName)
			if pkField.IsValid() && !pkField.IsZero() {
				isExisting = true
			}
			break
		}
	}

	for _, col := range table.Columns {
		colLower := strings.ToLower(col.ColumnName)
		if col.IsPK || col.IsFK || dmodelcore.IsInsertableOnlyColumn(colLower) || dmodelcore.IsSystemUpdatableColumn(colLower) {
			continue
		}

		if changedCols != nil {
			if _, changed := changedCols[col.ColumnName]; !changed {
				continue
			}
		}

		field := v.FieldByName(col.FieldName)
		if !field.IsValid() {
			continue // Field not present in struct, skip
		}

		val := field.Interface()

		// For existing entities validated via standalone ValidationInterceptor (changedCols == nil),
		// omitted fields retain existing values
		if changedCols == nil && isExisting && isZeroValue(val) {
			continue
		}

		// Check Mandatory (Nullable == false)
		if !col.Nullable && isZeroValue(val) {
			fails = append(fails, fmt.Sprintf("%s is mandatory", col.FieldName))
			continue
		}

		// Check Size for strings
		if col.Size > 0 && field.Kind() == reflect.String {
			strVal := field.String()
			if len(strVal) > col.Size {
				fails = append(fails, fmt.Sprintf("%s exceeds maximum size of %d", col.FieldName, col.Size))
			}
		}

		// Check Min / Max constraints for numerical and date fields
		validateMinMax(field, col, &fails)
	}

	for _, rel := range table.Relations {
		if rel.RelatedToType == coremodel.TENANT_TYPE {
			continue
		}
		if changedCols != nil {
			if rel.RelType != dmodelcore.BelongsTo || rel.ForeignKey == "" {
				continue
			}
			if _, changed := changedCols[rel.ForeignKey]; !changed {
				continue
			}
		} else if isExisting {
			continue
		}
		field := v.FieldByName(rel.FieldName)
		if !field.IsValid() {
			continue
		}

		// Relations are typically pointers.
		// Mandatory relation if rel.Nullable == false and pointer is nil.
		if !rel.Nullable && (field.IsZero() || (field.Kind() == reflect.Pointer && field.IsNil())) {
			fails = append(fails, fmt.Sprintf("%s is mandatory", rel.FieldName))
			continue
		}
	}

	if len(fails) > 0 {
		return core.AsErr(dmodelcore.ErrInvalidInput, strings.Join(fails, "|"))
	}

	return nil
}

func isZeroValue(i any) bool {
	if i == nil {
		return true
	}
	v := reflect.ValueOf(i)
	switch v.Kind() {
	case reflect.String, reflect.Slice, reflect.Map, reflect.Pointer, reflect.Interface:
		return v.IsZero()
	}
	// For primitives (numeric types, bool), zero/false is a valid functional value or database default.
	// We do not treat primitive zero values as missing mandatory fields.
	return false
}

// Note: Updated isZeroValue to use reflect.Value.IsZero() where possible for newer Go versions.
func isZeroValueReflect(v reflect.Value) bool {
	if !v.IsValid() {
		return true
	}
	return v.IsZero()
}

func validateMinMax(field reflect.Value, col dmodelcore.Column, fails *[]string) {
	if col.Min == "" && col.Max == "" {
		return
	}

	actual := field
	if actual.Kind() == reflect.Pointer {
		if actual.IsNil() {
			return // nil pointer: nullability check already handles mandatory check
		}
		actual = actual.Elem()
	}

	// 1. Numerical checks
	if isNumericKind(actual.Kind()) {
		num := getNumericFloat(actual)
		if col.Min != "" {
			if minVal, err := strconv.ParseFloat(col.Min, 64); err == nil {
				if num < minVal {
					*fails = append(*fails, fmt.Sprintf("%s must be at least %s", col.FieldName, col.Min))
				}
			}
		}
		if col.Max != "" {
			if maxVal, err := strconv.ParseFloat(col.Max, 64); err == nil {
				if num > maxVal {
					*fails = append(*fails, fmt.Sprintf("%s cannot exceed %s", col.FieldName, col.Max))
				}
			}
		}
		return
	}

	// 2. Date / Time checks
	if actual.Type() == reflect.TypeFor[time.Time]() {
		t := actual.Interface().(time.Time)
		if t.IsZero() {
			return
		}
		if col.Min != "" {
			if minDate, ok := parseDateConstraint(col.Min); ok {
				if t.Before(minDate) {
					*fails = append(*fails, fmt.Sprintf("%s cannot be earlier than %s", col.FieldName, col.Min))
				}
			}
		}
		if col.Max != "" {
			if maxDate, ok := parseDateConstraint(col.Max); ok {
				if t.After(maxDate) {
					*fails = append(*fails, fmt.Sprintf("%s cannot be later than %s", col.FieldName, col.Max))
				}
			}
		}
		return
	}
}

func isNumericKind(k reflect.Kind) bool {
	switch k {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64,
		reflect.Float32, reflect.Float64:
		return true
	}
	return false
}

func getNumericFloat(v reflect.Value) float64 {
	switch v.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return float64(v.Int())
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return float64(v.Uint())
	case reflect.Float32, reflect.Float64:
		return v.Float()
	}
	return 0
}

func parseDateConstraint(s string) (time.Time, bool) {
	if strings.EqualFold(s, "now") {
		return time.Now(), true
	}
	if strings.EqualFold(s, "today") {
		return core.ToDate(time.Now()), true
	}
	if t, err := time.Parse(time.DateOnly, s); err == nil {
		return core.ToDate(t), true
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t, true
	}
	if t, err := time.Parse(time.DateTime, s); err == nil {
		return t, true
	}
	return time.Time{}, false
}
