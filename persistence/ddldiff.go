package persistence

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"valluvapp/core"
	"valluvapp/dmodelcore"
	"valluvapp/shared"
)

// GenerateDeltaDDL compares schema (and its dependency schemas) against prev and returns
// strictly additive, non-destructive DDL statements in the standard GenerateDDLResult shape.
// It NEVER emits DROP TABLE or DROP COLUMN. Removed objects are reported as warnings and
// retained in the stored PhysicalSnapshot; narrowing or incompatible type changes fail fast.
func (e *RepositoryEngine) GenerateDeltaDDL(ctx context.Context, schema *dmodelcore.Schema, prev *PhysicalSnapshot) (*GenerateDDLResult, []string, core.Err) {
	if schema == nil {
		return nil, nil, core.AsErr(ErrSchemaNil, "Schema cannot be nil for GenerateDeltaDDL")
	}
	if prev == nil {
		res, cerr := e.GenerateDDL(ctx, schema, false)
		return res, nil, cerr
	}

	tables := schema.GetTables()
	if len(tables) == 0 {
		return nil, nil, core.AsErr(ErrNoSchemaFound, fmt.Sprintf("No tables in Model %q, DefaultSchema %q", schema.ModelName, schema.Name), nil)
	}

	result := &GenerateDDLResult{
		ModelName:              schema.ModelName,
		SchemaName:             schema.Name,
		SchemaOrder:            make([]string, 0),
		SchemaDropStatements:   make([]string, 0),
		SchemaCreateStatements: make([]string, 0),
		TableStatements:        make(map[string][]string),
	}
	var warnings []string

	orderedSchemas := establishSchemaOrder(tables)
	for _, thisSchemaName := range orderedSchemas {
		modelName, _ := dmodelcore.GetModelAndSchemaNames(thisSchemaName)
		thisSchema, found, cerr := dmodelcore.GetDataModel(modelName)
		if !found {
			return result, warnings, core.AsErr(core.ErrNotFound, modelName)
		}
		if cerr != nil {
			return result, warnings, cerr
		}

		prevSchema, hasPrevSchema := prev.Schemas[thisSchemaName]
		if !hasPrevSchema {
			// Brand-new schema: emit full schema bootstrap + all tables via existing generator
			stmts, serr := e.generateDDLForSchema(ctx, thisSchema)
			if serr != nil {
				return result, warnings, serr
			}
			if len(stmts) > 0 {
				result.SchemaOrder = append(result.SchemaOrder, thisSchemaName)
				auditSchema := thisSchemaName + "_a_"
				result.SchemaCreateStatements = append(result.SchemaCreateStatements,
					e.dialect.BuildSchemaBootstrap(thisSchemaName)+"\n"+e.dialect.BuildSchemaBootstrap(auditSchema)+"\n")
				result.TableStatements[thisSchemaName] = stmts
			}
			continue
		}

		deltaStmts, schemaWarns, derr := e.generateDeltaForSchema(ctx, thisSchema, prevSchema)
		warnings = append(warnings, schemaWarns...)
		if derr != nil {
			return result, warnings, derr
		}
		if len(deltaStmts) > 0 {
			result.SchemaOrder = append(result.SchemaOrder, thisSchemaName)
			result.SchemaCreateStatements = append(result.SchemaCreateStatements, "")
			result.TableStatements[thisSchemaName] = deduplicateAuditFunctions(deltaStmts)
		}
	}

	return result, warnings, nil
}

