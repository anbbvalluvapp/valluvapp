package persistence

import (
	"context"
	"database/sql"
	"fmt"
	"reflect"
	"strings"
	"valluvapp/core"
	"valluvapp/dmodelcore"
)

type MySQLDialect struct {
	ANSIDialect
}

func NewMySQLDialect() *MySQLDialect {
	d := &MySQLDialect{}
	d.ANSIDialect = NewANSIDialect(d)
	return d
}

func (d *MySQLDialect) Name() string {
	return "mysql"
}

func (d *MySQLDialect) QuoteIdentifier(name string) string {
	if strings.Contains(name, ".") {
		parts := strings.Split(name, ".")
		quoted := make([]string, len(parts))
		for i, p := range parts {
			quoted[i] = fmt.Sprintf("`%s`", p)
		}
		return strings.Join(quoted, ".")
	}
	return fmt.Sprintf("`%s`", name)
}

func (d *MySQLDialect) Placeholder(index int) string {
	return "?"
}

// func (d *MySQLDialect) BuildCommands(schemaName string, others ...GetCommands) (commands []string) {
// 	commands = []string{fmt.Sprintf("USE %s;", d.QuoteIdentifier(schemaName))}
// 	for _, o := range others {
// 		commands = append(commands, o()...)
// 	}
// 	return
// }

func (d *MySQLDialect) SQLType(col dmodelcore.Column, isPK bool, isFK bool) string {
	t := col.GoType
	if t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if isPK {
		return "BIGINT AUTO_INCREMENT"
	}
	if isFK {
		return "BIGINT"
	}

	if col.DBType != "" {
		switch strings.ToLower(col.DBType) {
		case "blob":
			return "LONGBLOB"
		case "clob":
			return "LONGTEXT"
		case "varbinary":
			if col.Size > 0 && col.Size <= 255 {
				return fmt.Sprintf("VARBINARY(%d)", col.Size)
			}
			return "LONGBLOB"
		case "tinytext":
			return "TINYTEXT"
		case "text":
			return "TEXT"
		case "mediumtext":
			return "MEDIUMTEXT"
		case "longtext":
			return "LONGTEXT"
		case "json":
			return "JSON"
		}
	}

	if t == dmodelcore.BLOB_TYPE || t == dmodelcore.POINTER_BLOB_TYPE {
		return "LONGBLOB"
	}
	if t == dmodelcore.CLOB_TYPE || t == dmodelcore.POINTER_CLOB_TYPE {
		return "LONGTEXT"
	}

	switch t.Kind() {
	case reflect.String:
		if col.Size > 0 && col.Size <= 512 {
			return fmt.Sprintf("VARCHAR(%d)", col.Size)
		}
		if col.Size == 0 {
			return "TINYTEXT"
		}
		return "TEXT"

	// 8-bit integers
	case reflect.Int8, reflect.Uint8:
		return "TINYINT"

	// 16-bit integers
	case reflect.Int16, reflect.Uint16:
		return "SMALLINT"

	// 32-bit integers
	case reflect.Int32, reflect.Uint32:
		return "INT"

	// 64-bit and platform-dependent integers
	case reflect.Int, reflect.Int64, reflect.Uint, reflect.Uint64, reflect.Uintptr:
		return "BIGINT"

	// Floating-point numbers
	case reflect.Float32:
		return "FLOAT"
	case reflect.Float64:
		return "DOUBLE"

	case reflect.Bool:
		return "BOOLEAN"
	case reflect.Struct:
		if t == dmodelcore.TIME_TYPE || t == dmodelcore.POINTER_TIME_TYPE {
			switch col.Temporality {
			case dmodelcore.Timestamp:
				return "TIMESTAMP"
			case dmodelcore.DateTime:
				return "DATETIME"
			default:
				return "DATE"
			}
		}
		return "JSON"
	case reflect.Slice, reflect.Array:
		return "JSON"
	case reflect.Map:
		return "JSON"
	default:
		return "TEXT"
	}
}

