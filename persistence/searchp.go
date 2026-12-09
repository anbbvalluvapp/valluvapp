package persistence

import (
	"fmt"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"valluvapp/core"
	"valluvapp/dmodelcore"
	"valluvapp/shared"
)

type PredicateNode struct {
	And      []*PredicateNode
	Or       []*PredicateNode
	Field    string
	Op       PredicateOp
	Value    any
	Subquery *SearchQuerySpec
}

func (p *PredicateNode) IsGroup() bool {
	return len(p.And) > 0 || len(p.Or) > 0
}

type JoinNode struct {
	Alias      string
	EntityType string
	LeftField  string
	RightField string
	JoinType   string // "INNER", "LEFT", etc.
}

type EntityNode struct {
	Alias      string
	EntityType string
	Projection []string
	Where      *PredicateNode
	Joins      []*JoinNode
}

type SearchQuerySpec struct {
	RootAlias     string
	Entities      map[string]*EntityNode
	Registry      *dmodelcore.Schema
	Sort          string
	Limit         int
	Offset        int
	IsSubquery    bool
	CaseSensitive bool
}

func normalizeSearchQuery(registry *dmodelcore.Schema, rootAlias string, spec map[string]any) (*SearchQuerySpec, error) {
	sq := &SearchQuerySpec{
		RootAlias: rootAlias,
		Entities:  make(map[string]*EntityNode),
		Registry:  registry,
	}

	if cs, ok := spec[shared.QueryKeyCaseSensitive].(bool); ok {
		sq.CaseSensitive = cs
	} else if cs, ok := spec[shared.QueryKeyCaseSensitiveCamel].(bool); ok {
		sq.CaseSensitive = cs
	}

	var parseEntity func(alias string, nodeVal map[string]any) error
	parseEntity = func(alias string, nodeVal map[string]any) error {
		entityNode := &EntityNode{Alias: alias}

		if t, ok := nodeVal[shared.QueryKeyType].(string); ok {
			entityNode.EntityType = t
		}

		// Handle typed slice (tests) and interface slice (JSON unmarshaling)
		if proj, ok := nodeVal[shared.QueryKeyProjection].([]string); ok {
			entityNode.Projection = proj
		} else if projRaw, ok := nodeVal[shared.QueryKeyProjection].([]any); ok {
			for _, p := range projRaw {
				if ps, ok := p.(string); ok {
					entityNode.Projection = append(entityNode.Projection, ps)
				}
			}
		}

		if where, ok := nodeVal[shared.QueryKeyWhere].(map[string]any); ok {
			pred, err := normalizePredicate(registry, where)
			if err != nil {
				return core.AsErr(ErrInvalidWhereClause, fmt.Sprintf("invalid where clause for %s", alias), map[string]any{"error": err.Error()})
			}
			entityNode.Where = pred
		}

		if joins, ok := nodeVal[shared.QueryKeyJoins].(map[string]any); ok {
			for jAlias, jVal := range joins {
				jv, ok := jVal.(map[string]any)
				if !ok {
					return core.AsErr(ErrJoinSpecInvalid, fmt.Sprintf("join spec for %s must be a map", jAlias))
				}

				jn := &JoinNode{Alias: jAlias}
				if t, ok := jv[shared.QueryKeyType].(string); ok {
					jn.EntityType = t
				}
				if jt, ok := jv[shared.QueryKeyJoinType].(string); ok {
					jn.JoinType = strings.ToUpper(strings.TrimSpace(jt))
				} else if jt, ok := jv[shared.QueryKeyJoinTypeCamel].(string); ok {
					jn.JoinType = strings.ToUpper(strings.TrimSpace(jt))
				}
				if on, ok := jv[shared.QueryKeyOn].(map[string]any); ok {
					if l, ok := on[shared.QueryKeyLeft].(string); ok {
						jn.LeftField = l
					}
					if r, ok := on[shared.QueryKeyRight].(string); ok {
						jn.RightField = r
					}
				}
				entityNode.Joins = append(entityNode.Joins, jn)

				// Recursively parse the joined entity and map it to sq.Entities
				if err := parseEntity(jAlias, jv); err != nil {
					return err
				}
			}
		}

		sq.Entities[alias] = entityNode
		return nil
	}

	// Iterate over the top-level spec (which should now be correctly alias-keyed)
	for alias, val := range spec {
		nodeVal, ok := val.(map[string]any)
		if !ok {
			// Skip metadata keys like "root": "someAlias" in subqueries where the value is a string
			if alias == shared.QueryKeyRoot {
				continue
			}
			return nil, core.AsErr(ErrEntitySpecInvalid, fmt.Sprintf("entity spec for %s must be a map", alias))
		}
		if err := parseEntity(alias, nodeVal); err != nil {
			return nil, err
		}
	}
	return sq, nil
}

func normalizePredicate(registry *dmodelcore.Schema, spec map[string]any) (*PredicateNode, error) {
	if and, ok := spec[shared.QueryKeyAnd].([]any); ok {
		var children []*PredicateNode
		for _, child := range and {
			cv, ok := child.(map[string]any)
			if !ok {
				return nil, core.AsErr(ErrAndElementInvalid, "AND element must be a map")
			}
			p, err := normalizePredicate(registry, cv)
			if err != nil {
				return nil, err
			}
			children = append(children, p)
		}
		return &PredicateNode{And: children}, nil
	}

	if or, ok := spec[shared.QueryKeyOr].([]any); ok {
		var children []*PredicateNode
		for _, child := range or {
			cv, ok := child.(map[string]any)
			if !ok {
				return nil, core.AsErr(ErrOrElementInvalid, "OR element must be a map")
			}
			p, err := normalizePredicate(registry, cv)
			if err != nil {
				return nil, err
			}
			children = append(children, p)
		}
		return &PredicateNode{Or: children}, nil
	}

	field, _ := spec[shared.QueryKeyField].(string)
	op, _ := spec[shared.QueryKeyOp].(string)
	val := spec[shared.QueryKeyValue]

	opStr := strings.ToLower(strings.TrimSpace(op))
	switch opStr {
	case string(OpNeq), string(OpNeqExc), string(OpNeqLtGt), "not_eq":
		opStr = string(OpNe)
	case string(OpEqEq), "=":
		opStr = string(OpEq)
	case string(OpIsNullUS):
		opStr = string(OpIsNull)
	case string(OpIsNotNullUS):
		opStr = string(OpIsNotNull)
	}

	node := &PredicateNode{
		Field: field,
		Op:    PredicateOp(opStr),
		Value: val,
	}

	if subqSpec, ok := spec[shared.QueryKeySubquery].(map[string]any); ok {
		rootAlias := "sq"
		if ra, ok := subqSpec[shared.QueryKeyRoot].(string); ok {
			rootAlias = ra
		}
		subq, err := normalizeSearchQuery(registry, rootAlias, subqSpec)
		if err != nil {
			return nil, err
		}
		subq.IsSubquery = true
		node.Subquery = subq
		return node, nil
	}

	return node, nil
}

