package dmodelcore

import (
	"reflect"
	"strings"
	"valluvapp/core"
)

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
