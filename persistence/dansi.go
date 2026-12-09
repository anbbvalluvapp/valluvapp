package persistence

import (
	"context"
	"fmt"
	"strings"
	"valluvapp/core"
	"valluvapp/dmodelcore"
)

// ANSIDialect provides standard ANSI SQL generation methods.
// Concrete dialects (MySQLDialect, PostgresDialect) embed ANSIDialect and override
// methods where vendor behavior differs.
type ANSIDialect struct {
	self Dialect
}

func NewANSIDialect(self Dialect) ANSIDialect {
	return ANSIDialect{self: self}
}

func (a *ANSIDialect) Name() string {
	return "ansi"
}

// any db specific commands that need to be executed
// can be put here
// e.g use `core`;; and such
func (a *ANSIDialect) BuildCommands(schemaName string, others ...GetCommands) (commands []string) {
	for _, o := range others {
		commands = append(commands, o()...)
	}
	return commands
}

// AsColumnDefinition formats a column DDL definition with an optional inline SQL comment.
func (a *ANSIDialect) AsColumnDefinition(def, comment string) string {
	comment = strings.TrimSpace(comment)
	if comment == "" {
		return fmt.Sprintf("  %-70s", def)
	}
	return fmt.Sprintf("  %-70s\t-- %s", def, comment)
}

func (a *ANSIDialect) BuildSchemaBootstrap(schemaName string) string {
	if strings.TrimSpace(schemaName) == "" {
		return ""
	}
	return fmt.Sprintf("CREATE SCHEMA IF NOT EXISTS %s%s", a.self.QuoteIdentifier(schemaName), STATEMENT_TERMINATOR)
}

func (a *ANSIDialect) BuildSchemaDrop(schemaName string) string {
	if strings.TrimSpace(schemaName) == "" {
		return ""
	}
	return fmt.Sprintf("DROP SCHEMA IF EXISTS %s%s", a.self.QuoteIdentifier(schemaName), STATEMENT_TERMINATOR)
}

func (a *ANSIDialect) BuildPrimaryKeyConstraint(pkCols []string) string {
	quoted := make([]string, len(pkCols))
	for i, col := range pkCols {
		quoted[i] = a.self.QuoteIdentifier(col)
	}
	return fmt.Sprintf("  PRIMARY KEY (%s)", strings.Join(quoted, ", "))
}

func (a *ANSIDialect) BuildForeignKeyConstraint(constraintName string, foreignKey string, targetTable string, refCol string) string {
	return fmt.Sprintf(
		"  CONSTRAINT %s FOREIGN KEY (%s) REFERENCES %s (%s)",
		a.self.QuoteIdentifier(constraintName),
		a.self.QuoteIdentifier(foreignKey),
		a.self.QuoteIdentifier(targetTable),
		a.self.QuoteIdentifier(refCol),
	)
}

func (a *ANSIDialect) BuildUniqueConstraints(table *dmodelcore.Table) ([]string, error) {
	statements := []string{}
	tenantCol := dmodelcore.GetTenantColName()
	for _, uniq := range table.Uniques {
		if len(uniq.FieldNames) == 0 {
			continue
		}
		fieldNames := uniq.FieldNames
		if table.IsTenanted() {
			hasTenantField := false
			for _, fn := range fieldNames {
				if strings.EqualFold(fn, tenantCol) || strings.EqualFold(fn, "Tenant") || strings.EqualFold(fn, "TenantId") {
					hasTenantField = true
					break
				}
			}
			if !hasTenantField {
				fieldNames = append([]string{tenantCol}, fieldNames...)
			}
		}
		constraintName := fmt.Sprintf("%s_%s_idx", table.TableName, strings.Join(fieldNames, "_"))
		quotedCols := make([]string, len(fieldNames))
		for i, fieldName := range fieldNames {
			c, ok := table.GetColumn(fieldName, "")
			if ok {
				quotedCols[i] = a.self.QuoteIdentifier(c.ColumnName)
			} else {
				quotedCols[i] = a.self.QuoteIdentifier(fieldName)
			}
		}
		stmt := fmt.Sprintf("  CONSTRAINT %s UNIQUE (%s)",
			a.self.QuoteIdentifier(strings.ToLower(constraintName)), strings.Join(quotedCols, ", "))
		statements = append(statements, stmt)
	}
	return statements, nil
}

