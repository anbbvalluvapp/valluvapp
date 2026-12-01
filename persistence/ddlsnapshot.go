package persistence

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"
	"valluvapp/core"
	"valluvapp/dmodelcore"
	"valluvapp/shared"
)

const PhysicalSnapshotFormatVersion = 1
const PhysicalSnapshotFileName = "translatedtodb_snapshot.json"

type PhysicalSnapshot struct {
	FormatVersion int                       `json:"format_version"`
	GeneratedAt   string                    `json:"generated_at"`
	Executed      bool                      `json:"executed"`
	DropReset     bool                      `json:"drop_reset,omitempty"`
	OLTPDialect   string                    `json:"oltp_dialect"`
	OLAPDialect   string                    `json:"olap_dialect,omitempty"`
	Schemas       map[string]SchemaSnapshot `json:"schemas"`
}

type SchemaSnapshot struct {
	ModelName string                   `json:"model_name"`
	Tables    map[string]TableSnapshot `json:"tables"`
	OLAP      map[string]OLAPSnapshot  `json:"olap,omitempty"`
}

type TableSnapshot struct {
	Columns     []ColumnSnapshot     `json:"columns"`
	Uniques     []ConstraintSnapshot `json:"uniques,omitempty"`
	ForeignKeys []FKSnapshot         `json:"foreign_keys,omitempty"`
	Comment     string               `json:"comment,omitempty"`
	Retained    bool                 `json:"retained,omitempty"`
}

type ColumnSnapshot struct {
	Name      string `json:"name"`
	SQLType   string `json:"sql_type"`
	BaseKind  string `json:"base_kind"`
	Size      int    `json:"size,omitempty"`
	Precision int    `json:"precision,omitempty"`
	Scale     int    `json:"scale,omitempty"`
	Nullable  bool   `json:"nullable"`
	Default   string `json:"default,omitempty"`
	IsPK      bool   `json:"is_pk,omitempty"`
	IsFK      bool   `json:"is_fk,omitempty"`
	Retained  bool   `json:"retained,omitempty"`
}

type ConstraintSnapshot struct {
	Name     string   `json:"name"`
	Columns  []string `json:"columns"`
	Retained bool     `json:"retained,omitempty"`
}

type FKSnapshot struct {
	Name        string `json:"name"`
	Column      string `json:"column"`
	TargetTable string `json:"target_table"`
	RefColumn   string `json:"ref_column"`
	Retained    bool   `json:"retained,omitempty"`
}

type OLAPSnapshot struct {
	SpoolTableName string           `json:"spool_table_name"`
	SpoolColumns   []ColumnSnapshot `json:"spool_columns"`
	TargetColumns  []ColumnSnapshot `json:"target_columns"`
	Indexes        []IndexSnapshot  `json:"indexes,omitempty"`
	TriggerSHA256  string           `json:"trigger_sha256,omitempty"`
	Retained       bool             `json:"retained,omitempty"`
}

type IndexSnapshot struct {
	Name        string   `json:"name"`
	KeyCols     []string `json:"key_cols"`
	IncludeCols []string `json:"include_cols,omitempty"`
}

func NewPhysicalSnapshot(oltpDialect, olapDialect string) *PhysicalSnapshot {
	return &PhysicalSnapshot{
		FormatVersion: PhysicalSnapshotFormatVersion,
		GeneratedAt:   time.Now().UTC().Format(time.RFC3339Nano),
		OLTPDialect:   strings.ToLower(strings.TrimSpace(oltpDialect)),
		OLAPDialect:   strings.ToLower(strings.TrimSpace(olapDialect)),
		Schemas:       make(map[string]SchemaSnapshot),
	}
}

func parseSnapshotTime(raw string) time.Time {
	s := strings.TrimSpace(raw)
	if s == "" {
		return time.Time{}
	}
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t
	}
	return time.Time{}
}

func snapshotHasOLAP(snap *PhysicalSnapshot) bool {
	if snap == nil {
		return false
	}
	if strings.TrimSpace(snap.OLAPDialect) != "" {
		return true
	}
	for _, s := range snap.Schemas {
		if len(s.OLAP) > 0 {
			return true
		}
	}
	return false
}

