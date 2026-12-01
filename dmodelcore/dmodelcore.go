package dmodelcore

import (
	"database/sql"
	"fmt"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"time"
	"valluvapp/common"
	"valluvapp/core"
	"valluvapp/shared"
)

const (
	MODULE_NAME = "dmodelcore"
	NAMESPACE   = "atdmodel"

	RELATION_TAG       = "rel"
	ATTR_TAG           = "attr"
	COMMENT_TAG        = "comment"
	DESCRIPTION_TAG    = "description"
	UNIQUE_TAG         = "unique"
	DISPLAY_FIELDS_TAG = "fields"
	DISPLAY_FORMAT_TAG = "format"
)

type Creatable = shared.Creatable
type Updatable = shared.Updatable
type Deletable = shared.Deletable
type Entity = shared.Entity
type UpdatableEntity = shared.UpdatableEntity
type DeletableEntity = shared.DeletableEntity

type HasUnique = shared.HasUnique

var HASUNIQUE_TYPE = shared.HASUNIQUE_TYPE

type HasDisplaySpec = shared.HasDisplaySpec

var HASDISPLAYSPEC_TYPE = shared.HASDISPLAYSPEC_TYPE

type HasSearchParams = shared.HasSearchParams

var HASSEARCHPARAMS_TYPE = shared.HASSEARCHPARAMS_TYPE

type HasReadOnlyVirtual = shared.HasReadOnlyVirtual

var HASREADONLYVIRTUAL_TYPE = shared.HASREADONLYVIRTUAL_TYPE

type HasOverrides = shared.HasOverrides

var HASOVERRIDES_TYPE = shared.HASOVERRIDES_TYPE

type HasOLAPSpec = shared.HasOLAPSpec

var HASOLAPSPEC_TYPE = shared.HASOLAPSPEC_TYPE

const MAX_READ_ONLY_VIRTUAL_FIELDS = shared.MAX_READ_ONLY_VIRTUAL_FIELDS
const MAX_SEARCH_PARAMS = shared.MAX_SEARCH_PARAMS

type HasEffective = shared.HasEffective
type Effective = shared.Effective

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

func GetCreatableFields() []string {
	return getExportedFieldNames(reflect.TypeFor[Creatable]())
}

func GetUpdatableFields() []string {
	return getExportedFieldNames(reflect.TypeFor[Updatable]())
}

func GetDeletableFields() []string {
	return getExportedFieldNames(reflect.TypeFor[Deletable]())
}

func GetEffectiveFields() []string {
	return getExportedFieldNames(reflect.TypeFor[Effective]())
}

func GetPolymorphicFields() []string {
	return getExportedFieldNames(reflect.TypeFor[PolymorphicLink]())
}

func GetTenantFields() []string {
	return []string{"Tenant", "TenantId"}
}

// --- Capability Interfaces ---

type IsEntity = shared.IsEntity

var ENTITY_TYPE = reflect.TypeFor[IsEntity]()

type EntityComment = shared.EntityComment

var ENTITYCOMMENT_TYPE = shared.ENTITYCOMMENT_TYPE

// IsVersionedType allows a model to specify its schema version independently of the record version
type IsVersionedType = shared.IsVersionedType

var VERSIONED_TYPE = shared.VERSIONED_TYPE

type IsUpdatable = shared.IsUpdatable

var UPDATABLE_TYPE = shared.UPDATABLE_TYPE

type IsDeletable = shared.IsDeletable

var DELETABLE_TYPE = shared.DELETABLE_TYPE

type IsVersioned = shared.IsVersioned

// Polymorphic defines models that link dynamically to another entity via polymorphic foreign keys.
type Polymorphic = shared.Polymorphic

// PolymorphicSetter defines mutation for models that link dynamically to another entity.
type PolymorphicSetter = shared.PolymorphicSetter

type PolymorphicLink = shared.PolymorphicLink
type OptionalPolymorphicLink = shared.OptionalPolymorphicLink

var POLYMORPHIC_TYPE = shared.POLYMORPHIC_TYPE

// Initializer defines the hook for "virgin" instantiations.
type Initializer = shared.Initializer

type VersionedTypeInitializer = shared.VersionedTypeInitializer

// Option allows functional chaining for our generic factory.
type Option[T any] func(*T) core.Err