func (e *RepositoryEngine) compilePredicate(sq *SearchQuerySpec, node *PredicateNode, alias string, globalArgs *[]any) (string, []any, error) {
	if node.IsGroup() {
		if len(node.And) > 0 {
			var parts []string
			for _, child := range node.And {
				s, args, err := e.compilePredicate(sq, child, alias, globalArgs)
				if err != nil {
					return "", nil, err
				}
				parts = append(parts, s)
				*globalArgs = append(*globalArgs, args...)
			}
			return "(" + strings.Join(parts, " AND ") + ")", nil, nil
		}
		if len(node.Or) > 0 {
			var parts []string
			for _, child := range node.Or {
				s, args, err := e.compilePredicate(sq, child, alias, globalArgs)
				if err != nil {
					return "", nil, err
				}
				parts = append(parts, s)
				*globalArgs = append(*globalArgs, args...)
			}
			return "(" + strings.Join(parts, " OR ") + ")", nil, nil
		}
	}

	targetAlias := alias
	targetField := node.Field

	// Parse explicitly aliased fields (e.g. "j_address_0.ZipCode")
	if strings.Contains(node.Field, ".") {
		parts := strings.SplitN(node.Field, ".", 2)
		targetAlias = parts[0]
		targetField = parts[1]
	}

	entityNode := sq.Entities[targetAlias]
	if entityNode == nil {
		return "", nil, core.AsErr(ErrAliasNotFound, fmt.Sprintf("could not resolve entity alias %s", targetAlias))
	}

	table := e.resolveEntityType(entityNode.EntityType)
	if table == nil {
		return "", nil, core.AsErr(ErrTableResolveFail, fmt.Sprintf("could not resolve table for entity type %s (alias %s)", entityNode.EntityType, targetAlias))
	}

	col, found := table.GetColumn(targetField, "")
	if !found {
		col, found = table.GetColumn("", core.ToSnakeCase(targetField))
	}
	if !found {
		return "", nil, core.AsErr(ErrFieldNotFound, fmt.Sprintf("field %s not found in table %s", targetField, table.TableName))
	}

	val := convertToGoType(node.Value, col.GoType)
	quotedCol := fmt.Sprintf("%s.%s", e.dialect.QuoteIdentifier(targetAlias), e.dialect.QuoteIdentifier(col.ColumnName))

	caseInsensitive := col.IsCaseInsensitive() && !sq.CaseSensitive

	switch node.Op {
	case OpEq, OpEqEq:
		if caseInsensitive {
			return fmt.Sprintf("LOWER(%s) = LOWER(%s)", quotedCol, e.dialect.Placeholder(len(*globalArgs)+1)), []any{val}, nil
		}
		return fmt.Sprintf("%s = %s", quotedCol, e.dialect.Placeholder(len(*globalArgs)+1)), []any{val}, nil
	case OpNe, OpNeq, OpNeqExc, OpNeqLtGt:
		if caseInsensitive {
			return fmt.Sprintf("LOWER(%s) <> LOWER(%s)", quotedCol, e.dialect.Placeholder(len(*globalArgs)+1)), []any{val}, nil
		}
		return fmt.Sprintf("%s <> %s", quotedCol, e.dialect.Placeholder(len(*globalArgs)+1)), []any{val}, nil
	case OpGt:
		if caseInsensitive {
			return fmt.Sprintf("LOWER(%s) > LOWER(%s)", quotedCol, e.dialect.Placeholder(len(*globalArgs)+1)), []any{val}, nil
		}
		return fmt.Sprintf("%s > %s", quotedCol, e.dialect.Placeholder(len(*globalArgs)+1)), []any{val}, nil
	case OpLt:
		if caseInsensitive {
			return fmt.Sprintf("LOWER(%s) < LOWER(%s)", quotedCol, e.dialect.Placeholder(len(*globalArgs)+1)), []any{val}, nil
		}
		return fmt.Sprintf("%s < %s", quotedCol, e.dialect.Placeholder(len(*globalArgs)+1)), []any{val}, nil
	case OpGte:
		if caseInsensitive {
			return fmt.Sprintf("LOWER(%s) >= LOWER(%s)", quotedCol, e.dialect.Placeholder(len(*globalArgs)+1)), []any{val}, nil
		}
		return fmt.Sprintf("%s >= %s", quotedCol, e.dialect.Placeholder(len(*globalArgs)+1)), []any{val}, nil
	case OpLte:
		if caseInsensitive {
			return fmt.Sprintf("LOWER(%s) <= LOWER(%s)", quotedCol, e.dialect.Placeholder(len(*globalArgs)+1)), []any{val}, nil
		}
		return fmt.Sprintf("%s <= %s", quotedCol, e.dialect.Placeholder(len(*globalArgs)+1)), []any{val}, nil
	case OpIn:
		sliceVal := reflect.ValueOf(val)
		if sliceVal.Kind() == reflect.Slice {
			count := sliceVal.Len()
			if count == 0 {
				return "", nil, core.AsErr(core.ErrUser, fmt.Sprintf("operator IN requires at least one value for field %s", targetField))
			}
			placeholders := make([]string, count)
			args := make([]any, count)
			for i := 0; i < count; i++ {
				ph := e.dialect.Placeholder(len(*globalArgs) + 1 + i)
				if caseInsensitive {
					ph = fmt.Sprintf("LOWER(%s)", ph)
				}
				placeholders[i] = ph
				args[i] = sliceVal.Index(i).Interface()
			}
			colExpr := quotedCol
			if caseInsensitive {
				colExpr = fmt.Sprintf("LOWER(%s)", quotedCol)
			}
			return e.dialect.BuildIn(colExpr, placeholders), args, nil
		}
		placeholder := e.dialect.Placeholder(len(*globalArgs) + 1)
		colExpr := quotedCol
		if caseInsensitive {
			colExpr = fmt.Sprintf("LOWER(%s)", quotedCol)
			placeholder = fmt.Sprintf("LOWER(%s)", placeholder)
		}
		return e.dialect.BuildIn(colExpr, []string{placeholder}), []any{val}, nil
	case OpIsNotNull, OpIsNotNullUS:
		return fmt.Sprintf("%s IS NOT NULL", quotedCol), nil, nil
	case OpIsNull, OpIsNullUS:
		return fmt.Sprintf("%s IS NULL", quotedCol), nil, nil
	case OpLike, OpIlike:
		colType := col.GoType
		if colType != nil && colType.Kind() == reflect.Pointer {
			colType = colType.Elem()
		}
		if colType == nil || colType.Kind() != reflect.String {
			cleanVal := val
			if s, ok := val.(string); ok {
				cleanVal = convertToGoType(strings.Trim(s, "%_"), col.GoType)
			}
			return fmt.Sprintf("%s = %s", quotedCol, e.dialect.Placeholder(len(*globalArgs)+1)), []any{cleanVal}, nil
		}
		placeholder := e.dialect.Placeholder(len(*globalArgs) + 1)
		likeCaseInsensitive := !sq.CaseSensitive || node.Op == OpIlike
		return e.dialect.BuildLike(quotedCol, placeholder, likeCaseInsensitive), []any{val}, nil
	case OpInSubquery:
		subSQL, subArgs, err := e.compileSearchSQL(node.Subquery)
		if err != nil {
			return "", nil, err
		}
		colExpr := quotedCol
		if caseInsensitive {
			colExpr = fmt.Sprintf("LOWER(%s)", quotedCol)
		}
		return e.dialect.BuildIn(colExpr, []string{subSQL}), subArgs, nil
	default:
		return "", nil, core.AsErr(ErrOperatorUnsupported, fmt.Sprintf("unsupported operator %s", node.Op))
	}
}

