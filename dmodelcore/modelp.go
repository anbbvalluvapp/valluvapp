package dmodelcore

import (
	"context"
	"fmt"
	"reflect"
	"strconv"
	"strings"
	"sync"
	_ "valluvapp/common"
	"valluvapp/core"
	"valluvapp/logging"
	"valluvapp/shared"
)

var (
	m2mTable *Table
	m2mInit  sync.Once
)

var SystemUpdatableColumns = map[string]bool{
	ToSnakeCase(core.LAST_UPDATED_AT_ATTR_NAME): true,
	ToSnakeCase(core.LAST_UPDATED_BY_ATTR_NAME): true,
	ToSnakeCase(core.VERSION_ATTR_NAME):         true,
	// ToSnakeCase(core.ACTIVE_ATTR_NAME):          true,
	// ToSnakeCase(core.DEACTIVATED_ON_ATTR_NAME):  true,
}

var InsertOnlyColumns = map[string]bool{
	ToSnakeCase(core.ID_ATTR_NAME):           true,
	ToSnakeCase(core.TYPE_NAME_ATTR_NAME):    true,
	ToSnakeCase(core.TYPE_VERSION_ATTR_NAME): true,
	ToSnakeCase(core.CREATED_AT_ATTR_NAME):   true,
	ToSnakeCase(core.CREATED_BY_ATTR_NAME):   true,
	ToSnakeCase(core.TENANT_ID_ATTR_NAME):    true,
}

func parseUniqueTag(tagVal string) []Unique {
	u := make([]Unique, 0)
	if tagVal == "" {
		return u
	}

	// Split by semicolon to separate individual unique constraints
	for _, constraintStr := range strings.Split(tagVal, ";") {
		constraintStr = strings.TrimSpace(constraintStr)
		if constraintStr == "" {
			continue
		}

		// Split by comma for columns inside a composite constraint
		var names []string
		for _, col := range strings.Split(constraintStr, ",") {
			col = strings.TrimSpace(col)
			if col != "" {
				names = append(names, col)
			}
		}

		if len(names) > 0 {
			u = append(u, Unique{FieldNames: names})
		}
	}

	return u
}

func parseColumn(tag string, field reflect.StructField, table *Table, currentIndexPath []int, sourceType string) {
	parts := strings.Split(tag, ",")

	fieldType := core.UnwrapType(field.Type)
	var csType CaseSensitiveType = CaseNA
	if fieldType != nil && fieldType.Kind() == reflect.String {
		csType = CaseInsensitive
	}

	col := Column{
		FieldName:       field.Name,
		ColumnName:      ToSnakeCase(field.Name),
		GoType:          field.Type,
		FieldIndex:      currentIndexPath,
		SourceType:      sourceType,
		Comment:         field.Tag.Get(COMMENT_TAG),
		Temporality:     Date, //default to date. Timestamp & DateTime has to be explicitly marked
		CaseSensitivity: csType,
	}
	if parts[0] != "" && parts[0] != "-" {
		col.ColumnName = parts[0]
	}

	// Directly set values on the col struct based on tags
	for _, opt := range parts[1:] {
		opt = strings.TrimSpace(opt)

		switch {
		case opt == "case_sensitive" || opt == "casesensitive":
			col.CaseSensitivity = CaseSensitive
		case opt == "case_insensitive" || opt == "caseinsensitive":
			col.CaseSensitivity = CaseInsensitive
		case opt == string(Timestamp):
			col.Temporality = Timestamp
		case opt == string(DateTime):
			col.Temporality = DateTime
		case opt == string(Date):
			col.Temporality = Date
		case opt == "pk":
			col.IsPK = true
		case opt == "fk":
			col.IsFK = true
		case opt == "nullable":
			col.Nullable = true
		case opt == "notnull":
			col.Nullable = false
		case strings.HasPrefix(opt, "size:"):
			col.Size, _ = strconv.Atoi(strings.TrimPrefix(opt, "size:"))
		case strings.HasPrefix(opt, "dbtype:"):
			col.DBType = strings.ToLower(strings.TrimPrefix(opt, "dbtype:"))
			if strings.Contains(col.DBType, "char") || strings.Contains(col.DBType, "text") || strings.Contains(col.DBType, "clob") {
				if col.CaseSensitivity == CaseNA {
					col.CaseSensitivity = CaseInsensitive
				}
			}
		case strings.HasPrefix(opt, "min:"):
			col.Min = strings.TrimPrefix(opt, "min:")
		case strings.HasPrefix(opt, "max:"):
			col.Max = strings.TrimPrefix(opt, "max:")
		case strings.HasPrefix(opt, "precision:"):
			precParts := strings.Split(strings.TrimPrefix(opt, "precision:"), ";")
			if len(precParts) > 0 {
				col.Precision, _ = strconv.Atoi(precParts[0])
			}
			if len(precParts) > 1 {
				col.Scale, _ = strconv.Atoi(precParts[1])
			}
		case opt == "unique":
			col.IsUnique = true
		}
	}

	if core.IsPointer(field.Type) {
		col.Nullable = true
	}

	shared.ParseOLAPColumnTag(field, &col, table)
	table.Columns = append(table.Columns, col)
}

