package dmodelcore

import (
	"reflect"
	"valluvapp/core"
)

func IsSystemUpdatableColumn(colName string) bool {
	return SystemUpdatableColumns[colName]
}

func IsInsertableOnlyColumn(colName string) bool {
	return InsertOnlyColumns[colName]
}

var tenantIdColName = ToSnakeCase(core.TENANT_ID_ATTR_NAME)

func GetTenantColName() string {
	return tenantIdColName
}

// IsPolymorphic returns true if the entity instance, struct, or reflect.Type implements the Polymorphic interface.
func IsPolymorphic(v any) bool {
	if v == nil {
		return false
	}
	if _, ok := v.(Polymorphic); ok {
		return true
	}
	var t reflect.Type
	if rt, ok := v.(reflect.Type); ok {
		t = rt
	} else {
		t = reflect.TypeOf(v)
	}
	t = core.GetUnderlyingType(t)
	if t == nil {
		return false
	}
	return reflect.PointerTo(t).Implements(POLYMORPHIC_TYPE) || t.Implements(POLYMORPHIC_TYPE)
}

// ExtractFKValue extracts the primary key ID from a BelongsTo relation field value.
// For nullable columns, a nil pointer or zero ID returns (nil, true).
func ExtractFKValue(val reflect.Value, nullable bool) (any, bool) {
	if !val.IsValid() {
		return nil, false
	}
	if val.Kind() == reflect.Pointer && val.IsNil() {
		return nil, true
	}
	if related, ok := val.Interface().(core.EntityType); ok {
		id := related.GetId()
		if id == 0 && nullable {
			return nil, true
		}
		return id, true
	}
	if val.CanAddr() {
		if related, ok := val.Addr().Interface().(core.EntityType); ok {
			id := related.GetId()
			if id == 0 && nullable {
				return nil, true
			}
			return id, true
		}
	}
	return nil, false
}