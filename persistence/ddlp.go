package persistence

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"valluvapp/common"
	"valluvapp/core"
	"valluvapp/dmodelcore"
	"valluvapp/logging"
)

func (e *RepositoryEngine) buildAuditTableDDL(table *dmodelcore.Table, auditColDefs []string) string {
	auditSchema := table.SchemaName + "_a_"
	quotedAuditTable := fmt.Sprintf("%s.%s", e.dialect.QuoteIdentifier(auditSchema), e.dialect.QuoteIdentifier(table.TableName))

	auditCreateSQL := ""
	if table.Comment != "" {
		auditCreateSQL = "-- Audit table for: " + table.Comment + "\n"
	}
	auditColDefs = append(auditColDefs, e.dialect.BuildAuditTimestampColumn())

	// The dialect appends a trailing comma to every column definition (before the comment).
	// Since the audit table has no 'otherDefs' (no constraints), we must cleanly strip
	// the comma from the final column. We isolate the SQL definition from the comment
	// to ensure we don't accidentally remove commas residing within the comment text itself.
	// Cleanly strip the trailing comma from the final audit column definition.
	// We split on the first occurrence of "--" to isolate the SQL from the comment.
	if len(auditColDefs) > 0 {
		lastIdx := len(auditColDefs) - 1
		line := auditColDefs[lastIdx]

		// Split into [SQL Definition + Padding, Comment]
		parts := strings.SplitN(line, "--", 2)

		colPart := strings.TrimSuffix(strings.TrimSpace(parts[0]), ",")

		// Reassemble using the exact same formatting, or just save the SQL part if no comment existed
		if len(parts) == 2 {
			auditColDefs[lastIdx] = e.dialect.AsColumnDefinition(colPart, parts[1])
		} else {
			auditColDefs[lastIdx] = e.dialect.AsColumnDefinition(colPart, "")
		}
	}
	auditCreateSQL = fmt.Sprintf(
		"%sCREATE TABLE IF NOT EXISTS %s (\n%s\n)%s\n",
		auditCreateSQL,
		quotedAuditTable,
		strings.Join(auditColDefs, "\n"),
		STATEMENT_TERMINATOR,
	)
	return auditCreateSQL
}

func (e *RepositoryEngine) walkGraph(
	ctx context.Context,
	table *dmodelcore.Table,
	tableMap map[string]*dmodelcore.Table,
	visited map[string]bool,
	visiting map[string]bool,
	statements *[]string,
) error {
	if table == nil {
		return nil
	}

	tableName := table.FullTableName()
	if visited[tableName] || visiting[tableName] {
		return nil
	}

	visiting[tableName] = true
	defer func() {
		visiting[tableName] = false
		visited[tableName] = true
	}()

	for _, rel := range table.Relations {
		if rel.RelType == dmodelcore.BelongsTo && rel.ForeignKey != "" {
			targetTable := rel.TargetTypeName
			if rel.TargetSchema != "" {
				targetTable = fmt.Sprintf("%s.%s", dmodelcore.ToSnakeCase(rel.TargetSchema), dmodelcore.ToSnakeCase(rel.TargetTypeName))
			}
			if targetSchema, exists := tableMap[targetTable]; exists {
				if logger.IsEnabled(common.MODULE_NAME, logging.LevelDebug) {
					logger.Debug(common.MODULE_NAME, "message.kv", ctx, "relation", targetTable)
				}
				if err := e.walkGraph(ctx, targetSchema, tableMap, visited, visiting, statements); err != nil {
					return err
				}
			}
		}
	}

	if logger.IsEnabled(MODULE_NAME, logging.LevelDebug) {
		logger.Info(MODULE_NAME, "generating.ddl.for", ctx, table.SchemaName, table.TableName, len(table.Columns))
	}

	// Generate DDL for current schema
	if len(table.Columns) > 0 && tableName != MANY_TO_MANY_FULLNAME {
		var colDefs []string
		var auditColDefs []string
		var otherDefs []string
		var pkCols []string

		for _, col := range table.Columns {
			// 1. Build main table column (retains PK/FK and AutoIncrement/Serial logic)
			def := e.dialect.BuildColumnDefinition(col, col.IsPK, col.IsFK)
			colDefs = append(colDefs, def)

			// 2. Build audit table column (isPK=false, IsFK ensures that it is appropriately typed be it a PK or FK)
			auditDef := e.dialect.BuildColumnDefinition(col, false, col.IsPK || col.IsFK)
			auditColDefs = append(auditColDefs, auditDef)

			if col.IsPK {
				pkCols = append(pkCols, col.ColumnName)
			}
		}

		if len(pkCols) == 0 || len(pkCols) > 1 {
			panic(core.AsErr(ErrTooManyPKs, fmt.Sprintf("%s.%s has more than 1 primary key column",
				table.SchemaName, table.TableName)))
		}

		if pkStmt := e.dialect.BuildPrimaryKeyConstraint(pkCols); pkStmt != "" {
			otherDefs = append(otherDefs, pkStmt)
		}

		if len(table.Uniques) > 0 {
			stmts, err := e.dialect.BuildUniqueConstraints(table)
			if err != nil {
				return err
			}
			otherDefs = append(otherDefs, stmts...)
		}

		for _, rel := range table.Relations {
			if rel.RelType == dmodelcore.BelongsTo && rel.ForeignKey != "" {
				targetTable := rel.TargetTypeName
				if rel.TargetSchema != "" {
					targetTable = fmt.Sprintf("%s.%s", dmodelcore.ToSnakeCase(rel.TargetSchema),
						dmodelcore.ToSnakeCase(rel.TargetTypeName))
				}
				refCol := rel.References
				if refCol == "" {
					refCol = dmodelcore.ToSnakeCase(core.ID_ATTR_NAME)
				}
				constraintName := fmt.Sprintf("fk_%s_%s", table.TableName, rel.ForeignKey)
				fkDef := e.dialect.BuildForeignKeyConstraint(constraintName, rel.ForeignKey, targetTable,
					refCol)
				if fkDef != "" {
					otherDefs = append(otherDefs, fkDef)
				}
			}
		}

		createSQL := ""
		if table.Comment != "" {
			createSQL = "-- " + table.Comment + "\n"
		}

		createSQL = fmt.Sprintf(
			"%sCREATE TABLE IF NOT EXISTS %s (\n%s\n%s\n)%s",
			createSQL,
			e.dialect.QuoteIdentifier(tableName),
			strings.Join(colDefs, "\n"),
			strings.Join(otherDefs, ",\n"),
			STATEMENT_TERMINATOR,
		)
		*statements = append(*statements, createSQL)

		// Audit Infra - START
		auditCreateSQL := e.buildAuditTableDDL(table, auditColDefs)
		*statements = append(*statements, auditCreateSQL)

		var colNames []string
		for _, col := range table.Columns {
			colNames = append(colNames, col.ColumnName)
		}

		triggerStmts := e.dialect.BuildAuditTrigger(table.SchemaName, table.TableName, colNames)
		*statements = append(*statements, triggerStmts...)
		// Audit Infra - END
	}
	return nil
}

