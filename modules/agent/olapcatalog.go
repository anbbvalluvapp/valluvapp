package agent

import (
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

const (
	OLAPToolKindSQL  = "sql"
	OLAPToolKindCube = "cube"
)

// OLAPCatalogFile is the unified stdlib JSON catalog envelope carrying both
// standalone bespoke SQL tools ("kind": "sql") and composable single-table additive cubes ("kind": "cube").
type OLAPCatalogFile struct {
	Module string                `json:"module,omitempty"`
	Tools  []OLAPCatalogToolSpec `json:"tools"`
}

// OLAPCatalogToolSpec defines a single analytical tool or cube inside an OLAP JSON catalog.
type OLAPCatalogToolSpec struct {
	Name             string                           `json:"name"`
	Kind             string                           `json:"kind,omitempty"` // "sql" (default) | "cube"
	Module           string                           `json:"module,omitempty"`
	Title            string                           `json:"title,omitempty"`
	Category         string                           `json:"category,omitempty"`
	Description      string                           `json:"description"`
	SamplePrompt     string                           `json:"sample_prompt,omitempty"`
	Entity           string                           `json:"entity,omitempty"`
	Grain            string                           `json:"grain,omitempty"`
	Tags             []string                         `json:"tags,omitempty"`
	Roles            []string                         `json:"roles,omitempty"`
	UIRepresentation string                           `json:"ui_representation,omitempty"`
	UIConfig         map[string]string                `json:"ui_config,omitempty"`
	Defaults         map[string]string                `json:"defaults,omitempty"`
	ScopeBindings    map[string]string                `json:"scope_bindings,omitempty"`
	PeriodPolicy     string                           `json:"period_policy,omitempty"`
	PeriodKind       string                           `json:"period_kind,omitempty"`
	PeriodColumn     string                           `json:"period_column,omitempty"`
	ScopeColumns     string                           `json:"scope_columns,omitempty"`
	ScopeNormalized  bool                             `json:"scope_normalized,omitempty"`
	ParamMeta        map[string]AnalyticToolParamMeta `json:"param_meta,omitempty"`

	// Standalone SQL tool fields ("kind": "sql").
	// SQLByDialect uses canonical "postgres" and "mysql" keys ("mysql" serves both MySQL and MariaDB via normalizeDialectName).
	SQL          string            `json:"sql,omitempty"`
	SQLByDialect map[string]string `json:"sql_by_dialect,omitempty"`

	// Composable single-table additive cube fields ("kind": "cube")
	Cube *OLAPCubeSpec `json:"cube,omitempty"`
}

// OLAPCubeSpec defines a single-table, additive-only composable analytical cube.
// Enforces zero 1:N joins (single table only) and additive-only measures (COUNT, SUM, MIN, MAX).
type OLAPCubeSpec struct {
	Table          string                       `json:"table"`
	BaseWhere      []string                     `json:"base_where"`
	MaxDims        int                          `json:"max_dims,omitempty"`
	DefaultDim     string                       `json:"default_dim"`
	DefaultLimit   int                          `json:"default_limit,omitempty"`
	DimensionOrder []string                     `json:"dimension_order,omitempty"`
	Dimensions     map[string]OLAPCubeDimension `json:"dimensions"`
	MeasureOrder   []string                     `json:"measure_order,omitempty"`
	Measures       map[string]OLAPCubeMeasure   `json:"measures"`
}

// OLAPCubeDimension defines one allowed GROUP BY dimension inside a cube.
type OLAPCubeDimension struct {
	Label        string `json:"label"`
	Kind         string `json:"kind,omitempty"` // "" | "year_month"
	Column       string `json:"column,omitempty"`
	Select       string `json:"select,omitempty"`
	Group        string `json:"group,omitempty"`
	OrderCol     string `json:"order_col,omitempty"`
	OrderDir     string `json:"order_dir,omitempty"` // "ASC" | "DESC"
	DefaultLimit int    `json:"default_limit,omitempty"`
	Viz          string `json:"viz,omitempty"`
}

// OLAPCubeMeasure defines one allowed additive measure inside a cube.
type OLAPCubeMeasure struct {
	Agg             string `json:"agg"` // COUNT | SUM | MIN | MAX
	Column          string `json:"column,omitempty"`
	Expr            string `json:"expr,omitempty"`
	Scale           int    `json:"scale,omitempty"`
	DefaultSelected bool   `json:"default_selected,omitempty"`
	Primary         bool   `json:"primary,omitempty"`
}

// ListEmbeddedOLAPCatalogSpecs parses all embedded olap_catalog_*.json resources
// for offline i18n key extraction without requiring a database connection.
func ListEmbeddedOLAPCatalogSpecs() ([]OLAPCatalogToolSpec, error) {
	entries, err := embeddedResources.ReadDir("resources")
	if err != nil {
		return nil, err
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	var out []OLAPCatalogToolSpec
	for _, e := range entries {
		name := e.Name()
		if !strings.HasPrefix(name, "olap_catalog_") || !strings.HasSuffix(name, ".json") {
			continue
		}
		mod := strings.TrimSuffix(strings.TrimPrefix(name, "olap_catalog_"), ".json")
		f, err := embeddedResources.Open("resources/" + name)
		if err != nil {
			return nil, err
		}
		specs, cerr := parseOLAPCatalogJSON(f, mod)
		_ = f.Close()
		if cerr != nil {
			return nil, cerr
		}
		out = append(out, specs...)
	}
	return out, nil
}

// ListOLAPCatalogSpecsFromDir walks dir for custom olap_catalog*.json files and parses
// their tool specifications for offline i18n key extraction.
func ListOLAPCatalogSpecsFromDir(dir string) ([]OLAPCatalogToolSpec, error) {
	cleanDir := strings.TrimSpace(dir)
	if cleanDir == "" {
		return nil, nil
	}
	var jsonPaths []string
	if err := filepath.WalkDir(cleanDir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			return nil
		}
		name := strings.ToLower(d.Name())
		if strings.HasPrefix(name, "olap_catalog") && strings.HasSuffix(name, ".json") {
			jsonPaths = append(jsonPaths, path)
		}
		return nil
	}); err != nil {
		return nil, err
	}
	sort.Strings(jsonPaths)
	var out []OLAPCatalogToolSpec
	for _, p := range jsonPaths {
		f, err := os.Open(p)
		if err != nil {
			return nil, err
		}
		base := strings.TrimSuffix(filepath.Base(p), filepath.Ext(p))
		mod := strings.TrimPrefix(base, "olap_catalog_")
		if mod == base {
			mod = ""
		}
		specs, cerr := parseOLAPCatalogJSON(f, mod)
		_ = f.Close()
		if cerr != nil {
			return nil, cerr
		}
		out = append(out, specs...)
	}
	return out, nil
}