func convertToGoType(val any, targetType reflect.Type) any {
	if val == nil || targetType == nil {
		return val
	}
	if targetType.Kind() == reflect.Pointer {
		targetType = targetType.Elem()
	}

	if slice, ok := val.([]any); ok {
		convertedSlice := make([]any, len(slice))
		for i, item := range slice {
			convertedSlice[i] = convertToGoType(item, targetType)
		}
		return convertedSlice
	}

	strVal, isStr := val.(string)
	if !isStr {
		return val
	}

	trimmed := strings.TrimSpace(strVal)

	switch targetType.Kind() {
	case reflect.Bool:
		if b, err := strconv.ParseBool(trimmed); err == nil {
			return b
		}
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		if i, err := strconv.ParseInt(trimmed, 10, 64); err == nil {
			return i
		}
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		if u, err := strconv.ParseUint(trimmed, 10, 64); err == nil {
			return u
		}
	case reflect.Float32, reflect.Float64:
		if f, err := strconv.ParseFloat(trimmed, 64); err == nil {
			return f
		}
	}

	return val
}

func getPKColumnName(t *dmodelcore.Table) string {
	for _, col := range t.Columns {
		if col.IsPK {
			return col.ColumnName
		}
	}
	return "id"
}

// resolveJoinColumns dynamically resolves Left/Right join column names according to
// parent (PK) -> child (FK) relational hierarchy.
// resolveJoinColumns dynamically resolves Left/Right join column names strictly using
// physical BelongsTo foreign key ownership (Child FK = Parent PK).
func resolveJoinColumns(sourceTable, targetTable *dmodelcore.Table, jn *JoinNode) (string, string, error) {
	// 1. Explicit field overrides supplied in the payload
	if jn.LeftField != "" && jn.RightField != "" {
		leftCol, okL := sourceTable.GetColumn(jn.LeftField, "")
		if !okL {
			leftCol, _ = sourceTable.GetColumn("", core.ToSnakeCase(jn.LeftField))
		}
		rightCol, okR := targetTable.GetColumn(jn.RightField, "")
		if !okR {
			rightCol, _ = targetTable.GetColumn("", core.ToSnakeCase(jn.RightField))
		}
		return leftCol.ColumnName, rightCol.ColumnName, nil
	}

	sourcePK := getPKColumnName(sourceTable)
	targetPK := getPKColumnName(targetTable)

	// 2. Source is Child -> Target is Parent (Source physically holds BelongsTo FK)
	var srcRel *dmodelcore.Relation
	for i := range sourceTable.Relations {
		r := &sourceTable.Relations[i]
		if r.RelType == dmodelcore.BelongsTo && strings.EqualFold(r.FieldName, jn.Alias) && strings.EqualFold(r.TargetTypeName, targetTable.Type.Name()) {
			srcRel = r
			break
		}
	}
	if srcRel == nil {
		for i := range sourceTable.Relations {
			r := &sourceTable.Relations[i]
			if r.RelType == dmodelcore.BelongsTo && strings.EqualFold(r.TargetTypeName, targetTable.Type.Name()) {
				srcRel = r
				break
			}
		}
	}
	if srcRel != nil {
		fk := srcRel.ForeignKey
		if col, ok := sourceTable.GetColumn(fk, ""); ok {
			fk = col.ColumnName
		} else if col, ok := sourceTable.GetColumn("", core.ToSnakeCase(fk)); ok {
			fk = col.ColumnName
		} else if fk == "" {
			fk = dmodelcore.ToSnakeCase(targetTable.Type.Name()) + "_id"
		}
		return fk, targetPK, nil
	}

	// 3. Target is Child -> Source is Parent (Target physically holds BelongsTo FK)
	var tgtRel *dmodelcore.Relation
	for i := range targetTable.Relations {
		r := &targetTable.Relations[i]
		if r.RelType == dmodelcore.BelongsTo && strings.EqualFold(r.FieldName, jn.Alias) && strings.EqualFold(r.TargetTypeName, sourceTable.Type.Name()) {
			tgtRel = r
			break
		}
	}
	if tgtRel == nil {
		for i := range targetTable.Relations {
			r := &targetTable.Relations[i]
			if r.RelType == dmodelcore.BelongsTo && strings.EqualFold(r.TargetTypeName, sourceTable.Type.Name()) {
				tgtRel = r
				break
			}
		}
	}
	if tgtRel != nil {
		fk := tgtRel.ForeignKey
		if col, ok := targetTable.GetColumn(fk, ""); ok {
			fk = col.ColumnName
		} else if col, ok := targetTable.GetColumn("", core.ToSnakeCase(fk)); ok {
			fk = col.ColumnName
		} else if fk == "" {
			fk = dmodelcore.ToSnakeCase(sourceTable.Type.Name()) + "_id"
		}
		return sourcePK, fk, nil
	}

	// 4. Physical Column Fallback: Check which table carries <other_entity>_id
	sourceAsParentFK := dmodelcore.ToSnakeCase(sourceTable.Type.Name()) + "_id"
	targetAsParentFK := dmodelcore.ToSnakeCase(targetTable.Type.Name()) + "_id"

	if _, ok := targetTable.GetColumn("", sourceAsParentFK); ok {
		// Target table carries source_id -> Source is Parent (PK), Target is Child (FK)
		return sourcePK, sourceAsParentFK, nil
	} else if _, ok := sourceTable.GetColumn("", targetAsParentFK); ok {
		// Source table carries target_id -> Source is Child (FK), Target is Parent (PK)
		return targetAsParentFK, targetPK, nil
	}

	return "", "", core.AsErr(ErrFKJoinFail, fmt.Sprintf("could not resolve physical FK join ON condition between entity %s and %s", sourceTable.Type.Name(), targetTable.Type.Name()))
}