func (a *ANSIDialect) BuildInsert(table string, cols []string, placeholders []string) string {
	quotedCols := make([]string, len(cols))
	for i, col := range cols {
		quotedCols[i] = a.self.QuoteIdentifier(col)
	}
	return fmt.Sprintf(
		"INSERT INTO %s (%s) VALUES (%s)",
		a.self.QuoteIdentifier(table),
		strings.Join(quotedCols, ", "),
		strings.Join(placeholders, ", "),
	)
}

func (a *ANSIDialect) BuildUpdate(table string, sets []string, whereClause string) string {
	return fmt.Sprintf(
		"UPDATE %s SET %s WHERE %s",
		a.self.QuoteIdentifier(table),
		strings.Join(sets, ", "),
		whereClause,
	)
}

func (a *ANSIDialect) BuildUpsert(table string, cols []string, pkCols []string) (string, bool) {
	return "", false
}

func (a *ANSIDialect) BuildSoftDelete(table string, activeCol string, pkCol string, placeholder string) string {
	return fmt.Sprintf(
		"UPDATE %s SET %s = false WHERE %s = %s",
		a.self.QuoteIdentifier(table),
		a.self.QuoteIdentifier(activeCol),
		a.self.QuoteIdentifier(pkCol),
		placeholder,
	)
}

func (a *ANSIDialect) BuildSelectByFields(table string, criteriaCols []string, projectionCols []string) string {
	quotedProjs := make([]string, len(projectionCols))
	for i, col := range projectionCols {
		quotedProjs[i] = a.self.QuoteIdentifier(col)
	}
	quotedCriteria := make([]string, len(criteriaCols))
	for i, col := range criteriaCols {
		quotedCriteria[i] = fmt.Sprintf("%s = %s", a.self.QuoteIdentifier(col), a.self.Placeholder(i+1))
	}
	whereClause := ""
	if len(quotedCriteria) > 0 {
		whereClause = " WHERE " + strings.Join(quotedCriteria, " AND ")
	}
	return fmt.Sprintf("SELECT %s FROM %s%s",
		strings.Join(quotedProjs, ", "),
		a.self.QuoteIdentifier(table),
		whereClause,
	)
}

func (a *ANSIDialect) BuildSelectIn(table string, criteriaCol string, projectionCols []string, numPlaceholders int) string {
	quotedProjs := make([]string, len(projectionCols))
	for i, p := range projectionCols {
		quotedProjs[i] = a.self.QuoteIdentifier(p)
	}
	placeholders := make([]string, numPlaceholders)
	for i := 0; i < numPlaceholders; i++ {
		placeholders[i] = a.self.Placeholder(i + 1)
	}
	return fmt.Sprintf("SELECT %s FROM %s WHERE %s IN (%s)",
		strings.Join(quotedProjs, ", "),
		a.self.QuoteIdentifier(table),
		a.self.QuoteIdentifier(criteriaCol),
		strings.Join(placeholders, ", "),
	)
}

func (a *ANSIDialect) BuildSearchSelect(projections []string, table string, alias string, joins []string, whereClause string) string {
	return a.BuildSearchSelectWindow(projections, table, alias, joins, whereClause, "", 0, 0)
}

func (a *ANSIDialect) BuildSearchSelectWindow(projections []string, table string, alias string, joins []string, whereClause string, orderByClause string, limit int, offset int) string {
	sql := fmt.Sprintf("SELECT %s FROM %s AS %s",
		strings.Join(projections, ", "),
		a.self.QuoteIdentifier(table),
		a.self.QuoteIdentifier(alias),
	)
	if len(joins) > 0 {
		sql += " " + strings.Join(joins, " ")
	}
	if whereClause != "" {
		sql += " WHERE " + whereClause
	}
	if orderByClause != "" {
		sql += " ORDER BY " + orderByClause
	}
	if limit > 0 {
		sql += fmt.Sprintf(" LIMIT %d", limit)
		if offset > 0 {
			sql += fmt.Sprintf(" OFFSET %d", offset)
		}
	}
	return strings.TrimSpace(sql)
}