func (s *Schema) parseRelation(ctx context.Context, relTag string, field reflect.StructField, t reflect.Type, table *Table, discovered map[string]*Table, currentIndexPath []int) {
	parts := strings.Split(relTag, ",")
	unwrappedType := core.UnwrapType(field.Type)
	_, base := core.GetPackageName(unwrappedType)
	_, schemaName := GetModelAndSchemaNames(base)
	var rel = Relation{
		FieldName:      field.Name,
		FieldIndex:     currentIndexPath,
		RelatedToType:  unwrappedType,
		TargetSchema:   schemaName,
		TargetTypeName: unwrappedType.Name(),
		References:     ToSnakeCase(core.ID_ATTR_NAME), // Default target primary key
	}

	for _, part := range parts {
		switch {
		case part == "nullable":
			rel.Nullable = true
		case part == "belongs_to":
			rel.RelType = BelongsTo
		case part == "has_many":
			rel.RelType = HasMany
		case part == "linked_to":
			rel.RelType = LinkedTo
		case part == "many_to_many":
			e, _ := core.GetValue(ctx, entityKey)
			rel.JoinTable = fmt.Sprintf("%s%s", e.Name(), rel.TargetTypeName)
			rel.RelType = ManyToMany
		case strings.HasPrefix(part, "join:"):
			rel.JoinTable = strings.TrimPrefix(part, "join:")
		case strings.HasPrefix(part, "schema:"):
			rel.TargetSchema = strings.TrimPrefix(part, "schema:")
		case strings.HasPrefix(part, "fk:"):
			rel.ForeignKey = strings.TrimPrefix(part, "fk:")
		case strings.HasPrefix(part, "references:"):
			rel.References = strings.TrimPrefix(part, "references:")
		}
	}

	if rel.RelType == ManyToMany && rel.TargetSchema == "" {
		panic(core.AsErr(ErrSchemaNotFound, fmt.Sprintf("%s.%s missing schema for %v", t.Name(), rel.FieldName, rel), nil))
	}

	if rel.ForeignKey == "" {
		switch rel.RelType {
		case ManyToMany:
			entity, ok := core.GetValue(ctx, entityKey)
			if !ok || entity == nil {
				panic(fmt.Sprintf("Unxpected value for %s, %v", entityKey, ctx.Value(entityKey)))
			}
			rel.ForeignKey = fmt.Sprintf("%s,%s", ToSnakeCase(entity.Name()+core.ID_ATTR_NAME), ToSnakeCase(rel.TargetTypeName+core.ID_ATTR_NAME))
		case BelongsTo:
			rel.ForeignKey = ToSnakeCase(rel.FieldName + core.ID_ATTR_NAME)
		case HasMany, LinkedTo:
			// No physical foreign key constraint on the table
		}
	}

	table.Relations = append(table.Relations, rel)
	isRelational := reflect.PointerTo(rel.RelatedToType).Implements(VERSIONED_TYPE) ||
		rel.RelatedToType.Implements(VERSIONED_TYPE)
	// Record and traverse target type for graph traversal
	if rel.RelatedToType.Kind() == reflect.Struct && rel.RelatedToType.Name() != "" && isRelational {
		_, _, key := core.GetQualifiedName(rel.RelatedToType)
		if _, exists := discovered[key]; !exists {
			targetSchema := &Table{
				Type:       rel.RelatedToType,
				SchemaName: rel.TargetSchema,
				TableName:  ToSnakeCase(rel.TargetTypeName),
				TypeName:   rel.TargetTypeName,
			}
			discovered[key] = targetSchema
			if logger.IsEnabled(MODULE_NAME, logging.LevelDebug) {
				logger.Debug(MODULE_NAME, "relation.type", ctx, t, rel.RelType, rel.RelatedToType)
			}
			// Recursively parse fields of the related struct type
			// r.parseSchemaLocked(rel.RelatedToType, rel.TargetSchema, discovered)
			if rel.TargetSchema == "" {
				rel.TargetSchema = targetSchema.SchemaName
			}
		}
	}

	// In a BelongsTo relation, current table is child and MUST contain the FK column!
	if rel.RelType == BelongsTo {
		table.AddForeignColumnIfNotExisting(rel, field.Type)
	}

	// Handle synthetic ManyToMany bridge registration in Registry
	if rel.RelType == ManyToMany {
		s.registerSyntheticBridgeTable(ctx, rel, table)
	}
}