type joinParentMeta struct {
	parentTable *dmodelcore.Table
	relation    *dmodelcore.Relation
}

func canonicalGridGoType(col dmodelcore.Column) string {
	if col.GoType == nil {
		return "string"
	}
	base := core.UnwrapType(col.GoType)
	if base == nil {
		return "string"
	}
	if base == dmodelcore.TIME_TYPE {
		if col.Temporality != "" {
			return string(col.Temporality)
		}
		return string(dmodelcore.Date)
	}
	return base.Kind().String()
}

func canonicalGridI18nKey(parentTable, entityTable *dmodelcore.Table, rel *dmodelcore.Relation, col dmodelcore.Column) string {
	fieldName := col.FieldName
	if fieldName == "" {
		fieldName = dmodelcore.ToPascalCase(col.ColumnName)
	}
	if parentTable != nil && rel != nil && rel.FieldName != "" &&
		(strings.EqualFold(parentTable.TypeName, entityTable.TypeName) || !strings.EqualFold(rel.FieldName, entityTable.TypeName)) {
		return fmt.Sprintf("%s.%s.%s.%s", parentTable.SchemaName, parentTable.TypeName, rel.FieldName, fieldName)
	}
	return fmt.Sprintf("%s.%s.%s", entityTable.SchemaName, entityTable.TypeName, fieldName)
}

func (e *RepositoryEngine) collectJoinParentMeta(sq *SearchQuerySpec) map[string]joinParentMeta {
	out := make(map[string]joinParentMeta)
	visited := make(map[string]bool)
	var walk func(alias string)
	walk = func(alias string) {
		node := sq.Entities[alias]
		if node == nil {
			return
		}
		sourceTable := e.resolveEntityType(node.EntityType)
		if sourceTable == nil {
			return
		}
		for _, jn := range node.Joins {
			if visited[jn.Alias] {
				continue
			}
			visited[jn.Alias] = true
			targetNode := sq.Entities[jn.Alias]
			if targetNode != nil {
				if targetTable := e.resolveEntityType(targetNode.EntityType); targetTable != nil {
					var rel *dmodelcore.Relation
					for i := range sourceTable.Relations {
						if strings.EqualFold(sourceTable.Relations[i].FieldName, jn.Alias) {
							rel = &sourceTable.Relations[i]
							break
						}
					}
					if rel == nil {
						for i := range sourceTable.Relations {
							if strings.EqualFold(sourceTable.Relations[i].TargetTypeName, targetTable.Type.Name()) {
								rel = &sourceTable.Relations[i]
								break
							}
						}
					}
					out[jn.Alias] = joinParentMeta{
						parentTable: sourceTable,
						relation:    rel,
					}
				}
			}
			walk(jn.Alias)
		}
	}
	walk(sq.RootAlias)
	return out
}

// compileSearchSQL builds the dialect SELECT statement, projections, joins, and WHERE clauses.
func (e *RepositoryEngine) compileSearchSQL(sq *SearchQuerySpec) (string, []any, error) {
	sql, args, _, err := e.compileSearchSQLWithColumns(sq)
	return sql, args, err
}