func (a *ANSIDialect) BuildSearchCountSelect(table string, alias string, joins []string, whereClause string) string {
	sql := fmt.Sprintf("SELECT COUNT(*) FROM %s AS %s",
		a.self.QuoteIdentifier(table),
		a.self.QuoteIdentifier(alias),
	)
	if len(joins) > 0 {
		sql += " " + strings.Join(joins, " ")
	}
	if whereClause != "" {
		sql += " WHERE " + whereClause
	}
	return strings.TrimSpace(sql)
}

func (a *ANSIDialect) BuildIn(col string, placeholders []string) string {
	return fmt.Sprintf("%s IN (%s)", col, strings.Join(placeholders, ", "))
}

func (a *ANSIDialect) BuildLike(col string, placeholder string, caseInsensitive bool) string {
	if caseInsensitive {
		return fmt.Sprintf("LOWER(%s) LIKE LOWER(%s)", col, placeholder)
	}
	return fmt.Sprintf("%s LIKE %s", col, placeholder)
}

func (a *ANSIDialect) CastDate(expr string) string {
	return fmt.Sprintf("CAST(%s AS DATE)", expr)
}

func (a *ANSIDialect) CastTimestamp(expr string) string {
	return fmt.Sprintf("CAST(%s AS TIMESTAMP)", expr)
}

func (a *ANSIDialect) BuildYearMonthIntExpr(expr string) string {
	return fmt.Sprintf("CAST((EXTRACT(YEAR FROM %s) * 100 + EXTRACT(MONTH FROM %s)) AS INTEGER)", expr, expr)
}

func (a *ANSIDialect) BuildElapsedSecondsExpr(startExpr, endExpr string) string {
	return fmt.Sprintf("CAST(EXTRACT(EPOCH FROM (%s - %s)) AS BIGINT)", endExpr, startExpr)
}

func (a *ANSIDialect) ExtractHourUTC(expr string) string {
	return fmt.Sprintf("CAST(EXTRACT(HOUR FROM ((%s)::timestamptz AT TIME ZONE 'UTC')) AS SMALLINT)", expr)
}

func (a *ANSIDialect) ExtractDayOfWeekUTC(expr string) string {
	return fmt.Sprintf("CAST(EXTRACT(DOW FROM ((%s)::timestamptz AT TIME ZONE 'UTC')) AS SMALLINT)", expr)
}

func (a *ANSIDialect) BuildDateRangePredicate(col string, startExpr, endExpr string) string {
	qCol := a.self.QuoteIdentifier(col)
	switch {
	case startExpr != "" && endExpr != "":
		return fmt.Sprintf("%s BETWEEN %s AND %s", qCol, a.self.CastDate(startExpr), a.self.CastDate(endExpr))
	case startExpr != "":
		return fmt.Sprintf("%s >= %s", qCol, a.self.CastDate(startExpr))
	case endExpr != "":
		return fmt.Sprintf("%s <= %s", qCol, a.self.CastDate(endExpr))
	default:
		return ""
	}
}

func (a *ANSIDialect) BuildOverlapRangePredicate(fromCol, toCol string, startExpr, endExpr string) string {
	qFrom := a.self.QuoteIdentifier(fromCol)
	qTo := a.self.QuoteIdentifier(toCol)
	switch {
	case startExpr != "" && endExpr != "":
		return fmt.Sprintf("(%s <= %s AND %s >= %s)", qFrom, a.self.CastDate(endExpr), qTo, a.self.CastDate(startExpr))
	case startExpr != "":
		return fmt.Sprintf("%s >= %s", qTo, a.self.CastDate(startExpr))
	case endExpr != "":
		return fmt.Sprintf("%s <= %s", qFrom, a.self.CastDate(endExpr))
	default:
		return ""
	}
}

