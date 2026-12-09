package persistence

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"valluvapp/core"
	"valluvapp/dmodelcore"
)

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
		if _, already := currTables[tbl.TableName]; already {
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
