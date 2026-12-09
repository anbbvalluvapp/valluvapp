package persistence

import (
	"context"
	"database/sql"
	"reflect"
	"time"
	"valluvapp/dmodelcore"
)

const MODULE_NAME = "persistence"
const NAMESPACE = "atpersistence"

const AUDIT_TS_ATTR_NAME = "AuditMoment"
const STATEMENT_TERMINATOR = ";;"

var AuditTimestamp = dmodelcore.Column{
	FieldName:   AUDIT_TS_ATTR_NAME,
	ColumnName:  dmodelcore.ToSnakeCase(AUDIT_TS_ATTR_NAME),
	Temporality: dmodelcore.Timestamp,
	IsPK:        false,
	IsFK:        false,
	GoType:      reflect.TypeFor[time.Time](),
	Default:     "CURRENT_TIMESTAMP",
	Comment:     "The moment the audit record was created by the trigger",
}

type GetCommands = func(params ...any) []string

// Dialect defines the database-specific SQL generation strategies.
type Dialect interface {
	Name() string
	QuoteIdentifier(name string) string
	Placeholder(index int) string
	SQLType(col dmodelcore.Column, isPK bool, isFK bool) string
	BuildColumnDefinition(col dmodelcore.Column, isPK bool, isFK bool) string
	BuildPrimaryKeyConstraint(pkCols []string) string
	BuildForeignKeyConstraint(constraintName string, foreignKey string, targetTable string, refCol string) string
	BuildUniqueConstraints(schema *dmodelcore.Table) ([]string, error)
	BuildTableComment(table string, comment string) string
	BuildColumnComment(table string, column string, comment string) string
	BuildSchemaBootstrap(schemaName string) string
	BuildSchemaDrop(schemaName string) string
	// NEW: Builds the audit triggers and functions for a given table
	BuildAuditTrigger(schemaName string, tableName string, cols []string) []string
	BuildCommands(schemaName string, others ...GetCommands) []string
	AsColumnDefinition(def, comment string) string
	BuildAuditTimestampColumn() string

	BuildInsert(table string, cols []string, placeholders []string) string
	EnhanceInsert(sql string) string

	BuildUpdate(table string, sets []string, whereClause string) string
	// BuildUpdateIn builds a bulk UPDATE statement using an IN clause.
	// It safely manages placeholder sequencing across different DB engines.
	BuildUpdateIn(table string, updateCols []string, whereCols []string, inCol string, inCount int) string
	BuildUpsert(table string, cols []string, pkCols []string) (string, bool)
	BuildSoftDelete(table string, activeCol string, pkCol string, placeholder string) string

	BuildSelectByFields(table string, criteriaCols []string, projectionCols []string) string
	BuildSelectIn(table string, criteriaCol string, projectionCols []string, numPlaceholders int) string
	BuildSearchSelect(projections []string, table string, alias string, joins []string, whereClause string) string
	BuildSearchSelectWindow(projections []string, table string, alias string, joins []string, whereClause string, orderByClause string, limit int, offset int) string
	BuildSearchCountSelect(table string, alias string, joins []string, whereClause string) string
	BuildIn(col string, placeholders []string) string
	BuildLike(col string, placeholder string, caseInsensitive bool) string
	CastDate(expr string) string
	CastTimestamp(expr string) string
	BuildYearMonthIntExpr(expr string) string
	BuildElapsedSecondsExpr(startExpr, endExpr string) string
	ExtractHourUTC(expr string) string
	ExtractDayOfWeekUTC(expr string) string
	BuildDateRangePredicate(col string, startExpr, endExpr string) string
	BuildOverlapRangePredicate(fromCol, toCol string, startExpr, endExpr string) string
	BuildCoalesceInPredicate(cols []string, placeholder string, caseInsensitive bool) string
	BuildNormalizedTextExpr(expr string) string
	FormatYearMonth(col string) string
	RoundExpr(expr string, scale int) string
	BuildAggregateExpr(agg string, expr string, scale int, alias string) string
	BuildCubeSelect(selectExprs []string, table string, baseWhere []string, groupExprs []string, orderExprs []string, limitExpr string) string
	BuildInlineIndex(indexName string, cols []string) (string, bool)
	BuildCreateIndex(table string, indexName string, cols []string, includeCols []string) string

	// Strictly additive / non-destructive delta DDL builders (no DROP TABLE / DROP COLUMN)
	BuildAddColumn(table string, col dmodelcore.Column, isFK bool) string
	BuildWidenColumn(table string, prev, curr ColumnSnapshot) []string
	BuildAddConstraint(table string, constraintDef string) string
	BuildDropIndex(table string, indexName string) string
	BuildDropAuditTrigger(schemaName string, tableName string) []string

	// ExecuteOperation runs a single, already-built SQLOperation against tx, a transaction
	// the CALLER opened and owns the lifecycle of (Begin/Commit/Rollback). It does not
	// begin, commit, or roll back anything itself. For an INSERT operation it also performs
	// the dialect-specific auto-generated primary key writeback onto op.Model - LastInsertId
	// for MySQL, RETURNING + Scan for Postgres - exactly as ExecutePlan's inline loop body
	// used to, factored out here so a caller persisting a multi-entity graph across several
	// build/execute steps (where each step's query depends on the previous step's
	// generated PK) can do so without each step opening and committing its own transaction.
	ExecuteOperation(ctx context.Context, tx *sql.Tx, op SQLOperation, registry *dmodelcore.Schema) error
	ExecutePlan(ctx context.Context, db *sql.DB, plan *ExecutionPlan, registry *dmodelcore.Schema) error

	GetInitCommands(ctx context.Context) []string
}

