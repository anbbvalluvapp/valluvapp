package dmodelcore

import (
	"reflect"
	"strconv"
	"strings"
	"sync"
	"valluvapp/core"
)

var (
	schemaSyncMu sync.Mutex
	syncedModels = make(map[string]bool)
)

func getExportedFieldNames(t reflect.Type) []string {
	var names []string
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		if f.IsExported() {
			names = append(names, f.Name)
		}
	}
	return names
}

func asDataModelName(modelName string) string {
	return core.PrefixString(NAMESPACE, modelName)
}

// extractDBFields recursively builds a map of `attr` tags to their memory addresses.
func extractDBFields(v reflect.Value, fieldMap map[string]any) {
	t := v.Type()
	for i := 0; i < t.NumField(); i++ {
		field := t.Field(i)
		fieldVal := v.Field(i)

		// Dive into embedded abstractions (Entity, UpdatableEntity, etc.)
		if field.Anonymous && field.Type.Kind() == reflect.Struct {
			extractDBFields(fieldVal, fieldMap)
			continue
		}

		tag := field.Tag.Get(ATTR_TAG)
		if tag == "" || tag == "-" {
			continue
		}

		// Strip out modifiers like `id,pk` or `till,nullable`
		colName := strings.Split(tag, ",")[0]
		if colName == "" {
			colName = ToSnakeCase(field.Name)
		}

		if fieldVal.CanAddr() {
			fieldMap[colName] = fieldVal.Addr().Interface()
		}
	}
}

func instantiateTarget(val reflect.Value, target reflect.Value) reflect.Value {
	var dbId uint64
	if val.CanUint() {
		dbId = val.Uint()
	} else if val.CanInt() {
		dbId = uint64(val.Int())
	} else if val.Kind() == reflect.Slice && val.Type().Elem().Kind() == reflect.Uint8 {
		if parsed, err := strconv.ParseUint(string(val.Bytes()), 10, 64); err == nil {
			dbId = parsed
		}
	} else if val.Kind() == reflect.String {
		if parsed, err := strconv.ParseUint(val.String(), 10, 64); err == nil {
			dbId = parsed
		}
	}

	if target.IsValid() && target.Kind() == reflect.Pointer {
		if target.IsNil() && target.CanSet() {
			target.Set(reflect.New(target.Type().Elem()))
		}
		target = target.Elem()
	}

	if target.IsValid() {
		if target.Kind() == reflect.Struct {
			if idField := target.FieldByName(core.ID_ATTR_NAME); idField.IsValid() && idField.CanSet() {
				idField.SetUint(dbId)
			}
		} else if target.CanSet() {
			// functionally dead code and never reachable as the if check
			// for any isFK should always point to a struct
			if target.CanUint() {
				target.SetUint(dbId)
			} else if target.CanInt() {
				target.SetInt(int64(dbId))
			}
		}
	}
	return target
}
