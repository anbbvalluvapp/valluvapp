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
	if !IsOLAPCandidateSchema(schema.Name) {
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

// DiffExistingTable computes additive delta DDL statements and warnings for a single existing table (exposed for vapp_test).
func (e *RepositoryEngine) DiffExistingTable(table *dmodelcore.Table, prevTbl, currTbl TableSnapshot) ([]string, []string, core.Err) {
	return e.diffExistingTable(table, prevTbl, currTbl)
}

// DiffOLAPColumnSet computes non-destructive OLAP spool/target column delta DDL statements (exposed for vapp_test).
func DiffOLAPColumnSet(
	d Dialect,
	fullTable string,
	prevCols, currCols []ColumnSnapshot,
	colDefs map[string]dmodelcore.Column,
) ([]string, []string, core.Err) {
	return diffOLAPColumnSet(d, fullTable, prevCols, currCols, colDefs)
}