func (a *ANSIDialect) BuildCoalesceInPredicate(cols []string, placeholder string, caseInsensitive bool) string {
	qCols := make([]string, len(cols))
	for i, c := range cols {
		qCols[i] = a.self.QuoteIdentifier(c)
	}
	var lhs string
	switch {
	case caseInsensitive:
		lhs = fmt.Sprintf("UPPER(COALESCE(%s, ''))", strings.Join(qCols, ", "))
	case len(qCols) == 1:
		lhs = qCols[0]
	default:
		lhs = fmt.Sprintf("COALESCE(%s)", strings.Join(qCols, ", "))
	}
	return a.self.BuildIn(lhs, []string{placeholder})
}

func (a *ANSIDialect) BuildNormalizedTextExpr(expr string) string {
	trimmed := strings.TrimSpace(expr)
	if trimmed == "" || strings.EqualFold(trimmed, "NULL") {
		return expr
	}
	return fmt.Sprintf("UPPER(NULLIF(TRIM(%s), ''))", trimmed)
}

func (a *ANSIDialect) FormatYearMonth(col string) string {
	return fmt.Sprintf("TO_CHAR(%s, 'YYYY-MM')", a.self.QuoteIdentifier(col))
}

func (a *ANSIDialect) RoundExpr(expr string, scale int) string {
	return fmt.Sprintf("ROUND(%s, %d)", expr, scale)
}

func (a *ANSIDialect) BuildAggregateExpr(agg string, expr string, scale int, alias string) string {
	aggUpper := strings.ToUpper(strings.TrimSpace(agg))
	qAlias := a.self.QuoteIdentifier(alias)
	if aggUpper == "COUNT" && (strings.TrimSpace(expr) == "" || strings.TrimSpace(expr) == "*") {
		return fmt.Sprintf("COUNT(*) AS %s", qAlias)
	}
	aggExpr := fmt.Sprintf("COALESCE(%s(%s), 0)", aggUpper, expr)
	if scale > 0 {
		aggExpr = a.self.RoundExpr(aggExpr, scale)
	}
	return fmt.Sprintf("%s AS %s", aggExpr, qAlias)
}

func (a *ANSIDialect) BuildCubeSelect(selectExprs []string, table string, baseWhere []string, groupExprs []string, orderExprs []string, limitExpr string) string {
	var sb strings.Builder
	sb.WriteString("SELECT ")
	sb.WriteString(strings.Join(selectExprs, ", "))
	sb.WriteString(" FROM ")
	sb.WriteString(a.self.QuoteIdentifier(table))
	if len(baseWhere) > 0 {
		sb.WriteString(" WHERE ")
		sb.WriteString(strings.Join(baseWhere, " AND "))
		sb.WriteString(" /* __FILTERS__ */")
	}
	if len(groupExprs) > 0 {
		sb.WriteString(" GROUP BY ")
		sb.WriteString(strings.Join(groupExprs, ", "))
	}
	if len(orderExprs) > 0 {
		sb.WriteString(" ORDER BY ")
		sb.WriteString(strings.Join(orderExprs, ", "))
	}
	if lim := strings.TrimSpace(limitExpr); lim != "" {
		sb.WriteString(" LIMIT ")
		sb.WriteString(lim)
	}
	return sb.String()
}

func (a *ANSIDialect) BuildInlineIndex(_ string, _ []string) (string, bool) {
	return "", false
}

func (a *ANSIDialect) BuildCreateIndex(table string, indexName string, cols []string, _ []string) string {
	qCols := make([]string, len(cols))
	for i, c := range cols {
		qCols[i] = a.self.QuoteIdentifier(c)
	}
	return fmt.Sprintf(
		"CREATE INDEX IF NOT EXISTS %s ON %s (%s)%s",
		a.self.QuoteIdentifier(indexName),
		a.self.QuoteIdentifier(table),
		strings.Join(qCols, ", "),
		STATEMENT_TERMINATOR,
	)
}