// New creates a strictly typed instance of any domain model.
// It automatically handles virgin instantiation and applies functional options (like SQL merging).
func New[T any](actor string, opts ...Option[T]) (*T, core.Err) {
	obj := new(T)

	// (a) Virgin Instantiation: Check if the struct implements Initializer
	// Note: Because domain structs embed DeletableEntity/etc., they automatically inherit this!
	if i, ok := any(obj).(Initializer); ok {
		if cerr := i.Init(actor, time.Now()); cerr != nil {
			return nil, cerr
		}
	}
	if i, ok := any(obj).(VersionedTypeInitializer); ok {
		t := reflect.TypeOf(obj)
		if t.Kind() == reflect.Pointer {
			t = t.Elem()
		}
		_, _, qualifiedName := core.GetQualifiedName(t)
		i.InitTypeDetails(qualifiedName, 1)
	}

	// Apply any functional options (like data merging)
	for _, opt := range opts {
		if err := opt(obj); err != nil {
			return nil, core.AsErr("", err)
		}
	}

	return obj, nil
}

// WithRow scans a single row from sql.Rows into a newly allocated struct of table.Type.
func WithRow(rows *sql.Rows, table *Table) (any, core.Err) {
	results, cerr := WithRows(rows, table)
	if cerr != nil {
		return nil, cerr
	}
	if len(results) == 0 {
		return nil, nil
	}
	return results[0], nil
}