// compileSearchSQLWithColumns builds the dialect SELECT statement and deterministic canonical GridColumn metadata.
// Fixes:
// 1. Restricts default projections to root.*; joined entities without explicit projections are omitted from SELECT.
// 2. Compiles 2-step ManyToMany bridge joins using synthetic table names and foreign keys (e1.pk = m2m.e1_fk AND m2m.e2_fk = e2.pk).
func (e *RepositoryEngine) compileSearchSQLWithColumns(sq *SearchQuerySpec) (string, []any, []shared.GridColumn, error) {
	var args []any
	var projections []string
	var gridCols []shared.GridColumn
	var joins []string

	rootNode := sq.Entities[sq.RootAlias]
	if rootNode == nil {
		return "", nil, nil, core.AsErr(ErrRootAliasNotFound, fmt.Sprintf("root alias %s not found", sq.RootAlias), nil)
	}

	rootTable := e.resolveEntityType(rootNode.EntityType)
	if rootTable == nil {
		return "", nil, nil, core.AsErr(ErrRootEntityResolveFail, fmt.Sprintf("could not resolve root entity type %s", rootNode.EntityType), nil)
	}

	joinMeta := e.collectJoinParentMeta(sq)
	aliases := make([]string, 0, len(sq.Entities))
	if _, hasRoot := sq.Entities[sq.RootAlias]; hasRoot {
		aliases = append(aliases, sq.RootAlias)
	}
	otherAliases := make([]string, 0, len(sq.Entities))
	for alias := range sq.Entities {
		if alias != sq.RootAlias {
			otherAliases = append(otherAliases, alias)
		}
	}
	sort.Strings(otherAliases)
	aliases = append(aliases, otherAliases...)

	joinTargetCounts := make(map[string]int)
	for _, alias := range aliases {
		if alias == sq.RootAlias {
			continue
		}
		node := sq.Entities[alias]
		if node == nil || len(node.Projection) == 0 || (len(node.Projection) == 1 && node.Projection[0] == "*") {
			continue
		}
		if entityTable := e.resolveEntityType(node.EntityType); entityTable != nil {
			eName := entityTable.Type.Name()
			if eName == "" {
				eName = node.EntityType
			}
			joinTargetCounts[strings.ToLower(eName)]++
		}
	}
	usedOutFields := make(map[string]bool)

	// 1. Compile Projections
	for _, alias := range aliases {
		node := sq.Entities[alias]
		entityTable := e.resolveEntityType(node.EntityType)
		if entityTable == nil {
			return "", nil, nil, core.AsErr(ErrTableResolveFail, fmt.Sprintf("could not resolve entity type %s for alias %s", node.EntityType, alias), nil)
		}

		if alias == sq.RootAlias {
			if len(node.Projection) == 0 || (len(node.Projection) == 1 && node.Projection[0] == "*") {
				projections = append(projections, fmt.Sprintf("%s.*", e.dialect.QuoteIdentifier(alias)))
				for _, col := range entityTable.Columns {
					usedOutFields[strings.ToLower(col.ColumnName)] = true
					gridCols = append(gridCols, shared.GridColumn{
						Field:   col.ColumnName,
						I18nKey: canonicalGridI18nKey(nil, entityTable, nil, col),
						GoType:  canonicalGridGoType(col),
					})
				}
			} else {
				var pkCol *dmodelcore.Column
				for i := range entityTable.Columns {
					if entityTable.Columns[i].IsPK {
						pkCol = &entityTable.Columns[i]
						break
					}
				}
				hasPK := false
				rootProjections := make([]string, 0, len(node.Projection)+1)
				rootGridCols := make([]shared.GridColumn, 0, len(node.Projection)+1)
				for _, fieldName := range node.Projection {
					col, found := entityTable.GetColumn(fieldName, "")
					if !found {
						col, found = entityTable.GetColumn("", core.ToSnakeCase(fieldName))
					}
					if !found {
						return "", nil, nil, core.AsErr(ErrFieldNotFound, fmt.Sprintf("field %s not found in entity %s", fieldName, alias), nil)
					}
					if col.IsPK {
						hasPK = true
					}
					projCol := e.dialect.QuoteIdentifier(col.ColumnName)
					projAlias := e.dialect.QuoteIdentifier(fieldName)
					usedOutFields[strings.ToLower(fieldName)] = true
					rootProjections = append(rootProjections, fmt.Sprintf("%s.%s AS %s", e.dialect.QuoteIdentifier(alias), projCol, projAlias))
					rootGridCols = append(rootGridCols, shared.GridColumn{
						Field:   fieldName,
						I18nKey: canonicalGridI18nKey(nil, entityTable, nil, col),
						GoType:  canonicalGridGoType(col),
					})
				}
				if !sq.IsSubquery && !hasPK && pkCol != nil {
					pkAlias := pkCol.FieldName
					if pkAlias == "" {
						pkAlias = pkCol.ColumnName
					}
					pkExpr := fmt.Sprintf("%s.%s AS %s",
						e.dialect.QuoteIdentifier(alias),
						e.dialect.QuoteIdentifier(pkCol.ColumnName),
						e.dialect.QuoteIdentifier(pkAlias),
					)
					usedOutFields[strings.ToLower(pkAlias)] = true
					rootProjections = append([]string{pkExpr}, rootProjections...)
					pkGrid := shared.GridColumn{
						Field:   pkAlias,
						I18nKey: canonicalGridI18nKey(nil, entityTable, nil, *pkCol),
						GoType:  canonicalGridGoType(*pkCol),
					}
					rootGridCols = append([]shared.GridColumn{pkGrid}, rootGridCols...)
				}
				projections = append(rootProjections, projections...)
				gridCols = append(rootGridCols, gridCols...)
			}
		} else {
			jm := joinMeta[alias]
			// Joined entities: project ONLY if explicitly requested
			if len(node.Projection) == 1 && node.Projection[0] == "*" {
				projections = append(projections, fmt.Sprintf("%s.*", e.dialect.QuoteIdentifier(alias)))
				for _, col := range entityTable.Columns {
					usedOutFields[strings.ToLower(col.ColumnName)] = true
					gridCols = append(gridCols, shared.GridColumn{
						Field:   col.ColumnName,
						I18nKey: canonicalGridI18nKey(jm.parentTable, entityTable, jm.relation, col),
						GoType:  canonicalGridGoType(col),
					})
				}
			} else if len(node.Projection) > 0 {
				for _, fieldName := range node.Projection {
					if fieldName == "*" {
						projections = append(projections, fmt.Sprintf("%s.*", e.dialect.QuoteIdentifier(alias)))
						for _, col := range entityTable.Columns {
							usedOutFields[strings.ToLower(col.ColumnName)] = true
							gridCols = append(gridCols, shared.GridColumn{
								Field:   col.ColumnName,
								I18nKey: canonicalGridI18nKey(jm.parentTable, entityTable, jm.relation, col),
								GoType:  canonicalGridGoType(col),
							})
						}
						continue
					}
					col, found := entityTable.GetColumn(fieldName, "")
					if !found {
						col, found = entityTable.GetColumn("", core.ToSnakeCase(fieldName))
					}
					if !found {
						return "", nil, nil, core.AsErr(ErrFieldNotFound, fmt.Sprintf("field %s not found in entity %s", fieldName, alias), nil)
					}
					projCol := e.dialect.QuoteIdentifier(col.ColumnName)
					entityName := entityTable.Type.Name()
					if entityName == "" {
						entityName = node.EntityType
					}
					outField := fmt.Sprintf("%s_%s", entityName, fieldName)
					if joinTargetCounts[strings.ToLower(entityName)] > 1 || usedOutFields[strings.ToLower(outField)] {
						if jm.relation != nil && jm.relation.FieldName != "" {
							candidate := fmt.Sprintf("%s_%s", jm.relation.FieldName, fieldName)
							if !usedOutFields[strings.ToLower(candidate)] {
								outField = candidate
							} else {
								outField = fmt.Sprintf("%s_%s", alias, fieldName)
							}
						} else {
							outField = fmt.Sprintf("%s_%s", alias, fieldName)
						}
					}
					usedOutFields[strings.ToLower(outField)] = true
					projAlias := e.dialect.QuoteIdentifier(outField)
					projections = append(projections, fmt.Sprintf("%s.%s AS %s", e.dialect.QuoteIdentifier(alias), projCol, projAlias))
					gridCols = append(gridCols, shared.GridColumn{
						Field:   outField,
						I18nKey: canonicalGridI18nKey(jm.parentTable, entityTable, jm.relation, col),
						GoType:  canonicalGridGoType(col),
					})
				}
			}
			// Non-root joins without explicit projections are excluded from SELECT clause
		}
	}

	if len(projections) == 0 {
		projections = append(projections, fmt.Sprintf("%s.*", e.dialect.QuoteIdentifier(sq.RootAlias)))
		for _, col := range rootTable.Columns {
			gridCols = append(gridCols, shared.GridColumn{
				Field:   col.ColumnName,
				I18nKey: canonicalGridI18nKey(nil, rootTable, nil, col),
				GoType:  canonicalGridGoType(col),
			})
		}
	}

	// 2. Compile Joins and Where
	joins, whereClause, args, err := e.compileJoinsAndWhere(sq)
	if err != nil {
		return "", nil, nil, err
	}

	// 3. Resolve Order By and Windowing
	if sq.Limit > 0 || sq.Offset > 0 || strings.TrimSpace(sq.Sort) != "" {
		var orderBy string
		if !sq.IsSubquery {
			ob, err := e.resolveOrderBy(sq, sq.Sort)
			if err != nil {
				return "", nil, nil, err
			}
			orderBy = ob
		}

		sql := e.dialect.BuildSearchSelectWindow(
			projections,
			rootTable.FullTableName(),
			sq.RootAlias,
			joins,
			whereClause,
			orderBy,
			sq.Limit,
			sq.Offset,
		)
		return sql, args, gridCols, nil
	}

	sql := e.dialect.BuildSearchSelect(
		projections,
		rootTable.FullTableName(),
		sq.RootAlias,
		joins,
		whereClause,
	)
	return sql, args, gridCols, nil
}