func asNames(discovered map[string]*Table) []string {
	names := make([]string, len(discovered))
	i := 0
	for k := range discovered {
		names[i] = k
		i++
	}
	return names
}

var entityKey = core.TypedContextKey[reflect.Type]{Name: "entity"}

type columnOverride struct {
	TargetType string
	FieldName  string
	Opts       []string
}

func parseOverridesTag(field reflect.StructField) []columnOverride {
	typeFilter := strings.TrimSpace(field.Tag.Get("type"))
	fieldsTag := strings.TrimSpace(field.Tag.Get(DISPLAY_FIELDS_TAG))
	defaultOptsRaw := strings.TrimSpace(field.Tag.Get("opts"))
	var defaultOpts []string
	if defaultOptsRaw != "" {
		for _, o := range strings.Split(defaultOptsRaw, ",") {
			if t := strings.TrimSpace(o); t != "" {
				defaultOpts = append(defaultOpts, t)
			}
		}
	}
	if fieldsTag == "" {
		return nil
	}
	var out []columnOverride
	for _, entry := range strings.Split(fieldsTag, ",") {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		var fieldName string
		var opts []string
		if idx := strings.Index(entry, ":"); idx >= 0 {
			fieldName = strings.TrimSpace(entry[:idx])
			optsStr := strings.TrimSpace(entry[idx+1:])
			for _, o := range strings.Split(optsStr, "|") {
				if t := strings.TrimSpace(o); t != "" {
					opts = append(opts, t)
				}
			}
		} else {
			fieldName = entry
			opts = append(opts, defaultOpts...)
		}
		if fieldName != "" && len(opts) > 0 {
			out = append(out, columnOverride{
				TargetType: typeFilter,
				FieldName:  fieldName,
				Opts:       opts,
			})
		}
	}
	return out
}

func parseAccessControlTag(field reflect.StructField) *EntityAccessControl {
	ac := &EntityAccessControl{
		App:      strings.ToLower(strings.TrimSpace(field.Tag.Get("app"))),
		Library:  strings.ToLower(strings.TrimSpace(field.Tag.Get("library"))),
		SelfCare: strings.ToLower(strings.TrimSpace(field.Tag.Get("selfcare"))),
	}
	if sfRaw := strings.TrimSpace(field.Tag.Get("safe_fields")); sfRaw != "" {
		for _, part := range strings.Split(sfRaw, ",") {
			if p := strings.TrimSpace(part); p != "" {
				ac.SafeFields = append(ac.SafeFields, p)
			}
		}
	}
	if mdRaw := strings.TrimSpace(field.Tag.Get("max_depth")); mdRaw != "" {
		if d, err := strconv.Atoi(mdRaw); err == nil && d > 0 {
			ac.MaxDepth = d
		}
	}
	if gRaw := strings.TrimSpace(field.Tag.Get("grantable")); gRaw != "" {
		if g, err := strconv.ParseBool(gRaw); err == nil {
			ac.Grantable = &g
		}
	}
	return ac
}