// AssemblePhysicalState scans immediate subdirectories of outBase for PhysicalSnapshotFileName
// and folds all past snapshots chronologically into the current cumulative physical state.
// A snapshot marked DropReset resets the fold (since -drop wiped prior physical state).
// When preferExecuted is true and at least one snapshot has Executed=true, assembly folds only
// Executed=true snapshots (ignoring any dry-run previews, whether trailing or interleaved) and
// reports how many unexecuted snapshots were skipped.
func AssemblePhysicalState(outBase string, preferExecuted bool) (*PhysicalSnapshot, string, int, error) {
	entries, err := os.ReadDir(outBase)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, "", 0, nil
		}
		return nil, "", 0, err
	}

	type candidate struct {
		snap    *PhysicalSnapshot
		path    string
		dirName string
		ts      time.Time
	}
	candidates := make([]candidate, 0, len(entries))
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		candPath := filepath.Join(outBase, entry.Name(), PhysicalSnapshotFileName)
		snap, exists, loadErr := LoadPhysicalSnapshot(candPath)
		if loadErr != nil {
			return nil, "", 0, loadErr
		}
		if !exists {
			continue
		}
		candidates = append(candidates, candidate{
			snap:    snap,
			path:    candPath,
			dirName: entry.Name(),
			ts:      parseSnapshotTime(snap.GeneratedAt),
		})
	}
	if len(candidates) == 0 {
		return nil, "", 0, nil
	}

	slices.SortFunc(candidates, func(a, b candidate) int {
		if cmp := a.ts.Compare(b.ts); cmp != 0 {
			return cmp
		}
		return strings.Compare(a.dirName, b.dirName)
	})

	skippedUnexecuted := 0
	if preferExecuted {
		executed := make([]candidate, 0, len(candidates))
		for _, c := range candidates {
			if c.snap.Executed {
				executed = append(executed, c)
			}
		}
		if len(executed) > 0 {
			skippedUnexecuted = len(candidates) - len(executed)
			candidates = executed
		}
	}

	var assembled *PhysicalSnapshot
	for _, c := range candidates {
		if assembled == nil || c.snap.DropReset {
			assembled = c.snap
		} else {
			assembled = MergeRetainedSnapshot(assembled, c.snap, snapshotHasOLAP(c.snap))
		}
	}
	latest := candidates[len(candidates)-1]
	assembled.GeneratedAt = latest.snap.GeneratedAt
	assembled.Executed = latest.snap.Executed
	return assembled, latest.path, skippedUnexecuted, nil
}

func LoadPhysicalSnapshot(path string) (*PhysicalSnapshot, bool, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, false, nil
		}
		return nil, false, err
	}
	var snap PhysicalSnapshot
	if err := json.Unmarshal(raw, &snap); err != nil {
		return nil, false, fmt.Errorf("invalid physical snapshot %s: %w", path, err)
	}
	if snap.Schemas == nil {
		snap.Schemas = make(map[string]SchemaSnapshot)
	}
	return &snap, true, nil
}