func (e *RepositoryEngine) compileSearchCountSQL(sq *SearchQuerySpec) (string, []any, error) {
	rootNode := sq.Entities[sq.RootAlias]
	if rootNode == nil {
		return "", nil, core.AsErr(ErrRootAliasNotFound, fmt.Sprintf("root alias %s not found", sq.RootAlias), nil)
	}

	rootTable := e.resolveEntityType(rootNode.EntityType)
	if rootTable == nil {
		return "", nil, core.AsErr(ErrRootEntityResolveFail, fmt.Sprintf("could not resolve root entity type %s", rootNode.EntityType), nil)
	}

	joins, whereClause, args, err := e.compileJoinsAndWhere(sq)
	if err != nil {
		return "", nil, err
	}

	sql := e.dialect.BuildSearchCountSelect(
		rootTable.FullTableName(),
		sq.RootAlias,
		joins,
		whereClause,
	)

	return sql, args, nil
}

func (e *RepositoryEngine) compileJoinsAndWhere(sq *SearchQuerySpec) (joins []string, whereClause string, args []any, err error) {
	visited := make(map[string]bool)
	inlinedJoinWhere := make(map[string]bool)

	joinKeywordFor := func(jt string) string {
		if strings.EqualFold(strings.TrimSpace(jt), "LEFT") || strings.EqualFold(strings.TrimSpace(jt), "LEFT OUTER") {
			return "LEFT JOIN"
		}
		return "JOIN"
	}

	var buildJoins func(alias string) error
	buildJoins = func(alias string) error {
		node := sq.Entities[alias]
		if node == nil {
			return nil
		}
		sourceTable := e.resolveEntityType(node.EntityType)
		if sourceTable == nil {
			return core.AsErr(ErrTableResolveFail, fmt.Sprintf("could not resolve entity type %s for alias %s", node.EntityType, alias), nil)
		}

		for _, jn := range node.Joins {
			if visited[jn.Alias] {
				continue
			}
			visited[jn.Alias] = true

			targetNode := sq.Entities[jn.Alias]
			if targetNode == nil {
				return core.AsErr(ErrAliasNotFound, fmt.Sprintf("join alias %s not found", jn.Alias), nil)
			}
			targetTable := e.resolveEntityType(targetNode.EntityType)
			if targetTable == nil {
				return core.AsErr(ErrTableResolveFail, fmt.Sprintf("could not resolve entity type %s for join alias %s", targetNode.EntityType, jn.Alias), nil)
			}

			var relation *dmodelcore.Relation
			for i := range sourceTable.Relations {
				if strings.EqualFold(sourceTable.Relations[i].FieldName, jn.Alias) {
					relation = &sourceTable.Relations[i]
					break
				}
			}
			if relation == nil {
				for i := range sourceTable.Relations {
					if strings.EqualFold(sourceTable.Relations[i].TargetTypeName, targetTable.Type.Name()) {
						relation = &sourceTable.Relations[i]
						break
					}
				}
			}

			joinKw := joinKeywordFor(jn.JoinType)
			isLeftJoin := joinKw == "LEFT JOIN"
			appendLeftWhereToOn := func(onExpr string) (string, error) {
				if !isLeftJoin || targetNode.Where == nil {
					return onExpr, nil
				}
				wSQL, wArgs, perr := e.compilePredicate(sq, targetNode.Where, jn.Alias, &args)
				if perr != nil {
					return "", core.AsErr(ErrPredicateCompileFail, fmt.Sprintf("failed to compile LEFT JOIN predicate for %s: %v", jn.Alias, perr), nil)
				}
				if wSQL != "" {
					args = append(args, wArgs...)
					inlinedJoinWhere[jn.Alias] = true
					return fmt.Sprintf("%s AND (%s)", onExpr, wSQL), nil
				}
				return onExpr, nil
			}

			if relation != nil && relation.RelType == dmodelcore.ManyToMany {
				bridgeTable := dmodelcore.FullTableName(sourceTable.SchemaName, dmodelcore.ToSnakeCase(relation.JoinTable))
				if relation.JoinTable == "" {
					bridgeTable = dmodelcore.FullTableName(sourceTable.SchemaName, dmodelcore.ToSnakeCase(sourceTable.TypeName+targetTable.TypeName))
				}

				sourcePK := dmodelcore.ToSnakeCase(core.ID_ATTR_NAME)
				targetPK := dmodelcore.ToSnakeCase(core.ID_ATTR_NAME)

				var sourceFK, targetFK string
				if relation.ForeignKey != "" {
					fks := strings.Split(relation.ForeignKey, ",")
					if len(fks) >= 2 {
						sourceFK = strings.TrimSpace(fks[0])
						targetFK = strings.TrimSpace(fks[1])
					}
				}
				if sourceFK == "" {
					sourceFK = dmodelcore.ToSnakeCase(sourceTable.TypeName + core.ID_ATTR_NAME)
				}
				if targetFK == "" {
					targetFK = dmodelcore.ToSnakeCase(targetTable.TypeName + core.ID_ATTR_NAME)
				}

				bridgeAlias := jn.Alias + "_m2m"

				// Step 1: e1.pk = bridge.e1_fk (with bridge active + tenant isolation boundaries)
				bridgeOn := fmt.Sprintf("%s.%s = %s.%s AND %s.%s = true",
					e.dialect.QuoteIdentifier(alias),
					e.dialect.QuoteIdentifier(sourcePK),
					e.dialect.QuoteIdentifier(bridgeAlias),
					e.dialect.QuoteIdentifier(sourceFK),
					e.dialect.QuoteIdentifier(bridgeAlias),
					e.dialect.QuoteIdentifier(dmodelcore.ToSnakeCase(core.ACTIVE_ATTR_NAME)),
				)
				if sourceTable.IsTenanted() {
					bridgeOn += fmt.Sprintf(" AND %s.%s = %s.%s",
						e.dialect.QuoteIdentifier(bridgeAlias),
						e.dialect.QuoteIdentifier(dmodelcore.GetTenantColName()),
						e.dialect.QuoteIdentifier(alias),
						e.dialect.QuoteIdentifier(dmodelcore.GetTenantColName()),
					)
				}
				joins = append(joins, fmt.Sprintf("%s %s AS %s ON %s",
					joinKw,
					bridgeTable,
					e.dialect.QuoteIdentifier(bridgeAlias),
					bridgeOn,
				))

				// Step 2: bridge.e2_fk = e2.pk
				step2On := fmt.Sprintf("%s.%s = %s.%s",
					e.dialect.QuoteIdentifier(bridgeAlias),
					e.dialect.QuoteIdentifier(targetFK),
					e.dialect.QuoteIdentifier(jn.Alias),
					e.dialect.QuoteIdentifier(targetPK),
				)
				step2On, jerr := appendLeftWhereToOn(step2On)
				if jerr != nil {
					return jerr
				}
				joins = append(joins, fmt.Sprintf("%s %s AS %s ON %s",
					joinKw,
					targetTable.FullTableName(),
					e.dialect.QuoteIdentifier(jn.Alias),
					step2On,
				))
			} else if relation != nil && relation.RelType == dmodelcore.LinkedTo {
				sourcePK := dmodelcore.ToSnakeCase(core.ID_ATTR_NAME)
				targetID := dmodelcore.ToSnakeCase("EntityId")
				targetType := dmodelcore.ToSnakeCase("EntityTypeName")
				targetVer := dmodelcore.ToSnakeCase("EntityTypeVersion")
				sourceTypeName := sourceTable.TypeName
				if _, _, qn := core.GetQualifiedName(sourceTable.Type); qn != "" {
					sourceTypeName = qn
				}
				sourceVersion := uint16(1)
				if sourceTable.Type != nil {
					inst := reflect.New(sourceTable.Type).Interface()
					if ent, ok := inst.(core.EntityType); ok {
						if v := ent.GetTypeVersion(); v != 0 {
							sourceVersion = v
						}
					}
				}
				linkedOn := fmt.Sprintf("%s.%s = %s.%s AND %s.%s = '%s' AND %s.%s = %d",
					e.dialect.QuoteIdentifier(alias),
					e.dialect.QuoteIdentifier(sourcePK),
					e.dialect.QuoteIdentifier(jn.Alias),
					e.dialect.QuoteIdentifier(targetID),
					e.dialect.QuoteIdentifier(jn.Alias),
					e.dialect.QuoteIdentifier(targetType),
					sourceTypeName,
					e.dialect.QuoteIdentifier(jn.Alias),
					e.dialect.QuoteIdentifier(targetVer),
					sourceVersion,
				)
				linkedOn, jerr := appendLeftWhereToOn(linkedOn)
				if jerr != nil {
					return jerr
				}
				joins = append(joins, fmt.Sprintf("%s %s AS %s ON %s",
					joinKw,
					targetTable.FullTableName(),
					e.dialect.QuoteIdentifier(jn.Alias),
					linkedOn,
				))
			} else {
				// Standard BelongsTo / HasMany join
				leftCol, rightCol, jerr := resolveJoinColumns(sourceTable, targetTable, jn)
				if jerr != nil {
					return jerr
				}
				stdOn := fmt.Sprintf("%s.%s = %s.%s",
					e.dialect.QuoteIdentifier(alias),
					e.dialect.QuoteIdentifier(leftCol),
					e.dialect.QuoteIdentifier(jn.Alias),
					e.dialect.QuoteIdentifier(rightCol),
				)
				stdOn, jerr = appendLeftWhereToOn(stdOn)
				if jerr != nil {
					return jerr
				}
				joins = append(joins, fmt.Sprintf("%s %s AS %s ON %s",
					joinKw,
					targetTable.FullTableName(),
					e.dialect.QuoteIdentifier(jn.Alias),
					stdOn,
				))
			}

			if jerr := buildJoins(jn.Alias); jerr != nil {
				return jerr
			}
		}
		return nil
	}

	if err = buildJoins(sq.RootAlias); err != nil {
		return nil, "", nil, err
	}

	var whereClauses []string
	for alias, node := range sq.Entities {
		if inlinedJoinWhere[alias] {
			continue
		}
		if node.Where != nil {
			whereSQL, whereArgs, perr := e.compilePredicate(sq, node.Where, alias, &args)
			if perr != nil {
				return nil, "", nil, core.AsErr(ErrPredicateCompileFail, fmt.Sprintf("failed to compile predicate for %s: %v", alias, perr), nil)
			}
			if whereSQL != "" {
				whereClauses = append(whereClauses, whereSQL)
				args = append(args, whereArgs...)
			}
		}
	}

	return joins, strings.Join(whereClauses, " AND "), args, nil
}