type SQLOperation struct {
	TableName string
	Query     string
	Args      []any
	IsJoin    bool
	Model     any
}

type ExecutionPlan struct {
	Operations []SQLOperation
}

type RepositoryEngine struct {
	dialect Dialect
}

func NewRepositoryEngine(d Dialect) *RepositoryEngine {
	return &RepositoryEngine{dialect: d}
}

var HYDRATION_GRAPH_DEPTH = 3

// TableReadGuard returns true if the caller is authorized to read records from table during hydration.
type TableReadGuard func(table *dmodelcore.Table) bool

// FetchOne hydrates relation-typed fields on an already-resolved entity to the given depth
// (capped at 3). It does not fetch the entity itself — callers resolve the root row via
// fetchByID/fetchByCriteria (which already enforce tenant/active boundaries) and pass it here.
func (e *RepositoryEngine) FetchOne(ctx context.Context, db *sql.DB, schema *dmodelcore.Schema, table *dmodelcore.Table, dest any, graphDepth int) error {
	return e.FetchOneWithGuard(ctx, db, schema, table, dest, graphDepth, nil)
}

// FetchOneWithGuard hydrates relation-typed fields on an already-resolved entity, skipping any
// relation whose target table fails allowRead (when allowRead is non-nil).
func (e *RepositoryEngine) FetchOneWithGuard(ctx context.Context, db *sql.DB, schema *dmodelcore.Schema, table *dmodelcore.Table, dest any, graphDepth int, allowRead TableReadGuard) error {
	if graphDepth > HYDRATION_GRAPH_DEPTH {
		graphDepth = HYDRATION_GRAPH_DEPTH
	}
	if graphDepth <= 0 || dest == nil {
		return nil
	}
	return hydrateRelations(ctx, db, schema, e, []any{dest}, table, graphDepth, seedRootVisited(table, dest), allowRead)
}

// HydrateEntities hydrates relation-typed fields across a collection of already-resolved entities
// to the given depth, batching queries with IN-predicates rather than executing sequential round-trips.
func (e *RepositoryEngine) HydrateEntities(ctx context.Context, db *sql.DB, schema *dmodelcore.Schema, table *dmodelcore.Table, entities []any, graphDepth int) error {
	return e.HydrateEntitiesWithGuard(ctx, db, schema, table, entities, graphDepth, nil)
}

// HydrateEntitiesWithGuard hydrates relation-typed fields across a collection of already-resolved
// entities, skipping any relation whose target table fails allowRead (when allowRead is non-nil).
func (e *RepositoryEngine) HydrateEntitiesWithGuard(ctx context.Context, db *sql.DB, schema *dmodelcore.Schema, table *dmodelcore.Table, entities []any, graphDepth int, allowRead TableReadGuard) error {
	if graphDepth > HYDRATION_GRAPH_DEPTH {
		graphDepth = HYDRATION_GRAPH_DEPTH
	}
	if graphDepth <= 0 || len(entities) == 0 {
		return nil
	}
	return hydrateRelations(ctx, db, schema, e, entities, table, graphDepth, seedRootVisited(table, entities...), allowRead)
}