func (e *RepositoryEngine) generateDeltaForSchema(ctx context.Context, schema *dmodelcore.Schema, prevSchema SchemaSnapshot) ([]string, []string, core.Err) {
	currSnap := BuildSchemaSnapshot(e.dialect, schema)
	var stmts []string
	var warnings []string

	// Index current live tables by full name (for walkGraph) and local table name
	allTableMap := make(map[string]*dmodelcore.Table)
	currTables := make(map[string]*dmodelcore.Table)
	var newTables []*dmodelcore.Table
	var existingNames []string

	for _, tbl := range schema.GetTables() {
		if tbl == nil || len(tbl.Columns) == 0 || tbl.FullTableName() == MANY_TO_MANY_FULLNAME {
			continue
		}
		allTableMap[tbl.FullTableName()] = tbl
		if !strings.EqualFold(tbl.SchemaName, schema.Name) {
			continue
		}
		currTables[tbl.TableName] = tbl
		if _, existed := prevSchema.Tables[tbl.TableName]; !existed {
			newTables = append(newTables, tbl)
		} else {
			existingNames = append(existingNames, tbl.TableName)
		}
	}

	// 1. Brand-new tables in FK-topological order (reusing walkGraph)
	if len(newTables) > 0 {
		slices.SortFunc(newTables, func(a, b *dmodelcore.Table) int {
			return strings.Compare(a.TableName, b.TableName)
		})
		visited := make(map[string]bool)
		// Mark already-existing tables as visited so walkGraph emits only brand-new tables
		for name, tbl := range currTables {
			if _, existed := prevSchema.Tables[name]; existed {
				visited[tbl.FullTableName()] = true
			}
		}
		visiting := make(map[string]bool)
		for _, nt := range newTables {
			if err := e.walkGraph(ctx, nt, allTableMap, visited, visiting, &stmts); err != nil {
				return nil, warnings, core.AsErr(core.ErrSystem, err)
			}
		}
	}

	// 2. Existing tables: additive columns, safe widening, new FKs/Uniques, retained columns
	slices.Sort(existingNames)
	for _, tblName := range existingNames {
		tbl := currTables[tblName]
		prevTbl := prevSchema.Tables[tblName]
		currTbl := currSnap.Tables[tblName]

		tblStmts, tblWarns, derr := e.diffExistingTable(tbl, prevTbl, currTbl)
		warnings = append(warnings, tblWarns...)
		if derr != nil {
			return nil, warnings, derr
		}
		stmts = append(stmts, tblStmts...)
	}

	// 3. Removed tables: NEVER DROP TABLE — emit informational notice + warning only
	prevTableNames := make([]string, 0, len(prevSchema.Tables))
	for tName := range prevSchema.Tables {
		prevTableNames = append(prevTableNames, tName)
	}
	slices.Sort(prevTableNames)
	for _, tName := range prevTableNames {
		pTbl := prevSchema.Tables[tName]
		if _, stillPresent := currTables[tName]; !stillPresent && !pTbl.Retained {
			msg := fmt.Sprintf("RETAINED table %s.%s (removed from Go model; physical live & audit tables preserved, never dropped)", schema.Name, tName)
			warnings = append(warnings, msg)
			stmts = append(stmts, "-- "+msg)
		}
	}

	return stmts, warnings, nil
}

