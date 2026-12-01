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

type PostgresDialect struct {
	ANSIDialect
}

func NewPostgresDialect() *PostgresDialect {
	d := &PostgresDialect{}
	d.ANSIDialect = NewANSIDialect(d)
	return d
}

func (d *PostgresDialect) Name() string {
	return "postgres"
}

func (d *PostgresDialect) QuoteIdentifier(name string) string {
	if strings.Contains(name, ".") {
		parts := strings.Split(name, ".")
		quoted := make([]string, len(parts))
		for i, p := range parts {
			quoted[i] = fmt.Sprintf("%q", p)
		}
		return strings.Join(quoted, ".")
	}
	return fmt.Sprintf("%q", name)
}

func (d *PostgresDialect) Placeholder(index int) string {
	return fmt.Sprintf("$%d", index)
}

func (d *PostgresDialect) SQLType(col dmodelcore.Column, isPK bool, isFK bool) string {
	t := col.GoType
	if t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if isPK {
		return "BIGINT GENERATED ALWAYS AS IDENTITY"
	}
	if isFK {
		return "BIGINT"
	}

	if col.DBType != "" {
		switch strings.ToLower(col.DBType) {
		case "blob", "varbinary":
			return "BYTEA"
		case "clob", "text", "mediumtext", "longtext":
			return "TEXT"
		case "tinytext":
			if col.Size > 0 && col.Size <= 512 {
				return fmt.Sprintf("VARCHAR(%d)", col.Size)
			}
			return "VARCHAR(255)"
		case "json":
			return "JSONB"
		}
	}

	if t == dmodelcore.BLOB_TYPE || t == dmodelcore.POINTER_BLOB_TYPE {
		return "BYTEA"
	}
	if t == dmodelcore.CLOB_TYPE || t == dmodelcore.POINTER_CLOB_TYPE {
		return "TEXT"
	}

	switch t.Kind() {
	case reflect.String:
		if col.Size > 0 && col.Size <= 512 {
			return fmt.Sprintf("VARCHAR(%d)", col.Size)
		}
		if col.Size == 0 {
			return "VARCHAR(255)"
		}
		return "TEXT"

	// Handle 8-bit and 16-bit integers
	case reflect.Int8, reflect.Int16, reflect.Uint8, reflect.Uint16:
		return "SMALLINT"

	// Handle 32-bit integers
	case reflect.Int32, reflect.Uint32:
		return "INTEGER"

	// Handle 64-bit and platform-dependent integers
	case reflect.Int, reflect.Int64, reflect.Uint, reflect.Uint64, reflect.Uintptr:
		return "BIGINT"

	// Handle floating-point numbers
	case reflect.Float32:
		return "REAL"
	case reflect.Float64:
		return "DOUBLE PRECISION"

	case reflect.Bool:
		return "BOOLEAN"
	case reflect.Struct:
		if t == dmodelcore.TIME_TYPE || t == dmodelcore.POINTER_TIME_TYPE {
			switch col.Temporality {
			case dmodelcore.Timestamp:
				return "TIMESTAMPTZ"
			case dmodelcore.DateTime:
				return "TIMESTAMP"
			default:
				return "DATE"
			}
		}
		return "JSONB"
	case reflect.Slice, reflect.Array:
		return "JSONB"
	case reflect.Map:
		return "JSONB"
	default:
		return "TEXT"
	}
}