func SavePhysicalSnapshotAtomic(path string, snap *PhysicalSnapshot) error {
	if snap == nil {
		return fmt.Errorf("cannot save nil physical snapshot")
	}
	if snap.FormatVersion == 0 {
		snap.FormatVersion = PhysicalSnapshotFormatVersion
	}
	if strings.TrimSpace(snap.GeneratedAt) == "" {
		snap.GeneratedAt = time.Now().UTC().Format(time.RFC3339Nano)
	}

	data, err := json.MarshalIndent(snap, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')

	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".translatedtodb_snapshot_*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return nil
}

func columnToSnapshot(d Dialect, col dmodelcore.Column, isPK, isFK bool) ColumnSnapshot {
	sqlType := d.SQLType(col, isPK, isFK)
	nullable := col.Nullable
	if isPK {
		nullable = false
	}
	baseKind, parsedSize, parsedPrec, parsedScale := parseSQLTypeMeta(sqlType)
	size := col.Size
	if size == 0 && parsedSize > 0 {
		size = parsedSize
	}
	prec := col.Precision
	if prec == 0 && parsedPrec > 0 {
		prec = parsedPrec
	}
	scale := col.Scale
	if scale == 0 && parsedScale > 0 {
		scale = parsedScale
	}
	return ColumnSnapshot{
		Name:      col.ColumnName,
		SQLType:   sqlType,
		BaseKind:  baseKind,
		Size:      size,
		Precision: prec,
		Scale:     scale,
		Nullable:  nullable,
		Default:   strings.TrimSpace(col.Default),
		IsPK:      isPK,
		IsFK:      isFK,
	}
}

func parseSQLTypeMeta(sqlType string) (baseKind string, size, prec, scale int) {
	up := strings.ToUpper(strings.TrimSpace(sqlType))
	switch {
	case strings.HasPrefix(up, "VARCHAR(") || strings.HasPrefix(up, "CHARACTER VARYING("):
		baseKind = "string"
		if s := extractParenNums(up); len(s) >= 1 {
			size = s[0]
		}
	case up == "TEXT" || up == "TINYTEXT" || up == "MEDIUMTEXT" || up == "LONGTEXT" || up == "CLOB":
		baseKind = "string"
	case strings.HasPrefix(up, "TINYINT") || strings.HasPrefix(up, "SMALLINT") || strings.HasPrefix(up, "INTEGER") || strings.HasPrefix(up, "INT") || strings.HasPrefix(up, "BIGINT"):
		baseKind = "int"
	case strings.HasPrefix(up, "DECIMAL(") || strings.HasPrefix(up, "NUMERIC("):
		baseKind = "decimal"
		if s := extractParenNums(up); len(s) >= 1 {
			prec = s[0]
			if len(s) >= 2 {
				scale = s[1]
			}
		}
	case up == "REAL" || up == "FLOAT" || up == "DOUBLE" || up == "DOUBLE PRECISION":
		baseKind = "float"
	case up == "BOOLEAN" || up == "BOOL":
		baseKind = "bool"
	case up == "DATE":
		baseKind = "date"
	case up == "TIMESTAMP" || up == "TIMESTAMPTZ" || up == "DATETIME":
		baseKind = "timestamp"
	case up == "JSON" || up == "JSONB":
		baseKind = "json"
	case up == "BYTEA" || strings.HasPrefix(up, "VARBINARY") || strings.Contains(up, "BLOB"):
		baseKind = "binary"
	default:
		baseKind = strings.ToLower(up)
	}
	return
}

func extractParenNums(s string) []int {
	l := strings.IndexByte(s, '(')
	r := strings.IndexByte(s, ')')
	if l < 0 || r <= l+1 {
		return nil
	}
	parts := strings.Split(s[l+1:r], ",")
	out := make([]int, 0, len(parts))
	for _, p := range parts {
		if n, err := strconv.Atoi(strings.TrimSpace(p)); err == nil {
			out = append(out, n)
		}
	}
	return out
}

func BuildSchemaSnapshot(d Dialect, schema *dmodelcore.Schema) SchemaSnapshot {
	snap := SchemaSnapshot{
		ModelName: schema.ModelName,
		Tables:    make(map[string]TableSnapshot),
	}
	tenantCol := dmodelcore.GetTenantColName()
	for _, table := range schema.GetTables() {
		if table == nil || len(table.Columns) == 0 || table.FullTableName() == MANY_TO_MANY_FULLNAME {
			continue
		}
		if !strings.EqualFold(table.SchemaName, schema.Name) {
			continue
		}
		ts := TableSnapshot{
			Columns: make([]ColumnSnapshot, 0, len(table.Columns)),
			Comment: table.Comment,
		}
		for _, col := range table.Columns {
			ts.Columns = append(ts.Columns, columnToSnapshot(d, col, col.IsPK, col.IsFK))
		}
		for _, uniq := range table.Uniques {
			if len(uniq.FieldNames) == 0 {
				continue
			}
			fieldNames := slices.Clone(uniq.FieldNames)
			if table.IsTenanted() {
				hasTenant := false
				for _, fn := range fieldNames {
					if strings.EqualFold(fn, tenantCol) || strings.EqualFold(fn, "Tenant") || strings.EqualFold(fn, "TenantId") {
						hasTenant = true
						break
					}
				}
				if !hasTenant {
					fieldNames = append([]string{tenantCol}, fieldNames...)
				}
			}
			cName := strings.ToLower(fmt.Sprintf("%s_%s_idx", table.TableName, strings.Join(fieldNames, "_")))
			cols := make([]string, len(fieldNames))
			for i, fn := range fieldNames {
				if c, ok := table.GetColumn(fn, ""); ok {
					cols[i] = c.ColumnName
				} else {
					cols[i] = fn
				}
			}
			ts.Uniques = append(ts.Uniques, ConstraintSnapshot{Name: cName, Columns: cols})
		}
		for _, rel := range table.Relations {
			if rel.RelType != dmodelcore.BelongsTo || rel.ForeignKey == "" {
				continue
			}
			targetTable := rel.TargetTypeName
			if rel.TargetSchema != "" {
				targetTable = fmt.Sprintf("%s.%s", dmodelcore.ToSnakeCase(rel.TargetSchema), dmodelcore.ToSnakeCase(rel.TargetTypeName))
			}
			refCol := rel.References
			if refCol == "" {
				refCol = dmodelcore.ToSnakeCase(core.ID_ATTR_NAME)
			}
			ts.ForeignKeys = append(ts.ForeignKeys, FKSnapshot{
				Name:        fmt.Sprintf("fk_%s_%s", table.TableName, rel.ForeignKey),
				Column:      rel.ForeignKey,
				TargetTable: targetTable,
				RefColumn:   refCol,
			})
		}
		snap.Tables[table.TableName] = ts
	}
	return snap
}

func (e *RepositoryEngine) BuildOLAPSchemaSnapshot(ctx context.Context, schema *dmodelcore.Schema, destDialect Dialect) (map[string]OLAPSnapshot, core.Err) {
	if schema == nil || !IsOLAPEligibleSchema(schema.Name) {
		return nil, nil
	}
	if destDialect == nil {
		destDialect = e.dialect
	}
	allTablesMap, domainTables, cerr := e.collectOLAPTables(ctx, schema)
	if cerr != nil {
		return nil, cerr
	}
	out := make(map[string]OLAPSnapshot, len(domainTables))
	for _, tbl := range domainTables {
		if resolveOLAPTableKind(tbl) == shared.OLAPKindIgnore {
			continue
		}
		spec := e.buildOLAPTableSpec(tbl, allTablesMap)
		out[spec.TableName] = e.olapSpecToSnapshot(spec, destDialect)
	}
	return out, nil
}

func (e *RepositoryEngine) olapSpecToSnapshot(spec *olapTableSpec, destDialect Dialect) OLAPSnapshot {
	spoolCols := make([]ColumnSnapshot, 0, len(spec.Columns)+3)
	spoolCols = append(spoolCols, columnToSnapshot(e.dialect, olapSKColumn, true, false))
	for _, c := range spec.Columns {
		spoolCols = append(spoolCols, columnToSnapshot(e.dialect, c.Col, false, c.Col.IsFK))
	}
	spoolCols = append(spoolCols, columnToSnapshot(e.dialect, spoolAttemptsColumn, false, false))
	spoolCols = append(spoolCols, columnToSnapshot(e.dialect, spoolLastErrorColumn, false, false))

	targetCols := make([]ColumnSnapshot, 0, len(spec.Columns)+2)
	targetCols = append(targetCols, columnToSnapshot(destDialect, olapSKColumn, true, false))
	for _, c := range spec.Columns {
		targetCols = append(targetCols, columnToSnapshot(destDialect, c.Col, false, c.Col.IsFK))
	}
	targetCols = append(targetCols, columnToSnapshot(destDialect, olapSourceSpoolSKColumn, false, true))

	idxSpecs := e.buildOLAPIndexSpecs(spec)
	idxs := make([]IndexSnapshot, 0, len(idxSpecs))
	for _, idx := range idxSpecs {
		idxs = append(idxs, IndexSnapshot{
			Name:        idx.Name,
			KeyCols:     slices.Clone(idx.Cols),
			IncludeCols: slices.Clone(idx.IncludeCols),
		})
	}

	trgStmts := e.buildOLAPTriggersDDL(spec)
	sum := sha256.Sum256([]byte(strings.Join(trgStmts, "\n")))

	return OLAPSnapshot{
		SpoolTableName: spec.SpoolTableName,
		SpoolColumns:   spoolCols,
		TargetColumns:  targetCols,
		Indexes:        idxs,
		TriggerSHA256:  hex.EncodeToString(sum[:]),
	}
}

func stringTypeRank(sqlType string) (rank int, varcharLen int) {
	up := strings.ToUpper(strings.TrimSpace(sqlType))
	switch {
	case strings.HasPrefix(up, "VARCHAR(") || strings.HasPrefix(up, "CHARACTER VARYING("):
		if nums := extractParenNums(up); len(nums) > 0 {
			return 1, nums[0]
		}
		return 1, 255
	case up == "TINYTEXT":
		return 1, 255
	case up == "TEXT":
		return 2, 0
	case up == "MEDIUMTEXT":
		return 3, 0
	case up == "LONGTEXT" || up == "CLOB":
		return 4, 0
	default:
		return 0, 0
	}
}

func intTypeRank(sqlType string) int {
	up := strings.ToUpper(strings.TrimSpace(sqlType))
	switch {
	case strings.HasPrefix(up, "TINYINT"):
		return 1
	case strings.HasPrefix(up, "SMALLINT"):
		return 2
	case strings.HasPrefix(up, "INTEGER") || strings.HasPrefix(up, "INT"):
		return 3
	case strings.HasPrefix(up, "BIGINT"):
		return 4
	default:
		return 0
	}
}

func floatTypeRank(sqlType string) int {
	up := strings.ToUpper(strings.TrimSpace(sqlType))
	switch up {
	case "REAL", "FLOAT":
		return 1
	case "DOUBLE", "DOUBLE PRECISION":
		return 2
	default:
		return 0
	}
}

// ClassifyColumnChange determines whether a column definition changed and whether the
// change is a strictly safe widening (or must be rejected fail-fast as narrowing/incompatible).
func ClassifyColumnChange(prev, curr ColumnSnapshot) (changed bool, safe bool, reason string) {
	typeChanged := !strings.EqualFold(strings.TrimSpace(prev.SQLType), strings.TrimSpace(curr.SQLType))
	nullChanged := prev.Nullable != curr.Nullable
	defChanged := strings.TrimSpace(prev.Default) != strings.TrimSpace(curr.Default)
	if !typeChanged && !nullChanged && !defChanged {
		return false, true, ""
	}

	if prev.Nullable && !curr.Nullable {
		return true, false, fmt.Sprintf("tightening NULL -> NOT NULL on column %q is not allowed in delta", curr.Name)
	}

	if typeChanged {
		// Permit safe widening from legacy MariaDB UUID columns to VARCHAR(>=36) / TEXT
		if prev.BaseKind == "uuid" && curr.BaseKind == "string" {
			cRank, cLen := stringTypeRank(curr.SQLType)
			if cRank >= 2 || (cRank == 1 && cLen >= 36) {
				return true, true, ""
			}
			return true, false, fmt.Sprintf("column narrowing on %q: %s -> %s", curr.Name, prev.SQLType, curr.SQLType)
		}
		if prev.BaseKind != curr.BaseKind {
			return true, false, fmt.Sprintf("incompatible type change on column %q: %s -> %s", curr.Name, prev.SQLType, curr.SQLType)
		}
		switch curr.BaseKind {
		case "string":
			pRank, pLen := stringTypeRank(prev.SQLType)
			cRank, cLen := stringTypeRank(curr.SQLType)
			if pRank == 0 || cRank == 0 {
				return true, false, fmt.Sprintf("unsupported string type change on column %q: %s -> %s", curr.Name, prev.SQLType, curr.SQLType)
			}
			if cRank < pRank || (cRank == 1 && pRank == 1 && cLen < pLen) {
				return true, false, fmt.Sprintf("column narrowing on %q: %s -> %s", curr.Name, prev.SQLType, curr.SQLType)
			}
		case "int":
			pRank := intTypeRank(prev.SQLType)
			cRank := intTypeRank(curr.SQLType)
			if pRank == 0 || cRank == 0 || cRank < pRank {
				return true, false, fmt.Sprintf("integer narrowing on %q: %s -> %s", curr.Name, prev.SQLType, curr.SQLType)
			}
		case "float":
			pRank := floatTypeRank(prev.SQLType)
			cRank := floatTypeRank(curr.SQLType)
			if pRank == 0 || cRank == 0 || cRank < pRank {
				return true, false, fmt.Sprintf("float narrowing on %q: %s -> %s", curr.Name, prev.SQLType, curr.SQLType)
			}
		case "decimal":
			pIntDigits := prev.Precision - prev.Scale
			cIntDigits := curr.Precision - curr.Scale
			if curr.Scale < prev.Scale || cIntDigits < pIntDigits {
				return true, false, fmt.Sprintf("decimal narrowing on %q: %s -> %s", curr.Name, prev.SQLType, curr.SQLType)
			}
		default:
			return true, false, fmt.Sprintf("unsupported type change on column %q: %s -> %s", curr.Name, prev.SQLType, curr.SQLType)
		}
	}

	return true, true, ""
}

// MergeRetainedSnapshot merges curr on top of prev, preserving any previously existing
// schemas, tables, or columns that were removed from Go structs with Retained=true,
// and preserving OLAP snapshots when running an OLTP-only pass (includeOLAP=false).
func MergeRetainedSnapshot(prev, curr *PhysicalSnapshot, includeOLAP bool) *PhysicalSnapshot {
	if curr == nil {
		return prev
	}
	merged := NewPhysicalSnapshot(curr.OLTPDialect, curr.OLAPDialect)
	if !includeOLAP && prev != nil && merged.OLAPDialect == "" {
		merged.OLAPDialect = prev.OLAPDialect
	}

	for sName, cSchema := range curr.Schemas {
		outSchema := SchemaSnapshot{
			ModelName: cSchema.ModelName,
			Tables:    make(map[string]TableSnapshot, len(cSchema.Tables)),
		}
		var pSchema SchemaSnapshot
		hasPrevSchema := false
		if prev != nil {
			pSchema, hasPrevSchema = prev.Schemas[sName]
		}

		for tName, cTbl := range cSchema.Tables {
			if hasPrevSchema {
				if pTbl, ok := pSchema.Tables[tName]; ok {
					cTbl = mergeRetainedTable(pTbl, cTbl)
				}
			}
			outSchema.Tables[tName] = cTbl
		}
		if hasPrevSchema {
			for tName, pTbl := range pSchema.Tables {
				if _, exists := outSchema.Tables[tName]; !exists {
					pTbl.Retained = true
					outSchema.Tables[tName] = pTbl
				}
			}
		}

		if includeOLAP {
			if len(cSchema.OLAP) > 0 || (hasPrevSchema && len(pSchema.OLAP) > 0) {
				outSchema.OLAP = make(map[string]OLAPSnapshot)
				for otName, cOlap := range cSchema.OLAP {
					if hasPrevSchema {
						if pOlap, ok := pSchema.OLAP[otName]; ok {
							cOlap.SpoolColumns = mergeRetainedColumns(pOlap.SpoolColumns, cOlap.SpoolColumns, true)
							cOlap.TargetColumns = mergeRetainedColumns(pOlap.TargetColumns, cOlap.TargetColumns, true)
						}
					}
					outSchema.OLAP[otName] = cOlap
				}
				if hasPrevSchema {
					for otName, pOlap := range pSchema.OLAP {
						if _, exists := outSchema.OLAP[otName]; !exists {
							pOlap.Retained = true
							outSchema.OLAP[otName] = pOlap
						}
					}
				}
			}
		} else if hasPrevSchema && len(pSchema.OLAP) > 0 {
			outSchema.OLAP = pSchema.OLAP
		}

		merged.Schemas[sName] = outSchema
	}

	if prev != nil {
		for sName, pSchema := range prev.Schemas {
			if _, exists := merged.Schemas[sName]; exists {
				continue
			}
			retSchema := SchemaSnapshot{
				ModelName: pSchema.ModelName,
				Tables:    make(map[string]TableSnapshot, len(pSchema.Tables)),
			}
			for tName, pTbl := range pSchema.Tables {
				pTbl.Retained = true
				retSchema.Tables[tName] = pTbl
			}
			if len(pSchema.OLAP) > 0 {
				retSchema.OLAP = make(map[string]OLAPSnapshot, len(pSchema.OLAP))
				for otName, pOlap := range pSchema.OLAP {
					pOlap.Retained = true
					retSchema.OLAP[otName] = pOlap
				}
			}
			merged.Schemas[sName] = retSchema
		}
	}

	return merged
}

func mergeRetainedTable(prev, curr TableSnapshot) TableSnapshot {
	curr.Columns = mergeRetainedColumns(prev.Columns, curr.Columns, true)
	curr.Uniques = mergeRetainedUniques(prev.Uniques, curr.Uniques)
	curr.ForeignKeys = mergeRetainedFKs(prev.ForeignKeys, curr.ForeignKeys)
	return curr
}

func mergeRetainedUniques(prevUniqs, currUniqs []ConstraintSnapshot) []ConstraintSnapshot {
	out := make([]ConstraintSnapshot, 0, len(currUniqs)+len(prevUniqs))
	seen := make(map[string]bool, len(currUniqs))
	for _, u := range currUniqs {
		seen[strings.ToLower(u.Name)] = true
		out = append(out, u)
	}
	for _, p := range prevUniqs {
		if seen[strings.ToLower(p.Name)] {
			continue
		}
		p.Retained = true
		out = append(out, p)
	}
	return out
}

func mergeRetainedFKs(prevFKs, currFKs []FKSnapshot) []FKSnapshot {
	out := make([]FKSnapshot, 0, len(currFKs)+len(prevFKs))
	seen := make(map[string]bool, len(currFKs))
	for _, fk := range currFKs {
		seen[strings.ToLower(fk.Name)] = true
		out = append(out, fk)
	}
	for _, p := range prevFKs {
		if seen[strings.ToLower(p.Name)] {
			continue
		}
		p.Retained = true
		out = append(out, p)
	}
	return out
}

func mergeRetainedColumns(prevCols, currCols []ColumnSnapshot, relaxLiveNotNull bool) []ColumnSnapshot {
	out := make([]ColumnSnapshot, 0, len(currCols)+len(prevCols))
	seen := make(map[string]bool, len(currCols))
	for _, c := range currCols {
		seen[strings.ToLower(c.Name)] = true
		out = append(out, c)
	}
	for _, p := range prevCols {
		if seen[strings.ToLower(p.Name)] {
			continue
		}
		p.Retained = true
		if relaxLiveNotNull && !p.Nullable && strings.TrimSpace(p.Default) == "" {
			p.Nullable = true
		}
		out = append(out, p)
	}
	return out
}

func equalIndexSnapshots(a, b []IndexSnapshot) bool {
	if len(a) != len(b) {
		return false
	}
	byName := make(map[string]IndexSnapshot, len(a))
	for _, x := range a {
		byName[strings.ToLower(x.Name)] = x
	}
	for _, y := range b {
		x, ok := byName[strings.ToLower(y.Name)]
		if !ok {
			return false
		}
		if !reflect.DeepEqual(x.KeyCols, y.KeyCols) || !reflect.DeepEqual(x.IncludeCols, y.IncludeCols) {
			return false
		}
	}
	return true
}