// ExtractSQLOutputAliases extracts the top-level output column names/aliases from a read-only
// SELECT query (skipping leading WITH CTEs and ignoring nested parenthesized AS expressions like CAST(x AS DECIMAL)).
func ExtractSQLOutputAliases(sqlStr string) []string {
	s := skipLeadingSQLTrivia(sqlStr, 0)
	if s >= len(sqlStr) {
		return nil
	}
	if hasSQLWordAt(sqlStr, s, "WITH") {
		s = skipCTEs(sqlStr, s+4)
		s = skipLeadingSQLTrivia(sqlStr, s)
	}
	if !hasSQLWordAt(sqlStr, s, "SELECT") {
		return nil
	}
	s = skipLeadingSQLTrivia(sqlStr, s+6)
	if hasSQLWordAt(sqlStr, s, "DISTINCT") {
		s = skipLeadingSQLTrivia(sqlStr, s+8)
	} else if hasSQLWordAt(sqlStr, s, "ALL") {
		s = skipLeadingSQLTrivia(sqlStr, s+3)
	}

	projStart := s
	projEnd := -1
	depth := 0
	for i := s; i < len(sqlStr); {
		if next, skipped := skipSQLQuotedOrComment(sqlStr, i); skipped {
			i = next
			continue
		}
		switch sqlStr[i] {
		case '(':
			depth++
			i++
		case ')':
			if depth > 0 {
				depth--
			}
			i++
		default:
			if depth == 0 && hasSQLWordAt(sqlStr, i, "FROM") {
				projEnd = i
				i = len(sqlStr)
				continue
			}
			i++
		}
	}
	if projEnd < 0 {
		projEnd = len(sqlStr)
	}

	var exprs []string
	segStart := projStart
	depth = 0
	for i := projStart; i < projEnd; {
		if next, skipped := skipSQLQuotedOrComment(sqlStr, i); skipped {
			i = next
			continue
		}
		switch sqlStr[i] {
		case '(':
			depth++
			i++
		case ')':
			if depth > 0 {
				depth--
			}
			i++
		case ',':
			if depth == 0 {
				exprs = append(exprs, sqlStr[segStart:i])
				segStart = i + 1
			}
			i++
		default:
			i++
		}
	}
	if segStart < projEnd {
		exprs = append(exprs, sqlStr[segStart:projEnd])
	}

	aliases := make([]string, 0, len(exprs))
	seen := make(map[string]bool, len(exprs))
	for _, expr := range exprs {
		if alias := extractProjectionAlias(expr); alias != "" && !seen[alias] {
			seen[alias] = true
			aliases = append(aliases, alias)
		}
	}
	return aliases
}