func applyColumnOverrides(table *Table, overrides []columnOverride) {
	if table == nil || len(overrides) == 0 {
		return
	}
	for _, ov := range overrides {
		for i := range table.Columns {
			col := &table.Columns[i]
			if ov.TargetType != "" && !strings.EqualFold(col.SourceType, ov.TargetType) {
				continue
			}
			if ov.FieldName != "*" && !strings.EqualFold(col.FieldName, ov.FieldName) && !strings.EqualFold(col.ColumnName, ov.FieldName) {
				continue
			}
			for _, opt := range ov.Opts {
				lower := strings.ToLower(strings.TrimSpace(opt))
				switch {
				case lower == "notnull":
					col.Nullable = false
				case lower == "nullable":
					col.Nullable = true
				case strings.HasPrefix(lower, "size:"):
					if sz, err := strconv.Atoi(strings.TrimPrefix(lower, "size:")); err == nil && sz > 0 {
						col.Size = sz
					}
				case strings.HasPrefix(lower, "precision:"):
					precParts := strings.Split(strings.TrimPrefix(lower, "precision:"), ";")
					if len(precParts) > 0 {
						if p, err := strconv.Atoi(precParts[0]); err == nil {
							col.Precision = p
						}
					}
					if len(precParts) > 1 {
						if sc, err := strconv.Atoi(precParts[1]); err == nil {
							col.Scale = sc
						}
					}
				}
			}
		}
	}
}

// parseFields processes struct fields, extracts schema metadata, and recursively traverses related types.
func (s *Schema) parseFields(ctx context.Context, t reflect.Type, table *Table, fieldPrefix string, indexPrefix []int, discovered map[string]*Table, overrides *[]columnOverride) {

	for i := 0; i < t.NumField(); i++ {
		field := t.Field(i)
		currentIndexPath := append(append([]int{}, indexPrefix...), i)
		if logger.IsEnabled(MODULE_NAME, logging.LevelVerbose) {
			logger.Verbose(MODULE_NAME, "type.field", ctx, fieldPrefix, field.Name, field.Anonymous, field.Tag.Get(RELATION_TAG))
		}
		tag := field.Tag.Get(ATTR_TAG)
		if tag != "" {
			if tag != "-" {
				parseColumn(tag, field, table, currentIndexPath, t.Name())
			}
			continue
		}

		if field.Type == ENTITYCOMMENT_TYPE {
			table.Comment = field.Tag.Get(COMMENT_TAG)
		}

		if field.Type == HASUNIQUE_TYPE {
			if uniqueTag := field.Tag.Get(UNIQUE_TAG); uniqueTag != "" {
				table.Uniques = parseUniqueTag(uniqueTag)
			}
			continue
		}

		if field.Type == HASDISPLAYSPEC_TYPE {
			if fieldsTag := field.Tag.Get(DISPLAY_FIELDS_TAG); fieldsTag != "" {
				var names []string
				for _, col := range strings.Split(fieldsTag, ",") {
					col = strings.TrimSpace(col)
					if col != "" {
						names = append(names, col)
					}
				}
				table.DisplayFields = names
			}
			table.DisplayFormat = field.Tag.Get(DISPLAY_FORMAT_TAG)
			continue
		}

		if field.Type == HASSEARCHPARAMS_TYPE {
			if fieldsTag := field.Tag.Get(DISPLAY_FIELDS_TAG); fieldsTag != "" {
				table.ParseSearchParams(fieldsTag)
			}
			continue
		}

		if field.Type == HASREADONLYVIRTUAL_TYPE {
			if fieldsTag := field.Tag.Get(DISPLAY_FIELDS_TAG); fieldsTag != "" {
				table.ParseReadOnlyVirtual(t, fieldsTag)
			}
			continue
		}

		if field.Type == HASOLAPSPEC_TYPE {
			shared.ParseOLAPSpecTag(field, table)
			continue
		}

		if field.Type == HASOVERRIDES_TYPE {
			if ovs := parseOverridesTag(field); len(ovs) > 0 && overrides != nil {
				*overrides = append(*overrides, ovs...)
			}
			continue
		}

		if field.Type == HASACCESSCONTROL_TYPE {
			table.AccessControl = parseAccessControlTag(field)
			continue
		}

		if field.Anonymous {
			fieldType := core.UnwrapType(field.Type)
			if fieldType.Kind() == reflect.Struct {
				s.parseFields(ctx, fieldType, table, fieldPrefix+"."+field.Name, currentIndexPath, discovered, overrides)
				continue
			} else {
				logger.Warning(MODULE_NAME, "type.field.ignored", ctx, fieldPrefix+"."+field.Name, field.Type, VERSIONED_TYPE.Name())
			}
		}

		// Relation parsing
		relTag := field.Tag.Get(RELATION_TAG)
		// SK: 5/Oct/2026
		// no need for it to be a pointer.  mandatory
		// objects can be non pointers.
		// if !core.IsPointerOrSliceOfPointers(field.Type) {
		// 	logger.Warning(MODULE_NAME, "type.ignored.wrong", ctx, field.Type, reflect.PointerTo(field.Type))
		// 	continue
		// }
		fieldType := core.UnwrapType(field.Type)
		isVersioned := fieldType.Kind() == reflect.Struct &&
			(reflect.PointerTo(fieldType).Implements(VERSIONED_TYPE) || fieldType.Implements(VERSIONED_TYPE))

		if relTag != "" && isVersioned {
			s.parseRelation(ctx, relTag, field, t, table, discovered, currentIndexPath)
			if logger.IsEnabled(MODULE_NAME, logging.LevelDebug) {
				logger.Debug(MODULE_NAME, "type.field.relation", ctx, t, field.Name, asNames(discovered))
			}
			continue
		}
	}
}