func (d *MySQLDialect) BuildColumnDefinition(col dmodelcore.Column, isPK bool, isFK bool) string {
	sqlType := d.SQLType(col, isPK, isFK)
	def := fmt.Sprintf("%s %s", d.QuoteIdentifier(col.ColumnName), sqlType)
	if isPK || !col.Nullable {
		def += " NOT NULL"
	}
	if col.Default != "" {
		def += (" DEFAULT " + col.Default)
	}
	def += ","
	return d.AsColumnDefinition(def, col.Comment)
	// if col.Comment != "" {
	// 	def = fmt.Sprintf("%-70s\t-- %s", def, col.Comment)
	// }
	// return def
}

func (d *MySQLDialect) BuildTableComment(table string, comment string) string {
	return fmt.Sprintf("ALTER TABLE %s COMMENT = '%s';", d.QuoteIdentifier(table),
		strings.ReplaceAll(comment, "'", "''"))
}

func (d *MySQLDialect) BuildUpsert(table string, cols []string, pkCols []string) (string, bool) {
	quotedCols := make([]string, len(cols))
	placeholders := make([]string, len(cols))
	for i, col := range cols {
		quotedCols[i] = d.QuoteIdentifier(col)
		placeholders[i] = d.Placeholder(i + 1)
	}

	pkSet := make(map[string]bool)
	for _, pk := range pkCols {
		key := strings.ToLower(pk)
		pkSet[key] = strings.HasSuffix(key, core.ID_ATTR_SUFFIX)
	}

	var updates []string
	count := 0
	for _, col := range cols {
		colLower := strings.ToLower(col)
		if pkSet[colLower] || dmodelcore.IsInsertableOnlyColumn(colLower) || dmodelcore.IsSystemUpdatableColumn(colLower) {
			continue
		}

		qCol := d.QuoteIdentifier(col)
		updates = append(updates, fmt.Sprintf("%s = new.%s", qCol, qCol)) // placeholders[i]))
		count++
	}

	var query, qCol string
	if count > 0 {
		qCol = d.QuoteIdentifier(dmodelcore.ToSnakeCase(core.VERSION_ATTR_NAME))
		updates = append(updates, fmt.Sprintf("%s = %s.%s + 1", qCol, d.QuoteIdentifier(table), qCol))
		qCol = d.QuoteIdentifier(dmodelcore.ToSnakeCase(core.LAST_UPDATED_AT_ATTR_NAME))
		updates = append(updates, fmt.Sprintf("%s = CURRENT_TIMESTAMP", qCol))
		qCol = d.QuoteIdentifier(dmodelcore.ToSnakeCase(core.LAST_UPDATED_BY_ATTR_NAME))
		updates = append(updates, fmt.Sprintf("%s = new.%s", qCol, qCol))
		query = fmt.Sprintf(
			"INSERT INTO %s (%s) VALUES (%s) AS new ON DUPLICATE KEY UPDATE %s",
			d.QuoteIdentifier(table),
			strings.Join(quotedCols, ", "),
			strings.Join(placeholders, ", "),
			strings.Join(updates, ", "),
		)
	} else {
		qCol = d.QuoteIdentifier(dmodelcore.ToSnakeCase(core.LAST_UPDATED_BY_ATTR_NAME))
		updates = append(updates, fmt.Sprintf("%s = %s.%s", qCol, d.QuoteIdentifier(table), qCol))

		query = fmt.Sprintf(
			"INSERT INTO %s (%s) VALUES (%s) AS new ON DUPLICATE KEY UPDATE %s",
			d.QuoteIdentifier(table),
			strings.Join(quotedCols, ", "),
			strings.Join(placeholders, ", "),
			strings.Join(updates, ", "),
		)
	}

	return query, true
}