func (e *RepositoryEngine) diffExistingTable(table *dmodelcore.Table, prevTbl, currTbl TableSnapshot) ([]string, []string, core.Err) {
	liveFull := table.FullTableName()
	auditFull := dmodelcore.FullTableName(table.SchemaName+"_a_", table.TableName)

	prevColMap := make(map[string]ColumnSnapshot, len(prevTbl.Columns))
	for _, c := range prevTbl.Columns {
		prevColMap[strings.ToLower(c.Name)] = c
	}
	currColSnapMap := make(map[string]ColumnSnapshot, len(currTbl.Columns))
	for _, c := range currTbl.Columns {
		currColSnapMap[strings.ToLower(c.Name)] = c
	}
	currColDefMap := make(map[string]dmodelcore.Column, len(table.Columns))
	activeColNames := make([]string, 0, len(table.Columns))
	for _, c := range table.Columns {
		currColDefMap[strings.ToLower(c.ColumnName)] = c
		activeColNames = append(activeColNames, c.ColumnName)
	}

	var stmts []string
	var warnings []string
	refreshAuditTrigger := false

	// 1. New columns & safe column widening
	for _, col := range table.Columns {
		key := strings.ToLower(col.ColumnName)
		currColSnap := currColSnapMap[key]
		prevColSnap, existed := prevColMap[key]
		if !existed {
			if !col.Nullable {
				return nil, warnings, core.AsErr(ErrDeltaUnsafeChange, fmt.Sprintf("%s: adding NOT NULL column %q to existing table is not allowed in delta (new columns must be nullable)", liveFull, col.ColumnName))
			}
			stmts = append(stmts, e.dialect.BuildAddColumn(liveFull, col, col.IsFK))
			auditCol := col
			auditCol.IsPK = false
			auditCol.Nullable = true
			stmts = append(stmts, e.dialect.BuildAddColumn(auditFull, auditCol, col.IsPK || col.IsFK))
			refreshAuditTrigger = true
			continue
		}

		if prevColSnap.Retained {
			// Previously removed column re-introduced to the Go model: physical column
			// was never dropped, so avoid ADD COLUMN but refresh audit triggers to resume capturing it.
			refreshAuditTrigger = true
		}

		changed, safe, reason := ClassifyColumnChange(prevColSnap, currColSnap)
		if !safe {
			return nil, warnings, core.AsErr(ErrDeltaUnsafeChange, fmt.Sprintf("%s: %s", liveFull, reason))
		}
		if changed {
			stmts = append(stmts, e.dialect.BuildWidenColumn(liveFull, prevColSnap, currColSnap)...)
			if !strings.EqualFold(strings.TrimSpace(prevColSnap.SQLType), strings.TrimSpace(currColSnap.SQLType)) {
				prevAudit := prevColSnap
				prevAudit.Nullable = true
				prevAudit.Default = ""
				currAudit := currColSnap
				currAudit.Nullable = true
				currAudit.Default = ""
				stmts = append(stmts, e.dialect.BuildWidenColumn(auditFull, prevAudit, currAudit)...)
			}
		}
	}

	// 2. Removed columns: NEVER DROP COLUMN. Relax NOT NULL without DEFAULT on live table only.
	for _, prevCol := range prevTbl.Columns {
		key := strings.ToLower(prevCol.Name)
		if _, stillPresent := currColDefMap[key]; stillPresent || prevCol.Retained {
			continue
		}
		msg := fmt.Sprintf("RETAINED column %s.%s (removed from Go model; kept on live & audit tables)", liveFull, prevCol.Name)
		warnings = append(warnings, msg)
		stmts = append(stmts, "-- "+msg)
		if !prevCol.Nullable && strings.TrimSpace(prevCol.Default) == "" && !prevCol.IsPK {
			relaxed := prevCol
			relaxed.Nullable = true
			stmts = append(stmts, e.dialect.BuildWidenColumn(liveFull, prevCol, relaxed)...)
		}
		refreshAuditTrigger = true
	}

	// 3. New & Retained Foreign Keys
	prevFKs := make(map[string]bool, len(prevTbl.ForeignKeys))
	for _, fk := range prevTbl.ForeignKeys {
		prevFKs[strings.ToLower(fk.Name)] = true
	}
	currFKs := make(map[string]bool, len(currTbl.ForeignKeys))
	for _, fk := range currTbl.ForeignKeys {
		currFKs[strings.ToLower(fk.Name)] = true
		if prevFKs[strings.ToLower(fk.Name)] {
			continue
		}
		fkDef := e.dialect.BuildForeignKeyConstraint(fk.Name, fk.Column, fk.TargetTable, fk.RefColumn)
		if stmt := e.dialect.BuildAddConstraint(liveFull, fkDef); stmt != "" {
			stmts = append(stmts, stmt)
		}
	}
	for _, fk := range prevTbl.ForeignKeys {
		if currFKs[strings.ToLower(fk.Name)] || fk.Retained {
			continue
		}
		msg := fmt.Sprintf("RETAINED foreign key %s.%s (removed from Go model; constraint preserved, never dropped)", liveFull, fk.Name)
		warnings = append(warnings, msg)
		stmts = append(stmts, "-- "+msg)
	}

	// 4. New & Retained UNIQUE Constraints
	prevUniqs := make(map[string]bool, len(prevTbl.Uniques))
	for _, u := range prevTbl.Uniques {
		prevUniqs[strings.ToLower(u.Name)] = true
	}
	currUniqs := make(map[string]bool, len(currTbl.Uniques))
	for _, u := range currTbl.Uniques {
		currUniqs[strings.ToLower(u.Name)] = true
		if prevUniqs[strings.ToLower(u.Name)] {
			continue
		}
		qCols := make([]string, len(u.Columns))
		for i, c := range u.Columns {
			qCols[i] = e.dialect.QuoteIdentifier(c)
		}
		uniqDef := fmt.Sprintf("CONSTRAINT %s UNIQUE (%s)", e.dialect.QuoteIdentifier(u.Name), strings.Join(qCols, ", "))
		if stmt := e.dialect.BuildAddConstraint(liveFull, uniqDef); stmt != "" {
			stmts = append(stmts, stmt)
		}
	}
	for _, u := range prevTbl.Uniques {
		if currUniqs[strings.ToLower(u.Name)] || u.Retained {
			continue
		}
		msg := fmt.Sprintf("RETAINED unique constraint %s.%s (removed from Go model; constraint preserved, never dropped)", liveFull, u.Name)
		warnings = append(warnings, msg)
		stmts = append(stmts, "-- "+msg)
	}

	// 5. Refresh audit triggers whenever live column set changed
	if refreshAuditTrigger {
		stmts = append(stmts, e.dialect.BuildDropAuditTrigger(table.SchemaName, table.TableName)...)
		stmts = append(stmts, e.dialect.BuildAuditTrigger(table.SchemaName, table.TableName, activeColNames)...)
	}

	return stmts, warnings, nil
}