func (s *Schema) addTableMappings(packageQualifiedName string, table *Table) {
	if s.Name != table.SchemaName {
		panic(fmt.Sprintf("Schema name mismatch: %s vs %s for table %s", s.Name, table.SchemaName, packageQualifiedName))
	}
	// package and schema have difference - xxxmodel vs xmodel
	// so register the type under various combos so that it can be found by any of them
	// 1. package.TypeName
	// 2. schema.snake_case_type_name
	// 3. schema.TypeName
	// 4. TypeName
	// 5. snake_case_type_name
	// This ensures that the table can be retrieved using any of these keys.
	// the package.TypeName, schema.snake_case_type_name, schema.TypeName, TypeName
	// all should be available alone
	for _, key := range []string{packageQualifiedName,
		fmt.Sprintf("%s.%s", s.Name, table.TypeName),
		table.TypeName,
		fmt.Sprintf("%s.%s", s.Name, ToSnakeCase(table.TypeName)),
		ToSnakeCase(table.TypeName),
		strings.ToLower(table.TypeName),
		strings.ReplaceAll(ToSnakeCase(table.TypeName), "_", "")} {
		s.tables[key] = table
	}
}

func (*Schema) panicIfM2MTemplateNotLoaded() {
	m2mInit.Do(func() {
		coreSchema, found, cerr := GetDataModel("coremodel")
		if !found {
			panic("Systemic Failure: Schema 'coremodel' not registered.")
		}
		if cerr != nil {
			panic(fmt.Sprintf("Systemic Failure: Error loading coremodel schema: %v", cerr))
		}
		m2mTable, _ = coreSchema.GetTableForName("coremodel.ManyToMany")
	})

	if m2mTable == nil {
		panic("systemic failure: ManyToMany not loaded from coremodel")
	}
}

func (s *Schema) registerSyntheticBridgeTable(ctx context.Context, rel Relation, sourceTable *Table) {
	source, ok := core.GetValue(ctx, entityKey) //what is the source type that is being processed?  this is the type that has the many to many relation
	if !ok || source == nil {
		panic(fmt.Sprintf("Unexpected value for %s, %v", entityKey, ctx.Value(entityKey)))
	}
	bridgeTypeName := source.Name() + rel.TargetTypeName
	bridgeTableName := ToSnakeCase(bridgeTypeName)

	s.panicIfM2MTemplateNotLoaded() // Ensure the ManyToMany template is loaded before proceeding
	bridgeTable := CloneDeep(m2mTable)

	// Override identity for this specific instance of a bridge table
	bridgeTable.TableName = bridgeTableName
	bridgeTable.SchemaName = sourceTable.SchemaName
	bridgeTable.TypeName = bridgeTypeName
	bridgeTable.OLAP = &shared.OLAPTableSpec{Kind: shared.OLAPKindFact}

	_, sourcePackage := core.GetPackageName(sourceTable.Type)

	packageQualifiedName := sourcePackage + "." + bridgeTypeName
	if _, exists := s.tables[packageQualifiedName]; exists {
		return
	}
	s.addTableMappings(packageQualifiedName, bridgeTable)

	sourceId := source.Name() + core.ID_ATTR_NAME
	destId := rel.TargetTypeName + core.ID_ATTR_NAME
	bridgeTable.Uniques = parseUniqueTag(fmt.Sprintf("%s,%s", sourceId, destId))

	sourceFK := ToSnakeCase(sourceId)
	destFK := ToSnakeCase(destId)

	sourceRel := Relation{
		RelType:        BelongsTo,
		FieldName:      source.Name(),
		TargetSchema:   sourceTable.SchemaName,
		TargetTypeName: source.Name(),
		ForeignKey:     sourceFK,
		References:     ToSnakeCase(core.ID_ATTR_NAME),
	}
	destRel := Relation{
		RelType:        BelongsTo,
		FieldName:      rel.TargetTypeName,
		TargetSchema:   rel.TargetSchema,
		TargetTypeName: rel.TargetTypeName,
		ForeignKey:     destFK,
		References:     ToSnakeCase(core.ID_ATTR_NAME),
	}

	bridgeTable.Relations = append(bridgeTable.Relations, sourceRel, destRel)
	bridgeTable.AddForeignColumnIfNotExisting(sourceRel, core.PK_TYPE)
	bridgeTable.AddForeignColumnIfNotExisting(destRel, core.PK_TYPE)

}