// ExecuteOperation executes a single SQL operation against an already-open, caller-managed
// transaction. On a successful INSERT, it writes the auto-incremented primary key back onto
// op.Model via setPKValue so that any subsequently-built operation (e.g. a child row whose
// foreign key is this entity's id) can read a real, non-zero value off it.
func (d *MySQLDialect) ExecuteOperation(ctx context.Context, tx *sql.Tx, op SQLOperation, registry *dmodelcore.Schema) error {
	res, err := tx.ExecContext(ctx, op.Query, op.Args...)
	if err != nil {
		return err
	}
	if op.Model != nil && strings.HasPrefix(strings.TrimSpace(op.Query), "INSERT") {
		id, err := res.LastInsertId()
		if err == nil && id > 0 {
			setPKValue(op.Model, registry, uint64(id))
		}
	}
	return checkOptimisticLock(d.self, op, res)
}

func (d *MySQLDialect) ExecutePlan(ctx context.Context, db *sql.DB, plan *ExecutionPlan, registry *dmodelcore.Schema) error {
	if plan == nil || len(plan.Operations) == 0 {
		return nil
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, op := range plan.Operations {
		if err := d.ExecuteOperation(ctx, tx, op, registry); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (d *MySQLDialect) BuildAuditTrigger(schemaName string, tableName string, cols []string) []string {
	auditSchema := schemaName + "_a_"

	var colList, oldList []string
	for _, c := range cols {
		q := d.QuoteIdentifier(c)
		colList = append(colList, q)
		oldList = append(oldList, "OLD."+q)
	}

	quotedSchema := d.QuoteIdentifier(schemaName)
	quotedTable := d.QuoteIdentifier(tableName)
	quotedAuditSchema := d.QuoteIdentifier(auditSchema)
	joinedCols := strings.Join(colList, ", ")
	joinedOlds := strings.Join(oldList, ", ")

	// BEFORE UPDATE Trigger
	updateTrgName := d.QuoteIdentifier(tableName + "_bu_atrg")
	updateTrgSql := fmt.Sprintf(`CREATE TRIGGER %s.%s
BEFORE UPDATE ON %s.%s
FOR EACH ROW
    INSERT INTO %s.%s
    (%s)
    VALUES
    (%s)%s`,
		quotedSchema, updateTrgName,
		quotedSchema, quotedTable,
		quotedAuditSchema, quotedTable,
		joinedCols,
		joinedOlds,
		STATEMENT_TERMINATOR)

	// BEFORE DELETE Trigger
	deleteTrgName := d.QuoteIdentifier(tableName + "_bd_atrg")
	deleteTrgSql := fmt.Sprintf(`CREATE TRIGGER %s.%s
BEFORE DELETE ON %s.%s
FOR EACH ROW
    INSERT INTO %s.%s
    (%s)
    VALUES
    (%s)%s`,
		quotedSchema, deleteTrgName,
		quotedSchema, quotedTable,
		quotedAuditSchema, quotedTable,
		joinedCols,
		joinedOlds,
		STATEMENT_TERMINATOR)

	return []string{updateTrgSql, deleteTrgSql}
}

func (d *MySQLDialect) GetInitCommands(ctx context.Context) []string {
	if cfg, ok := core.GetTenantConfig(ctx); ok {
		return []string{
			fmt.Sprintf("SET SESSION time_zone='%s'", cfg.TimeZone),
		}
	}
	return []string{
		fmt.Sprintf("SET SESSION time_zone='%s'", DEFAULT_TIMEZONE),
	}
}

func (d *MySQLDialect) BuildUpdateIn(table string, updateCols []string, whereCols []string, inCol string, inCount int) string {
	var setClauses []string

	for _, col := range updateCols {
		switch col {
		case core.M2M_COL_NAMES[core.ATTR_INDEX_LAST_UPDATED_AT]:
			setClauses = append(setClauses, fmt.Sprintf("%s = CURRENT_TIMESTAMP", d.QuoteIdentifier(col)))
		case core.M2M_COL_NAMES[core.ATTR_INDEX_VERSION]:
			setClauses = append(setClauses, fmt.Sprintf("%s = %s + 1", d.QuoteIdentifier(col), d.QuoteIdentifier(col)))
		default:
			setClauses = append(setClauses, fmt.Sprintf("%s = ?", d.QuoteIdentifier(col)))
		}
	}

	var whereClauses []string
	for _, col := range whereCols {
		whereClauses = append(whereClauses, fmt.Sprintf("%s = ?", d.QuoteIdentifier(col)))
	}

	var inPlaceholders []string
	for i := 0; i < inCount; i++ {
		inPlaceholders = append(inPlaceholders, "?")
	}

	whereClause := strings.Join(whereClauses, " AND ")
	if len(whereClauses) > 0 {
		whereClause += " AND "
	}
	whereClause += fmt.Sprintf("%s IN (%s)", d.QuoteIdentifier(inCol), strings.Join(inPlaceholders, ", "))

	return fmt.Sprintf("UPDATE %s SET %s WHERE %s", d.QuoteIdentifier(table), strings.Join(setClauses, ", "), whereClause)
}

func (d *MySQLDialect) BuildInlineIndex(indexName string, cols []string) (string, bool) {
	qCols := make([]string, len(cols))
	for i, c := range cols {
		qCols[i] = d.QuoteIdentifier(c)
	}
	return fmt.Sprintf("  INDEX %s (%s)", d.QuoteIdentifier(indexName), strings.Join(qCols, ", ")), true
}

func (d *MySQLDialect) CastTimestamp(expr string) string {
	return fmt.Sprintf("CAST(%s AS DATETIME)", expr)
}

func (d *MySQLDialect) BuildYearMonthIntExpr(expr string) string {
	return fmt.Sprintf("(EXTRACT(YEAR FROM %s) * 100 + EXTRACT(MONTH FROM %s))", expr, expr)
}

func (d *MySQLDialect) BuildElapsedSecondsExpr(startExpr, endExpr string) string {
	return fmt.Sprintf("TIMESTAMPDIFF(SECOND, %s, %s)", startExpr, endExpr)
}

func (d *MySQLDialect) ExtractHourUTC(expr string) string {
	return fmt.Sprintf("HOUR(DATE_SUB(%s, INTERVAL TIMESTAMPDIFF(MINUTE, UTC_TIMESTAMP(), NOW()) MINUTE))", expr)
}

func (d *MySQLDialect) ExtractDayOfWeekUTC(expr string) string {
	return fmt.Sprintf("(DAYOFWEEK(DATE_SUB(%s, INTERVAL TIMESTAMPDIFF(MINUTE, UTC_TIMESTAMP(), NOW()) MINUTE)) - 1)", expr)
}

func (d *MySQLDialect) FormatYearMonth(col string) string {
	return fmt.Sprintf("DATE_FORMAT(%s, '%%Y-%%m')", d.QuoteIdentifier(col))
}

func (d *MySQLDialect) BuildWidenColumn(table string, prev, curr ColumnSnapshot) []string {
	stmt := fmt.Sprintf("ALTER TABLE %s MODIFY COLUMN %s %s", d.QuoteIdentifier(table), d.QuoteIdentifier(curr.Name), curr.SQLType)
	if curr.Nullable {
		stmt += " NULL"
	} else {
		stmt += " NOT NULL"
	}
	if strings.TrimSpace(curr.Default) != "" {
		stmt += " DEFAULT " + strings.TrimSpace(curr.Default)
	}
	return []string{stmt + STATEMENT_TERMINATOR}
}

func (d *MySQLDialect) BuildDropIndex(table string, indexName string) string {
	return fmt.Sprintf("DROP INDEX %s ON %s%s", d.QuoteIdentifier(indexName), d.QuoteIdentifier(table), STATEMENT_TERMINATOR)
}

func (d *MySQLDialect) BuildDropAuditTrigger(schemaName string, tableName string) []string {
	qSchema := d.QuoteIdentifier(schemaName)
	return []string{
		fmt.Sprintf("DROP TRIGGER IF EXISTS %s.%s%s", qSchema, d.QuoteIdentifier(tableName+"_bu_atrg"), STATEMENT_TERMINATOR),
		fmt.Sprintf("DROP TRIGGER IF EXISTS %s.%s%s", qSchema, d.QuoteIdentifier(tableName+"_bd_atrg"), STATEMENT_TERMINATOR),
	}
}