func WithRows(rows *sql.Rows, table *Table) ([]any, core.Err) {
	cols, err := rows.Columns()
	if err != nil {
		return nil, core.AsErr(ErrSQLScanFail, fmt.Sprintf("failed to get columns from sql.Rows: %v", err), nil)
	}

	colMap := make(map[string]Column)
	for _, c := range table.Columns {
		colMap[strings.ToLower(c.ColumnName)] = c
	}

	// PRE-COMPUTE: Clean column names to avoid per-row string allocation overhead
	cleanCols := make([]string, len(cols))
	for i, colName := range cols {
		cleanColName := strings.ToLower(colName)
		if idx := strings.Index(cleanColName, "."); idx != -1 {
			cleanColName = cleanColName[idx+1:]
		}
		cleanCols[i] = cleanColName
	}

	var results []any

	for rows.Err() == nil && rows.Next() {
		structPtr := reflect.New(table.Type)
		structVal := structPtr.Elem()

		scanArgs := make([]any, len(cols))
		scanTargets := make([]reflect.Value, len(cols))

		for i, cleanColName := range cleanCols {
			if colDef, ok := colMap[cleanColName]; ok && len(colDef.FieldIndex) > 0 {
				fieldVal := structVal.FieldByIndex(colDef.FieldIndex)
				scanTargets[i] = fieldVal
				switch colDef.IsFK {
				case true:
					// the fieldVal points to a related entity
					// though the column itself is a foreign key and not
					// of the type fieldVal
					var foreignKey any
					scanArgs[i] = &foreignKey
				case false:
					scanArgs[i] = reflect.New(reflect.PointerTo(fieldVal.Type())).Interface()
				}
			} else {
				// this is functionally dead code as if will always be true
				// given that even FieldIndex of other referred objects is also
				// set now
				var dummy any
				scanArgs[i] = &dummy
			}
		}

		if err := rows.Scan(scanArgs...); err != nil {
			return nil, core.AsErr(ErrSQLScanFail, fmt.Sprintf("failed scanning row into struct %s: %v", table.TableName, err))
		}

		for i, target := range scanTargets {
			if !target.IsValid() {
				continue
			}

			scannedPtr := reflect.ValueOf(scanArgs[i]).Elem()
			if scannedPtr.IsNil() {
				continue
			}
			val := scannedPtr.Elem()
			cleanColName := cleanCols[i]
			colDef := colMap[cleanColName]

			if colDef.IsFK {
				// an attribute referring to another related entity
				target = instantiateTarget(val, target)
				continue
			}
			// an attribute
			if target.Kind() == reflect.Pointer {
				target.Set(val)
			} else if val.Kind() == reflect.Pointer {
				if !val.IsNil() {
					target.Set(val.Elem())
				}
			} else {
				if val.Type().AssignableTo(target.Type()) {
					target.Set(val)
				} else if val.Type().ConvertibleTo(target.Type()) {
					target.Set(val.Convert(target.Type()))
				}
			}
		}

		results = append(results, structPtr.Interface())
	}

	if rows.Err() != nil {
		return nil, core.AsErr("", rows.Err())
	}

	return results, nil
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

// TypedWithRow maps a sql.Row (or equivalent) directly into the entity's db-tagged fields.
func TypedWithRow[T any](scanner Scanner, columns []string) Option[T] {
	return func(obj *T) core.Err {
		v := reflect.ValueOf(obj)
		if v.Kind() != reflect.Pointer || v.Elem().Kind() != reflect.Struct {
			return core.AsErr("", "MergeRow requires a pointer to a struct")
		}

		// Map column names to struct field pointers
		fieldMap := make(map[string]any)
		extractDBFields(v.Elem(), fieldMap)

		dest := make([]any, len(columns))
		for i, col := range columns {
			if ptr, ok := fieldMap[col]; ok {
				dest[i] = ptr
			} else {
				// Dummy sink to prevent Scan() from failing on unmapped columns
				dest[i] = new(any)
			}
		}

		err := scanner.Scan(dest...)
		if err != nil {
			return core.AsErr(ErrSQLScanFail, err)
		}
		return nil
	}
}

var (
	schemaSyncMu sync.Mutex
	syncedModels = make(map[string]bool)
)

// EnsureModelSchemasRegistered materializes any domain model schemas that were registered
// via shared.RegisterModelTypes() into the dmodelcore Schema registry.
func EnsureModelSchemasRegistered() {
	regs := shared.GetRegisteredModelTypes()
	if len(regs) == 0 {
		return
	}
	schemaSyncMu.Lock()
	defer schemaSyncMu.Unlock()

	registerOne := func(reg shared.ModelRegistration) {
		s, cerr := RegisterDataModel(reg.ModelName)
		if cerr != nil {
			panic(fmt.Sprintf("model registration failed for %s: %v", reg.ModelName, cerr))
		}
		if s != nil {
			if err := s.RegisterTypes(core.GetSysContext(), reg.RootTypes...); err != nil {
				panic(fmt.Sprintf("schema type registration failed for %s: %v", reg.ModelName, err))
			}
		}
	}

	// Always register coremodel first if present so ManyToMany template is available.
	if coreReg, ok := regs["coremodel"]; ok && !syncedModels["coremodel"] {
		syncedModels["coremodel"] = true
		registerOne(coreReg)
	}
	for name, reg := range regs {
		if syncedModels[name] {
			continue
		}
		syncedModels[name] = true
		registerOne(reg)
	}
}

func RegisterDataModel(modelName string) (*Schema, core.Err) {
	modelName = strings.TrimSpace(modelName)
	if modelName == "" {
		return nil, core.AsErr(ErrModelNameInvalid, "Modelname is empty. Need to be valid and unique value.", nil)
	}
	if !strings.HasSuffix(modelName, core.MODEL_SUFFIX) {
		return nil, core.AsErr(ErrModelNameInvalid, fmt.Sprintf("Modelname %q does not have the required suffix %q", modelName, core.MODEL_SUFFIX), nil)
	}
	dmname := asDataModelName(modelName)

	v, found, cerr := core.GetItemForName[Schema](dmname)
	if found {
		return v, nil
	} else if cerr != nil {
		return nil, cerr
	}

	schemaName := strings.TrimSuffix(modelName, core.MODEL_SUFFIX)
	schema := &Schema{
		tables:    make(map[string]*Table),
		Name:      ToSnakeCase(schemaName),
		ModelName: modelName,
	}
	core.RegisterItem(dmname, schema)
	return schema, nil
}

// GetDataModel returns the SchemaRegistry if the modelName is registered with SchemaRegistry. Else core.Err
func GetDataModel(modelName string) (*Schema, bool, core.Err) {
	v, found, cerr := core.GetItemForName[Schema](asDataModelName(modelName))
	if !found {
		EnsureModelSchemasRegistered()
		v, found, cerr = core.GetItemForName[Schema](asDataModelName(modelName))
	}
	return v, found, cerr
}

// GetSchema returns the registered *Schema for the given modelName (building it from shared registrations if needed).
func GetSchema(modelName string) *Schema {
	s, _, _ := GetDataModel(modelName)
	return s
}

func GetSchemas() []*Schema {
	EnsureModelSchemasRegistered()
	ro := core.GetRegisteredObjects(NAMESPACE)
	rarray := make([]*Schema, 0, len(ro))
	for _, v := range ro {
		if r, ok := v.(*Schema); ok {
			rarray = append(rarray, r)
		}
	}
	return rarray
}

func FullTableName(schemaName, tableName string) string {
	if schemaName != "" {
		return fmt.Sprintf("%s.%s", schemaName, tableName)
	}
	return tableName
}

var ToSnakeCase = core.ToSnakeCase
var ToPascalCase = core.ToPascalCase

func CloneDeep(ts *Table) *Table {
	if ts == nil {
		return nil
	}

	clone := &Table{
		Type:       ts.Type,
		SchemaName: ts.SchemaName,
		TableName:  ts.TableName,
		Comment:    ts.Comment,
	}

	// Deep copy Columns slice and its contents
	if ts.Columns != nil {
		clone.Columns = make([]Column, len(ts.Columns))
		for i, col := range ts.Columns {
			clone.Columns[i] = col
			// Deep copy FieldIndex slice if present
			if col.FieldIndex != nil {
				clone.Columns[i].FieldIndex = make([]int, len(col.FieldIndex))
				copy(clone.Columns[i].FieldIndex, col.FieldIndex)
			}
		}
	}

	// Deep copy Relations slice and its contents
	if ts.Relations != nil {
		clone.Relations = make([]Relation, len(ts.Relations))
		copy(clone.Relations, ts.Relations)
	}

	// Deep copy Unique constraints
	if ts.Uniques != nil {
		clone.Uniques = make([]Unique, len(ts.Uniques))
		copy(clone.Uniques, ts.Uniques)
	}

	// Deep copy VirtualFields
	if ts.VirtualFields != nil {
		clone.VirtualFields = make([]ReadOnlyVirtualField, len(ts.VirtualFields))
		copy(clone.VirtualFields, ts.VirtualFields)
	}

	return clone
}

func GetModelAndSchemaNames(s string) (model string, schema string) {
	s = strings.TrimSpace(s)
	s = strings.ToLower(s)
	if s == "" {
		return s, s
	}
	if strings.HasSuffix(s, core.MODEL_SUFFIX) {
		return s, strings.TrimSuffix(s, core.MODEL_SUFFIX)
	}
	return s + core.MODEL_SUFFIX, s
}

func ConvertIfTemporal(raw any, variant TemporalityType) any {
	if raw == nil {
		return raw
	}
	var t time.Time
	switch v := raw.(type) {
	case time.Time:
		t = v
	case *time.Time:
		if v != nil {
			t = *v
		}
	default:
		return raw
	}

	if t.IsZero() {
		return t
	}

	switch variant {
	case Timestamp:
		return t.UTC()
	case DateTime:
		return t.In(time.Local)
	default:
		return core.ToDate(t)
	}
}

var TIME_TYPE = reflect.TypeFor[time.Time]()
var POINTER_TIME_TYPE = reflect.TypeFor[*time.Time]()

type Blob = shared.Blob
type Clob = shared.Clob

var BLOB_TYPE = shared.BLOB_TYPE
var POINTER_BLOB_TYPE = shared.POINTER_BLOB_TYPE
var CLOB_TYPE = shared.CLOB_TYPE
var POINTER_CLOB_TYPE = shared.POINTER_CLOB_TYPE

func ResolveForName(name string) (*Schema, *Table, core.Err) {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, nil, core.AsErr(common.ErrInvalidData, "entity name is empty")
	}
	EnsureModelSchemasRegistered()
	var schema *Schema
	var t *Table
	var found, ok bool
	for _, obj := range core.GetRegisteredObjects(NAMESPACE) {
		if schema, ok = obj.(*Schema); ok {
			t, found = schema.GetTableForName(name)
		}
		if found {
			break
		}
	}
	if found {
		return schema, t, nil
	}
	return nil, nil, core.AsErr(ErrEntityNotFound, name)
}

func ResolveForType[T any]() (*Schema, *Table, core.Err) {
	t := core.UnwrapType(reflect.TypeFor[T]())
	if t == nil {
		return nil, nil, core.AsErr(common.ErrInvalidType, "cannot resolve type parameter")
	}
	_, _, qualifiedName := core.GetQualifiedName(t)
	return ResolveForName(qualifiedName)
}