func (e *RepositoryEngine) resolveOrderBy(sq *SearchQuerySpec, sortStr string) (string, error) {
	rootNode := sq.Entities[sq.RootAlias]
	if rootNode == nil {
		return "", core.AsErr(ErrRootAliasNotFound, fmt.Sprintf("root alias %s not found", sq.RootAlias), nil)
	}
	rootTable := e.resolveEntityType(rootNode.EntityType)
	if rootTable == nil {
		return "", core.AsErr(ErrRootEntityResolveFail, fmt.Sprintf("could not resolve root entity type %s", rootNode.EntityType), nil)
	}

	// Default sort when empty: root.LastUpdatedAt DESC -> fallback CreatedAt DESC -> fallback PK DESC
	if strings.TrimSpace(sortStr) == "" {
		if col, found := rootTable.GetColumn("LastUpdatedAt", ""); found {
			return fmt.Sprintf("%s.%s DESC", e.dialect.QuoteIdentifier(sq.RootAlias), e.dialect.QuoteIdentifier(col.ColumnName)), nil
		}
		if col, found := rootTable.GetColumn("", "last_updated_at"); found {
			return fmt.Sprintf("%s.%s DESC", e.dialect.QuoteIdentifier(sq.RootAlias), e.dialect.QuoteIdentifier(col.ColumnName)), nil
		}
		if col, found := rootTable.GetColumn("CreatedAt", ""); found {
			return fmt.Sprintf("%s.%s DESC", e.dialect.QuoteIdentifier(sq.RootAlias), e.dialect.QuoteIdentifier(col.ColumnName)), nil
		}
		if col, found := rootTable.GetColumn("", "created_at"); found {
			return fmt.Sprintf("%s.%s DESC", e.dialect.QuoteIdentifier(sq.RootAlias), e.dialect.QuoteIdentifier(col.ColumnName)), nil
		}
		pkCol := getPKColumnName(rootTable)
		return fmt.Sprintf("%s.%s DESC", e.dialect.QuoteIdentifier(sq.RootAlias), e.dialect.QuoteIdentifier(pkCol)), nil
	}

	terms := strings.Split(sortStr, ",")
	var resolvedTerms []string

	for _, rawTerm := range terms {
		term := strings.TrimSpace(rawTerm)
		if term == "" {
			continue
		}

		direction := "ASC"
		if strings.HasPrefix(term, "-") {
			direction = "DESC"
			term = strings.TrimPrefix(term, "-")
		} else if strings.HasPrefix(term, "+") {
			direction = "ASC"
			term = strings.TrimPrefix(term, "+")
		} else {
			parts := strings.Fields(term)
			if len(parts) == 2 {
				term = parts[0]
				if strings.EqualFold(parts[1], "DESC") {
					direction = "DESC"
				} else if strings.EqualFold(parts[1], "ASC") {
					direction = "ASC"
				}
			}
		}

		term = strings.TrimSpace(term)
		targetAlias := sq.RootAlias
		targetField := term

		if strings.Contains(term, ".") {
			p := strings.SplitN(term, ".", 2)
			targetAlias = p[0]
			targetField = p[1]
		}

		node := sq.Entities[targetAlias]
		if node == nil {
			return "", core.AsErr(ErrAliasNotFound, fmt.Sprintf("unknown sort alias %s in term %s", targetAlias, rawTerm), nil)
		}
		table := e.resolveEntityType(node.EntityType)
		if table == nil {
			return "", core.AsErr(ErrTableResolveFail, fmt.Sprintf("could not resolve entity type %s for sort alias %s", node.EntityType, targetAlias), nil)
		}

		col, found := table.GetColumn(targetField, "")
		if !found {
			col, found = table.GetColumn("", core.ToSnakeCase(targetField))
		}
		if !found {
			return "", core.AsErr(ErrFieldNotFound, fmt.Sprintf("field %s not found in entity %s for sorting", targetField, targetAlias), nil)
		}

		resolvedTerms = append(resolvedTerms, fmt.Sprintf("%s.%s %s",
			e.dialect.QuoteIdentifier(targetAlias),
			e.dialect.QuoteIdentifier(col.ColumnName),
			direction,
		))
	}

	if len(resolvedTerms) == 0 {
		return "", nil
	}
	return strings.Join(resolvedTerms, ", "), nil
}

