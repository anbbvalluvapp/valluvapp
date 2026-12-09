package persistence

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"valluvapp/core"
	"valluvapp/dmodelcore"
	"valluvapp/shared"
)

const (
	OLAP_SPOOL_SCHEMA       = "olap"
	OLAP_SCHEMA_SUFFIX      = "_o_"
	OLAP_HIGH_DATETIME      = "'9999-12-31 23:59:59'"
	OLAP_HIGH_DATE          = "'9999-12-31'"
	OLAP_DEFAULT_BATCH_SIZE = 500
	OLAP_MAX_SPOOL_ATTEMPTS = 5
)

// GenerateOLAPDDLResult holds the self-contained drop and create DDL statements
// for a domain module's OLAP schema (<schema>_o_), spool tables (olap.<schema>_<table>),
// and OLTP-to-spool E+T triggers, separated into Source (OLTP DB) and Dest (OLAP DB) sets.
type GenerateOLAPDDLResult struct {
	ModelName              string
	SchemaName             string
	OLAPSchemaName         string
	SpoolSchemaName        string
	DropStatements         []string
	CreateStatements       []string
	SourceDropStatements   []string
	SourceCreateStatements []string
	DestDropStatements     []string
	DestCreateStatements   []string
}

// IsOLAPEligibleSchema returns true for domain schemas (e.g., hcpayer, hcprovider, finrbank)
// and false for system/infrastructure schemas (core, agent, batch, olap, *_a_, *_o_).
func IsOLAPEligibleSchema(schemaName string) bool {
	s := strings.ToLower(strings.TrimSpace(schemaName))
	switch s {
	case "", "core", "agent", "batch", "olapagent", OLAP_SPOOL_SCHEMA:
		return false
	default:
		return !strings.HasSuffix(s, "_a_") && !strings.HasSuffix(s, OLAP_SCHEMA_SUFFIX)
	}
}

// IsPlatformOptInSchema returns true for platform schemas whose tables
// participate in OLAP only when explicitly annotated with HasOLAPSpec opt_in:"true".
func IsPlatformOptInSchema(schemaName string) bool {
	switch strings.ToLower(strings.TrimSpace(schemaName)) {
	case "core", "agent", "batch":
		return true
	default:
		return false
	}
}

// IsOLAPCandidateSchema returns true for vertical domain schemas and platform opt-in schemas.
func IsOLAPCandidateSchema(schemaName string) bool {
	return IsOLAPEligibleSchema(schemaName) || IsPlatformOptInSchema(schemaName)
}

// IsOLAPEligibleTable determines whether a specific table participates in OLAP.
func IsOLAPEligibleTable(schemaName string, table *dmodelcore.Table) bool {
	if table == nil || len(table.Columns) == 0 || table.FullTableName() == MANY_TO_MANY_FULLNAME {
		return false
	}
	if resolveOLAPTableKind(table) == shared.OLAPKindIgnore {
		return false
	}
	if IsPlatformOptInSchema(schemaName) {
		return table.OLAP != nil && table.OLAP.OptIn
	}
	return IsOLAPEligibleSchema(schemaName)
}

// SchemaHasOLAPTables returns true if schema is an OLAP candidate schema containing at least one OLAP-eligible table.
func SchemaHasOLAPTables(schema *dmodelcore.Schema) bool {
	if schema == nil || !IsOLAPCandidateSchema(schema.Name) {
		return false
	}
	for _, t := range schema.GetTables() {
		if t == nil || !strings.EqualFold(t.SchemaName, schema.Name) {
			continue
		}
		if IsOLAPEligibleTable(schema.Name, t) {
			return true
		}
	}
	return false
}

// GenerateOLAPDDL constructs the self-contained OLAP DDL using e.dialect for both OLTP and OLAP.
func (e *RepositoryEngine) GenerateOLAPDDL(ctx context.Context, schema *dmodelcore.Schema, drop bool) (*GenerateOLAPDDLResult, core.Err) {
	return e.GenerateOLAPDDLForTarget(ctx, schema, e.dialect, drop)
}