func (a *ANSIDialect) BuildAddColumn(table string, col dmodelcore.Column, isFK bool) string {
	sqlType := a.self.SQLType(col, false, isFK)
	stmt := fmt.Sprintf("ALTER TABLE %s ADD COLUMN %s %s", a.self.QuoteIdentifier(table), a.self.QuoteIdentifier(col.ColumnName), sqlType)
	if !col.Nullable {
		stmt += " NOT NULL"
	}
	if strings.TrimSpace(col.Default) != "" {
		stmt += " DEFAULT " + strings.TrimSpace(col.Default)
	}
	return stmt + STATEMENT_TERMINATOR
}

func (a *ANSIDialect) BuildWidenColumn(table string, prev, curr ColumnSnapshot) []string {
	var stmts []string
	qTbl := a.self.QuoteIdentifier(table)
	qCol := a.self.QuoteIdentifier(curr.Name)
	if !strings.EqualFold(strings.TrimSpace(prev.SQLType), strings.TrimSpace(curr.SQLType)) {
		stmts = append(stmts, fmt.Sprintf("ALTER TABLE %s ALTER COLUMN %s TYPE %s%s", qTbl, qCol, curr.SQLType, STATEMENT_TERMINATOR))
	}
	if !prev.Nullable && curr.Nullable {
		stmts = append(stmts, fmt.Sprintf("ALTER TABLE %s ALTER COLUMN %s DROP NOT NULL%s", qTbl, qCol, STATEMENT_TERMINATOR))
	}
	currDef := strings.TrimSpace(curr.Default)
	if strings.TrimSpace(prev.Default) != currDef {
		if currDef == "" {
			stmts = append(stmts, fmt.Sprintf("ALTER TABLE %s ALTER COLUMN %s DROP DEFAULT%s", qTbl, qCol, STATEMENT_TERMINATOR))
		} else {
			stmts = append(stmts, fmt.Sprintf("ALTER TABLE %s ALTER COLUMN %s SET DEFAULT %s%s", qTbl, qCol, currDef, STATEMENT_TERMINATOR))
		}
	}
	return stmts
}

func (a *ANSIDialect) BuildAddConstraint(table string, constraintDef string) string {
	def := strings.TrimSpace(constraintDef)
	if def == "" {
		return ""
	}
	return fmt.Sprintf("ALTER TABLE %s ADD %s%s", a.self.QuoteIdentifier(table), def, STATEMENT_TERMINATOR)
}

func (a *ANSIDialect) BuildDropIndex(table string, indexName string) string {
	schemaPrefix := ""
	if idx := strings.IndexByte(table, '.'); idx > 0 {
		schemaPrefix = a.self.QuoteIdentifier(table[:idx]) + "."
	}
	return fmt.Sprintf("DROP INDEX IF EXISTS %s%s%s", schemaPrefix, a.self.QuoteIdentifier(indexName), STATEMENT_TERMINATOR)
}

func (a *ANSIDialect) BuildDropAuditTrigger(_ string, _ string) []string {
	return nil
}

func (a *ANSIDialect) EnhanceInsert(sql string) string {
	return sql
}

func (a *ANSIDialect) BuildTableComment(table string, comment string) string {
	return ""
}

func (a *ANSIDialect) BuildColumnComment(table string, column string, comment string) string {
	return ""
}

// Added audit table for each and every table in schema.table
// to copy old values on update
// since there is no hard delete.  would it make sense to add
// delete trigger too - in case there are off app deletes?
// TODO: make the triggers on delete too - technically before delete/update should work
// with the same code
func (a *ANSIDialect) BuildAuditTrigger(schemaName string, tableName string, cols []string) []string {
	// ANSI standard does not define a universal trigger syntax; concrete dialects override this.
	return []string{}
}

func (d *ANSIDialect) BuildAuditTimestampColumn() string {
	return d.self.BuildColumnDefinition(AuditTimestamp, false, false)
}

var INIT_COMMANDS = []string{}
var DEFAULT_TIMEZONE = core.DEFAULT_TIMEZONE

func (d *ANSIDialect) GetInitCommands(_ context.Context) []string {
	return INIT_COMMANDS
}