func establishSchemaOrder(tables []*dmodelcore.Table) []string {
	schemaOrder := []string{tables[0].SchemaName}
	for i := 0; i < len(tables); i++ {
		table := tables[i]
		for _, rel := range table.Relations {
			if rel.RelType == dmodelcore.BelongsTo && rel.TargetSchema != "" && !slices.Contains(schemaOrder, rel.TargetSchema) { //got a parent table
				schemaOrder = core.InsertBefore(schemaOrder, table.SchemaName, rel.TargetSchema)
			}
		}
	}
	return schemaOrder
}

func (e *RepositoryEngine) generateDDLForSchema(ctx context.Context, schema *dmodelcore.Schema) ([]string, core.Err) {
	if schema == nil {
		return nil, core.AsErr(ErrSchemaNil, "Schema cannot be nil")
	}

	tables := schema.GetTables()
	if len(tables) == 0 {
		return nil, nil
	}

	tableMap := make(map[string]*dmodelcore.Table)
	for _, s := range tables {
		if s != nil {
			tableMap[s.FullTableName()] = s
		}
	}
	if logger.IsEnabled(common.MODULE_NAME, logging.LevelDebug) {
		logger.Debug("common", "message.kv", ctx, "knownschemas", slices.Collect(maps.Keys(tableMap)))
	}

	visited := make(map[string]bool)
	visiting := make(map[string]bool)
	var statements = e.dialect.BuildCommands(schema.Name)

	for _, table := range tables {
		if table != nil {
			if err := e.walkGraph(ctx, table, tableMap, visited, visiting, &statements); err != nil {
				return nil, core.AsErr(core.ErrSystem, err)
			}
		}
	}

	return deduplicateAuditFunctions(statements), nil
}

func deduplicateAuditFunctions(statements []string) []string {
	seenFns := make(map[string]bool)
	out := make([]string, 0, len(statements))
	for _, stmt := range statements {
		trimmed := strings.TrimSpace(stmt)
		if strings.HasPrefix(trimmed, "CREATE OR REPLACE FUNCTION ") {
			if seenFns[trimmed] {
				continue
			}
			seenFns[trimmed] = true
		}
		out = append(out, stmt)
	}
	return out
}