func (e *RepositoryEngine) resolveEntityType(typeName string) *dmodelcore.Table {
	// 1. Handle qualified names (e.g., "hcpayer.Subscriber")
	if strings.Contains(typeName, ".") {
		parts := strings.SplitN(typeName, ".", 2)
		schemaName, entityName := parts[0], parts[1]

		// Use existing infra to find the registry for this schema
		modelName, _ := dmodelcore.GetModelAndSchemaNames(schemaName)
		registry, found, err := dmodelcore.GetDataModel(modelName)
		if found && err == nil {
			if t, ok := registry.GetTableForName(typeName); ok && t != nil {
				return t
			}
			if t, ok := registry.GetTableForName(entityName); ok && t != nil {
				return t
			}
			for _, t := range registry.GetTables() {
				if t.TypeName == entityName || t.TableName == entityName || t.Type.Name() == entityName {
					return t
				}
			}
		}
	}

	// 2. Fallback to global search for unqualified names
	for _, registry := range dmodelcore.GetSchemas() {
		if t, ok := registry.GetTableForName(typeName); ok && t != nil {
			return t
		}
		for _, t := range registry.GetTables() {
			if t.TypeName == typeName || t.TableName == typeName || t.Type.Name() == typeName {
				return t
			}
		}
	}
	return nil
}