// parseSchemaLocked is the workhorse that actually walks starting with the given type
// and creates the TableSchema for that and all the related types
func (s *Schema) parseSchemaLocked(ctx context.Context, t reflect.Type, schemaName string, discovered map[string]*Table) (*Table, map[string]*Table) {
	table := &Table{
		Type:       t,
		TableName:  ToSnakeCase(t.Name()),
		SchemaName: ToSnakeCase(schemaName),
		TypeName:   t.Name(),
	}

	var overrides []columnOverride
	s.parseFields(ctx, t, table, t.Name(), []int{}, discovered, &overrides)
	applyColumnOverrides(table, overrides)
	for _, col := range table.Columns {
		if !col.IsUnique {
			continue
		}
		alreadyPresent := false
		for _, u := range table.Uniques {
			if len(u.FieldNames) == 1 && (strings.EqualFold(u.FieldNames[0], col.FieldName) || strings.EqualFold(u.FieldNames[0], col.ColumnName)) {
				alreadyPresent = true
				break
			}
		}
		if !alreadyPresent {
			table.Uniques = append(table.Uniques, Unique{FieldNames: []string{col.FieldName}})
		}
	}
	var validVfs []ReadOnlyVirtualField
	for _, vf := range table.VirtualFields {
		matchedRel, _ := table.FindRelation(vf.RelationName)
		if matchedRel != nil && matchedRel.RelType == BelongsTo {
			validVfs = append(validVfs, vf)
		} else if logger.IsEnabled(MODULE_NAME, logging.LevelWarning) {
			logger.Warning(MODULE_NAME, "virtual.field.ignored", ctx, t.Name(), vf.RelationName)
		}
	}
	table.VirtualFields = validVfs
	return table, discovered
}

// registerTypeLocked recursively walks the graph of types via relations
func (s *Schema) registerTypeLocked(ctx context.Context, t reflect.Type, discovered map[string]*Table) core.Err {
	if discovered == nil {
		discovered = make(map[string]*Table)
	}

	t = core.UnwrapType(t)
	if t.Kind() != reflect.Struct || !t.Implements(VERSIONED_TYPE) {
		logger.Warning(MODULE_NAME, "type.ignored.wrong", ctx, t, VERSIONED_TYPE)
		return nil
	}
	_, _, packageQualifiedName := core.GetQualifiedName(t)
	if t, exists := s.tables[packageQualifiedName]; exists && t.Loaded {
		return nil
	}

	if logger.IsEnabled(MODULE_NAME, logging.LevelInfo) {
		logger.Info(MODULE_NAME, "type.registration", ctx, t, s.ModelName, s.Name)
	}
	ctx = core.WithValue(ctx, entityKey, t)
	_, packageName := core.GetPackageName(t)
	if packageName == "" || packageName != s.ModelName {
		logger.Warning(MODULE_NAME, "type.ignored.package", ctx, t, packageName, s.Name)
		return nil
	}
	// Parse table for current type
	registeredTable, discovered := s.parseSchemaLocked(ctx, t, s.Name, discovered)
	if logger.IsEnabled(MODULE_NAME, logging.LevelVerbose) {
		registeredTable.PrintRecursive(logger, " ", make(map[string]bool))
	}
	s.addTableMappings(packageQualifiedName, registeredTable)
	registeredTable.Loaded = true
	if logger.IsEnabled(MODULE_NAME, logging.LevelDebug) {
		logger.Debug(MODULE_NAME, "type.registered", ctx, t, len(registeredTable.Columns), len(registeredTable.Relations), len(registeredTable.Uniques))
	}
	ctx = core.WithValue(ctx, entityKey, nil)

	// Walk graph: recursively register all discovered target relation types
	for key, discTable := range discovered {
		discoveredType := discTable.Type
		if logger.IsEnabled(MODULE_NAME, logging.LevelDebug) {
			logger.Debug(MODULE_NAME, "type.discovered", ctx, key, discoveredType)
		}

		_, base := core.GetPackageName(discoveredType)
		modelName, schemaName := GetModelAndSchemaNames(base)

		if modelName == "" || schemaName == "" {
			return core.AsErr(ErrModelNameInvalid, fmt.Sprintf("%T: modelName %q or schemaName %q can't be empty", discoveredType, modelName, schemaName), nil)
		}
		if thisSchema, err := RegisterDataModel(modelName); err != nil {
			return err
		} else {
			if err = thisSchema.registerTypeLocked(ctx, discoveredType, discovered); err != nil {
				return err
			}
		}
	}
	return nil
}

