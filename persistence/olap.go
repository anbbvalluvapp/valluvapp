package persistence

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"time"
	"valluvapp/core"
	"valluvapp/dmodelcore"
	"valluvapp/dmodels/coremodel"
	"valluvapp/shared"

	"github.com/go-sql-driver/mysql"
	"github.com/jackc/pgx/v5/pgconn"
)

const (
	OLAP_SPOOL_SCHEMA       = "olap"
	OLAP_SCHEMA_SUFFIX      = "_o_"
	OLAP_HIGH_DATETIME      = "'9999-12-31 23:59:59'"
	OLAP_HIGH_DATE          = "'9999-12-31'"
	OLAP_DEFAULT_BATCH_SIZE = 500
	OLAP_MAX_SPOOL_ATTEMPTS = 5
	maxSQLIdentLen          = 60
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

type olapColumnExpr struct {
	Col        dmodelcore.Column
	InsertExpr string
	UpdateExpr string
	DeleteExpr string
}

type olapTableSpec struct {
	SchemaName      string
	OLAPSchemaName  string
	SpoolSchemaName string
	TableName       string
	SpoolTableName  string
	Kind            shared.OLAPKindType
	PeriodKind      string
	ScopeCols       []string
	Comment         string
	HasTenant       bool
	Columns         []olapColumnExpr
	JoinClauses     []string
}

var olapSKColumn = dmodelcore.Column{
	FieldName:  "OlapSk",
	ColumnName: "olap_sk",
	IsPK:       true,
	IsFK:       false,
	Nullable:   false,
	GoType:     reflect.TypeFor[uint64](),
	Comment:    "Surrogate primary key for this longitudinal OLAP version slice",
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
	if !IsOLAPEligibleSchema(schema.Name) {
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

func (e *RepositoryEngine) collectOLAPTables(ctx context.Context, schema *dmodelcore.Schema) (map[string]*dmodelcore.Table, []*dmodelcore.Table, core.Err) {
	allTablesMap := make(map[string]*dmodelcore.Table)

	registerIntoMap := func(t *dmodelcore.Table) {
		if t == nil {
			return
		}
		full := strings.ToLower(t.FullTableName())
		allTablesMap[full] = t
		typeKey := strings.ToLower(fmt.Sprintf("%s.%s", dmodelcore.ToSnakeCase(t.SchemaName), dmodelcore.ToSnakeCase(t.TypeName)))
		allTablesMap[typeKey] = t
	}

	if coreSchema, found, cerr := dmodelcore.GetDataModel(coremodel.MODULE_NAME); found && cerr == nil && coreSchema != nil {
		for _, t := range coreSchema.GetTables() {
			registerIntoMap(t)
		}
	}

	rawTables := schema.GetTables()
	for _, t := range rawTables {
		registerIntoMap(t)
	}

	candidates := make([]*dmodelcore.Table, 0, len(rawTables))
	for _, t := range rawTables {
		if t == nil || len(t.Columns) == 0 || t.FullTableName() == MANY_TO_MANY_FULLNAME {
			continue
		}
		if strings.EqualFold(t.SchemaName, schema.Name) {
			candidates = append(candidates, t)
		}
	}
	slices.SortFunc(candidates, func(a, b *dmodelcore.Table) int {
		return strings.Compare(a.TableName, b.TableName)
	})

	ordered := make([]*dmodelcore.Table, 0, len(candidates))
	visited := make(map[string]bool)
	visiting := make(map[string]bool)

	var visit func(t *dmodelcore.Table)
	visit = func(t *dmodelcore.Table) {
		if t == nil {
			return
		}
		key := strings.ToLower(t.FullTableName())
		if visited[key] || visiting[key] {
			return
		}
		visiting[key] = true
		for _, rel := range t.Relations {
			if rel.RelType == dmodelcore.BelongsTo && rel.ForeignKey != "" {
				targetKey := resolveTargetTableKey(t.SchemaName, rel)
				if targetTbl, ok := allTablesMap[targetKey]; ok && strings.EqualFold(targetTbl.SchemaName, schema.Name) {
					visit(targetTbl)
				}
			}
		}
		visiting[key] = false
		visited[key] = true
		ordered = append(ordered, t)
	}

	for _, c := range candidates {
		visit(c)
	}
	return allTablesMap, ordered, nil
}

func resolveTargetTableKey(defaultSchema string, rel dmodelcore.Relation) string {
	targetSchema := rel.TargetSchema
	if targetSchema == "" {
		targetSchema = defaultSchema
	}
	return strings.ToLower(fmt.Sprintf("%s.%s", dmodelcore.ToSnakeCase(targetSchema), dmodelcore.ToSnakeCase(rel.TargetTypeName)))
}

func resolveOLAPTableKind(table *dmodelcore.Table) shared.OLAPKindType {
	if table != nil && table.OLAP != nil && table.OLAP.Kind != "" {
		return table.OLAP.Kind
	}
	if table != nil && table.OLAP != nil && table.OLAP.MDMDomain != "" {
		return shared.OLAPKindDimension
	}
	for _, col := range table.Columns {
		if isMeasureColumn(col) {
			return shared.OLAPKindFact
		}
	}
	if len(table.Uniques) > 0 && len(table.DisplayFields) > 0 {
		return shared.OLAPKindDimension
	}
	return shared.OLAPKindFact
}

type olapJoinInfo struct {
	Alias       string
	Prefix      string
	Table       *dmodelcore.Table
	JoinSQL     string
	Depth       int
	IsSelfRef   bool
	ParentAlias string
}

func (e *RepositoryEngine) buildOLAPTableSpec(table *dmodelcore.Table, allTablesMap map[string]*dmodelcore.Table) *olapTableSpec {
	olapSchema := table.SchemaName + OLAP_SCHEMA_SUFFIX
	spoolTableName := clampSQLIdent(fmt.Sprintf("%s_%s", table.SchemaName, table.TableName), maxSQLIdentLen)
	kind := resolveOLAPTableKind(table)

	periodKind := "event"
	if table.OLAP != nil && strings.EqualFold(strings.TrimSpace(table.OLAP.PeriodKind), "range") {
		periodKind = "range"
	}

	spec := &olapTableSpec{
		SchemaName:      table.SchemaName,
		OLAPSchemaName:  olapSchema,
		SpoolSchemaName: OLAP_SPOOL_SCHEMA,
		TableName:       table.TableName,
		SpoolTableName:  spoolTableName,
		Kind:            kind,
		PeriodKind:      periodKind,
		Comment:         table.Comment,
		HasTenant:       table.IsTenanted(),
		Columns:         make([]olapColumnExpr, 0, len(table.Columns)+36),
		JoinClauses:     make([]string, 0, 8),
	}

	usedCols := make(map[string]bool)
	reserveCol := func(name string) {
		usedCols[strings.ToLower(name)] = true
	}

	for _, reserved := range []string{
		"olap_sk", "olap_source_spool_sk", "spool_attempts", "spool_last_error",
		"mdm_natural_key", "mdm_party_lineage_key", "mdm_party_key",
		"mdm_party_natural_id", "mdm_product_key", "mdm_rate_key", "mdm_currency", "mdm_payer_member_xref",
		"olap_event_date", "olap_year_month", "olap_subject_age_years",
		"olap_version", "olap_op", "olap_prev_sk", "olap_prev_status", "olap_status_changed",
		"olap_valid_from", "olap_valid_to", "olap_dwell_seconds", "olap_is_current", "olap_is_first",
		"olap_eff_from", "olap_eff_to",
	} {
		reserveCol(reserved)
	}
	for _, col := range table.Columns {
		reserveCol(col.ColumnName)
		if isMeasureColumn(col) {
			reserveCol(clampSQLIdent("olap_delta_"+col.ColumnName, maxSQLIdentLen))
		}
		if isDateDimensionColumn(col) {
			reserveCol(clampSQLIdent(col.ColumnName+"_year", maxSQLIdentLen))
			reserveCol(clampSQLIdent(col.ColumnName+"_ym", maxSQLIdentLen))
		}
	}

	// 1. Base OLTP Columns + Automatic Date-to-Dimension Decomposition (<date_col>_year, <date_col>_ym)
	var measureCols []dmodelcore.Column
	var dateDimCols []dmodelcore.Column
	hasActiveCol := false
	hasVersionCol := false
	hasSinceCol := false
	hasTillCol := false
	statusColName := resolveTableStatusColumn(table)

	for _, col := range table.Columns {
		cCopy := col
		cCopy.IsPK = false
		cCopy.IsFK = col.IsPK || col.IsFK
		qCol := e.dialect.QuoteIdentifier(col.ColumnName)
		rowExpr := "{ROW}." + qCol
		spec.Columns = append(spec.Columns, olapColumnExpr{
			Col:        cCopy,
			InsertExpr: rowExpr,
			UpdateExpr: rowExpr,
			DeleteExpr: rowExpr,
		})

		colLower := strings.ToLower(col.ColumnName)
		switch colLower {
		case "active":
			hasActiveCol = true
		case "version":
			hasVersionCol = true
		case "since":
			hasSinceCol = true
		case "till":
			hasTillCol = true
		}
		if isMeasureColumn(col) {
			measureCols = append(measureCols, col)
		}
		if isDateDimensionColumn(col) {
			dateDimCols = append(dateDimCols, col)
		}
	}

	// Expand Date Dimension columns into <col>_year and <col>_ym cohort dimensions
	for _, dCol := range dateDimCols {
		qCol := fmt.Sprintf("{ROW}.%s", e.dialect.QuoteIdentifier(dCol.ColumnName))
		yearColName := clampSQLIdent(dCol.ColumnName+"_year", maxSQLIdentLen)
		ymColName := clampSQLIdent(dCol.ColumnName+"_ym", maxSQLIdentLen)

		yearExpr := fmt.Sprintf("EXTRACT(YEAR FROM %s)", qCol)
		ymExpr := e.dialect.BuildYearMonthIntExpr(qCol)

		spec.Columns = append(spec.Columns,
			olapColumnExpr{
				Col: dmodelcore.Column{
					FieldName:  dCol.FieldName + "Year",
					ColumnName: yearColName,
					Nullable:   true,
					GoType:     reflect.TypeFor[int16](),
					Comment:    fmt.Sprintf("Calendar year dimension derived from %s", dCol.ColumnName),
				},
				InsertExpr: yearExpr,
				UpdateExpr: yearExpr,
				DeleteExpr: yearExpr,
			},
			olapColumnExpr{
				Col: dmodelcore.Column{
					FieldName:  dCol.FieldName + "Ym",
					ColumnName: ymColName,
					Nullable:   true,
					GoType:     reflect.TypeFor[int32](),
					Comment:    fmt.Sprintf("YYYYMM month-year dimension derived from %s", dCol.ColumnName),
				},
				InsertExpr: ymExpr,
				UpdateExpr: ymExpr,
				DeleteExpr: ymExpr,
			},
		)
	}

	// 2. Discover Transitive BelongsTo Joins (Domain + Core) and Generic Reverse M2M Party Joins
	joins := e.discoverOLAPJoins(table, allTablesMap)
	for _, j := range joins {
		spec.JoinClauses = append(spec.JoinClauses, j.JoinSQL)
	}

	// 3. Inline Referenced Core Attributes & Transitive Domain Ancestor Dimension Columns
	for _, j := range joins {
		inlined := e.buildInlinedColumnsForJoin(table, j, usedCols)
		spec.Columns = append(spec.Columns, inlined...)
	}

	// 4. Financial & Quantity Delta Measures (olap_delta_<col>)
	qActive := e.dialect.QuoteIdentifier("active")
	for _, mCol := range measureCols {
		deltaName := clampSQLIdent("olap_delta_"+mCol.ColumnName, maxSQLIdentLen)
		qCol := e.dialect.QuoteIdentifier(mCol.ColumnName)
		insExpr := fmt.Sprintf("COALESCE(NEW.%s, 0)", qCol)
		delExpr := fmt.Sprintf("-COALESCE(OLD.%s, 0)", qCol)
		var updExpr string
		if hasActiveCol {
			updExpr = fmt.Sprintf(
				"CASE WHEN NEW.%s = FALSE AND OLD.%s = TRUE THEN -COALESCE(OLD.%s, 0) WHEN NEW.%s = TRUE AND OLD.%s = FALSE THEN COALESCE(NEW.%s, 0) ELSE (COALESCE(NEW.%s, 0) - COALESCE(OLD.%s, 0)) END",
				qActive, qActive, qCol,
				qActive, qActive, qCol,
				qCol, qCol,
			)
		} else {
			updExpr = fmt.Sprintf("(COALESCE(NEW.%s, 0) - COALESCE(OLD.%s, 0))", qCol, qCol)
		}

		deltaCol := dmodelcore.Column{
			FieldName:  "OlapDelta" + mCol.FieldName,
			ColumnName: deltaName,
			Nullable:   true,
			GoType:     mCol.GoType,
			Comment:    "Longitudinal version delta for measure " + mCol.ColumnName,
		}
		spec.Columns = append(spec.Columns, olapColumnExpr{
			Col:        deltaCol,
			InsertExpr: insExpr,
			UpdateExpr: updExpr,
			DeleteExpr: delExpr,
		})
	}

	// 5. Standardized Cross-Domain MDM Keys (mdm_*) driven by HasOLAPSpec
	mdmCols := e.buildMDMColumnExprs(table, joins, allTablesMap)
	spec.Columns = append(spec.Columns, mdmCols...)

	// 6. Calendar & Demographic Cohort Keys (olap_event_date, olap_year_month, olap_subject_age_years)
	cohortCols, eventDateExpr := e.buildCohortColumnExprs(table, joins)
	spec.Columns = append(spec.Columns, cohortCols...)

	// 7. Longitudinal SCD Type-2 & State-Transition Velocity Columns
	scdCols := e.buildLongitudinalSCDColumnExprs(hasActiveCol, hasVersionCol, hasSinceCol, hasTillCol, statusColName, eventDateExpr)
	spec.Columns = append(spec.Columns, scdCols...)

	// 8. Canonical Scope Column Normalization (UPPER(NULLIF(TRIM(...), ''))) & Covering Index Metadata
	if table.OLAP != nil && len(table.OLAP.ScopeCols) > 0 {
		colIdx := make(map[string]int, len(spec.Columns))
		for i, c := range spec.Columns {
			colIdx[strings.ToLower(c.Col.ColumnName)] = i
		}
		seenScope := make(map[string]bool, len(table.OLAP.ScopeCols))
		for _, sc := range table.OLAP.ScopeCols {
			norm := strings.ToLower(strings.TrimSpace(sc))
			if norm == "" || seenScope[norm] {
				continue
			}
			idx, ok := colIdx[norm]
			if !ok {
				continue
			}
			seenScope[norm] = true
			spec.ScopeCols = append(spec.ScopeCols, spec.Columns[idx].Col.ColumnName)
			if baseType := core.UnwrapType(spec.Columns[idx].Col.GoType); baseType != nil && baseType.Kind() == reflect.String {
				spec.Columns[idx].InsertExpr = e.dialect.BuildNormalizedTextExpr(spec.Columns[idx].InsertExpr)
				spec.Columns[idx].UpdateExpr = e.dialect.BuildNormalizedTextExpr(spec.Columns[idx].UpdateExpr)
				spec.Columns[idx].DeleteExpr = e.dialect.BuildNormalizedTextExpr(spec.Columns[idx].DeleteExpr)
			}
		}
	}

	return spec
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

func (e *RepositoryEngine) discoverOLAPJoins(rootTable *dmodelcore.Table, allTablesMap map[string]*dmodelcore.Table) []olapJoinInfo {
	joins := make([]olapJoinInfo, 0, 8)
	joinedTargets := make(map[string]olapJoinInfo)
	usedPrefixes := make(map[string]bool)
	aliasCounter := 0

	nextAlias := func(hint string) string {
		aliasCounter++
		clean := strings.ReplaceAll(strings.ToLower(hint), "_", "")
		if len(clean) > 8 {
			clean = clean[:8]
		}
		return fmt.Sprintf("j%d_%s", aliasCounter, clean)
	}

	uniquePrefix := func(base string) string {
		p := dmodelcore.ToSnakeCase(base)
		if p == "" {
			p = "rel"
		}
		if !usedPrefixes[p] {
			usedPrefixes[p] = true
			return p
		}
		for i := 2; ; i++ {
			cand := fmt.Sprintf("%s_%d", p, i)
			if !usedPrefixes[cand] {
				usedPrefixes[cand] = true
				return cand
			}
		}
	}

	type queueItem struct {
		SourceTable *dmodelcore.Table
		SourceAlias string
		Depth       int
		ChainTypes  map[string]bool
	}

	rootKey := strings.ToLower(rootTable.FullTableName())
	queue := []queueItem{{
		SourceTable: rootTable,
		SourceAlias: "{ROW}",
		Depth:       0,
		ChainTypes:  map[string]bool{rootKey: true},
	}}

	for len(queue) > 0 {
		curr := queue[0]
		queue = queue[1:]
		if curr.Depth >= 4 {
			continue
		}

		for _, rel := range curr.SourceTable.Relations {
			if rel.RelType != dmodelcore.BelongsTo || rel.ForeignKey == "" {
				continue
			}
			targetKey := resolveTargetTableKey(curr.SourceTable.SchemaName, rel)
			targetTbl, ok := allTablesMap[targetKey]
			if !ok || targetTbl == nil {
				continue
			}
			targetFull := strings.ToLower(targetTbl.FullTableName())

			if targetFull == "core.tenant" && curr.Depth > 0 {
				continue
			}

			isSelfRef := strings.EqualFold(targetFull, strings.ToLower(curr.SourceTable.FullTableName()))
			if isSelfRef && curr.Depth > 0 {
				continue
			}
			if !isSelfRef && curr.ChainTypes[targetFull] {
				continue
			}

			if _, already := joinedTargets[targetFull]; already && (curr.Depth > 0 || targetFull == "core.tenant") {
				continue
			}

			alias := nextAlias(targetTbl.TableName)
			prefixBase := rel.FieldName
			if prefixBase == "" || strings.EqualFold(prefixBase, targetTbl.TypeName) {
				prefixBase = targetTbl.TableName
			}
			prefix := uniquePrefix(prefixBase)

			refCol := rel.References
			if refCol == "" {
				refCol = "id"
			}
			qTarget := fmt.Sprintf("%s.%s", e.dialect.QuoteIdentifier(targetTbl.SchemaName), e.dialect.QuoteIdentifier(targetTbl.TableName))
			joinSQL := fmt.Sprintf(
				"LEFT JOIN %s AS %s ON %s.%s = %s.%s",
				qTarget,
				e.dialect.QuoteIdentifier(alias),
				e.dialect.QuoteIdentifier(alias),
				e.dialect.QuoteIdentifier(refCol),
				quoteRowOrAlias(e.dialect, curr.SourceAlias),
				e.dialect.QuoteIdentifier(rel.ForeignKey),
			)

			jInfo := olapJoinInfo{
				Alias:       alias,
				Prefix:      prefix,
				Table:       targetTbl,
				JoinSQL:     joinSQL,
				Depth:       curr.Depth + 1,
				IsSelfRef:   isSelfRef,
				ParentAlias: curr.SourceAlias,
			}
			joins = append(joins, jInfo)
			if _, exists := joinedTargets[targetFull]; !exists {
				joinedTargets[targetFull] = jInfo
			}

			if !isSelfRef && targetTbl.SchemaName != "core" {
				nextChain := make(map[string]bool, len(curr.ChainTypes)+1)
				for k, v := range curr.ChainTypes {
					nextChain[k] = v
				}
				nextChain[targetFull] = true
				queue = append(queue, queueItem{
					SourceTable: targetTbl,
					SourceAlias: alias,
					Depth:       curr.Depth + 1,
					ChainTypes:  nextChain,
				})
			}
		}
	}

	// Generic Reverse Many-to-Many Party Resolution:
	// Inspect schema tables declaring mdm_domain="party" (or "sub_party") that own a ManyToMany
	// relation to rootTable or any joined BelongsTo ancestor of rootTable.
	schemaTables := collectUniqueSchemaTables(rootTable.SchemaName, allTablesMap)
	for _, partyTbl := range schemaTables {
		if partyTbl.OLAP == nil || (partyTbl.OLAP.MDMDomain != shared.OLAPMDMParty && partyTbl.OLAP.MDMDomain != shared.OLAPMDMSubParty) {
			continue
		}
		partyFull := strings.ToLower(partyTbl.FullTableName())
		if strings.EqualFold(partyFull, rootKey) {
			continue
		}
		if _, alreadyJoined := joinedTargets[partyFull]; alreadyJoined {
			continue
		}

		for _, rel := range partyTbl.Relations {
			if rel.RelType != dmodelcore.ManyToMany {
				continue
			}
			targetKey := resolveTargetTableKey(partyTbl.SchemaName, rel)
			targetTbl, ok := allTablesMap[targetKey]
			if !ok || targetTbl == nil {
				continue
			}
			targetFull := strings.ToLower(targetTbl.FullTableName())

			targetIDExpr := ""
			if strings.EqualFold(targetFull, rootKey) {
				targetIDExpr = fmt.Sprintf("{ROW}.%s", e.dialect.QuoteIdentifier("id"))
			} else if tJoin, hasTarget := joinedTargets[targetFull]; hasTarget {
				targetIDExpr = fmt.Sprintf("%s.%s", e.dialect.QuoteIdentifier(tJoin.Alias), e.dialect.QuoteIdentifier("id"))
			}
			if targetIDExpr == "" {
				continue
			}

			bridgeTableName := dmodelcore.ToSnakeCase(partyTbl.TypeName + rel.TargetTypeName)
			if rel.JoinTable != "" {
				bridgeTableName = dmodelcore.ToSnakeCase(rel.JoinTable)
			}
			bridgeKey := strings.ToLower(fmt.Sprintf("%s.%s", partyTbl.SchemaName, bridgeTableName))
			bridgeTbl := allTablesMap[bridgeKey]

			partyFK := dmodelcore.ToSnakeCase(partyTbl.TypeName + core.ID_ATTR_NAME)
			targetFK := dmodelcore.ToSnakeCase(rel.TargetTypeName + core.ID_ATTR_NAME)
			activeFilter := ""
			if bridgeTbl != nil {
				if _, hasActive := bridgeTbl.GetColumn("active", ""); hasActive {
					activeFilter = fmt.Sprintf(" AND b.%s = TRUE", e.dialect.QuoteIdentifier("active"))
				}
			}

			alias := nextAlias(partyTbl.TableName)
			prefix := uniquePrefix(partyTbl.TableName)
			qPartyTbl := fmt.Sprintf("%s.%s", e.dialect.QuoteIdentifier(partyTbl.SchemaName), e.dialect.QuoteIdentifier(partyTbl.TableName))
			qBridgeTbl := fmt.Sprintf("%s.%s", e.dialect.QuoteIdentifier(partyTbl.SchemaName), e.dialect.QuoteIdentifier(bridgeTableName))

			joinSQL := fmt.Sprintf(
				"LEFT JOIN %s AS %s ON %s.%s = (SELECT b.%s FROM %s AS b WHERE b.%s = %s%s ORDER BY b.%s ASC LIMIT 1)",
				qPartyTbl,
				e.dialect.QuoteIdentifier(alias),
				e.dialect.QuoteIdentifier(alias),
				e.dialect.QuoteIdentifier("id"),
				e.dialect.QuoteIdentifier(partyFK),
				qBridgeTbl,
				e.dialect.QuoteIdentifier(targetFK),
				targetIDExpr,
				activeFilter,
				e.dialect.QuoteIdentifier("id"),
			)

			jInfo := olapJoinInfo{
				Alias:       alias,
				Prefix:      prefix,
				Table:       partyTbl,
				JoinSQL:     joinSQL,
				Depth:       2,
				ParentAlias: "{ROW}",
			}
			joins = append(joins, jInfo)
			joinedTargets[partyFull] = jInfo
			break
		}
	}

	// Generic Polymorphic Primary Address Resolution (core.address via rel:"linked_to"):
	// For rootTable and any joined domain table (e.g. Subscriber, Dependent, Patient, Customer)
	// that links to core.Address, inline its current primary active address dimensions.
	if addrTbl, hasAddrTbl := allTablesMap["core.address"]; hasAddrTbl && addrTbl != nil {
		type addrSource struct {
			Table  *dmodelcore.Table
			Alias  string
			Prefix string
		}
		var addrSources []addrSource
		hasAddressRel := func(t *dmodelcore.Table) bool {
			if t == nil {
				return false
			}
			for _, rel := range t.Relations {
				if rel.RelType == dmodelcore.LinkedTo &&
					strings.EqualFold(rel.TargetSchema, "core") &&
					strings.EqualFold(rel.TargetTypeName, "Address") {
					return true
				}
			}
			return false
		}
		if hasAddressRel(rootTable) {
			addrSources = append(addrSources, addrSource{
				Table:  rootTable,
				Alias:  "{ROW}",
				Prefix: "address",
			})
		}
		for _, j := range joins {
			if j.Table != nil && !strings.EqualFold(j.Table.SchemaName, "core") && hasAddressRel(j.Table) {
				addrSources = append(addrSources, addrSource{
					Table:  j.Table,
					Alias:  j.Alias,
					Prefix: j.Prefix,
				})
			}
		}

		qAddrTbl := fmt.Sprintf("%s.%s", e.dialect.QuoteIdentifier("core"), e.dialect.QuoteIdentifier("address"))
		for _, src := range addrSources {
			_, _, qualTypeName := core.GetQualifiedName(src.Table.Type)
			if qualTypeName == "" {
				qualTypeName = src.Table.TypeName
			}
			escapedTypeName := strings.ReplaceAll(qualTypeName, "'", "''")
			srcIDExpr := fmt.Sprintf("%s.%s", quoteRowOrAlias(e.dialect, src.Alias), e.dialect.QuoteIdentifier("id"))
			alias := nextAlias("addr")
			joinSQL := fmt.Sprintf(
				"LEFT JOIN %s AS %s ON %s.%s = (SELECT a.%s FROM %s AS a WHERE a.%s = '%s' AND a.%s = %s AND a.%s = TRUE ORDER BY a.%s DESC, CASE WHEN UPPER(a.%s) = 'PRIMARY' THEN 0 ELSE 1 END, a.%s DESC LIMIT 1)",
				qAddrTbl,
				e.dialect.QuoteIdentifier(alias),
				e.dialect.QuoteIdentifier(alias),
				e.dialect.QuoteIdentifier("id"),
				e.dialect.QuoteIdentifier("id"),
				qAddrTbl,
				e.dialect.QuoteIdentifier("entity_type_name"),
				escapedTypeName,
				e.dialect.QuoteIdentifier("entity_id"),
				srcIDExpr,
				e.dialect.QuoteIdentifier("active"),
				e.dialect.QuoteIdentifier("is_primary"),
				e.dialect.QuoteIdentifier("address_type"),
				e.dialect.QuoteIdentifier("id"),
			)
			joins = append(joins, olapJoinInfo{
				Alias:       alias,
				Prefix:      src.Prefix,
				Table:       addrTbl,
				JoinSQL:     joinSQL,
				Depth:       2,
				ParentAlias: src.Alias,
			})
		}
	}

	return joins
}

func collectUniqueSchemaTables(schemaName string, allTablesMap map[string]*dmodelcore.Table) []*dmodelcore.Table {
	seen := make(map[string]bool)
	out := make([]*dmodelcore.Table, 0, len(allTablesMap))
	for _, t := range allTablesMap {
		if t == nil || !strings.EqualFold(t.SchemaName, schemaName) {
			continue
		}
		full := strings.ToLower(t.FullTableName())
		if !seen[full] {
			seen[full] = true
			out = append(out, t)
		}
	}
	slices.SortFunc(out, func(a, b *dmodelcore.Table) int {
		return strings.Compare(a.TableName, b.TableName)
	})
	return out
}

func (e *RepositoryEngine) buildInlinedColumnsForJoin(rootTable *dmodelcore.Table, j olapJoinInfo, usedCols map[string]bool) []olapColumnExpr {
	result := make([]olapColumnExpr, 0, 8)
	qAlias := e.dialect.QuoteIdentifier(j.Alias)

	addInlined := func(colName string, srcCol dmodelcore.Column, isFK bool, comment string) {
		colName = clampSQLIdent(colName, maxSQLIdentLen)
		lower := strings.ToLower(colName)
		if usedCols[lower] {
			colName = clampSQLIdent(j.Prefix+"_"+colName, maxSQLIdentLen)
			lower = strings.ToLower(colName)
			if usedCols[lower] {
				return
			}
		}
		usedCols[lower] = true

		c := srcCol
		c.ColumnName = colName
		c.IsPK = false
		c.IsFK = isFK
		c.Nullable = true
		c.Default = ""
		if comment != "" {
			c.Comment = comment
		}
		expr := fmt.Sprintf("%s.%s", qAlias, e.dialect.QuoteIdentifier(srcCol.ColumnName))
		result = append(result, olapColumnExpr{
			Col:        c,
			InsertExpr: expr,
			UpdateExpr: expr,
			DeleteExpr: expr,
		})
	}

	// Case A: Referenced core entity (core.tenant, core.product, core.rate, etc.)
	if strings.EqualFold(j.Table.SchemaName, "core") {
		if strings.EqualFold(j.Table.TableName, "tenant") {
			for _, col := range j.Table.Columns {
				if isCoreSystemSkipColumn(col) || isNonScalarColumn(col) {
					continue
				}
				addInlined("tenant_"+col.ColumnName, col, false, fmt.Sprintf("Inlined from core.tenant.%s", col.ColumnName))
			}
			return result
		}

		for _, col := range j.Table.Columns {
			if isCoreSystemSkipColumn(col) || col.OLAPRole == shared.OLAPColIgnore {
				continue
			}
			if strings.EqualFold(j.Table.TableName, "address") && col.OLAPRole != shared.OLAPColDimension {
				continue
			}
			inlinedName := composePrefixedColName(j.Prefix, col.ColumnName)
			addInlined(inlinedName, col, col.IsFK, fmt.Sprintf("Inlined from core.%s.%s", j.Table.TableName, col.ColumnName))
		}
		return result
	}

	// Case B: Domain ancestor table
	if j.Depth >= 2 {
		if idCol, ok := j.Table.GetColumn("id", ""); ok {
			addInlined(j.Prefix+"_id", idCol, true, fmt.Sprintf("Transitive ancestor FK to %s.%s.id", j.Table.SchemaName, j.Table.TableName))
		}
	}

	uniqueCols := collectTableUniqueColumnNames(j.Table)
	displayCols := collectTableDisplayColumnNames(j.Table)
	mdmKeyCols := collectTableMDMKeyColumnNames(j.Table)

	for _, col := range j.Table.Columns {
		if isDomainAncestorSkipColumn(col) {
			continue
		}
		colLower := strings.ToLower(col.ColumnName)
		if uniqueCols[colLower] || displayCols[colLower] || mdmKeyCols[colLower] || isDimensionalAncestorColumn(col) {
			inlinedName := composePrefixedColName(j.Prefix, col.ColumnName)
			if !strings.HasPrefix(strings.ToLower(inlinedName), strings.ToLower(j.Prefix)+"_") {
				inlinedName = j.Prefix + "_" + col.ColumnName
			}
			addInlined(inlinedName, col, col.IsFK, fmt.Sprintf("Denormalized dimension from %s.%s.%s", j.Table.SchemaName, j.Table.TableName, col.ColumnName))
		}
	}

	return result
}

func (e *RepositoryEngine) buildMDMColumnExprs(table *dmodelcore.Table, joins []olapJoinInfo, allTablesMap map[string]*dmodelcore.Table) []olapColumnExpr {
	strType := reflect.TypeFor[string]()

	// 1. mdm_natural_key
	naturalExpr := e.buildNaturalKeyExpr(table, "{ROW}", joins)

	// 2. Party MDM keys (mdm_party_lineage_key, mdm_party_key, mdm_party_natural_id) driven by HasOLAPSpec
	lineageExpr, partyKeyExpr, partyNatIDExpr := e.buildPartyMDMExprs(table, joins)

	// 3. Product, Rate, Currency, and Cross-Domain Xref MDM keys driven by HasOLAPSpec
	productKeyExpr := e.buildDomainMDMKeyExpr(table, joins, shared.OLAPMDMProduct)
	rateKeyExpr := e.buildDomainMDMKeyExpr(table, joins, shared.OLAPMDMRate)
	currencyExpr := e.buildCurrencyMDMExpr(table, joins)
	payerXrefExpr := e.buildMDMXrefExpr(table, joins, allTablesMap, "payer_member")

	makeMDM := func(fieldName, colName string, size int, expr, comment string) olapColumnExpr {
		return olapColumnExpr{
			Col: dmodelcore.Column{
				FieldName:  fieldName,
				ColumnName: colName,
				Size:       size,
				Nullable:   true,
				GoType:     strType,
				Comment:    comment,
			},
			InsertExpr: expr,
			UpdateExpr: expr,
			DeleteExpr: expr,
		}
	}

	return []olapColumnExpr{
		makeMDM("MdmNaturalKey", "mdm_natural_key", 128, naturalExpr, "MDM canonical natural key for this entity record"),
		makeMDM("MdmPartyLineageKey", "mdm_party_lineage_key", 64, lineageExpr, "Immutable intra-domain party lineage key (<party_type>:<party_id>) surviving name/attribute edits"),
		makeMDM("MdmPartyKey", "mdm_party_key", 128, partyKeyExpr, "Cross-domain golden MDM party key derived from HasOLAPSpec mdm_keys"),
		makeMDM("MdmPartyNaturalId", "mdm_party_natural_id", 64, partyNatIDExpr, "Root party domain natural identifier"),
		makeMDM("MdmProductKey", "mdm_product_key", 128, productKeyExpr, "MDM canonical product key derived from HasOLAPSpec mdm_domain=product"),
		makeMDM("MdmRateKey", "mdm_rate_key", 128, rateKeyExpr, "MDM canonical rate key derived from HasOLAPSpec mdm_domain=rate"),
		makeMDM("MdmCurrency", "mdm_currency", 16, currencyExpr, "MDM ISO currency code for financial aggregation"),
		makeMDM("MdmPayerMemberXref", "mdm_payer_member_xref", 64, payerXrefExpr, "Cross-domain MDM correlation key resolved from HasOLAPSpec mdm_xref=payer_member"),
	}
}

func (e *RepositoryEngine) buildNaturalKeyExpr(table *dmodelcore.Table, rowAlias string, joins []olapJoinInfo) string {
	qRow := quoteRowOrAlias(e.dialect, rowAlias)
	uniqCols := getPrimaryUniqueBusinessColumns(table)
	if len(uniqCols) == 1 {
		return e.castToTextExpr(fmt.Sprintf("%s.%s", qRow, e.dialect.QuoteIdentifier(uniqCols[0])))
	}
	if len(uniqCols) > 1 {
		parts := make([]string, 0, len(uniqCols)*2-1)
		for i, c := range uniqCols {
			if i > 0 {
				parts = append(parts, "':'")
			}
			parts = append(parts, fmt.Sprintf("COALESCE(%s, '')", e.castToTextExpr(fmt.Sprintf("%s.%s", qRow, e.dialect.QuoteIdentifier(c)))))
		}
		return fmt.Sprintf("CONCAT(%s)", strings.Join(parts, ", "))
	}

	idText := e.castToTextExpr(fmt.Sprintf("%s.%s", qRow, e.dialect.QuoteIdentifier("id")))
	for _, j := range joins {
		if j.Depth == 1 && !strings.EqualFold(j.Table.SchemaName, "core") {
			pUniq := getPrimaryUniqueBusinessColumns(j.Table)
			if len(pUniq) > 0 {
				pExpr := e.castToTextExpr(fmt.Sprintf("%s.%s", e.dialect.QuoteIdentifier(j.Alias), e.dialect.QuoteIdentifier(pUniq[0])))
				return fmt.Sprintf("CONCAT(COALESCE(%s, '%s'), '#', %s)", pExpr, table.TableName, idText)
			}
		}
	}
	return fmt.Sprintf("CONCAT('%s#', %s)", table.TableName, idText)
}

func (e *RepositoryEngine) buildPartyMDMExprs(table *dmodelcore.Table, joins []olapJoinInfo) (lineageExpr, partyKeyExpr, partyNatIDExpr string) {
	partyTbl, partyAlias := resolveRootPartySource(table, joins)
	if partyTbl == nil {
		return "NULL", "NULL", "NULL"
	}

	qParty := quoteRowOrAlias(e.dialect, partyAlias)
	qID := fmt.Sprintf("%s.%s", qParty, e.dialect.QuoteIdentifier("id"))
	idText := e.castToTextExpr(qID)

	// Tenant-scoped tables already carry tenant_id/tenant_mnemonic and tenant-prefixed indexes;
	// omit the tenant prefix on mdm_party_lineage_key to avoid repeating it on every row/index.
	if table.IsTenanted() {
		lineageExpr = fmt.Sprintf(
			"CASE WHEN %s IS NOT NULL THEN CONCAT('%s:', %s) ELSE NULL END",
			qID, partyTbl.TableName, idText,
		)
	} else {
		lineageExpr = fmt.Sprintf(
			"CASE WHEN %s IS NOT NULL THEN CONCAT('%s:%s:', %s) ELSE NULL END",
			qID, table.SchemaName, partyTbl.TableName, idText,
		)
	}

	partyNatIDExpr = "NULL"
	uniqCols := getPrimaryUniqueBusinessColumns(partyTbl)
	if len(uniqCols) > 0 {
		partyNatIDExpr = e.castToTextExpr(fmt.Sprintf("%s.%s", qParty, e.dialect.QuoteIdentifier(uniqCols[0])))
	}

	fallbackExpr := fmt.Sprintf("CONCAT('%s:', COALESCE(%s, %s))", strings.ToUpper(partyTbl.TableName), partyNatIDExpr, idText)
	if partyNatIDExpr == "NULL" {
		fallbackExpr = fmt.Sprintf("CONCAT('%s:', %s)", strings.ToUpper(partyTbl.TableName), idText)
	}

	var cases []string
	if partyTbl.OLAP != nil {
		for _, grp := range partyTbl.OLAP.MDMKeys {
			if len(grp) == 2 {
				col1, ok1 := resolveColumnByFieldOrName(partyTbl, grp[0])
				col2, ok2 := resolveColumnByFieldOrName(partyTbl, grp[1])
				if ok1 && ok2 {
					qC1 := fmt.Sprintf("%s.%s", qParty, e.dialect.QuoteIdentifier(col1.ColumnName))
					qC2 := fmt.Sprintf("%s.%s", qParty, e.dialect.QuoteIdentifier(col2.ColumnName))
					cases = append(cases, fmt.Sprintf(
						"WHEN %s IS NOT NULL AND TRIM(%s) <> '' THEN CONCAT(UPPER(TRIM(COALESCE(%s, 'ID'))), ':', UPPER(TRIM(%s)))",
						qC2, qC2, qC1, qC2,
					))
				}
			} else if len(grp) == 1 {
				col1, ok1 := resolveColumnByFieldOrName(partyTbl, grp[0])
				if ok1 {
					qC1 := fmt.Sprintf("%s.%s", qParty, e.dialect.QuoteIdentifier(col1.ColumnName))
					tagPrefix := strings.ToUpper(col1.ColumnName)
					cases = append(cases, fmt.Sprintf(
						"WHEN %s IS NOT NULL AND TRIM(%s) <> '' THEN CONCAT('%s:', UPPER(TRIM(%s)))",
						qC1, qC1, tagPrefix, qC1,
					))
				}
			}
		}
	}

	if len(cases) > 0 {
		partyKeyExpr = fmt.Sprintf("CASE WHEN %s IS NULL THEN NULL %s ELSE %s END", qID, strings.Join(cases, " "), fallbackExpr)
	} else {
		partyKeyExpr = fmt.Sprintf("CASE WHEN %s IS NULL THEN NULL ELSE %s END", qID, fallbackExpr)
	}

	return lineageExpr, partyKeyExpr, partyNatIDExpr
}

func resolveRootPartySource(table *dmodelcore.Table, joins []olapJoinInfo) (*dmodelcore.Table, string) {
	partyPriority := func(t *dmodelcore.Table) int {
		if t == nil || t.OLAP == nil {
			return 999
		}
		switch t.OLAP.MDMDomain {
		case shared.OLAPMDMParty:
			return 1
		case shared.OLAPMDMSubParty:
			return 2
		default:
			return 999
		}
	}

	if partyPriority(table) == 1 {
		return table, "{ROW}"
	}

	bestPri := 999
	var bestTbl *dmodelcore.Table
	bestAlias := ""

	for _, j := range joins {
		pri := partyPriority(j.Table)
		if pri < bestPri {
			bestPri = pri
			bestTbl = j.Table
			bestAlias = j.Alias
		}
	}

	if bestTbl != nil && bestPri == 1 {
		return bestTbl, bestAlias
	}
	if pri := partyPriority(table); pri < bestPri {
		return table, "{ROW}"
	}
	return bestTbl, bestAlias
}

func (e *RepositoryEngine) buildDomainMDMKeyExpr(table *dmodelcore.Table, joins []olapJoinInfo, domain shared.OLAPMDMDomainType) string {
	var coreCandidates []string
	var domainCandidates []string

	extractKeyExpr := func(t *dmodelcore.Table, alias string) string {
		if t == nil || t.OLAP == nil || t.OLAP.MDMDomain != domain {
			return ""
		}
		qAlias := quoteRowOrAlias(e.dialect, alias)
		for _, grp := range t.OLAP.MDMKeys {
			if len(grp) > 0 {
				if col, ok := resolveColumnByFieldOrName(t, grp[0]); ok {
					return fmt.Sprintf("%s.%s", qAlias, e.dialect.QuoteIdentifier(col.ColumnName))
				}
			}
		}
		uniq := getPrimaryUniqueBusinessColumns(t)
		if len(uniq) > 0 {
			return fmt.Sprintf("%s.%s", qAlias, e.dialect.QuoteIdentifier(uniq[0]))
		}
		return ""
	}

	if expr := extractKeyExpr(table, "{ROW}"); expr != "" {
		if strings.EqualFold(table.SchemaName, "core") {
			coreCandidates = append(coreCandidates, expr)
		} else {
			domainCandidates = append(domainCandidates, expr)
		}
	}

	for _, j := range joins {
		if expr := extractKeyExpr(j.Table, j.Alias); expr != "" {
			if strings.EqualFold(j.Table.SchemaName, "core") {
				coreCandidates = append(coreCandidates, expr)
			} else {
				domainCandidates = append(domainCandidates, expr)
			}
		}
	}

	candidates := append(coreCandidates, domainCandidates...)
	if len(candidates) == 0 {
		return "NULL"
	}
	if len(candidates) == 1 {
		return candidates[0]
	}
	return fmt.Sprintf("COALESCE(%s)", strings.Join(candidates, ", "))
}

func (e *RepositoryEngine) buildCurrencyMDMExpr(table *dmodelcore.Table, joins []olapJoinInfo) string {
	var candidates []string
	if col, ok := table.GetColumn("currency", "currency"); ok || func() bool { col, ok = table.GetColumn("", "currency"); return ok }() {
		candidates = append(candidates, fmt.Sprintf("{ROW}.%s", e.dialect.QuoteIdentifier(col.ColumnName)))
	}
	for _, j := range joins {
		if col, ok := j.Table.GetColumn("", "currency"); ok {
			candidates = append(candidates, fmt.Sprintf("%s.%s", e.dialect.QuoteIdentifier(j.Alias), e.dialect.QuoteIdentifier(col.ColumnName)))
		}
	}
	if len(candidates) == 0 {
		return "NULL"
	}
	if len(candidates) == 1 {
		return candidates[0]
	}
	return fmt.Sprintf("COALESCE(%s)", strings.Join(candidates, ", "))
}

func (e *RepositoryEngine) buildMDMXrefExpr(table *dmodelcore.Table, joins []olapJoinInfo, allTablesMap map[string]*dmodelcore.Table, xrefKey string) string {
	resolveDirectXref := func(t *dmodelcore.Table, alias string) string {
		if t == nil || t.OLAP == nil || len(t.OLAP.MDMXrefs) == 0 {
			return ""
		}
		fieldRef, ok := t.OLAP.MDMXrefs[xrefKey]
		if !ok || fieldRef == "" {
			return ""
		}
		if col, found := resolveColumnByFieldOrName(t, fieldRef); found {
			return fmt.Sprintf("%s.%s", quoteRowOrAlias(e.dialect, alias), e.dialect.QuoteIdentifier(col.ColumnName))
		}
		return ""
	}

	// 1. Check root table or joined BelongsTo ancestors first
	if expr := resolveDirectXref(table, "{ROW}"); expr != "" {
		return expr
	}
	for _, j := range joins {
		if expr := resolveDirectXref(j.Table, j.Alias); expr != "" {
			return expr
		}
	}

	// 2. Check if another table in the same schema declares this mdm_xref and links to the same root Party
	partyTbl, partyAlias := resolveRootPartySource(table, joins)
	if partyTbl == nil {
		return "NULL"
	}

	partyIDExpr := fmt.Sprintf("%s.%s", quoteRowOrAlias(e.dialect, partyAlias), e.dialect.QuoteIdentifier("id"))
	// Prefer the local FK column on rootTable if rootTable directly belongs to partyTbl
	for _, rel := range table.Relations {
		if rel.RelType == dmodelcore.BelongsTo && strings.EqualFold(rel.TargetTypeName, partyTbl.TypeName) && rel.ForeignKey != "" {
			partyIDExpr = fmt.Sprintf("{ROW}.%s", e.dialect.QuoteIdentifier(rel.ForeignKey))
			break
		}
	}

	for _, candidateTbl := range collectUniqueSchemaTables(table.SchemaName, allTablesMap) {
		if candidateTbl.OLAP == nil || len(candidateTbl.OLAP.MDMXrefs) == 0 {
			continue
		}
		fieldRef, ok := candidateTbl.OLAP.MDMXrefs[xrefKey]
		if !ok || fieldRef == "" {
			continue
		}
		xrefCol, found := resolveColumnByFieldOrName(candidateTbl, fieldRef)
		if !found {
			continue
		}
		// Find BelongsTo relation on candidateTbl pointing to partyTbl
		for _, rel := range candidateTbl.Relations {
			if rel.RelType == dmodelcore.BelongsTo && strings.EqualFold(rel.TargetTypeName, partyTbl.TypeName) && rel.ForeignKey != "" {
				qCandTbl := fmt.Sprintf("%s.%s", e.dialect.QuoteIdentifier(candidateTbl.SchemaName), e.dialect.QuoteIdentifier(candidateTbl.TableName))
				activeFilter := ""
				if _, hasActive := candidateTbl.GetColumn("active", "active"); hasActive || func() bool { _, ok := candidateTbl.GetColumn("", "active"); return ok }() {
					activeFilter = fmt.Sprintf(" AND x.%s = TRUE", e.dialect.QuoteIdentifier("active"))
				}
				return fmt.Sprintf(
					"(SELECT x.%s FROM %s AS x WHERE x.%s = %s%s ORDER BY x.%s DESC LIMIT 1)",
					e.dialect.QuoteIdentifier(xrefCol.ColumnName),
					qCandTbl,
					e.dialect.QuoteIdentifier(rel.ForeignKey),
					partyIDExpr,
					activeFilter,
					e.dialect.QuoteIdentifier("id"),
				)
			}
		}
	}

	return "NULL"
}

func (e *RepositoryEngine) buildCohortColumnExprs(table *dmodelcore.Table, joins []olapJoinInfo) ([]olapColumnExpr, string) {
	qEventCol := e.resolveEventTimestampExpr(table, joins)
	eventDateExpr := e.dialect.CastDate(qEventCol)
	yearMonthExpr := e.dialect.BuildYearMonthIntExpr(qEventCol)

	ageBaseExpr := e.resolveAgeBaseExpr(table, joins)
	ageExpr := "NULL"
	if ageBaseExpr != "" {
		ageExpr = fmt.Sprintf(
			"CASE WHEN %s IS NOT NULL AND %s IS NOT NULL THEN (EXTRACT(YEAR FROM %s) - EXTRACT(YEAR FROM %s)) ELSE NULL END",
			ageBaseExpr, qEventCol, qEventCol, ageBaseExpr,
		)
	}

	return []olapColumnExpr{
		{
			Col: dmodelcore.Column{
				FieldName:   "OlapEventDate",
				ColumnName:  "olap_event_date",
				Temporality: dmodelcore.Date,
				Nullable:    true,
				GoType:      reflect.TypeFor[time.Time](),
				Comment:     "Primary business event date for longitudinal cohorting",
			},
			InsertExpr: eventDateExpr,
			UpdateExpr: eventDateExpr,
			DeleteExpr: eventDateExpr,
		},
		{
			Col: dmodelcore.Column{
				FieldName:  "OlapYearMonth",
				ColumnName: "olap_year_month",
				Nullable:   true,
				GoType:     reflect.TypeFor[int32](),
				Comment:    "YYYYMM integer calendar partition key derived from olap_event_date",
			},
			InsertExpr: yearMonthExpr,
			UpdateExpr: yearMonthExpr,
			DeleteExpr: yearMonthExpr,
		},
		{
			Col: dmodelcore.Column{
				FieldName:  "OlapSubjectAgeYears",
				ColumnName: "olap_subject_age_years",
				Nullable:   true,
				GoType:     reflect.TypeFor[int16](),
				Comment:    "Subject age in years at olap_event_date when party age_base is available",
			},
			InsertExpr: ageExpr,
			UpdateExpr: ageExpr,
			DeleteExpr: ageExpr,
		},
	}, eventDateExpr
}

func (e *RepositoryEngine) resolveEventTimestampExpr(table *dmodelcore.Table, joins []olapJoinInfo) string {
	// 1. Explicit HasOLAPSpec event_date on table
	if table.OLAP != nil && table.OLAP.EventDate != "" {
		if col, ok := resolveColumnByFieldOrName(table, table.OLAP.EventDate); ok {
			expr := fmt.Sprintf("{ROW}.%s", e.dialect.QuoteIdentifier(col.ColumnName))
			if col.Nullable {
				if _, hasCreated := table.GetColumn("", "created_at"); hasCreated {
					expr = fmt.Sprintf("COALESCE(%s, {ROW}.%s)", expr, e.dialect.QuoteIdentifier("created_at"))
				}
			}
			return expr
		}
	}

	// 2. Inherit event_date from depth-1 parent Fact/Dimension if child line item has no explicit event_date
	for _, j := range joins {
		if j.Depth == 1 && j.Table.OLAP != nil && j.Table.OLAP.EventDate != "" {
			if col, ok := resolveColumnByFieldOrName(j.Table, j.Table.OLAP.EventDate); ok {
				pExpr := fmt.Sprintf("%s.%s", e.dialect.QuoteIdentifier(j.Alias), e.dialect.QuoteIdentifier(col.ColumnName))
				if _, hasCreated := table.GetColumn("", "created_at"); hasCreated {
					return fmt.Sprintf("COALESCE(%s, {ROW}.%s)", pExpr, e.dialect.QuoteIdentifier("created_at"))
				}
				return pExpr
			}
		}
	}

	// 3. Fallback to Effective.since or Creatable.created_at
	if _, hasSince := table.GetColumn("", "since"); hasSince {
		return fmt.Sprintf("{ROW}.%s", e.dialect.QuoteIdentifier("since"))
	}
	return fmt.Sprintf("{ROW}.%s", e.dialect.QuoteIdentifier("created_at"))
}

func (e *RepositoryEngine) resolveAgeBaseExpr(table *dmodelcore.Table, joins []olapJoinInfo) string {
	findOnTable := func(t *dmodelcore.Table, alias string) string {
		if t == nil {
			return ""
		}
		if t.OLAP != nil && t.OLAP.AgeBase != "" {
			if col, ok := resolveColumnByFieldOrName(t, t.OLAP.AgeBase); ok {
				return fmt.Sprintf("%s.%s", quoteRowOrAlias(e.dialect, alias), e.dialect.QuoteIdentifier(col.ColumnName))
			}
		}
		for _, col := range t.Columns {
			if col.OLAPRole == shared.OLAPColAgeBase {
				return fmt.Sprintf("%s.%s", quoteRowOrAlias(e.dialect, alias), e.dialect.QuoteIdentifier(col.ColumnName))
			}
		}
		return ""
	}

	if expr := findOnTable(table, "{ROW}"); expr != "" {
		return expr
	}
	for _, j := range joins {
		if expr := findOnTable(j.Table, j.Alias); expr != "" {
			return expr
		}
	}
	return ""
}

func resolveTableStatusColumn(table *dmodelcore.Table) string {
	if table == nil {
		return ""
	}
	if table.OLAP != nil && table.OLAP.StatusField != "" {
		if col, ok := resolveColumnByFieldOrName(table, table.OLAP.StatusField); ok {
			return col.ColumnName
		}
	}
	for _, col := range table.Columns {
		if col.OLAPRole == shared.OLAPColStatus {
			return col.ColumnName
		}
	}
	return ""
}

func (e *RepositoryEngine) buildLongitudinalSCDColumnExprs(
	hasActiveCol, hasVersionCol, hasSinceCol, hasTillCol bool,
	statusColName, eventDateExpr string,
) []olapColumnExpr {
	versionInsExpr := "1"
	versionUpdExpr := "1"
	versionDelExpr := "1"
	if hasVersionCol {
		qVer := e.dialect.QuoteIdentifier("version")
		versionInsExpr = fmt.Sprintf("COALESCE(NEW.%s, 1)", qVer)
		versionUpdExpr = fmt.Sprintf("COALESCE(NEW.%s, 1)", qVer)
		versionDelExpr = fmt.Sprintf("COALESCE(OLD.%s, 1)", qVer)
	}

	opUpdExpr := "'U'"
	if hasActiveCol {
		qAct := e.dialect.QuoteIdentifier("active")
		opUpdExpr = fmt.Sprintf(
			"CASE WHEN NEW.%s = FALSE AND OLD.%s = TRUE THEN 'S' WHEN NEW.%s = TRUE AND OLD.%s = FALSE THEN 'R' ELSE 'U' END",
			qAct, qAct, qAct, qAct,
		)
	}

	prevStatusUpdExpr := "NULL"
	prevStatusDelExpr := "NULL"
	statusChangedUpdExpr := "FALSE"
	if statusColName != "" {
		qSt := e.dialect.QuoteIdentifier(statusColName)
		prevStatusUpdExpr = fmt.Sprintf("OLD.%s", qSt)
		prevStatusDelExpr = fmt.Sprintf("OLD.%s", qSt)
		statusChangedUpdExpr = fmt.Sprintf(
			"CASE WHEN COALESCE(NEW.%s, '') <> COALESCE(OLD.%s, '') THEN TRUE ELSE FALSE END",
			qSt, qSt,
		)
	}

	effFromExpr := eventDateExpr
	if hasSinceCol {
		effFromExpr = e.dialect.CastDate(fmt.Sprintf("{ROW}.%s", e.dialect.QuoteIdentifier("since")))
	}
	effToExpr := e.dialect.CastDate(OLAP_HIGH_DATE)
	if hasTillCol {
		effToExpr = fmt.Sprintf("COALESCE(%s, %s)", e.dialect.CastDate(fmt.Sprintf("{ROW}.%s", e.dialect.QuoteIdentifier("till"))), e.dialect.CastDate(OLAP_HIGH_DATE))
	}

	highValidToExpr := e.dialect.CastTimestamp(OLAP_HIGH_DATETIME)

	return []olapColumnExpr{
		{
			Col: dmodelcore.Column{
				FieldName:  "OlapVersion",
				ColumnName: "olap_version",
				Nullable:   false,
				Default:    "1",
				GoType:     reflect.TypeFor[int32](),
				Comment:    "Monotonic version counter for this entity in OLAP",
			},
			InsertExpr: versionInsExpr,
			UpdateExpr: versionUpdExpr,
			DeleteExpr: versionDelExpr,
		},
		{
			Col: dmodelcore.Column{
				FieldName:  "OlapOp",
				ColumnName: "olap_op",
				Size:       1,
				Nullable:   false,
				GoType:     reflect.TypeFor[string](),
				Comment:    "Lifecycle operation: I=Insert, U=Update, S=SoftDelete, R=Reactivate, D=HardDelete",
			},
			InsertExpr: "'I'",
			UpdateExpr: opUpdExpr,
			DeleteExpr: "'D'",
		},
		{
			Col: dmodelcore.Column{
				FieldName:  "OlapPrevSk",
				ColumnName: "olap_prev_sk",
				Nullable:   true,
				GoType:     reflect.TypeFor[uint64](),
				Comment:    "Pointer to the immediately preceding olap_sk version slice of this entity",
			},
			InsertExpr: "NULL",
			UpdateExpr: "NULL",
			DeleteExpr: "NULL",
		},
		{
			Col: dmodelcore.Column{
				FieldName:  "OlapPrevStatus",
				ColumnName: "olap_prev_status",
				Size:       64,
				Nullable:   true,
				GoType:     reflect.TypeFor[string](),
				Comment:    "Status value prior to this version transition",
			},
			InsertExpr: "NULL",
			UpdateExpr: prevStatusUpdExpr,
			DeleteExpr: prevStatusDelExpr,
		},
		{
			Col: dmodelcore.Column{
				FieldName:  "OlapStatusChanged",
				ColumnName: "olap_status_changed",
				Nullable:   false,
				Default:    "TRUE",
				GoType:     reflect.TypeFor[bool](),
				Comment:    "True if this version represents initial creation or a status transition",
			},
			InsertExpr: "TRUE",
			UpdateExpr: statusChangedUpdExpr,
			DeleteExpr: "TRUE",
		},
		{
			Col: dmodelcore.Column{
				FieldName:   "OlapValidFrom",
				ColumnName:  "olap_valid_from",
				Temporality: dmodelcore.DateTime,
				Nullable:    false,
				Default:     "CURRENT_TIMESTAMP",
				GoType:      reflect.TypeFor[time.Time](),
				Comment:     "System transaction timestamp when this version slice became active",
			},
			InsertExpr: "CURRENT_TIMESTAMP",
			UpdateExpr: "CURRENT_TIMESTAMP",
			DeleteExpr: "CURRENT_TIMESTAMP",
		},
		{
			Col: dmodelcore.Column{
				FieldName:   "OlapValidTo",
				ColumnName:  "olap_valid_to",
				Temporality: dmodelcore.DateTime,
				Nullable:    false,
				Default:     OLAP_HIGH_DATETIME,
				GoType:      reflect.TypeFor[time.Time](),
				Comment:     "System transaction timestamp when superseded (9999-12-31 23:59:59 while current)",
			},
			InsertExpr: highValidToExpr,
			UpdateExpr: highValidToExpr,
			DeleteExpr: "CURRENT_TIMESTAMP",
		},
		{
			Col: dmodelcore.Column{
				FieldName:  "OlapDwellSeconds",
				ColumnName: "olap_dwell_seconds",
				Nullable:   true,
				GoType:     reflect.TypeFor[int64](),
				Comment:    "Duration in seconds this version slice remained active before being superseded",
			},
			InsertExpr: "NULL",
			UpdateExpr: "NULL",
			DeleteExpr: "0",
		},
		{
			Col: dmodelcore.Column{
				FieldName:  "OlapIsCurrent",
				ColumnName: "olap_is_current",
				Nullable:   false,
				Default:    "TRUE",
				GoType:     reflect.TypeFor[bool](),
				Comment:    "True if this row is the latest longitudinal version slice of the entity",
			},
			InsertExpr: "TRUE",
			UpdateExpr: "TRUE",
			DeleteExpr: "FALSE",
		},
		{
			Col: dmodelcore.Column{
				FieldName:  "OlapIsFirst",
				ColumnName: "olap_is_first",
				Nullable:   false,
				Default:    "TRUE",
				GoType:     reflect.TypeFor[bool](),
				Comment:    "True if this row is the initial birth version slice (olap_op = I)",
			},
			InsertExpr: "TRUE",
			UpdateExpr: "FALSE",
			DeleteExpr: "FALSE",
		},
		{
			Col: dmodelcore.Column{
				FieldName:   "OlapEffFrom",
				ColumnName:  "olap_eff_from",
				Temporality: dmodelcore.Date,
				Nullable:    true,
				GoType:      reflect.TypeFor[time.Time](),
				Comment:     "Normalized business effective start date for bitemporal analysis",
			},
			InsertExpr: effFromExpr,
			UpdateExpr: effFromExpr,
			DeleteExpr: effFromExpr,
		},
		{
			Col: dmodelcore.Column{
				FieldName:   "OlapEffTo",
				ColumnName:  "olap_eff_to",
				Temporality: dmodelcore.Date,
				Nullable:    true,
				GoType:      reflect.TypeFor[time.Time](),
				Comment:     "Normalized business effective end date (9999-12-31 if open-ended) for bitemporal analysis",
			},
			InsertExpr: effToExpr,
			UpdateExpr: effToExpr,
			DeleteExpr: effToExpr,
		},
	}
}

var (
	spoolAttemptsColumn = dmodelcore.Column{
		FieldName:  "SpoolAttempts",
		ColumnName: "spool_attempts",
		Nullable:   false,
		Default:    "0",
		GoType:     reflect.TypeFor[int16](),
		Comment:    "Number of failed OLAP loader delivery attempts",
	}
	spoolLastErrorColumn = dmodelcore.Column{
		FieldName:  "SpoolLastError",
		ColumnName: "spool_last_error",
		DBType:     "text",
		Nullable:   true,
		GoType:     reflect.TypeFor[string](),
		Comment:    "Last delivery error recorded by the OLAP loader",
	}
	olapSourceSpoolSKColumn = dmodelcore.Column{
		FieldName:  "OlapSourceSpoolSk",
		ColumnName: "olap_source_spool_sk",
		IsFK:       true,
		Nullable:   false,
		GoType:     reflect.TypeFor[uint64](),
		Comment:    "Originating olap.<schema>_<table>.olap_sk used for idempotent cross-DB loading",
	}
)

func (e *RepositoryEngine) buildOLAPSpoolTableDDL(spec *olapTableSpec) string {
	qTable := fmt.Sprintf("%s.%s", e.dialect.QuoteIdentifier(spec.SpoolSchemaName), e.dialect.QuoteIdentifier(spec.SpoolTableName))
	colDefs := make([]string, 0, len(spec.Columns)+3)
	colDefs = append(colDefs, e.dialect.BuildColumnDefinition(olapSKColumn, true, false))
	for _, c := range spec.Columns {
		colDefs = append(colDefs, e.dialect.BuildColumnDefinition(c.Col, false, c.Col.IsFK))
	}
	colDefs = append(colDefs, e.dialect.BuildColumnDefinition(spoolAttemptsColumn, false, false))
	colDefs = append(colDefs, e.dialect.BuildColumnDefinition(spoolLastErrorColumn, false, false))
	pkStmt := e.dialect.BuildPrimaryKeyConstraint([]string{olapSKColumn.ColumnName})
	commentHeader := fmt.Sprintf("-- OLAP [%s] E+T spool queue table for %s.%s\n", strings.ToUpper(string(spec.Kind)), spec.SchemaName, spec.TableName)
	return fmt.Sprintf(
		"%sCREATE TABLE IF NOT EXISTS %s (\n%s\n%s\n)%s",
		commentHeader,
		qTable,
		strings.Join(colDefs, "\n"),
		pkStmt,
		STATEMENT_TERMINATOR,
	)
}

func (e *RepositoryEngine) buildOLAPAnalyticalTableDDL(spec *olapTableSpec, destDialect Dialect) []string {
	fullTable := spec.OLAPSchemaName + "." + spec.TableName
	qTable := destDialect.QuoteIdentifier(fullTable)
	colDefs := make([]string, 0, len(spec.Columns)+2)
	colDefs = append(colDefs, destDialect.BuildColumnDefinition(olapSKColumn, true, false))
	for _, c := range spec.Columns {
		colDefs = append(colDefs, destDialect.BuildColumnDefinition(c.Col, false, c.Col.IsFK))
	}
	colDefs = append(colDefs, destDialect.BuildColumnDefinition(olapSourceSpoolSKColumn, false, true))

	otherDefs := []string{
		destDialect.BuildPrimaryKeyConstraint([]string{olapSKColumn.ColumnName}),
		fmt.Sprintf("  CONSTRAINT %s UNIQUE (%s)",
			destDialect.QuoteIdentifier(clampSQLIdent(fmt.Sprintf("uidx_%s_spool", spec.TableName), maxSQLIdentLen)),
			destDialect.QuoteIdentifier(olapSourceSpoolSKColumn.ColumnName)),
	}
	indexSpecs := e.buildOLAPIndexSpecs(spec)

	var deferredIndexStmts []string
	for _, idx := range indexSpecs {
		if inlineDef, ok := destDialect.BuildInlineIndex(idx.Name, idx.Cols); ok {
			otherDefs = append(otherDefs, inlineDef)
		} else {
			deferredIndexStmts = append(deferredIndexStmts, destDialect.BuildCreateIndex(fullTable, idx.Name, idx.Cols, idx.IncludeCols))
		}
	}

	commentHeader := fmt.Sprintf("-- OLAP [%s] longitudinal SCD2 + MDM analytical table for %s.%s\n", strings.ToUpper(string(spec.Kind)), spec.SchemaName, spec.TableName)
	if spec.Comment != "" {
		commentHeader += "-- " + spec.Comment + "\n"
	}

	createSQL := fmt.Sprintf(
		"%sCREATE TABLE IF NOT EXISTS %s (\n%s\n%s\n)%s",
		commentHeader,
		qTable,
		strings.Join(colDefs, "\n"),
		strings.Join(otherDefs, ",\n"),
		STATEMENT_TERMINATOR,
	)

	stmts := make([]string, 0, 1+len(deferredIndexStmts))
	stmts = append(stmts, createSQL)
	stmts = append(stmts, deferredIndexStmts...)
	return stmts
}

type olapIndexSpec struct {
	Name        string
	Cols        []string
	IncludeCols []string
}

func (e *RepositoryEngine) buildOLAPIndexSpecs(spec *olapTableSpec) []olapIndexSpec {
	filterCols := func(cols ...string) []string {
		out := make([]string, 0, len(cols))
		for _, c := range cols {
			if c == "tenant_id" && !spec.HasTenant {
				continue
			}
			out = append(out, c)
		}
		return out
	}

	hasTenantMnemonic := false
	for _, c := range spec.Columns {
		if strings.EqualFold(c.Col.ColumnName, "tenant_mnemonic") {
			hasTenantMnemonic = true
			break
		}
	}

	anaCols := make([]string, 0, 4)
	if hasTenantMnemonic {
		anaCols = append(anaCols, "tenant_mnemonic")
	}
	anaCols = append(anaCols, "olap_is_current")
	if spec.PeriodKind == "range" {
		anaCols = append(anaCols, "olap_eff_from", "olap_eff_to")
	} else {
		anaCols = append(anaCols, "olap_event_date")
	}
	anaIdx := olapIndexSpec{
		Name:        clampSQLIdent(fmt.Sprintf("idx_%s_ana", spec.TableName), maxSQLIdentLen),
		Cols:        filterCols(anaCols...),
		IncludeCols: slices.Clone(spec.ScopeCols),
	}

	tbl := spec.TableName
	return []olapIndexSpec{
		anaIdx,
		{
			Name: clampSQLIdent(fmt.Sprintf("idx_%s_curr", tbl), maxSQLIdentLen),
			Cols: filterCols("tenant_id", "id", "olap_is_current"),
		},
		{
			Name: clampSQLIdent(fmt.Sprintf("idx_%s_valid", tbl), maxSQLIdentLen),
			Cols: filterCols("tenant_id", "id", "olap_valid_from", "olap_valid_to"),
		},
		{
			Name: clampSQLIdent(fmt.Sprintf("idx_%s_party", tbl), maxSQLIdentLen),
			Cols: filterCols("tenant_id", "mdm_party_key", "olap_valid_from"),
		},
		{
			Name: clampSQLIdent(fmt.Sprintf("idx_%s_pline", tbl), maxSQLIdentLen),
			Cols: filterCols("tenant_id", "mdm_party_lineage_key", "olap_valid_from"),
		},
		{
			Name: clampSQLIdent(fmt.Sprintf("idx_%s_prod", tbl), maxSQLIdentLen),
			Cols: filterCols("tenant_id", "mdm_product_key", "olap_valid_from"),
		},
		{
			Name: clampSQLIdent(fmt.Sprintf("idx_%s_nat", tbl), maxSQLIdentLen),
			Cols: filterCols("tenant_id", "mdm_natural_key"),
		},
	}
}

func (e *RepositoryEngine) buildOLAPTriggerDrops(spec *olapTableSpec) []string {
	return e.buildOLAPTriggerDropsForNames(spec.SchemaName, spec.TableName)
}

func (e *RepositoryEngine) buildOLAPTriggerDropsForNames(schemaName, tableName string) []string {
	qSchema := e.dialect.QuoteIdentifier(schemaName)
	qTable := e.dialect.QuoteIdentifier(tableName)

	if e.dialect.Name() == "postgres" {
		aiuTrg := e.dialect.QuoteIdentifier(clampSQLIdent(fmt.Sprintf("%s_%s_aiu_otrg", schemaName, tableName), maxSQLIdentLen))
		bdTrg := e.dialect.QuoteIdentifier(clampSQLIdent(fmt.Sprintf("%s_%s_bd_otrg", schemaName, tableName), maxSQLIdentLen))
		fnName := fmt.Sprintf("%s.%s", qSchema, e.dialect.QuoteIdentifier(clampSQLIdent(tableName+"_ofn", maxSQLIdentLen)))
		return []string{
			fmt.Sprintf("DROP TRIGGER IF EXISTS %s ON %s.%s%s", aiuTrg, qSchema, qTable, STATEMENT_TERMINATOR),
			fmt.Sprintf("DROP TRIGGER IF EXISTS %s ON %s.%s%s", bdTrg, qSchema, qTable, STATEMENT_TERMINATOR),
			fmt.Sprintf("DROP FUNCTION IF EXISTS %s()%s", fnName, STATEMENT_TERMINATOR),
		}
	}

	// Non-Postgres dialects share the MySQL/MariaDB trigger syntax (MariaDBDialect embeds MySQLDialect).
	aiTrg := e.dialect.QuoteIdentifier(clampSQLIdent(tableName+"_ai_otrg", maxSQLIdentLen))
	auTrg := e.dialect.QuoteIdentifier(clampSQLIdent(tableName+"_au_otrg", maxSQLIdentLen))
	bdTrg := e.dialect.QuoteIdentifier(clampSQLIdent(tableName+"_bd_otrg", maxSQLIdentLen))
	return []string{
		fmt.Sprintf("DROP TRIGGER IF EXISTS %s.%s%s", qSchema, aiTrg, STATEMENT_TERMINATOR),
		fmt.Sprintf("DROP TRIGGER IF EXISTS %s.%s%s", qSchema, auTrg, STATEMENT_TERMINATOR),
		fmt.Sprintf("DROP TRIGGER IF EXISTS %s.%s%s", qSchema, bdTrg, STATEMENT_TERMINATOR),
	}
}

func (e *RepositoryEngine) buildOLAPTriggersDDL(spec *olapTableSpec) []string {
	qSchema := e.dialect.QuoteIdentifier(spec.SchemaName)
	qTable := e.dialect.QuoteIdentifier(spec.TableName)
	qSpoolTable := fmt.Sprintf("%s.%s", e.dialect.QuoteIdentifier(spec.SpoolSchemaName), e.dialect.QuoteIdentifier(spec.SpoolTableName))

	colNames := make([]string, 0, len(spec.Columns))
	insExprs := make([]string, 0, len(spec.Columns))
	updExprs := make([]string, 0, len(spec.Columns))
	delExprs := make([]string, 0, len(spec.Columns))

	for _, c := range spec.Columns {
		colNames = append(colNames, e.dialect.QuoteIdentifier(c.Col.ColumnName))
		insExprs = append(insExprs, strings.ReplaceAll(c.InsertExpr, "{ROW}", "NEW"))
		updExprs = append(updExprs, strings.ReplaceAll(c.UpdateExpr, "{ROW}", "NEW"))
		delExprs = append(delExprs, strings.ReplaceAll(c.DeleteExpr, "{ROW}", "OLD"))
	}

	joinsNew := make([]string, 0, len(spec.JoinClauses))
	joinsOld := make([]string, 0, len(spec.JoinClauses))
	for _, j := range spec.JoinClauses {
		joinsNew = append(joinsNew, strings.ReplaceAll(j, "{ROW}", "NEW"))
		joinsOld = append(joinsOld, strings.ReplaceAll(j, "{ROW}", "OLD"))
	}

	joinedCols := strings.Join(colNames, ", ")
	fromNew := "FROM (SELECT 1 AS _d) AS _src"
	if len(joinsNew) > 0 {
		fromNew += "\n    " + strings.Join(joinsNew, "\n    ")
	}
	fromOld := "FROM (SELECT 1 AS _d) AS _src"
	if len(joinsOld) > 0 {
		fromOld += "\n    " + strings.Join(joinsOld, "\n    ")
	}

	insertStmtBody := fmt.Sprintf("INSERT INTO %s (%s)\n    SELECT %s\n    %s", qSpoolTable, joinedCols, strings.Join(insExprs, ", "), fromNew)
	updateStmtBody := fmt.Sprintf("INSERT INTO %s (%s)\n    SELECT %s\n    %s", qSpoolTable, joinedCols, strings.Join(updExprs, ", "), fromNew)
	deleteStmtBody := fmt.Sprintf("INSERT INTO %s (%s)\n    SELECT %s\n    %s", qSpoolTable, joinedCols, strings.Join(delExprs, ", "), fromOld)

	if e.dialect.Name() == "postgres" {
		fnIdent := e.dialect.QuoteIdentifier(clampSQLIdent(spec.TableName+"_ofn", maxSQLIdentLen))
		fnName := fmt.Sprintf("%s.%s", qSchema, fnIdent)
		aiuTrg := e.dialect.QuoteIdentifier(clampSQLIdent(fmt.Sprintf("%s_%s_aiu_otrg", spec.SchemaName, spec.TableName), maxSQLIdentLen))
		bdTrg := e.dialect.QuoteIdentifier(clampSQLIdent(fmt.Sprintf("%s_%s_bd_otrg", spec.SchemaName, spec.TableName), maxSQLIdentLen))

		fnSQL := fmt.Sprintf(`CREATE OR REPLACE FUNCTION %s() RETURNS TRIGGER AS $$
BEGIN
    IF (TG_OP = 'INSERT') THEN
        %s_sc_
        RETURN NEW_sc_
    ELSIF (TG_OP = 'UPDATE') THEN
        %s_sc_
        RETURN NEW_sc_
    ELSIF (TG_OP = 'DELETE') THEN
        %s_sc_
        RETURN OLD_sc_
    END IF_sc_
    RETURN NULL_sc_
END_sc_
$$ LANGUAGE plpgsql%s`,
			fnName,
			insertStmtBody,
			updateStmtBody,
			deleteStmtBody,
			STATEMENT_TERMINATOR,
		)

		aiuSQL := fmt.Sprintf(`CREATE OR REPLACE TRIGGER %s
AFTER INSERT OR UPDATE ON %s.%s
FOR EACH ROW
EXECUTE FUNCTION %s()%s`,
			aiuTrg, qSchema, qTable, fnName, STATEMENT_TERMINATOR)

		bdSQL := fmt.Sprintf(`CREATE OR REPLACE TRIGGER %s
BEFORE DELETE ON %s.%s
FOR EACH ROW
EXECUTE FUNCTION %s()%s`,
			bdTrg, qSchema, qTable, fnName, STATEMENT_TERMINATOR)

		return []string{fnSQL, aiuSQL, bdSQL}
	}

	// Non-Postgres dialects share the MySQL/MariaDB trigger syntax (MariaDBDialect embeds MySQLDialect).
	aiTrg := e.dialect.QuoteIdentifier(clampSQLIdent(spec.TableName+"_ai_otrg", maxSQLIdentLen))
	auTrg := e.dialect.QuoteIdentifier(clampSQLIdent(spec.TableName+"_au_otrg", maxSQLIdentLen))
	bdTrg := e.dialect.QuoteIdentifier(clampSQLIdent(spec.TableName+"_bd_otrg", maxSQLIdentLen))

	aiSQL := fmt.Sprintf("DROP TRIGGER IF EXISTS %s.%s%s\nCREATE TRIGGER %s.%s\nAFTER INSERT ON %s.%s\nFOR EACH ROW\n    %s%s",
		qSchema, aiTrg, STATEMENT_TERMINATOR, qSchema, aiTrg, qSchema, qTable, insertStmtBody, STATEMENT_TERMINATOR)
	auSQL := fmt.Sprintf("DROP TRIGGER IF EXISTS %s.%s%s\nCREATE TRIGGER %s.%s\nAFTER UPDATE ON %s.%s\nFOR EACH ROW\n    %s%s",
		qSchema, auTrg, STATEMENT_TERMINATOR, qSchema, auTrg, qSchema, qTable, updateStmtBody, STATEMENT_TERMINATOR)
	bdSQL := fmt.Sprintf("DROP TRIGGER IF EXISTS %s.%s%s\nCREATE TRIGGER %s.%s\nBEFORE DELETE ON %s.%s\nFOR EACH ROW\n    %s%s",
		qSchema, bdTrg, STATEMENT_TERMINATOR, qSchema, bdTrg, qSchema, qTable, deleteStmtBody, STATEMENT_TERMINATOR)

	return []string{aiSQL, auSQL, bdSQL}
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

// isOLAPObjectMissingError reports dialect-native missing table/schema/database errors
// across PostgreSQL (42P01/3F000) and MySQL/MariaDB (1146/1049).
func isOLAPObjectMissingError(err error) bool {
	if err == nil {
		return false
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return pgErr.Code == "42P01" || pgErr.Code == "3F000"
	}
	var myErr *mysql.MySQLError
	if errors.As(err, &myErr) {
		return myErr.Number == 1146 || myErr.Number == 1049
	}
	return false
}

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
	if schema == nil || !IsOLAPEligibleSchema(schema.Name) || oltpCtx == nil || olapCtx == nil {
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

func (e *RepositoryEngine) syncSingleTableSpoolBatch(ctx context.Context, oltpCtx *DBContext, olapCtx *DBContext, spec *olapTableSpec, batchSize int) (int, bool, error) {
	oltpDialect := oltpCtx.Dialect
	olapDialect := olapCtx.Dialect

	oltpConn, err := oltpCtx.DB.Conn(ctx)
	if err != nil {
		return 0, false, err
	}
	defer oltpConn.Close()

	// Acquire non-blocking per-table advisory lock so multiple loader workers never race on entity version order
	lockName := "vapp_olap_" + spec.SpoolTableName
	locked, lockErr := acquireSpoolAdvisoryLock(ctx, oltpConn, oltpDialect, lockName)
	if lockErr != nil {
		return 0, false, lockErr
	}
	if !locked {
		return 0, false, nil
	}
	defer releaseSpoolAdvisoryLock(ctx, oltpConn, oltpDialect, lockName)

	qSpool := fmt.Sprintf("%s.%s", oltpDialect.QuoteIdentifier(spec.SpoolSchemaName), oltpDialect.QuoteIdentifier(spec.SpoolTableName))
	qOlap := fmt.Sprintf("%s.%s", olapDialect.QuoteIdentifier(spec.OLAPSchemaName), olapDialect.QuoteIdentifier(spec.TableName))
	qSrcSK := oltpDialect.QuoteIdentifier("olap_sk")

	selectCols := make([]string, 0, len(spec.Columns)+1)
	selectCols = append(selectCols, qSrcSK)
	idIdx, validFromIdx, prevSKIdx := -1, -1, -1
	for i, c := range spec.Columns {
		selectCols = append(selectCols, oltpDialect.QuoteIdentifier(c.Col.ColumnName))
		switch c.Col.ColumnName {
		case "id":
			idIdx = i
		case "olap_valid_from":
			validFromIdx = i
		case "olap_prev_sk":
			prevSKIdx = i
		}
	}

	readSQL := fmt.Sprintf(
		"SELECT %s FROM %s WHERE %s < %d ORDER BY %s ASC LIMIT %d",
		strings.Join(selectCols, ", "),
		qSpool,
		oltpDialect.QuoteIdentifier(spoolAttemptsColumn.ColumnName),
		OLAP_MAX_SPOOL_ATTEMPTS,
		qSrcSK,
		batchSize,
	)

	rows, err := oltpConn.QueryContext(ctx, readSQL)
	if err != nil {
		if isOLAPObjectMissingError(err) {
			return 0, false, fmt.Errorf("%w: %v", ErrOLAPNotProvisioned, err)
		}
		return 0, false, err
	}

	type scannedBatchRow struct {
		spoolSK   int64
		entityID  int64
		validFrom time.Time
		vals      []any
	}
	var batch []scannedBatchRow
	for rows.Next() {
		var skDest sql.NullInt64
		dests := make([]any, 0, len(spec.Columns)+1)
		dests = append(dests, &skDest)
		colDests := make([]any, len(spec.Columns))
		for i, c := range spec.Columns {
			colDests[i] = allocOLAPScanDest(c.Col)
			dests = append(dests, colDests[i])
		}
		if scanErr := rows.Scan(dests...); scanErr != nil {
			rows.Close()
			return 0, false, scanErr
		}
		vals := make([]any, len(spec.Columns))
		for i := range colDests {
			vals[i] = extractOLAPScanVal(colDests[i])
		}
		var entityID int64
		if idIdx >= 0 {
			if idVal, ok := vals[idIdx].(int64); ok {
				entityID = idVal
			}
		}
		validFrom := time.Now().UTC()
		if validFromIdx >= 0 {
			if vfVal, ok := vals[validFromIdx].(time.Time); ok {
				validFrom = vfVal
			}
		}
		batch = append(batch, scannedBatchRow{
			spoolSK:   skDest.Int64,
			entityID:  entityID,
			validFrom: validFrom,
			vals:      vals,
		})
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, false, err
	}
	if len(batch) == 0 {
		return 0, false, nil
	}

	hasMore := len(batch) == batchSize

	// Prepare OLAP destination SQL statements using olapDialect
	qDstSK := olapDialect.QuoteIdentifier("olap_sk")
	qDstID := olapDialect.QuoteIdentifier("id")
	qValidFrom := olapDialect.QuoteIdentifier("olap_valid_from")
	qValidTo := olapDialect.QuoteIdentifier("olap_valid_to")
	qIsCurrent := olapDialect.QuoteIdentifier("olap_is_current")
	qDwell := olapDialect.QuoteIdentifier("olap_dwell_seconds")
	qSpoolSKCol := olapDialect.QuoteIdentifier(olapSourceSpoolSKColumn.ColumnName)

	existsSQL := fmt.Sprintf("SELECT 1 FROM %s WHERE %s = %s LIMIT 1", qOlap, qSpoolSKCol, olapDialect.Placeholder(1))

	dwellExpr := olapDialect.BuildElapsedSecondsExpr(qValidFrom, olapDialect.CastTimestamp(olapDialect.Placeholder(2)))
	closeSQL := fmt.Sprintf(
		"UPDATE %s SET %s = %s, %s = FALSE, %s = %s WHERE %s = %s AND %s = TRUE",
		qOlap, qValidTo, olapDialect.Placeholder(1), qIsCurrent, qDwell,
		dwellExpr, qDstID, olapDialect.Placeholder(3), qIsCurrent,
	)
	prevSKSQL := fmt.Sprintf("SELECT %s FROM %s WHERE %s = %s ORDER BY %s DESC LIMIT 1", qDstSK, qOlap, qDstID, olapDialect.Placeholder(1), qDstSK)

	dstCols := make([]string, 0, len(spec.Columns)+1)
	dstPlaceholders := make([]string, 0, len(spec.Columns)+1)
	for i, c := range spec.Columns {
		dstCols = append(dstCols, olapDialect.QuoteIdentifier(c.Col.ColumnName))
		dstPlaceholders = append(dstPlaceholders, olapDialect.Placeholder(i+1))
	}
	dstCols = append(dstCols, qSpoolSKCol)
	dstPlaceholders = append(dstPlaceholders, olapDialect.Placeholder(len(spec.Columns)+1))

	insertSQL := fmt.Sprintf(
		"INSERT INTO %s (%s) VALUES (%s)",
		qOlap,
		strings.Join(dstCols, ", "),
		strings.Join(dstPlaceholders, ", "),
	)

	olapTx, err := olapCtx.DB.BeginTx(ctx, nil)
	if err != nil {
		return 0, hasMore, err
	}
	defer olapTx.Rollback()

	recordSpoolFailure := func(spoolSK int64, cause error) {
		updFailSQL := fmt.Sprintf(
			"UPDATE %s SET %s = %s + 1, %s = %s WHERE %s = %s",
			qSpool,
			oltpDialect.QuoteIdentifier(spoolAttemptsColumn.ColumnName),
			oltpDialect.QuoteIdentifier(spoolAttemptsColumn.ColumnName),
			oltpDialect.QuoteIdentifier(spoolLastErrorColumn.ColumnName),
			oltpDialect.Placeholder(1),
			qSrcSK,
			oltpDialect.Placeholder(2),
		)
		_, _ = oltpConn.ExecContext(ctx, updFailSQL, cause.Error(), spoolSK)
	}

	ackSKs := make([]int64, 0, len(batch))
	for _, row := range batch {
		// Idempotency check in case a prior run committed OLAP before deleting from OLTP spool
		var dummy int
		if chkErr := olapTx.QueryRowContext(ctx, existsSQL, row.spoolSK).Scan(&dummy); chkErr == nil {
			ackSKs = append(ackSKs, row.spoolSK)
			continue
		} else if !errors.Is(chkErr, sql.ErrNoRows) {
			olapTx.Rollback()
			if isOLAPObjectMissingError(chkErr) {
				// Target <schema>_o_ table not provisioned yet; do not burn spool retry attempts
				return 0, hasMore, fmt.Errorf("%w: %v", ErrOLAPNotProvisioned, chkErr)
			}
			recordSpoolFailure(row.spoolSK, chkErr)
			return 0, hasMore, chkErr
		}

		// 1. Close prior current version slice on OLAP DB using the event's captured validFrom timestamp
		if _, err := olapTx.ExecContext(ctx, closeSQL, row.validFrom, row.validFrom, row.entityID); err != nil {
			olapTx.Rollback()
			if isOLAPObjectMissingError(err) {
				return 0, hasMore, fmt.Errorf("%w: %v", ErrOLAPNotProvisioned, err)
			}
			recordSpoolFailure(row.spoolSK, err)
			return 0, hasMore, err
		}

		// 2. Resolve olap_prev_sk within OLAP DB
		if prevSKIdx >= 0 {
			var prevSK int64
			if pErr := olapTx.QueryRowContext(ctx, prevSKSQL, row.entityID).Scan(&prevSK); pErr == nil && prevSK > 0 {
				row.vals[prevSKIdx] = prevSK
			} else {
				row.vals[prevSKIdx] = nil
			}
		}

		// 3. Insert new SCD2 slice into <schema>_o_.<table>
		args := append(row.vals, row.spoolSK)
		if _, err := olapTx.ExecContext(ctx, insertSQL, args...); err != nil {
			olapTx.Rollback()
			if isOLAPObjectMissingError(err) {
				return 0, hasMore, fmt.Errorf("%w: %v", ErrOLAPNotProvisioned, err)
			}
			recordSpoolFailure(row.spoolSK, err)
			return 0, hasMore, err
		}
		ackSKs = append(ackSKs, row.spoolSK)
	}

	if err := olapTx.Commit(); err != nil {
		return 0, hasMore, err
	}

	// 4. Acknowledge & delete committed rows from OLTP spool table
	delPlaceholders := make([]string, len(ackSKs))
	delArgs := make([]any, len(ackSKs))
	for i, sk := range ackSKs {
		delPlaceholders[i] = oltpDialect.Placeholder(i + 1)
		delArgs[i] = sk
	}
	delSQL := fmt.Sprintf("DELETE FROM %s WHERE %s IN (%s)", qSpool, qSrcSK, strings.Join(delPlaceholders, ", "))
	if _, err := oltpConn.ExecContext(ctx, delSQL, delArgs...); err != nil {
		return len(ackSKs), hasMore, err
	}

	return len(ackSKs), hasMore, nil
}

// acquireSpoolAdvisoryLock obtains a non-blocking session advisory lock (pg_try_advisory_lock on Postgres;
// shared GET_LOCK on MySQL and MariaDB).
func acquireSpoolAdvisoryLock(ctx context.Context, conn *sql.Conn, d Dialect, lockName string) (bool, error) {
	var ok bool
	if d.Name() == "postgres" {
		err := conn.QueryRowContext(ctx, fmt.Sprintf("SELECT pg_try_advisory_lock(hashtext(%s))", d.Placeholder(1)), lockName).Scan(&ok)
		return ok, err
	}
	var res sql.NullInt64
	err := conn.QueryRowContext(ctx, fmt.Sprintf("SELECT GET_LOCK(%s, 0)", d.Placeholder(1)), lockName).Scan(&res)
	return res.Valid && res.Int64 == 1, err
}

func releaseSpoolAdvisoryLock(ctx context.Context, conn *sql.Conn, d Dialect, lockName string) {
	if d.Name() == "postgres" {
		var ignored bool
		_ = conn.QueryRowContext(ctx, fmt.Sprintf("SELECT pg_advisory_unlock(hashtext(%s))", d.Placeholder(1)), lockName).Scan(&ignored)
		return
	}
	var ignored sql.NullInt64
	_ = conn.QueryRowContext(ctx, fmt.Sprintf("SELECT RELEASE_LOCK(%s)", d.Placeholder(1)), lockName).Scan(&ignored)
}

func allocOLAPScanDest(col dmodelcore.Column) any {
	if col.GoType == dmodelcore.BLOB_TYPE || col.GoType == dmodelcore.POINTER_BLOB_TYPE {
		var b []byte
		return &b
	}
	t := col.GoType
	if t == nil {
		var s sql.NullString
		return &s
	}
	if t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t == dmodelcore.TIME_TYPE {
		var tm sql.NullTime
		return &tm
	}
	switch t.Kind() {
	case reflect.Bool:
		var b sql.NullBool
		return &b
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		var n sql.NullInt64
		return &n
	case reflect.Float32, reflect.Float64:
		var f sql.NullFloat64
		return &f
	default:
		var s sql.NullString
		return &s
	}
}

func extractOLAPScanVal(dest any) any {
	switch v := dest.(type) {
	case *sql.NullBool:
		if v.Valid {
			return v.Bool
		}
		return nil
	case *sql.NullInt64:
		if v.Valid {
			return v.Int64
		}
		return nil
	case *sql.NullFloat64:
		if v.Valid {
			return v.Float64
		}
		return nil
	case *sql.NullTime:
		if v.Valid {
			return v.Time
		}
		return nil
	case *sql.NullString:
		if v.Valid {
			return v.String
		}
		return nil
	case *[]byte:
		if v != nil && *v != nil {
			return *v
		}
		return nil
	default:
		return nil
	}
}

func (e *RepositoryEngine) castToTextExpr(expr string) string {
	if e.dialect.Name() == "postgres" {
		return fmt.Sprintf("CAST(%s AS TEXT)", expr)
	}
	return fmt.Sprintf("CAST(%s AS CHAR)", expr)
}

func quoteRowOrAlias(d Dialect, alias string) string {
	if alias == "{ROW}" || alias == "NEW" || alias == "OLD" {
		return alias
	}
	return d.QuoteIdentifier(alias)
}

func ensureStatementTerminator(stmt string) string {
	s := strings.TrimSpace(stmt)
	if s == "" || strings.HasSuffix(s, STATEMENT_TERMINATOR) {
		return s
	}
	s = strings.TrimSuffix(s, ";")
	return s + STATEMENT_TERMINATOR
}

func clampSQLIdent(ident string, maxLen int) string {
	ident = strings.ToLower(strings.TrimSpace(ident))
	if len(ident) <= maxLen {
		return ident
	}
	var h uint32 = 2166136261
	for i := 0; i < len(ident); i++ {
		h ^= uint32(ident[i])
		h *= 16777619
	}
	suffix := fmt.Sprintf("_%04x", h&0xffff)
	return ident[:maxLen-len(suffix)] + suffix
}

func composePrefixedColName(prefix, colName string) string {
	pLower := strings.ToLower(prefix)
	cLower := strings.ToLower(colName)
	if strings.HasPrefix(cLower, pLower+"_") {
		return cLower
	}
	return pLower + "_" + cLower
}

func resolveColumnByFieldOrName(table *dmodelcore.Table, name string) (dmodelcore.Column, bool) {
	if table == nil || name == "" {
		return dmodelcore.Column{}, false
	}
	if col, ok := table.GetColumn(name, ""); ok {
		return col, true
	}
	if col, ok := table.GetColumn("", name); ok {
		return col, true
	}
	snake := dmodelcore.ToSnakeCase(name)
	if col, ok := table.GetColumn("", snake); ok {
		return col, true
	}
	return dmodelcore.Column{}, false
}

func isCoreSystemSkipColumn(col dmodelcore.Column) bool {
	if col.GoType == dmodelcore.BLOB_TYPE || col.GoType == dmodelcore.POINTER_BLOB_TYPE {
		return true
	}
	if dmodelcore.IsInsertableOnlyColumn(col.ColumnName) || dmodelcore.IsSystemUpdatableColumn(col.ColumnName) {
		return true
	}
	switch strings.ToLower(col.ColumnName) {
	case "active", "deactivated_on", "entity_id", "entity_type_name", "entity_type_version":
		return true
	default:
		return false
	}
}

func isNonScalarColumn(col dmodelcore.Column) bool {
	if col.GoType == dmodelcore.CLOB_TYPE || col.GoType == dmodelcore.POINTER_CLOB_TYPE ||
		col.GoType == dmodelcore.BLOB_TYPE || col.GoType == dmodelcore.POINTER_BLOB_TYPE {
		return true
	}
	switch strings.ToLower(col.DBType) {
	case "text", "mediumtext", "longtext", "clob", "blob", "json":
		return true
	}
	t := col.GoType
	if t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	return t.Kind() == reflect.Map || t.Kind() == reflect.Slice
}

func isDomainAncestorSkipColumn(col dmodelcore.Column) bool {
	if col.OLAPRole == shared.OLAPColIgnore {
		return true
	}
	return isCoreSystemSkipColumn(col) || isNonScalarColumn(col)
}

func isDimensionalAncestorColumn(col dmodelcore.Column) bool {
	if col.IsPK || col.IsFK || col.OLAPRole == shared.OLAPColIgnore || col.OLAPRole == shared.OLAPColMeasure {
		return false
	}
	switch col.OLAPRole {
	case shared.OLAPColDimension, shared.OLAPColDateDim, shared.OLAPColStatus, shared.OLAPColAgeBase, shared.OLAPColEventDate:
		return true
	}
	switch strings.ToLower(col.ColumnName) {
	case "since", "till":
		return false
	}
	t := col.GoType
	if t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t == dmodelcore.TIME_TYPE {
		return true
	}
	switch t.Kind() {
	case reflect.String:
		return col.Size > 0 && col.Size <= 160
	case reflect.Bool, reflect.Int8, reflect.Int16, reflect.Uint8, reflect.Uint16:
		return true
	default:
		return false
	}
}

func isMeasureColumn(col dmodelcore.Column) bool {
	if col.IsPK || col.IsFK || col.OLAPRole == shared.OLAPColIgnore {
		return false
	}
	if col.OLAPRole == shared.OLAPColMeasure {
		return true
	}
	return false
}

func isDateDimensionColumn(col dmodelcore.Column) bool {
	if col.IsPK || col.IsFK || col.OLAPRole == shared.OLAPColIgnore {
		return false
	}
	switch col.OLAPRole {
	case shared.OLAPColDateDim, shared.OLAPColEventDate, shared.OLAPColAgeBase:
		return true
	default:
		return false
	}
}

func collectTableUniqueColumnNames(table *dmodelcore.Table) map[string]bool {
	out := make(map[string]bool)
	for _, c := range getPrimaryUniqueBusinessColumns(table) {
		out[strings.ToLower(c)] = true
	}
	return out
}

func collectTableDisplayColumnNames(table *dmodelcore.Table) map[string]bool {
	out := make(map[string]bool)
	if table == nil {
		return out
	}
	for _, fn := range table.DisplayFields {
		if col, ok := resolveColumnByFieldOrName(table, fn); ok {
			out[strings.ToLower(col.ColumnName)] = true
		}
	}
	return out
}

func collectTableMDMKeyColumnNames(table *dmodelcore.Table) map[string]bool {
	out := make(map[string]bool)
	if table == nil || table.OLAP == nil {
		return out
	}
	for _, grp := range table.OLAP.MDMKeys {
		for _, fn := range grp {
			if col, ok := resolveColumnByFieldOrName(table, fn); ok {
				out[strings.ToLower(col.ColumnName)] = true
			}
		}
	}
	return out
}

func getPrimaryUniqueBusinessColumns(table *dmodelcore.Table) []string {
	var cols []string
	for _, u := range table.Uniques {
		var candidate []string
		for _, fn := range u.FieldNames {
			col, ok := table.GetColumn(fn, "")
			colName := fn
			if ok {
				colName = col.ColumnName
			}
			cLower := strings.ToLower(colName)
			if dmodelcore.IsInsertableOnlyColumn(cLower) || col.IsFK ||
				cLower == "entity_id" || cLower == "entity_type_name" || cLower == "entity_type_version" {
				continue
			}
			candidate = append(candidate, colName)
		}
		if len(candidate) > 0 {
			cols = candidate
			break
		}
	}
	return cols
}