// GenerateOLAPDeltaDDLForTarget diffs a domain schema's OLAP spool, target (<schema>_o_),
// indexes, and E+T triggers against prev, emitting strictly additive / non-destructive changes.
func (e *RepositoryEngine) GenerateOLAPDeltaDDLForTarget(
	ctx context.Context,
	schema *dmodelcore.Schema,
	destDialect Dialect,
	prev *PhysicalSnapshot,
) (*GenerateOLAPDDLResult, []string, core.Err) {
	if schema == nil {
		return nil, nil, core.AsErr(ErrSchemaNil, "Schema cannot be nil for GenerateOLAPDeltaDDLForTarget")
	}
	if destDialect == nil {
		destDialect = e.dialect
	}
	if !IsOLAPEligibleSchema(schema.Name) {
		return nil, nil, nil
	}
	if prev == nil {
		res, cerr := e.GenerateOLAPDDLForTarget(ctx, schema, destDialect, false)
		return res, nil, cerr
	}

	prevSchema, hasPrevSchema := prev.Schemas[schema.Name]
	if !hasPrevSchema || len(prevSchema.OLAP) == 0 {
		// No OLAP baseline yet for this schema -> emit full OLAP DDL
		res, cerr := e.GenerateOLAPDDLForTarget(ctx, schema, destDialect, false)
		return res, nil, cerr
	}

	allTablesMap, domainTables, cerr := e.collectOLAPTables(ctx, schema)
	if cerr != nil {
		return nil, nil, cerr
	}
	if len(domainTables) == 0 {
		return nil, nil, nil
	}

	olapSchema := schema.Name + OLAP_SCHEMA_SUFFIX
	res := &GenerateOLAPDDLResult{
		ModelName:              schema.ModelName,
		SchemaName:             schema.Name,
		OLAPSchemaName:         olapSchema,
		SpoolSchemaName:        OLAP_SPOOL_SCHEMA,
		DropStatements:         make([]string, 0),
		CreateStatements:       make([]string, 0),
		SourceDropStatements:   make([]string, 0),
		SourceCreateStatements: make([]string, 0),
		DestDropStatements:     make([]string, 0),
		DestCreateStatements:   make([]string, 0),
	}
	var warnings []string

	currTableSet := make(map[string]bool)
	for _, tbl := range domainTables {
		if resolveOLAPTableKind(tbl) == shared.OLAPKindIgnore {
			continue
		}
		spec := e.buildOLAPTableSpec(tbl, allTablesMap)
		currTableSet[spec.TableName] = true
		currSnap := e.olapSpecToSnapshot(spec, destDialect)

		prevOlap, existed := prevSchema.OLAP[spec.TableName]
		if !existed {
			// Brand-new OLAP table -> emit spool, target + indexes, and E+T triggers
			spoolDDL := e.buildOLAPSpoolTableDDL(spec)
			res.SourceCreateStatements = append(res.SourceCreateStatements, spoolDDL)
			res.CreateStatements = append(res.CreateStatements, spoolDDL)

			olapDDLs := e.buildOLAPAnalyticalTableDDL(spec, destDialect)
			res.DestCreateStatements = append(res.DestCreateStatements, olapDDLs...)
			res.CreateStatements = append(res.CreateStatements, olapDDLs...)

			trgDDLs := e.buildOLAPTriggersDDL(spec)
			res.SourceCreateStatements = append(res.SourceCreateStatements, trgDDLs...)
			res.CreateStatements = append(res.CreateStatements, trgDDLs...)
			continue
		}

		spoolFull := spec.SpoolSchemaName + "." + spec.SpoolTableName
		targetFull := spec.OLAPSchemaName + "." + spec.TableName

		colMap := make(map[string]dmodelcore.Column, len(spec.Columns)+4)
		colMap[strings.ToLower(olapSKColumn.ColumnName)] = olapSKColumn
		for _, c := range spec.Columns {
			colMap[strings.ToLower(c.Col.ColumnName)] = c.Col
		}
		colMap[strings.ToLower(spoolAttemptsColumn.ColumnName)] = spoolAttemptsColumn
		colMap[strings.ToLower(spoolLastErrorColumn.ColumnName)] = spoolLastErrorColumn
		colMap[strings.ToLower(olapSourceSpoolSKColumn.ColumnName)] = olapSourceSpoolSKColumn

		// 1. Diff Spool columns (Source / OLTP DB)
		spoolStmts, spoolWarns, serr := diffOLAPColumnSet(e.dialect, spoolFull, prevOlap.SpoolColumns, currSnap.SpoolColumns, colMap)
		warnings = append(warnings, spoolWarns...)
		if serr != nil {
			return nil, warnings, serr
		}
		res.SourceCreateStatements = append(res.SourceCreateStatements, spoolStmts...)
		res.CreateStatements = append(res.CreateStatements, spoolStmts...)

		// 2. Diff Target (<schema>_o_) columns (Dest / OLAP DB)
		targetStmts, targetWarns, terr := diffOLAPColumnSet(destDialect, targetFull, prevOlap.TargetColumns, currSnap.TargetColumns, colMap)
		warnings = append(warnings, targetWarns...)
		if terr != nil {
			return nil, warnings, terr
		}
		res.DestCreateStatements = append(res.DestCreateStatements, targetStmts...)
		res.CreateStatements = append(res.CreateStatements, targetStmts...)

		// 3. Diff OLAP Indexes (safe non-destructive drop + recreate, plus drop removed indexes)
		if !equalIndexSnapshots(prevOlap.Indexes, currSnap.Indexes) {
			prevIdxMap := make(map[string]IndexSnapshot, len(prevOlap.Indexes))
			for _, idx := range prevOlap.Indexes {
				prevIdxMap[strings.ToLower(idx.Name)] = idx
			}
			currIdxMap := make(map[string]bool, len(currSnap.Indexes))
			for _, idx := range currSnap.Indexes {
				currIdxMap[strings.ToLower(idx.Name)] = true
				pIdx, existedIdx := prevIdxMap[strings.ToLower(idx.Name)]
				if existedIdx && equalIndexSnapshots([]IndexSnapshot{pIdx}, []IndexSnapshot{idx}) {
					continue
				}
				if existedIdx {
					dropIdx := destDialect.BuildDropIndex(targetFull, idx.Name)
					res.DestCreateStatements = append(res.DestCreateStatements, dropIdx)
					res.CreateStatements = append(res.CreateStatements, dropIdx)
				}
				createIdx := destDialect.BuildCreateIndex(targetFull, idx.Name, idx.KeyCols, idx.IncludeCols)
				res.DestCreateStatements = append(res.DestCreateStatements, createIdx)
				res.CreateStatements = append(res.CreateStatements, createIdx)
			}
			for _, pIdx := range prevOlap.Indexes {
				if currIdxMap[strings.ToLower(pIdx.Name)] {
					continue
				}
				dropIdx := destDialect.BuildDropIndex(targetFull, pIdx.Name)
				res.DestCreateStatements = append(res.DestCreateStatements, dropIdx)
				res.CreateStatements = append(res.CreateStatements, dropIdx)
			}
		}

		// 4. Refresh E+T Triggers if table was previously retained, trigger SQL hash changed, or spool columns changed
		if prevOlap.Retained || prevOlap.TriggerSHA256 != currSnap.TriggerSHA256 || len(spoolStmts) > 0 {
			dropTrgs := e.buildOLAPTriggerDrops(spec)
			trgDDLs := e.buildOLAPTriggersDDL(spec)
			res.SourceCreateStatements = append(res.SourceCreateStatements, dropTrgs...)
			res.SourceCreateStatements = append(res.SourceCreateStatements, trgDDLs...)
			res.CreateStatements = append(res.CreateStatements, dropTrgs...)
			res.CreateStatements = append(res.CreateStatements, trgDDLs...)
		}
	}

	// 5. Retained OLAP tables: never drop tables, but drop E+T triggers so OLTP stops spooling
	// and emit comments so the retained snapshot commits cleanly.
	prevOlapNames := make([]string, 0, len(prevSchema.OLAP))
	for otName := range prevSchema.OLAP {
		prevOlapNames = append(prevOlapNames, otName)
	}
	slices.Sort(prevOlapNames)
	for _, otName := range prevOlapNames {
		pOlap := prevSchema.OLAP[otName]
		if !currTableSet[otName] && !pOlap.Retained {
			msg := fmt.Sprintf("RETAINED OLAP table %s.%s (removed from Go model or marked ignore; physical spool & _o_ tables preserved, E+T triggers dropped)", olapSchema, otName)
			warnings = append(warnings, msg)
			dropTrgs := e.buildOLAPTriggerDropsForNames(schema.Name, otName)
			res.SourceCreateStatements = append(res.SourceCreateStatements, "-- "+msg)
			res.SourceCreateStatements = append(res.SourceCreateStatements, dropTrgs...)
			res.CreateStatements = append(res.CreateStatements, "-- "+msg)
			res.CreateStatements = append(res.CreateStatements, dropTrgs...)
		}
	}

	if len(res.SourceCreateStatements) == 0 && len(res.DestCreateStatements) == 0 {
		return nil, warnings, nil
	}
	return res, warnings, nil
}