func hasColumnFieldCaseInsensitive(tbl *Table, fieldName string) bool {
	if tbl == nil || fieldName == "" {
		return false
	}
	for _, col := range tbl.Columns {
		if strings.EqualFold(col.FieldName, fieldName) {
			return true
		}
	}
	return false
}

// validateSearchParams verifies at schema registration time that every entry declared in
// HasSearchParams resolves to a real column on table or a 1-level relation's target table.
func (s *Schema) validateSearchParams(table *Table) core.Err {
	if table == nil || len(table.SearchParams) == 0 {
		return nil
	}
	for _, param := range table.SearchParams {
		if !strings.Contains(param, ".") {
			if !hasColumnFieldCaseInsensitive(table, param) {
				return core.AsErr(core.ErrInvalidValue, fmt.Sprintf("invalid HasSearchParams field %q on %s.%s: column not found", param, table.SchemaName, table.TypeName))
			}
			continue
		}
		parts := strings.SplitN(param, ".", 2)
		relName, attrName := parts[0], parts[1]
		rel, ok := table.FindRelation(relName)
		if !ok || rel == nil {
			return core.AsErr(core.ErrInvalidValue, fmt.Sprintf("invalid HasSearchParams relation %q in %q on %s.%s: relation not found", relName, param, table.SchemaName, table.TypeName))
		}
		var targetTable *Table
		if strings.EqualFold(rel.TargetSchema, s.Name) || rel.TargetSchema == "" {
			targetTable, _ = s.GetTableForName(rel.TargetTypeName)
		} else {
			mName, _ := GetModelAndSchemaNames(rel.TargetSchema)
			if targetSchema, found, err := core.GetItemForName[Schema](asDataModelName(mName)); found && err == nil && targetSchema != nil {
				targetTable, _ = targetSchema.GetTableForName(rel.TargetTypeName)
			}
		}
		if targetTable == nil {
			return core.AsErr(core.ErrInvalidValue, fmt.Sprintf("invalid HasSearchParams target table %q for %q on %s.%s: target schema not resolved", rel.TargetTypeName, param, table.SchemaName, table.TypeName))
		}
		if !hasColumnFieldCaseInsensitive(targetTable, attrName) {
			return core.AsErr(core.ErrInvalidValue, fmt.Sprintf("invalid HasSearchParams attribute %q in %q on %s.%s: column not found on %s.%s", attrName, param, table.SchemaName, table.TypeName, targetTable.SchemaName, targetTable.TypeName))
		}
	}
	return nil
}

func (s *Schema) captureState(ctx context.Context, m any) map[string]any {
	state := make(map[string]any)
	v := reflect.ValueOf(m)
	if v.Kind() == reflect.Pointer {
		v = v.Elem()
	}

	schema := s.GetTableForType(ctx, core.GetUnderlyingType(m))
	for _, col := range schema.Columns {
		if len(col.FieldIndex) > 0 {
			val := v.FieldByIndex(col.FieldIndex)
			if col.IsFK {
				if fkVal, ok := ExtractFKValue(val, col.Nullable); ok {
					state[col.ColumnName] = fkVal
					continue
				}
			}
			// Convert zero values of nullable columns to nil (SQL NULL)
			if col.Nullable && val.IsZero() {
				state[col.ColumnName] = nil
			} else {
				state[col.ColumnName] = ConvertIfTemporal(val.Interface(), col.Temporality)
			}
		}
	}
	return state
}
