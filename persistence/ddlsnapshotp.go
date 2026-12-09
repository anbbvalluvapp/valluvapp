package persistence

import (
	"crypto/sha256"
	"encoding/hex"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"
	"valluvapp/dmodelcore"
)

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