func diffOLAPColumnSet(
	d Dialect,
	fullTable string,
	prevCols, currCols []ColumnSnapshot,
	colDefs map[string]dmodelcore.Column,
) ([]string, []string, core.Err) {
	prevMap := make(map[string]ColumnSnapshot, len(prevCols))
	for _, c := range prevCols {
		prevMap[strings.ToLower(c.Name)] = c
	}
	currMap := make(map[string]ColumnSnapshot, len(currCols))
	for _, c := range currCols {
		currMap[strings.ToLower(c.Name)] = c
	}

	var stmts []string
	var warnings []string

	for _, curr := range currCols {
		key := strings.ToLower(curr.Name)
		prev, existed := prevMap[key]
		if !existed {
			colDef := colDefs[key]
			if !colDef.Nullable {
				return nil, warnings, core.AsErr(ErrDeltaUnsafeChange, fmt.Sprintf("%s: adding NOT NULL OLAP column %q to existing table is not allowed in delta (new columns must be nullable)", fullTable, colDef.ColumnName))
			}
			stmts = append(stmts, d.BuildAddColumn(fullTable, colDef, colDef.IsFK))
			continue
		}
		changed, safe, reason := ClassifyColumnChange(prev, curr)
		if !safe {
			return nil, warnings, core.AsErr(ErrDeltaUnsafeChange, fmt.Sprintf("%s: %s", fullTable, reason))
		}
		if changed {
			stmts = append(stmts, d.BuildWidenColumn(fullTable, prev, curr)...)
		}
	}

	for _, prev := range prevCols {
		key := strings.ToLower(prev.Name)
		if _, stillPresent := currMap[key]; !stillPresent && !prev.Retained {
			msg := fmt.Sprintf("RETAINED OLAP column %s.%s (kept for longitudinal history)", fullTable, prev.Name)
			warnings = append(warnings, msg)
			stmts = append(stmts, "-- "+msg)
			if !prev.Nullable && strings.TrimSpace(prev.Default) == "" && !prev.IsPK {
				relaxed := prev
				relaxed.Nullable = true
				stmts = append(stmts, d.BuildWidenColumn(fullTable, prev, relaxed)...)
			}
		}
	}

	return stmts, warnings, nil
}
