package agent

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"valluvapp/core"
	"valluvapp/persistence"
)

const (
	OLAPToolKindSQL  = "sql"
	OLAPToolKindCube = "cube"
)

var (
	validCubeAggregations = map[string]bool{
		"COUNT": true,
		"SUM":   true,
		"MIN":   true,
		"MAX":   true,
	}
	reForbiddenCubeExpr = regexp.MustCompile(`(?i)\b(SELECT|FROM|JOIN|UNION|INTERSECT|EXCEPT|WITH|OVER|DISTINCT|AVG)\b`)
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

func parseOLAPCatalogJSON(r io.Reader, defaultModule string) ([]OLAPCatalogToolSpec, core.Err) {
	rawBytes, err := io.ReadAll(r)
	if err != nil {
		return nil, core.AsErr(ErrAnalyticsToolInvalid, fmt.Sprintf("failed reading OLAP JSON catalog: %v", err))
	}
	dec := json.NewDecoder(bytes.NewReader(rawBytes))
	dec.DisallowUnknownFields()

	var catalog OLAPCatalogFile
	if err := dec.Decode(&catalog); err != nil {
		return nil, core.AsErr(ErrAnalyticsToolInvalid, fmt.Sprintf("invalid OLAP JSON catalog schema: %v", err))
	}
	fileMod := strings.TrimSpace(catalog.Module)
	if fileMod == "" {
		fileMod = strings.TrimSpace(defaultModule)
	}
	for i := range catalog.Tools {
		if strings.TrimSpace(catalog.Tools[i].Module) == "" {
			catalog.Tools[i].Module = fileMod
		}
	}
	return catalog.Tools, nil
}

func resolveCatalogToolSQL(spec OLAPCatalogToolSpec, normDialect string) string {
	if len(spec.SQLByDialect) > 0 {
		for k, v := range spec.SQLByDialect {
			if normalizeDialectName(k) == normDialect && strings.TrimSpace(v) != "" {
				return strings.TrimSpace(v)
			}
		}
	}
	return strings.TrimSpace(spec.SQL)
}

func buildAnalyticToolsFromJSONSpecs(specs []OLAPCatalogToolSpec, normDialect string, dialect persistence.Dialect) (map[string]*AnalyticTool, core.Err) {
	out := make(map[string]*AnalyticTool, len(specs))
	for _, spec := range specs {
		tool, cerr := buildValidatedAnalyticToolFromJSON(spec, normDialect, dialect)
		if cerr != nil {
			return nil, cerr
		}
		out[tool.Name] = tool
	}
	return out, nil
}

func buildValidatedAnalyticToolFromJSON(spec OLAPCatalogToolSpec, normDialect string, dialect persistence.Dialect) (*AnalyticTool, core.Err) {
	name := strings.TrimSpace(spec.Name)
	desc := strings.TrimSpace(spec.Description)
	if name == "" || desc == "" {
		return nil, core.AsErr(ErrAnalyticsToolInvalid, fmt.Sprintf("JSON catalog tool %q must define both name and description", name))
	}
	kind := strings.ToLower(strings.TrimSpace(spec.Kind))
	if kind == "" {
		if spec.Cube != nil {
			kind = OLAPToolKindCube
		} else {
			kind = OLAPToolKindSQL
		}
	}
	if kind != OLAPToolKindSQL && kind != OLAPToolKindCube {
		return nil, core.AsErr(ErrAnalyticsToolInvalid, fmt.Sprintf("tool %q has unsupported kind %q (expected sql or cube)", name, kind))
	}

	uiRep := strings.ToLower(strings.TrimSpace(spec.UIRepresentation))
	if uiRep == "" || uiRep == "table" {
		if kind == OLAPToolKindCube {
			uiRep = "bar"
		} else {
			uiRep = "grid"
		}
	}
	if !validUIRepresentations[uiRep] {
		return nil, core.AsErr(ErrAnalyticsToolInvalid, fmt.Sprintf("tool %q has unsupported ui_representation %q", name, uiRep))
	}

	var sqlStr string
	var userParams, sysParams []string
	var cubeCopy *OLAPCubeSpec

	if kind == OLAPToolKindCube {
		if spec.Cube == nil {
			return nil, core.AsErr(ErrAnalyticsToolInvalid, fmt.Sprintf("cube tool %q must define cube metadata", name))
		}
		cCopy, cerr := validateAndNormalizeCubeSpec(name, spec.Cube)
		if cerr != nil {
			return nil, cerr
		}
		cubeCopy = cCopy
		_, sysParams = extractNamedParams(strings.Join(cubeCopy.BaseWhere, " AND "))
		if !slices.Contains(sysParams, "_tenant_mnemonic") && !slices.Contains(sysParams, "_tenant_id") {
			return nil, core.AsErr(ErrAnalyticsUnsafeSQL, fmt.Sprintf("cube tool %q base_where must bind :_tenant_mnemonic or :_tenant_id", name))
		}
		userParams = []string{"group_by", "measures", "limit"}
	} else {
		sqlStr = resolveCatalogToolSQL(spec, normDialect)
		if sqlStr == "" {
			return nil, core.AsErr(ErrAnalyticsToolInvalid, fmt.Sprintf("tool %q must define sql or sql_by_dialect[%s]", name, normDialect))
		}
		if err := validateReadOnlySQL(name, sqlStr); err != nil {
			return nil, err
		}
		userParams, sysParams = extractNamedParams(sqlStr)
		if !slices.Contains(sysParams, "_tenant_mnemonic") && !slices.Contains(sysParams, "_tenant_id") {
			return nil, core.AsErr(ErrAnalyticsUnsafeSQL, fmt.Sprintf("tool %q SQL must bind :_tenant_mnemonic or :_tenant_id for tenant isolation", name))
		}
	}

	sqlUserParams := slices.Clone(userParams)
	modName := strings.TrimSpace(spec.Module)
	defaults := cloneStringMap(spec.Defaults)
	scopeBindings := cloneStringMap(spec.ScopeBindings)
	scopeColsRaw, scopeColsParsed, cerr := parseScopeColumnsProp(spec.ScopeColumns)
	if cerr != nil {
		return nil, cerr
	}

	periodPolicyRaw := strings.ToLower(strings.TrimSpace(spec.PeriodPolicy))
	periodColRaw := strings.TrimSpace(spec.PeriodColumn)
	periodKind, pkErr := normalizePeriodKind(spec.PeriodKind)
	if pkErr != nil {
		return nil, pkErr
	}
	if periodPolicyRaw == "none" || strings.EqualFold(periodColRaw, "none") {
		periodKind = OLAPPeriodKindNone
	}
	entityName := strings.TrimSpace(spec.Entity)

	sqlHasExplicitTemporal := slices.Contains(sqlUserParams, "start_date") ||
		slices.Contains(sqlUserParams, "end_date") ||
		slices.Contains(sqlUserParams, "as_of_date")
	if !sqlHasExplicitTemporal {
		for _, up := range sqlUserParams {
			if pm, ok := spec.ParamMeta[up]; ok {
				r := strings.ToLower(strings.TrimSpace(pm.Role))
				if r == "period_start" || r == "period_end" || r == "as_of_date" {
					sqlHasExplicitTemporal = true
					break
				}
			}
		}
	}

	dynamicPeriod := false
	periodCol := periodColRaw
	if !sqlHasExplicitTemporal && periodKind != OLAPPeriodKindNone {
		dynamicPeriod = true
		if periodKind == OLAPPeriodKindEvent {
			if periodCol == "" {
				periodCol = defaultOLAPPeriodColumn
			}
			if err := validatePeriodColumn(periodCol); err != nil {
				return nil, err
			}
		} else if periodKind == OLAPPeriodKindRange && periodCol == "" {
			periodCol = "olap_eff_from"
		}
		if !slices.Contains(userParams, "start_date") {
			userParams = append(userParams, "start_date")
		}
		if !slices.Contains(userParams, "end_date") {
			userParams = append(userParams, "end_date")
		}
	} else if periodKind == OLAPPeriodKindNone {
		periodCol = ""
	}

	var dynamicScopeCols map[string][][]string
	if len(scopeColsParsed) > 0 {
		scopeKeys := make([]string, 0, len(scopeColsParsed))
		for k := range scopeColsParsed {
			scopeKeys = append(scopeKeys, k)
		}
		sort.Strings(scopeKeys)
		for _, p := range scopeKeys {
			if slices.Contains(sqlUserParams, p) {
				continue
			}
			if dynamicScopeCols == nil {
				dynamicScopeCols = make(map[string][][]string, len(scopeKeys))
			}
			dynamicScopeCols[p] = scopeColsParsed[p]
			if !slices.Contains(userParams, p) {
				userParams = append(userParams, p)
			}
			if _, hasBind := scopeBindings[p]; !hasBind {
				switch strings.ToLower(p) {
				case "states", "branches", "facilities", "departments":
					if scopeBindings == nil {
						scopeBindings = make(map[string]string)
					}
					scopeBindings[p] = p
				}
			}
		}
	}

	if kind == OLAPToolKindSQL {
		if mErr := validateDynamicSQLMarkers(name, sqlStr, dynamicPeriod || len(dynamicScopeCols) > 0); mErr != nil {
			return nil, mErr
		}
	}
	if eErr := validateToolEntityMetadata(dialect, name, modName, entityName, periodCol, periodKind, scopeColsParsed); eErr != nil {
		return nil, eErr
	}
	if cubeCopy != nil {
		if cErr := validateCubeEntityColumns(dialect, name, modName, entityName, cubeCopy); cErr != nil {
			return nil, cErr
		}
	}

	// Synthesize cube defaults & parameter metadata before merging explicit overrides
	attrs := make(map[string]string)
	if periodPolicyRaw != "" {
		attrs["period_policy"] = periodPolicyRaw
	}
	for pName, pm := range spec.ParamMeta {
		lp := strings.ToLower(strings.TrimSpace(pName))
		if pm.Role != "" {
			attrs["param."+lp+".role"] = pm.Role
		}
		if pm.Type != "" {
			attrs["param."+lp+".type"] = pm.Type
		}
		if len(pm.Values) > 0 {
			attrs["param."+lp+".values"] = strings.Join(pm.Values, ",")
		}
		if pm.Desc != "" {
			attrs["param."+lp+".desc"] = pm.Desc
		}
	}
	if cubeCopy != nil {
		if defaults == nil {
			defaults = make(map[string]string)
		}
		if defaults["group_by"] == "" {
			defaults["group_by"] = cubeCopy.DefaultDim
		}
		if defaults["limit"] == "" && cubeCopy.DefaultLimit > 0 {
			defaults["limit"] = strconv.Itoa(cubeCopy.DefaultLimit)
		}
		if attrs["param.group_by.values"] == "" {
			attrs["param.group_by.values"] = strings.Join(cubeCopy.DimensionOrder, ",")
		}
		if attrs["param.group_by.type"] == "" {
			attrs["param.group_by.type"] = "string"
		}
		if attrs["param.group_by.desc"] == "" {
			attrs["param.group_by.desc"] = fmt.Sprintf("1 to %d comma-separated dimension(s) to group by (%s).", cubeCopy.MaxDims, strings.Join(cubeCopy.DimensionOrder, ", "))
		}
		if attrs["param.measures.values"] == "" {
			attrs["param.measures.values"] = strings.Join(cubeCopy.MeasureOrder, ",")
		}
		if attrs["param.measures.type"] == "" {
			attrs["param.measures.type"] = "string"
		}
		if attrs["param.measures.desc"] == "" {
			attrs["param.measures.desc"] = fmt.Sprintf("Optional comma-separated measures (%s).", strings.Join(cubeCopy.MeasureOrder, ", "))
		}
		if attrs["param.limit.type"] == "" {
			attrs["param.limit.type"] = "int"
		}
		if attrs["param.limit.desc"] == "" {
			attrs["param.limit.desc"] = "Optional maximum number of grouped rows to return."
		}
	}

	paramMeta, periodPolicy := buildAnalyticToolParamMeta(userParams, attrs, defaults, scopeBindings, dynamicPeriod, dynamicScopeCols)

	paramProps := make(map[string]any, len(userParams))
	for _, up := range userParams {
		pSchema := map[string]any{"type": "string"}
		if pm, ok := paramMeta[up]; ok {
			if pm.Type == "int" || pm.Type == "float" {
				pSchema["type"] = "number"
			}
			if len(pm.Values) > 0 {
				pSchema["enum"] = pm.Values
			}
			if pm.Desc != "" {
				pSchema["description"] = pm.Desc
			}
		}
		if def, ok := defaults[up]; ok && def != "" {
			pSchema["default"] = def
		}
		paramProps[up] = pSchema
	}

	var examples []string
	if sp := strings.TrimSpace(spec.SamplePrompt); sp != "" {
		examples = []string{sp}
	}
	title := strings.TrimSpace(spec.Title)
	if title == "" {
		title = humanizeToolName(name)
	}

	tool := &AnalyticTool{
		Tool: Tool{
			Name:        name,
			Module:      modName,
			Category:    strings.TrimSpace(spec.Category),
			Description: desc,
			Parameters: map[string]any{
				"type":       "object",
				"properties": paramProps,
			},
			Examples: examples,
			Endpoint: "/agent/aa/execute",
			Method:   http.MethodPost,
		},
		Kind:             kind,
		Title:            title,
		SamplePrompt:     strings.TrimSpace(spec.SamplePrompt),
		SQL:              sqlStr,
		Cube:             cubeCopy,
		UIRepresentation: uiRep,
		UIConfig:         cloneStringMap(spec.UIConfig),
		UserParams:       userParams,
		SystemParams:     sysParams,
		AllowedRoles:     slices.Clone(spec.Roles),
		Defaults:         defaults,
		ScopeBindings:    scopeBindings,
		Tags:             slices.Clone(spec.Tags),
		Grain:            strings.ToLower(strings.TrimSpace(spec.Grain)),
		PeriodPolicy:     periodPolicy,
		PeriodKind:       periodKind,
		PeriodColumn:     periodCol,
		Entity:           entityName,
		ScopeColumns:     scopeColsRaw,
		ScopeNormalized:  spec.ScopeNormalized,
		DynamicPeriod:    dynamicPeriod,
		DynamicScopeCols: dynamicScopeCols,
		ParamMeta:        paramMeta,
	}

	// Boot-time dry compile across every cube dimension and all measures to verify
	// dialect SQL generation and read-only safety immediately.
	if cubeCopy != nil && dialect != nil {
		allMeasures := strings.Join(cubeCopy.MeasureOrder, ",")
		for _, dimKey := range cubeCopy.DimensionOrder {
			drySQL, _, _, _, cerr := compileCubeSQL(tool, map[string]any{
				"group_by": dimKey,
				"measures": allMeasures,
			}, dialect)
			if cerr != nil {
				return nil, cerr
			}
			if err := validateReadOnlySQL(name, drySQL); err != nil {
				return nil, err
			}
		}
	}

	return tool, nil
}

func validateAndNormalizeCubeSpec(toolName string, in *OLAPCubeSpec) (*OLAPCubeSpec, core.Err) {
	if in == nil {
		return nil, core.AsErr(ErrAnalyticsToolInvalid, fmt.Sprintf("cube %q specification is nil", toolName))
	}
	table := strings.TrimSpace(in.Table)
	if table == "" || !reSafeSQLColumnIdent.MatchString(table) {
		return nil, core.AsErr(ErrAnalyticsUnsafeSQL, fmt.Sprintf("cube %q table %q must be a single schema.table identifier (no joins allowed)", toolName, in.Table))
	}
	if len(in.BaseWhere) == 0 {
		return nil, core.AsErr(ErrAnalyticsUnsafeSQL, fmt.Sprintf("cube %q must declare base_where with tenant isolation predicate", toolName))
	}
	baseWhere := make([]string, 0, len(in.BaseWhere))
	for _, cond := range in.BaseWhere {
		c := strings.TrimSpace(cond)
		if c == "" {
			continue
		}
		if err := validateCubeExprSafety(toolName, "base_where", c, false); err != nil {
			return nil, err
		}
		baseWhere = append(baseWhere, c)
	}
	if len(baseWhere) == 0 {
		return nil, core.AsErr(ErrAnalyticsUnsafeSQL, fmt.Sprintf("cube %q base_where cannot be empty", toolName))
	}

	maxDims := in.MaxDims
	if maxDims <= 0 {
		maxDims = 2
	}
	if maxDims > 3 {
		maxDims = 3
	}
	if len(in.Dimensions) == 0 {
		return nil, core.AsErr(ErrAnalyticsToolInvalid, fmt.Sprintf("cube %q must define at least one dimension", toolName))
	}
	if len(in.Measures) == 0 {
		return nil, core.AsErr(ErrAnalyticsToolInvalid, fmt.Sprintf("cube %q must define at least one additive measure", toolName))
	}

	dims := make(map[string]OLAPCubeDimension, len(in.Dimensions))
	for rawKey, d := range in.Dimensions {
		key := strings.ToLower(strings.TrimSpace(rawKey))
		if key == "" || !reSafeSQLColumnIdent.MatchString(key) {
			return nil, core.AsErr(ErrAnalyticsToolInvalid, fmt.Sprintf("cube %q has invalid dimension key %q", toolName, rawKey))
		}
		d.Label = strings.TrimSpace(d.Label)
		if d.Label == "" {
			d.Label = key
		}
		if !reSafeSQLColumnIdent.MatchString(d.Label) {
			return nil, core.AsErr(ErrAnalyticsUnsafeSQL, fmt.Sprintf("cube %q dimension %q has invalid label %q", toolName, key, d.Label))
		}
		d.Kind = strings.ToLower(strings.TrimSpace(d.Kind))
		d.Column = strings.TrimSpace(d.Column)
		d.Select = strings.TrimSpace(d.Select)
		d.Group = strings.TrimSpace(d.Group)
		d.OrderCol = strings.TrimSpace(d.OrderCol)
		d.OrderDir = strings.ToUpper(strings.TrimSpace(d.OrderDir))
		d.Viz = strings.ToLower(strings.TrimSpace(d.Viz))

		if d.Viz != "" && !validUIRepresentations[d.Viz] {
			return nil, core.AsErr(ErrAnalyticsToolInvalid, fmt.Sprintf("cube %q dimension %q has unsupported viz %q", toolName, key, d.Viz))
		}
		if d.OrderDir != "" && d.OrderDir != "ASC" && d.OrderDir != "DESC" {
			return nil, core.AsErr(ErrAnalyticsToolInvalid, fmt.Sprintf("cube %q dimension %q has invalid order_dir %q", toolName, key, d.OrderDir))
		}
		if d.OrderCol != "" && !reSafeSQLColumnIdent.MatchString(d.OrderCol) {
			return nil, core.AsErr(ErrAnalyticsUnsafeSQL, fmt.Sprintf("cube %q dimension %q has invalid order_col %q", toolName, key, d.OrderCol))
		}

		switch d.Kind {
		case "year_month":
			if d.Column == "" || !reSafeSQLColumnIdent.MatchString(d.Column) {
				return nil, core.AsErr(ErrAnalyticsUnsafeSQL, fmt.Sprintf("cube %q year_month dimension %q requires valid column", toolName, key))
			}
		case "":
			if d.Column != "" {
				if !reSafeSQLColumnIdent.MatchString(d.Column) {
					return nil, core.AsErr(ErrAnalyticsUnsafeSQL, fmt.Sprintf("cube %q dimension %q has invalid column %q", toolName, key, d.Column))
				}
			} else if d.Select != "" {
				if err := validateCubeExprSafety(toolName, "dimension."+key+".select", d.Select, true); err != nil {
					return nil, err
				}
				if d.Group != "" {
					if err := validateCubeExprSafety(toolName, "dimension."+key+".group", d.Group, true); err != nil {
						return nil, err
					}
				}
			} else {
				return nil, core.AsErr(ErrAnalyticsToolInvalid, fmt.Sprintf("cube %q dimension %q must define column or select expression", toolName, key))
			}
		default:
			return nil, core.AsErr(ErrAnalyticsToolInvalid, fmt.Sprintf("cube %q dimension %q has unsupported kind %q", toolName, key, d.Kind))
		}
		dims[key] = d
	}

	dimOrder := normalizeOrderKeys(in.DimensionOrder, dims)
	defaultDim := strings.ToLower(strings.TrimSpace(in.DefaultDim))
	if defaultDim == "" {
		defaultDim = dimOrder[0]
	}
	if _, ok := dims[defaultDim]; !ok {
		return nil, core.AsErr(ErrAnalyticsToolInvalid, fmt.Sprintf("cube %q default_dim %q not found in dimensions", toolName, in.DefaultDim))
	}

	measures := make(map[string]OLAPCubeMeasure, len(in.Measures))
	for rawKey, m := range in.Measures {
		key := strings.ToLower(strings.TrimSpace(rawKey))
		if key == "" || !reSafeSQLColumnIdent.MatchString(key) {
			return nil, core.AsErr(ErrAnalyticsToolInvalid, fmt.Sprintf("cube %q has invalid measure key %q", toolName, rawKey))
		}
		m.Agg = strings.ToUpper(strings.TrimSpace(m.Agg))
		if !validCubeAggregations[m.Agg] {
			return nil, core.AsErr(ErrAnalyticsToolInvalid, fmt.Sprintf("cube %q measure %q uses non-additive agg %q (only COUNT, SUM, MIN, MAX allowed in cubes; use kind=sql for ratios/AVG/DISTINCT/windows)", toolName, key, m.Agg))
		}
		m.Column = strings.TrimSpace(m.Column)
		m.Expr = strings.TrimSpace(m.Expr)
		if m.Agg == "COUNT" && (m.Column == "" || m.Column == "*") && m.Expr == "" {
			m.Column = "*"
		} else if m.Column != "" {
			if m.Column != "*" && !reSafeSQLColumnIdent.MatchString(m.Column) {
				return nil, core.AsErr(ErrAnalyticsUnsafeSQL, fmt.Sprintf("cube %q measure %q has invalid column %q", toolName, key, m.Column))
			}
		} else if m.Expr != "" {
			if err := validateCubeExprSafety(toolName, "measure."+key+".expr", m.Expr, true); err != nil {
				return nil, err
			}
		} else {
			return nil, core.AsErr(ErrAnalyticsToolInvalid, fmt.Sprintf("cube %q measure %q must define column or expr", toolName, key))
		}
		measures[key] = m
	}
	measureOrder := normalizeOrderKeys(in.MeasureOrder, measures)

	return &OLAPCubeSpec{
		Table:          table,
		BaseWhere:      baseWhere,
		MaxDims:        maxDims,
		DefaultDim:     defaultDim,
		DefaultLimit:   in.DefaultLimit,
		DimensionOrder: dimOrder,
		Dimensions:     dims,
		MeasureOrder:   measureOrder,
		Measures:       measures,
	}, nil
}

func validateCubeExprSafety(toolName, field, expr string, forbidCubeKeywords bool) core.Err {
	if strings.Contains(expr, ";") || strings.Contains(expr, "/*") || strings.Contains(expr, "*/") || strings.Contains(expr, "--") {
		return core.AsErr(ErrAnalyticsUnsafeSQL, fmt.Sprintf("cube %q %s contains forbidden SQL token", toolName, field))
	}
	if forbiddenSQLRegex.MatchString(expr) {
		return core.AsErr(ErrAnalyticsUnsafeSQL, fmt.Sprintf("cube %q %s contains forbidden write/DDL keyword", toolName, field))
	}
	if forbidCubeKeywords && reForbiddenCubeExpr.MatchString(expr) {
		return core.AsErr(ErrAnalyticsUnsafeSQL, fmt.Sprintf("cube %q %s contains forbidden subquery/join/non-additive keyword", toolName, field))
	}
	return nil
}

func normalizeOrderKeys[T any](preferred []string, m map[string]T) []string {
	out := make([]string, 0, len(m))
	seen := make(map[string]bool, len(m))
	for _, k := range preferred {
		lk := strings.ToLower(strings.TrimSpace(k))
		if _, ok := m[lk]; ok && !seen[lk] {
			seen[lk] = true
			out = append(out, lk)
		}
	}
	var rest []string
	for k := range m {
		if !seen[k] {
			rest = append(rest, k)
		}
	}
	sort.Strings(rest)
	return append(out, rest...)
}

func cloneStringMap(m map[string]string) map[string]string {
	if len(m) == 0 {
		return nil
	}
	out := make(map[string]string, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

// compileCubeSQL deterministically compiles a validated single-table additive OLAPCubeSpec
// into dialect-native SQL (via persistence.Dialect) along with resolved visualization metadata.
func compileCubeSQL(tool *AnalyticTool, effectiveParams map[string]any, dialect persistence.Dialect) (string, string, map[string]string, []string, core.Err) {
	if tool == nil || tool.Cube == nil {
		return "", "", nil, nil, core.AsErr(ErrAnalyticsToolInvalid, "cube specification is missing")
	}
	if dialect == nil {
		return "", "", nil, nil, core.AsErr(ErrAnalyticsToolInvalid, "OLAP SQL dialect is required")
	}
	cube := tool.Cube

	// 1. Parse requested group_by dimensions (1..MaxDims)
	rawDims := extractParamTokens(effectiveParams["group_by"])
	if len(rawDims) == 0 {
		rawDims = []string{cube.DefaultDim}
	}
	selectedDims := make([]string, 0, len(rawDims))
	seenDim := make(map[string]bool, len(rawDims))
	for _, d := range rawDims {
		ld := strings.ToLower(strings.TrimSpace(d))
		if ld == "" || seenDim[ld] {
			continue
		}
		if _, ok := cube.Dimensions[ld]; !ok {
			return "", "", nil, nil, core.AsErr(ErrAnalyticsToolInvalid, fmt.Sprintf("cube %q does not support group_by dimension %q (allowed: %s)", tool.Name, d, strings.Join(cube.DimensionOrder, ", ")))
		}
		seenDim[ld] = true
		selectedDims = append(selectedDims, ld)
	}
	if len(selectedDims) == 0 {
		selectedDims = []string{cube.DefaultDim}
	}
	if len(selectedDims) > cube.MaxDims {
		return "", "", nil, nil, core.AsErr(ErrAnalyticsToolInvalid, fmt.Sprintf("cube %q allows at most %d group_by dimensions (got %d)", tool.Name, cube.MaxDims, len(selectedDims)))
	}

	// 2. Parse requested measures (or default-selected measures)
	rawMeasures := extractParamTokens(effectiveParams["measures"])
	selectedMeasures := make([]string, 0, len(cube.MeasureOrder))
	if len(rawMeasures) > 0 {
		seenM := make(map[string]bool, len(rawMeasures))
		for _, m := range rawMeasures {
			lm := strings.ToLower(strings.TrimSpace(m))
			if lm == "" || seenM[lm] {
				continue
			}
			if _, ok := cube.Measures[lm]; !ok {
				return "", "", nil, nil, core.AsErr(ErrAnalyticsToolInvalid, fmt.Sprintf("cube %q does not support measure %q (allowed: %s)", tool.Name, m, strings.Join(cube.MeasureOrder, ", ")))
			}
			seenM[lm] = true
			selectedMeasures = append(selectedMeasures, lm)
		}
	}
	if len(selectedMeasures) == 0 {
		for _, mk := range cube.MeasureOrder {
			if cube.Measures[mk].DefaultSelected {
				selectedMeasures = append(selectedMeasures, mk)
			}
		}
	}
	if len(selectedMeasures) == 0 {
		selectedMeasures = slices.Clone(cube.MeasureOrder)
	}

	// Determine primary measure for default ORDER BY and chart Y axis
	primaryMeasure := selectedMeasures[0]
	for _, mk := range selectedMeasures {
		if cube.Measures[mk].Primary {
			primaryMeasure = mk
			break
		}
	}

	// 3. Build SELECT, GROUP BY, and ORDER BY expressions strictly via dialect
	selectExprs := make([]string, 0, len(selectedDims)+len(selectedMeasures))
	groupExprs := make([]string, 0, len(selectedDims)+1)
	var orderExprs []string
	for _, dk := range selectedDims {
		dim := cube.Dimensions[dk]
		qLabel := dialect.QuoteIdentifier(dim.Label)
		switch {
		case dim.Kind == "year_month":
			ymExpr := dialect.FormatYearMonth(dim.Column)
			selectExprs = append(selectExprs, fmt.Sprintf("%s AS %s", ymExpr, qLabel))
			groupExprs = append(groupExprs, ymExpr)
		case dim.Select != "":
			selectExprs = append(selectExprs, fmt.Sprintf("%s AS %s", dim.Select, qLabel))
			grp := dim.Group
			if grp == "" {
				grp = dim.Select
			}
			groupExprs = append(groupExprs, grp)
		default:
			qCol := dialect.QuoteIdentifier(dim.Column)
			selectExprs = append(selectExprs, fmt.Sprintf("%s AS %s", qCol, qLabel))
			groupExprs = append(groupExprs, qCol)
		}
		if dim.OrderCol != "" {
			qOrd := dialect.QuoteIdentifier(dim.OrderCol)
			if !slices.Contains(groupExprs, qOrd) {
				groupExprs = append(groupExprs, qOrd)
			}
			dir := dim.OrderDir
			if dir == "" {
				dir = "ASC"
			}
			orderExprs = append(orderExprs, fmt.Sprintf("%s %s", qOrd, dir))
		}
	}

	for _, mk := range selectedMeasures {
		m := cube.Measures[mk]
		var targetExpr string
		switch {
		case m.Column == "*":
			targetExpr = "*"
		case m.Column != "":
			targetExpr = dialect.QuoteIdentifier(m.Column)
		default:
			targetExpr = m.Expr
		}
		selectExprs = append(selectExprs, dialect.BuildAggregateExpr(m.Agg, targetExpr, m.Scale, mk))
	}

	primaryOrder := fmt.Sprintf("%s DESC", dialect.QuoteIdentifier(primaryMeasure))
	if len(orderExprs) == 0 {
		orderExprs = []string{primaryOrder}
	} else if len(selectedDims) > 1 {
		orderExprs = append(orderExprs, primaryOrder)
	}

	limitExpr := ""
	if _, hasLimit := effectiveParams["limit"]; hasLimit {
		limitExpr = ":limit"
	} else if len(selectedDims) == 1 && cube.Dimensions[selectedDims[0]].DefaultLimit > 0 {
		effectiveParams["limit"] = cube.Dimensions[selectedDims[0]].DefaultLimit
		limitExpr = ":limit"
	} else if cube.DefaultLimit > 0 {
		effectiveParams["limit"] = cube.DefaultLimit
		limitExpr = ":limit"
	}

	rawSQL := dialect.BuildCubeSelect(selectExprs, cube.Table, cube.BaseWhere, groupExprs, orderExprs, limitExpr)

	// 4. Resolve deterministic visualization config from selected dimensions + primary measure
	firstDim := cube.Dimensions[selectedDims[0]]
	viz := tool.UIRepresentation
	if len(selectedDims) > 1 {
		viz = "grid"
	} else if firstDim.Viz != "" {
		viz = firstDim.Viz
	}
	uiCfg := cloneStringMap(tool.UIConfig)
	if uiCfg == nil {
		uiCfg = make(map[string]string, 2)
	}
	uiCfg["x"] = firstDim.Label
	uiCfg["y"] = primaryMeasure

	return rawSQL, viz, uiCfg, selectedDims, nil
}

func extractParamTokens(v any) []string {
	if v == nil {
		return nil
	}
	if sliceVals, isSlice := toAnySlice(v); isSlice {
		out := make([]string, 0, len(sliceVals))
		for _, item := range sliceVals {
			if s := strings.TrimSpace(fmt.Sprint(item)); s != "" {
				out = append(out, s)
			}
		}
		return out
	}
	raw := strings.TrimSpace(fmt.Sprint(v))
	if raw == "" {
		return nil
	}
	if parts := splitMultiValueString(raw); len(parts) > 0 {
		return parts
	}
	return []string{raw}
}