func (d *PostgresDialect) BuildColumnDefinition(col dmodelcore.Column, isPK bool, isFK bool) string {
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

func (d *PostgresDialect) BuildTableComment(table string, comment string) string {
	return fmt.Sprintf("COMMENT ON TABLE %s IS '%s';", d.QuoteIdentifier(table), escapeSQLString(comment))
}

func (d *PostgresDialect) BuildColumnComment(table string, column string, comment string) string {
	return fmt.Sprintf("COMMENT ON COLUMN %s.%s IS '%s';", d.QuoteIdentifier(table), d.QuoteIdentifier(column), escapeSQLString(comment))
}

func escapeSQLString(s string) string {
	return strings.ReplaceAll(s, "'", "''")
}

func (d *PostgresDialect) BuildSchemaDrop(schemaName string) string {
	if strings.TrimSpace(schemaName) == "" {
		return ""
	}
	return fmt.Sprintf("DROP SCHEMA IF EXISTS %s CASCADE;", d.QuoteIdentifier(schemaName))
}

func (d *PostgresDialect) BuildUpsert(table string, cols []string, pkCols []string) (string, bool) {
	quotedCols := make([]string, len(cols))
	placeholders := make([]string, len(cols))
	actorIndex := -1
	for i, col := range cols {
		quotedCols[i] = d.QuoteIdentifier(col)
		placeholders[i] = d.Placeholder(i + 1)
		if col == core.M2M_COL_NAMES[core.ATTR_INDEX_LAST_UPDATED_BY] || col == core.M2M_COL_NAMES[core.ATTR_INDEX_CREATED_BY] {
			actorIndex = i
		}
	}

	pkSet := make(map[string]bool)
	for _, pk := range pkCols {
		pkSet[strings.ToLower(pk)] = true
	}

	var updates []string
	count := 0
	for i, col := range cols {
		colLower := strings.ToLower(col)
		if pkSet[colLower] || dmodelcore.IsInsertableOnlyColumn(colLower) || dmodelcore.IsSystemUpdatableColumn(colLower) {
			continue
		}
		qCol := d.QuoteIdentifier(col)
		updates = append(updates, fmt.Sprintf("%s = %s", qCol, placeholders[i]))
		count++
	}
	conflictCols := make([]string, len(pkCols))
	for i, pk := range pkCols {
		conflictCols[i] = d.QuoteIdentifier(pk)
	}
	var query, qCol string
	if count > 0 {
		qCol = d.QuoteIdentifier(core.M2M_COL_NAMES[core.ATTR_INDEX_VERSION])
		updates = append(updates, fmt.Sprintf("%s = %s.%s + 1", qCol, d.QuoteIdentifier(table), qCol))
		qCol = d.QuoteIdentifier(core.M2M_COL_NAMES[core.ATTR_INDEX_LAST_UPDATED_AT])
		updates = append(updates, fmt.Sprintf("%s = CURRENT_TIMESTAMP", qCol))
		qCol = d.QuoteIdentifier(core.M2M_COL_NAMES[core.ATTR_INDEX_LAST_UPDATED_BY])
		updates = append(updates, fmt.Sprintf("%s = %s", qCol, placeholders[actorIndex]))
		query = fmt.Sprintf(
			"INSERT INTO %s (%s) VALUES (%s) ON CONFLICT (%s) DO UPDATE SET %s",
			d.QuoteIdentifier(table),
			strings.Join(quotedCols, ", "),
			strings.Join(placeholders, ", "),
			strings.Join(conflictCols, ", "),
			strings.Join(updates, ", "),
		)
	} else {
		query = fmt.Sprintf(
			"INSERT INTO %s (%s) VALUES (%s) ON CONFLICT (%s) DO NOTHING",
			d.QuoteIdentifier(table),
			strings.Join(quotedCols, ", "),
			strings.Join(placeholders, ", "),
			strings.Join(conflictCols, ", "),
		)
	}

	return query, true
}

func (d *PostgresDialect) EnhanceInsert(sql string) string {
	return fmt.Sprintf("%s RETURNING %s", sql, d.QuoteIdentifier("id"))
}

// ExecuteOperation executes a single SQL operation against an already-open, caller-managed
// transaction. On a successful INSERT, EnhanceInsert has already appended "RETURNING id" to
// the query, so the generated primary key is read via Scan rather than LastInsertId, and
// written back onto op.Model via setPKValue for any subsequently-built operation to read.
func (d *PostgresDialect) ExecuteOperation(ctx context.Context, tx *sql.Tx, op SQLOperation, registry *dmodelcore.Schema) error {
	if op.Model != nil && strings.HasPrefix(strings.TrimSpace(op.Query), "INSERT") {
		var insertedID uint64
		if err := tx.QueryRowContext(ctx, op.Query, op.Args...).Scan(&insertedID); err != nil {
			return err
		}
		setPKValue(op.Model, registry, insertedID)
		return nil
	}
	res, err := tx.ExecContext(ctx, op.Query, op.Args...)
	if err != nil {
		return err
	}
	return checkOptimisticLock(d.self, op, res)
}

func (d *PostgresDialect) ExecutePlan(ctx context.Context, db *sql.DB, plan *ExecutionPlan, schema *dmodelcore.Schema) error {
	if plan == nil || len(plan.Operations) == 0 {
		return nil
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, op := range plan.Operations {
		if err := d.ExecuteOperation(ctx, tx, op, schema); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// Postgres copies explicit column projections of OLD into the audit table, keeping
// audit tables immune to column ordinal drift from incremental ADD COLUMN and safe
// when historical columns are retained on <schema>_a_.*.
const AUDIT_FN_DDL = `CREATE OR REPLACE FUNCTION %s() RETURNS TRIGGER AS $$
BEGIN
	EXECUTE format('INSERT INTO %%s (%%s) SELECT %%s', TG_ARGV[0], TG_ARGV[1], TG_ARGV[2]) USING OLD;
	IF (TG_OP = 'DELETE') THEN
		RETURN OLD;
	END IF;
	RETURN NEW;
END;
$$ LANGUAGE plpgsql%s`

const TRIGGER_DDL = `CREATE OR REPLACE TRIGGER %s
BEFORE UPDATE OR DELETE ON %s.%s
FOR EACH ROW
EXECUTE FUNCTION %s('%s.%s', '%s', '%s')%s`

func (d *PostgresDialect) BuildAuditTrigger(schemaName string, tableName string, cols []string) []string {
	funcName := fmt.Sprintf("%s.%s", d.QuoteIdentifier(schemaName), d.QuoteIdentifier(schemaName+"_afn"))
	triggerName := d.QuoteIdentifier(schemaName + "_" + tableName + "_atrg")

	quotedSchema := d.QuoteIdentifier(schemaName)
	quotedTable := d.QuoteIdentifier(tableName)
	quotedAuditSchema := d.QuoteIdentifier(schemaName + "_a_")

	colList := make([]string, 0, len(cols))
	oldList := make([]string, 0, len(cols))
	for _, c := range cols {
		q := d.QuoteIdentifier(c)
		colList = append(colList, q)
		oldList = append(oldList, "($1)."+q)
	}

	fnSql := fmt.Sprintf(AUDIT_FN_DDL, funcName, STATEMENT_TERMINATOR)
	trgSql := fmt.Sprintf(TRIGGER_DDL,
		triggerName, quotedSchema, quotedTable, funcName,
		quotedAuditSchema, quotedTable,
		escapeSQLString(strings.Join(colList, ", ")),
		escapeSQLString(strings.Join(oldList, ", ")),
		STATEMENT_TERMINATOR)

	return []string{fnSql, trgSql}
}

func (d *PostgresDialect) GetInitCommands(ctx context.Context) []string {
	if cfg, ok := core.GetTenantConfig(ctx); ok {
		return []string{
			fmt.Sprintf("SET SESSION TIME ZONE '%s'", cfg.TimeZone),
		}

	}
	return []string{
		fmt.Sprintf("SET SESSION TIME ZONE '%s'", DEFAULT_TIMEZONE),
	}
}

func (d *PostgresDialect) BuildUpdateIn(table string, updateCols []string, whereCols []string, inCol string, inCount int) string {
	var setClauses []string
	paramIdx := 1

	for _, col := range updateCols {
		switch col {
		case core.M2M_COL_NAMES[core.ATTR_INDEX_LAST_UPDATED_AT]:
			setClauses = append(setClauses, fmt.Sprintf(`%s = CURRENT_TIMESTAMP`, d.QuoteIdentifier(col)))
		case core.M2M_COL_NAMES[core.ATTR_INDEX_VERSION]:
			setClauses = append(setClauses, fmt.Sprintf(`%s = %s + 1`, d.QuoteIdentifier(col), d.QuoteIdentifier(col)))
		default:
			setClauses = append(setClauses, fmt.Sprintf(`%s = %s`, d.QuoteIdentifier(col), d.Placeholder(paramIdx)))
			paramIdx++
		}
	}

	var whereClauses []string
	for _, col := range whereCols {
		whereClauses = append(whereClauses, fmt.Sprintf(`%s = %s`, d.QuoteIdentifier(col), d.Placeholder(paramIdx)))
		paramIdx++
	}

	var inPlaceholders []string
	for i := 0; i < inCount; i++ {
		inPlaceholders = append(inPlaceholders, fmt.Sprintf("%s", d.Placeholder(paramIdx)))
		paramIdx++
	}

	whereClause := strings.Join(whereClauses, " AND ")
	if len(whereClauses) > 0 {
		whereClause += " AND "
	}
	whereClause += fmt.Sprintf(`%s IN (%s)`, d.QuoteIdentifier(inCol), strings.Join(inPlaceholders, ", "))

	return fmt.Sprintf(`UPDATE %s SET %s WHERE %s`, d.QuoteIdentifier(table), strings.Join(setClauses, ", "), whereClause)
}

func (d *PostgresDialect) BuildLike(col string, placeholder string, caseInsensitive bool) string {
	if caseInsensitive {
		return fmt.Sprintf("%s ILIKE %s", col, placeholder)
	}
	return fmt.Sprintf("%s LIKE %s", col, placeholder)
}

func (d *PostgresDialect) RoundExpr(expr string, scale int) string {
	return fmt.Sprintf("ROUND((%s)::numeric, %d)", expr, scale)
}

func (d *PostgresDialect) BuildCreateIndex(table string, indexName string, cols []string, includeCols []string) string {
	qCols := make([]string, len(cols))
	for i, c := range cols {
		qCols[i] = d.QuoteIdentifier(c)
	}
	if len(includeCols) > 0 {
		qInc := make([]string, len(includeCols))
		for i, c := range includeCols {
			qInc[i] = d.QuoteIdentifier(c)
		}
		return fmt.Sprintf(
			"CREATE INDEX IF NOT EXISTS %s ON %s (%s) INCLUDE (%s)%s",
			d.QuoteIdentifier(indexName),
			d.QuoteIdentifier(table),
			strings.Join(qCols, ", "),
			strings.Join(qInc, ", "),
			STATEMENT_TERMINATOR,
		)
	}
	return fmt.Sprintf(
		"CREATE INDEX IF NOT EXISTS %s ON %s (%s)%s",
		d.QuoteIdentifier(indexName),
		d.QuoteIdentifier(table),
		strings.Join(qCols, ", "),
		STATEMENT_TERMINATOR,
	)
}

func (d *PostgresDialect) BuildAddColumn(table string, col dmodelcore.Column, isFK bool) string {
	sqlType := d.SQLType(col, false, isFK)
	stmt := fmt.Sprintf("ALTER TABLE %s ADD COLUMN IF NOT EXISTS %s %s", d.QuoteIdentifier(table), d.QuoteIdentifier(col.ColumnName), sqlType)
	if !col.Nullable {
		stmt += " NOT NULL"
	}
	if strings.TrimSpace(col.Default) != "" {
		stmt += " DEFAULT " + strings.TrimSpace(col.Default)
	}
	return stmt + STATEMENT_TERMINATOR
}