// GenerateOLAPDDLForTarget constructs Source (OLTP spool/trigger via e.dialect) and
// Dest (OLAP analytical tables/indexes via destDialect) DDL statements cleanly separated
// so OLTP and OLAP can reside either on the same database or on separate database instances.
func (e *RepositoryEngine) GenerateOLAPDDLForTarget(ctx context.Context, schema *dmodelcore.Schema, destDialect Dialect, drop bool) (*GenerateOLAPDDLResult, core.Err) {
	if schema == nil {
		return nil, core.AsErr(ErrSchemaNil, "Schema cannot be nil for GenerateOLAPDDL")
	}
	if destDialect == nil {
		destDialect = e.dialect
	}
	if !IsOLAPCandidateSchema(schema.Name) {
		return nil, nil
	}

	allTablesMap, domainTables, cerr := e.collectOLAPTables(ctx, schema)
	if cerr != nil {
		return nil, cerr
	}
	if len(domainTables) == 0 {
		return nil, nil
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

	specs := make([]*olapTableSpec, 0, len(domainTables))
	for _, tbl := range domainTables {
		if resolveOLAPTableKind(tbl) == shared.OLAPKindIgnore {
			continue
		}
		spec := e.buildOLAPTableSpec(tbl, allTablesMap)
		specs = append(specs, spec)
	}

	// 1. Optional Drops (OLTP triggers + spool tables; OLAP <schema>_o_ schema)
	if drop {
		for i := len(specs) - 1; i >= 0; i-- {
			res.SourceDropStatements = append(res.SourceDropStatements, e.buildOLAPTriggerDrops(specs[i])...)
		}
		for i := len(specs) - 1; i >= 0; i-- {
			qSpoolTbl := fmt.Sprintf("%s.%s", e.dialect.QuoteIdentifier(specs[i].SpoolSchemaName), e.dialect.QuoteIdentifier(specs[i].SpoolTableName))
			res.SourceDropStatements = append(res.SourceDropStatements, fmt.Sprintf("DROP TABLE IF EXISTS %s%s", qSpoolTbl, STATEMENT_TERMINATOR))
		}
		res.DestDropStatements = append(res.DestDropStatements, ensureStatementTerminator(destDialect.BuildSchemaDrop(olapSchema)))

		res.DropStatements = append(res.DropStatements, res.SourceDropStatements...)
		res.DropStatements = append(res.DropStatements, res.DestDropStatements...)
	}

	// 2. Schema Bootstraps
	srcBootstrap := ensureStatementTerminator(e.dialect.BuildSchemaBootstrap(OLAP_SPOOL_SCHEMA))
	dstBootstrap := ensureStatementTerminator(destDialect.BuildSchemaBootstrap(olapSchema))
	res.SourceCreateStatements = append(res.SourceCreateStatements, srcBootstrap)
	res.DestCreateStatements = append(res.DestCreateStatements, dstBootstrap)
	res.CreateStatements = append(res.CreateStatements, srcBootstrap+"\n"+dstBootstrap)

	// 3. Spool Tables on OLTP & Target Analytical Tables (<schema>_o_.<table> + indexes) on OLAP
	for _, spec := range specs {
		spoolDDL := e.buildOLAPSpoolTableDDL(spec)
		res.SourceCreateStatements = append(res.SourceCreateStatements, spoolDDL)
		res.CreateStatements = append(res.CreateStatements, spoolDDL)

		olapTableDDLs := e.buildOLAPAnalyticalTableDDL(spec, destDialect)
		res.DestCreateStatements = append(res.DestCreateStatements, olapTableDDLs...)
		res.CreateStatements = append(res.CreateStatements, olapTableDDLs...)
	}

	// 4. OLTP -> Spool E+T Triggers on <schema>.<table>
	for _, spec := range specs {
		trgDDLs := e.buildOLAPTriggersDDL(spec)
		res.SourceCreateStatements = append(res.SourceCreateStatements, trgDDLs...)
		res.CreateStatements = append(res.CreateStatements, trgDDLs...)
	}

	return res, nil
}

// GetOLAPTableColumnNames returns the lowercase set of materialized OLAP column names
// for a domain entity or table name within schema using the provided target dialect.
func GetOLAPTableColumnNames(dialect Dialect, schema *dmodelcore.Schema, entityOrTable string) (map[string]bool, bool) {
	if dialect == nil || schema == nil || strings.TrimSpace(entityOrTable) == "" {
		return nil, false
	}
	eng := NewRepositoryEngine(dialect)
	allTablesMap, domainTables, cerr := eng.collectOLAPTables(context.Background(), schema)
	if cerr != nil {
		return nil, false
	}
	target := strings.TrimSpace(entityOrTable)
	for _, tbl := range domainTables {
		if tbl == nil {
			continue
		}
		if strings.EqualFold(tbl.TypeName, target) || strings.EqualFold(tbl.TableName, target) {
			spec := eng.buildOLAPTableSpec(tbl, allTablesMap)
			cols := make(map[string]bool, len(spec.Columns)+2)
			cols[olapSKColumn.ColumnName] = true
			cols[olapSourceSpoolSKColumn.ColumnName] = true
			for _, c := range spec.Columns {
				cols[strings.ToLower(c.Col.ColumnName)] = true
			}
			return cols, true
		}
	}
	return nil, false
}

// SyncOLAPSpool drains all pending E+T rows across eligible tables of schema from oltpCtx (olap.<schema>_<table>)
// into olapCtx (<schema>_o_.<table>) in bounded batches until caught up or ctx is cancelled.
func (e *RepositoryEngine) SyncOLAPSpool(ctx context.Context, oltpCtx *DBContext, olapCtx *DBContext, schema *dmodelcore.Schema, batchSize int) (int, core.Err) {
	if batchSize <= 0 {
		batchSize = OLAP_DEFAULT_BATCH_SIZE
	}
	totalApplied := 0
	for {
		if ctx.Err() != nil {
			return totalApplied, core.AsErr(core.ErrSystem, ctx.Err())
		}
		n, hasMore, cerr := e.SyncOLAPSpoolPass(ctx, oltpCtx, olapCtx, schema, batchSize)
		totalApplied += n
		if cerr != nil {
			return totalApplied, cerr
		}
		if !hasMore || n == 0 {
			break
		}
	}
	return totalApplied, nil
}

// ErrOLAPNotProvisioned indicates that an OLAP spool table (olap.<schema>_<table>)
// or target analytical table (<schema>_o_.<table>) has not yet been created by generateddl -olap.
var ErrOLAPNotProvisioned = errors.New("olap spool or target table not yet provisioned")

// SyncOLAPSpoolPass processes at most one bounded batch per eligible table in schema from oltpCtx into olapCtx.
// Returns total rows applied during this pass and hasMore=true if any table still had a full batch remaining.
func (e *RepositoryEngine) SyncOLAPSpoolPass(ctx context.Context, oltpCtx *DBContext, olapCtx *DBContext, schema *dmodelcore.Schema, batchSize int) (int, bool, core.Err) {
	totalApplied, hasMore, _, _, cerr := e.SyncOLAPSpoolPassDetailed(ctx, oltpCtx, olapCtx, schema, batchSize)
	return totalApplied, hasMore, cerr
}

// SyncOLAPSpoolPassDetailed processes at most one bounded batch per eligible table in schema,
// skipping tables whose olap.* spool or <schema>_o_ target is not yet provisioned so live tables
// can continue draining and unprovisioned ones are retried once DDL is executed.
func (e *RepositoryEngine) SyncOLAPSpoolPassDetailed(ctx context.Context, oltpCtx *DBContext, olapCtx *DBContext, schema *dmodelcore.Schema, batchSize int) (totalApplied int, hasMore bool, provisionedTables int, missingTables int, cerr core.Err) {
	if schema == nil || !IsOLAPCandidateSchema(schema.Name) || oltpCtx == nil || olapCtx == nil {
		return 0, false, 0, 0, nil
	}
	if batchSize <= 0 {
		batchSize = OLAP_DEFAULT_BATCH_SIZE
	}
	allTablesMap, domainTables, err := e.collectOLAPTables(ctx, schema)
	if err != nil {
		return 0, false, 0, 0, err
	}

	for _, tbl := range domainTables {
		if ctx.Err() != nil {
			return totalApplied, hasMore, provisionedTables, missingTables, core.AsErr(core.ErrSystem, ctx.Err())
		}
		if resolveOLAPTableKind(tbl) == shared.OLAPKindIgnore {
			continue
		}
		spec := e.buildOLAPTableSpec(tbl, allTablesMap)
		n, more, batchErr := e.syncSingleTableSpoolBatch(ctx, oltpCtx, olapCtx, spec, batchSize)
		if batchErr != nil {
			if errors.Is(batchErr, ErrOLAPNotProvisioned) {
				missingTables++
				continue
			}
			return totalApplied, hasMore, provisionedTables, missingTables, core.AsErr(core.ErrSystem, batchErr)
		}
		provisionedTables++
		totalApplied += n
		if more {
			hasMore = true
		}
	}
	return totalApplied, hasMore, provisionedTables, missingTables, nil
}
