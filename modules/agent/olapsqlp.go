package agent

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"valluvapp/core"
	"valluvapp/dmodelcore"
	"valluvapp/persistence"
	"valluvapp/shared"
)

const defaultOLAPPeriodColumn = "olap_event_date"

var (
	reSafeSQLColumnIdent = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]*(\.[a-zA-Z_][a-zA-Z0-9_]*)?$`)
	// Standard comment markers:
	//   /* __FILTERS__ */             unqualified WHERE filter slot
	//   /* __FILTERS:c__ */           alias-qualified WHERE filter slot (prefixes unqualified cols with c.)
	//   /* __ON_FILTERS:c__ */        alias-qualified LEFT/INNER JOIN ON filter slot
	// Legacy anchors /*:dynamic_filters*/ and /*:period_filter*/ remain supported for backward compatibility.
	reFilterMarker = regexp.MustCompile(`/\*\s*(?:__(FILTERS|ON_FILTERS)(?::([a-zA-Z_][a-zA-Z0-9_]*))?__|:(dynamic_filters|period_filter))\s*\*/`)
)

func normalizePeriodKind(raw string) (string, core.Err) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", OLAPPeriodKindEvent:
		return OLAPPeriodKindEvent, nil
	case OLAPPeriodKindRange:
		return OLAPPeriodKindRange, nil
	case OLAPPeriodKindNone:
		return OLAPPeriodKindNone, nil
	default:
		return "", core.AsErr(ErrAnalyticsToolInvalid, fmt.Sprintf("unsupported period_kind %q (expected event, range, or none)", raw))
	}
}

func validatePeriodColumn(col string) core.Err {
	trimmed := strings.TrimSpace(col)
	if trimmed == "" {
		return nil
	}
	if !reSafeSQLColumnIdent.MatchString(trimmed) {
		return core.AsErr(ErrAnalyticsUnsafeSQL, fmt.Sprintf("invalid period_column identifier %q", col))
	}
	return nil
}

// parseScopeColumnsProp parses comma-separated param=expr scope column definitions,
// supporting `|` for OR branches and `>` for COALESCE fallback chains.
// Example: states=service_state>dependent_state>subscriber_state|dependent_state>subscriber_state,branches=branch_code
func parseScopeColumnsProp(raw string) (map[string]string, map[string][][]string, core.Err) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil, nil
	}
	rawMap := make(map[string]string)
	parsed := make(map[string][][]string)

	for _, pair := range strings.Split(raw, ",") {
		pair = strings.TrimSpace(pair)
		if pair == "" {
			continue
		}
		paramName, expr, ok := strings.Cut(pair, "=")
		paramName = strings.TrimSpace(paramName)
		expr = strings.TrimSpace(expr)
		if !ok || paramName == "" || expr == "" {
			return nil, nil, core.AsErr(ErrAnalyticsToolInvalid, fmt.Sprintf("invalid scope_columns entry %q", pair))
		}
		if !reSafeSQLColumnIdent.MatchString(paramName) {
			return nil, nil, core.AsErr(ErrAnalyticsUnsafeSQL, fmt.Sprintf("invalid scope_columns parameter %q", paramName))
		}

		branches := strings.Split(expr, "|")
		orChains := make([][]string, 0, len(branches))
		normBranches := make([]string, 0, len(branches))
		for _, br := range branches {
			br = strings.TrimSpace(br)
			if br == "" {
				return nil, nil, core.AsErr(ErrAnalyticsToolInvalid, fmt.Sprintf("empty OR branch in scope_columns for %q", paramName))
			}
			parts := strings.Split(br, ">")
			chain := make([]string, 0, len(parts))
			for _, col := range parts {
				col = strings.TrimSpace(col)
				if col == "" || !reSafeSQLColumnIdent.MatchString(col) {
					return nil, nil, core.AsErr(ErrAnalyticsUnsafeSQL, fmt.Sprintf("invalid column %q in scope_columns for %q", col, paramName))
				}
				chain = append(chain, col)
			}
			orChains = append(orChains, chain)
			normBranches = append(normBranches, strings.Join(chain, ">"))
		}
		rawMap[paramName] = strings.Join(normBranches, "|")
		parsed[paramName] = orChains
	}
	if len(parsed) == 0 {
		return nil, nil, nil
	}
	return rawMap, parsed, nil
}

func qualifySQLIdent(col, alias string) string {
	col = strings.TrimSpace(col)
	alias = strings.TrimSpace(alias)
	if alias == "" || col == "" || strings.Contains(col, ".") {
		return col
	}
	return alias + "." + col
}

func validateGeneratedSQLFragment(fragment string) core.Err {
	if strings.Contains(fragment, "*/") || strings.Contains(fragment, ";") {
		return core.AsErr(ErrAnalyticsUnsafeSQL, "generated dynamic SQL filter fragment contains forbidden comment terminator or statement separator")
	}
	return nil
}

func isUnconstrainedScopeValue(val any) bool {
	if val == nil {
		return true
	}
	if s, ok := val.(string); ok {
		t := strings.ToUpper(strings.TrimSpace(s))
		return t == "" || t == "ALL" || t == "*"
	}
	if sliceVals, isSlice := toAnySlice(val); isSlice {
		if len(sliceVals) == 0 {
			return true
		}
		allEmpty := true
		for _, item := range sliceVals {
			t := strings.ToUpper(strings.TrimSpace(fmt.Sprint(item)))
			if t == "ALL" || t == "*" {
				return true
			}
			if t != "" {
				allEmpty = false
			}
		}
		return allEmpty
	}
	return false
}

func buildScopeColumnPredicate(paramName string, orChains [][]string, alias string, normalized bool, dialect persistence.Dialect) string {
	exprs := make([]string, 0, len(orChains))
	placeholder := ":" + paramName
	for _, chain := range orChains {
		qualified := make([]string, len(chain))
		for i, col := range chain {
			qualified[i] = qualifySQLIdent(col, alias)
		}
		exprs = append(exprs, dialect.BuildCoalesceInPredicate(qualified, placeholder, !normalized))
	}
	if len(exprs) == 1 {
		return exprs[0]
	}
	return "(" + strings.Join(exprs, " OR ") + ")"
}

func buildPeriodPredicate(tool *AnalyticTool, effectiveParams map[string]any, alias string, dialect persistence.Dialect) (string, core.Err) {
	if tool == nil || !tool.DynamicPeriod || tool.PeriodKind == OLAPPeriodKindNone {
		return "", nil
	}
	startKey, endKey, asOfKey := findTemporalParamKeys(tool)
	asOfExpr := ""
	if asOfKey != "" && normalizeDateParam(effectiveParams[asOfKey]) != "" {
		asOfExpr = ":" + asOfKey
	}
	startExpr := ""
	if startKey != "" && normalizeDateParam(effectiveParams[startKey]) != "" {
		startExpr = ":" + startKey
	}
	endExpr := ""
	if endKey != "" && normalizeDateParam(effectiveParams[endKey]) != "" {
		endExpr = ":" + endKey
	}

	if tool.PeriodKind == OLAPPeriodKindRange {
		effFrom := qualifySQLIdent("olap_eff_from", alias)
		effTo := qualifySQLIdent("olap_eff_to", alias)
		if asOfExpr != "" {
			return dialect.BuildOverlapRangePredicate(effFrom, effTo, asOfExpr, asOfExpr), nil
		}
		return dialect.BuildOverlapRangePredicate(effFrom, effTo, startExpr, endExpr), nil
	}

	col := strings.TrimSpace(tool.PeriodColumn)
	if col == "" {
		return "", nil
	}
	if err := validatePeriodColumn(col); err != nil {
		return "", err
	}
	qCol := qualifySQLIdent(col, alias)
	if asOfExpr != "" {
		return dialect.BuildDateRangePredicate(qCol, "", asOfExpr), nil
	}
	return dialect.BuildDateRangePredicate(qCol, startExpr, endExpr), nil
}

func buildDynamicPredicatesForAlias(tool *AnalyticTool, effectiveParams map[string]any, alias string, dialect persistence.Dialect) ([]string, core.Err) {
	var predicates []string

	periodPred, cerr := buildPeriodPredicate(tool, effectiveParams, alias, dialect)
	if cerr != nil {
		return nil, cerr
	}
	if periodPred != "" {
		if err := validateGeneratedSQLFragment(periodPred); err != nil {
			return nil, err
		}
		predicates = append(predicates, periodPred)
	}

	if len(tool.DynamicScopeCols) > 0 {
		scopeKeys := make([]string, 0, len(tool.DynamicScopeCols))
		for k := range tool.DynamicScopeCols {
			scopeKeys = append(scopeKeys, k)
		}
		slices.Sort(scopeKeys)
		for _, paramName := range scopeKeys {
			if !isUnconstrainedScopeValue(effectiveParams[paramName]) {
				pred := buildScopeColumnPredicate(paramName, tool.DynamicScopeCols[paramName], alias, tool.ScopeNormalized, dialect)
				if err := validateGeneratedSQLFragment(pred); err != nil {
					return nil, err
				}
				predicates = append(predicates, pred)
			}
		}
	}
	return predicates, nil
}

// buildDynamicOLAPSQL builds the executable SQL for an AnalyticTool by dynamically
// tucking dialect-crafted parameterized period and scope predicates into period/scope-free
// core SQL only when requested by the user/LLM or constrained by the user's role tenure or scope.
func buildDynamicOLAPSQL(tool *AnalyticTool, effectiveParams map[string]any, dialect persistence.Dialect) (string, core.Err) {
	if tool == nil {
		return "", core.AsErr(ErrAnalyticsToolInvalid, "analytic tool is nil")
	}
	if dialect == nil {
		return "", core.AsErr(ErrAnalyticsToolInvalid, "OLAP SQL dialect is required")
	}

	matches := reFilterMarker.FindAllStringSubmatchIndex(tool.SQL, -1)
	if len(matches) > 0 {
		var out strings.Builder
		lastPos := 0
		for _, m := range matches {
			out.WriteString(tool.SQL[lastPos:m[0]])
			alias := ""
			if m[4] >= 0 && m[5] >= 0 {
				alias = tool.SQL[m[4]:m[5]]
			}
			predicates, cerr := buildDynamicPredicatesForAlias(tool, effectiveParams, alias, dialect)
			if cerr != nil {
				return "", cerr
			}
			if len(predicates) > 0 {
				fragment := "AND " + strings.Join(predicates, " AND ")
				if err := validateGeneratedSQLFragment(fragment); err != nil {
					return "", err
				}
				out.WriteString(fragment)
			}
			lastPos = m[1]
		}
		out.WriteString(tool.SQL[lastPos:])
		return out.String(), nil
	}

	predicates, cerr := buildDynamicPredicatesForAlias(tool, effectiveParams, "", dialect)
	if cerr != nil {
		return "", cerr
	}
	if len(predicates) == 0 {
		return tool.SQL, nil
	}
	return injectSQLWherePredicates(tool.SQL, predicates)
}

type sqlStructuralSummary struct {
	HasWhere  bool
	HasSetOp  bool
	HasWith   bool
	HasJoin   bool
	HasMarker bool
}

func inspectSQLStructure(rawSQL string) sqlStructuralSummary {
	var summary sqlStructuralSummary
	summary.HasMarker = reFilterMarker.MatchString(rawSQL)

	n := len(rawSQL)
	depth := 0
	for i := 0; i < n; i++ {
		ch := rawSQL[i]
		if ch == '\'' || ch == '"' || ch == '`' {
			quote := ch
			i++
			for i < n {
				if rawSQL[i] == quote {
					if i+1 < n && rawSQL[i+1] == quote {
						i += 2
						continue
					}
					break
				}
				i++
			}
			continue
		}
		if ch == '-' && i+1 < n && rawSQL[i+1] == '-' {
			i += 2
			for i < n && rawSQL[i] != '\n' {
				i++
			}
			continue
		}
		if ch == '/' && i+1 < n && rawSQL[i+1] == '*' {
			i += 2
			for i+1 < n && !(rawSQL[i] == '*' && rawSQL[i+1] == '/') {
				i++
			}
			if i+1 < n {
				i++
			}
			continue
		}
		if ch == '(' {
			depth++
			continue
		}
		if ch == ')' {
			if depth > 0 {
				depth--
			}
			continue
		}
		if depth != 0 {
			continue
		}
		if isIdentStart(ch) && (i == 0 || !isIdentChar(rawSQL[i-1])) {
			j := i + 1
			for j < n && isIdentChar(rawSQL[j]) {
				j++
			}
			switch strings.ToUpper(rawSQL[i:j]) {
			case "WHERE":
				summary.HasWhere = true
			case "UNION", "INTERSECT", "EXCEPT":
				summary.HasSetOp = true
			case "WITH":
				summary.HasWith = true
			case "JOIN":
				summary.HasJoin = true
			}
			i = j - 1
		}
	}
	return summary
}

// validateDynamicSQLMarkers enforces fail-closed structural invariants at catalog boot time:
//  1. Explicit /* __FILTERS...__ */ markers require a WHERE clause in the template SQL.
//  2. Complex queries using top-level UNION/INTERSECT/EXCEPT, WITH (CTE), or JOIN with
//     dynamic filters must declare explicit /* __FILTERS__ */ (or alias-qualified) markers
//     rather than relying on the flat single-table WHERE scanner.
func validateDynamicSQLMarkers(toolName, rawSQL string, hasDynamicFilters bool) core.Err {
	st := inspectSQLStructure(rawSQL)

	if st.HasMarker {
		matches := reFilterMarker.FindAllStringSubmatch(rawSQL, -1)
		needsWhere := false
		for _, m := range matches {
			kind := m[1]
			legacy := m[3]
			if kind == "FILTERS" || legacy != "" {
				needsWhere = true
				break
			}
		}
		if needsWhere && !st.HasWhere {
			return core.AsErr(ErrAnalyticsToolInvalid, fmt.Sprintf("tool %q uses /* __FILTERS__ */ marker without a WHERE clause", toolName))
		}
		return nil
	}

	if hasDynamicFilters && (st.HasSetOp || st.HasWith || st.HasJoin) {
		return core.AsErr(ErrAnalyticsToolInvalid, fmt.Sprintf("tool %q uses UNION/CTE/JOIN with dynamic filters and must declare an explicit /* __FILTERS__ */ (or /* __FILTERS:<alias>__ */) marker", toolName))
	}
	return nil
}

func resolveOLAPEntityColumnSet(dialect persistence.Dialect, toolName, modName, entityName string) (map[string]bool, core.Err) {
	entityName = strings.TrimSpace(entityName)
	if entityName == "" || dialect == nil {
		return nil, nil
	}
	schemaKey := strings.ToLower(strings.TrimSpace(modName))
	ent := entityName
	if sPart, ePart, ok := strings.Cut(entityName, "."); ok {
		schemaKey = strings.ToLower(strings.TrimSpace(sPart))
		ent = strings.TrimSpace(ePart)
	}
	if schemaKey == "" || ent == "" {
		return nil, nil
	}
	modelName := schemaKey
	if !strings.HasSuffix(modelName, shared.MODEL_SUFFIX) {
		modelName += shared.MODEL_SUFFIX
	}
	schema, found, cerr := dmodelcore.GetDataModel(modelName)
	if cerr != nil || !found || schema == nil {
		return nil, nil
	}
	colSet, ok := persistence.GetOLAPTableColumnNames(dialect, schema, ent)
	if !ok {
		return nil, core.AsErr(ErrAnalyticsToolInvalid, fmt.Sprintf("tool %q declares unknown OLAP entity %q in module %q", toolName, entityName, schemaKey))
	}
	return colSet, nil
}

// validateToolEntityMetadata cross-checks declared .period_column and .scope_columns
// against the registered dmodelcore OLAP table specification when .entity is specified.
func validateToolEntityMetadata(dialect persistence.Dialect, toolName, modName, entityName, periodCol, periodKind string, scopeCols map[string][][]string) core.Err {
	colSet, cerr := resolveOLAPEntityColumnSet(dialect, toolName, modName, entityName)
	if cerr != nil || colSet == nil {
		return cerr
	}
	stripAlias := func(c string) string {
		if _, after, hasDot := strings.Cut(c, "."); hasDot {
			return strings.ToLower(strings.TrimSpace(after))
		}
		return strings.ToLower(strings.TrimSpace(c))
	}
	if periodKind == OLAPPeriodKindEvent && strings.TrimSpace(periodCol) != "" {
		pc := stripAlias(periodCol)
		if !colSet[pc] {
			return core.AsErr(ErrAnalyticsToolInvalid, fmt.Sprintf("tool %q period_column %q does not exist on OLAP entity %q", toolName, periodCol, entityName))
		}
	}
	for paramName, chains := range scopeCols {
		for _, chain := range chains {
			for _, col := range chain {
				sc := stripAlias(col)
				if !colSet[sc] {
					return core.AsErr(ErrAnalyticsToolInvalid, fmt.Sprintf("tool %q scope_columns[%s] references unknown column %q on OLAP entity %q", toolName, paramName, col, entityName))
				}
			}
		}
	}
	return nil
}

// validateCubeEntityColumns cross-checks explicit column/order_col references across
// every cube dimension and measure against the registered dmodelcore OLAP table specification.
func validateCubeEntityColumns(dialect persistence.Dialect, toolName, modName, entityName string, cube *OLAPCubeSpec) core.Err {
	if cube == nil {
		return nil
	}
	colSet, cerr := resolveOLAPEntityColumnSet(dialect, toolName, modName, entityName)
	if cerr != nil || colSet == nil {
		return cerr
	}
	for dimKey, dim := range cube.Dimensions {
		if dim.Column != "" && !colSet[strings.ToLower(strings.TrimSpace(dim.Column))] {
			return core.AsErr(ErrAnalyticsToolInvalid, fmt.Sprintf("cube %q dimension %q references unknown column %q on OLAP entity %q", toolName, dimKey, dim.Column, entityName))
		}
		if dim.OrderCol != "" && !colSet[strings.ToLower(strings.TrimSpace(dim.OrderCol))] {
			return core.AsErr(ErrAnalyticsToolInvalid, fmt.Sprintf("cube %q dimension %q references unknown order_col %q on OLAP entity %q", toolName, dimKey, dim.OrderCol, entityName))
		}
	}
	for mKey, m := range cube.Measures {
		if m.Column != "" && m.Column != "*" && !colSet[strings.ToLower(strings.TrimSpace(m.Column))] {
			return core.AsErr(ErrAnalyticsToolInvalid, fmt.Sprintf("cube %q measure %q references unknown column %q on OLAP entity %q", toolName, mKey, m.Column, entityName))
		}
	}
	return nil
}

// summarizeOLAPQueryFingerprint builds compact active period/scope descriptors for DBA index telemetry.
func summarizeOLAPQueryFingerprint(tool *AnalyticTool, effectiveParams map[string]any) (periodMode, activeScopes string) {
	if tool == nil {
		return "none", "none"
	}
	startKey, endKey, asOfKey := findTemporalParamKeys(tool)
	hasAsOf := asOfKey != "" && normalizeDateParam(effectiveParams[asOfKey]) != ""
	hasStart := startKey != "" && normalizeDateParam(effectiveParams[startKey]) != ""
	hasEnd := endKey != "" && normalizeDateParam(effectiveParams[endKey]) != ""
	switch {
	case hasAsOf:
		periodMode = "as_of"
	case hasStart && hasEnd:
		periodMode = "bounded"
	case hasStart:
		periodMode = "start_only"
	case hasEnd:
		periodMode = "end_only"
	default:
		periodMode = "open"
	}

	var scopes []string
	for paramName := range tool.DynamicScopeCols {
		if !isUnconstrainedScopeValue(effectiveParams[paramName]) {
			scopes = append(scopes, paramName)
		}
	}
	if len(scopes) == 0 {
		for paramName := range tool.ScopeBindings {
			if _, isDyn := tool.DynamicScopeCols[paramName]; isDyn {
				continue
			}
			if !isUnconstrainedScopeValue(effectiveParams[paramName]) {
				scopes = append(scopes, paramName)
			}
		}
	}
	if len(scopes) == 0 {
		return periodMode, "none"
	}
	slices.Sort(scopes)
	return periodMode, strings.Join(scopes, ",")
}

// injectSQLWherePredicates safely inserts AND-ed predicates into the outermost
// query's WHERE clause (or creates one before GROUP BY/HAVING/ORDER BY/LIMIT)
// while respecting string literals, quoted identifiers, comments, and parenthesized sub-expressions.
func injectSQLWherePredicates(rawSQL string, predicates []string) (string, core.Err) {
	if len(predicates) == 0 {
		return rawSQL, nil
	}

	n := len(rawSQL)
	depth := 0
	seenFrom := false
	whereIdx := -1
	whereEnd := -1
	hasTopLevelOR := false
	insertPos := n

	skipWhitespaceAndComments := func(pos int) int {
		for pos < n {
			ch := rawSQL[pos]
			if ch == ' ' || ch == '\t' || ch == '\r' || ch == '\n' {
				pos++
				continue
			}
			if ch == '-' && pos+1 < n && rawSQL[pos+1] == '-' {
				pos += 2
				for pos < n && rawSQL[pos] != '\n' {
					pos++
				}
				continue
			}
			if ch == '/' && pos+1 < n && rawSQL[pos+1] == '*' {
				pos += 2
				for pos+1 < n && !(rawSQL[pos] == '*' && rawSQL[pos+1] == '/') {
					pos++
				}
				if pos+1 < n {
					pos += 2
				}
				continue
			}
			break
		}
		return pos
	}

	for i := 0; i < n; i++ {
		ch := rawSQL[i]
		if ch == '\'' {
			i++
			for i < n {
				if rawSQL[i] == '\'' {
					if i+1 < n && rawSQL[i+1] == '\'' {
						i += 2
						continue
					}
					break
				}
				i++
			}
			continue
		}
		if ch == '"' {
			i++
			for i < n {
				if rawSQL[i] == '"' {
					if i+1 < n && rawSQL[i+1] == '"' {
						i += 2
						continue
					}
					break
				}
				i++
			}
			continue
		}
		if ch == '`' {
			i++
			for i < n {
				if rawSQL[i] == '`' {
					if i+1 < n && rawSQL[i+1] == '`' {
						i += 2
						continue
					}
					break
				}
				i++
			}
			continue
		}
		if ch == '-' && i+1 < n && rawSQL[i+1] == '-' {
			i += 2
			for i < n && rawSQL[i] != '\n' {
				i++
			}
			continue
		}
		if ch == '/' && i+1 < n && rawSQL[i+1] == '*' {
			i += 2
			for i+1 < n && !(rawSQL[i] == '*' && rawSQL[i+1] == '/') {
				i++
			}
			if i+1 < n {
				i++
			}
			continue
		}

		if ch == '(' {
			depth++
			continue
		}
		if ch == ')' {
			if depth > 0 {
				depth--
			}
			continue
		}

		if depth != 0 {
			continue
		}

		if ch == ';' {
			insertPos = i
			break
		}

		if isIdentStart(ch) && (i == 0 || !isIdentChar(rawSQL[i-1])) {
			j := i + 1
			for j < n && isIdentChar(rawSQL[j]) {
				j++
			}
			tok := strings.ToUpper(rawSQL[i:j])

			if !seenFrom {
				if tok == "FROM" {
					seenFrom = true
				}
			} else {
				switch tok {
				case "WHERE":
					if whereIdx < 0 {
						whereIdx = i
						whereEnd = j
					}
				case "OR":
					if whereIdx >= 0 {
						hasTopLevelOR = true
					}
				case "HAVING", "LIMIT", "OFFSET", "FETCH", "WINDOW", "UNION", "INTERSECT", "EXCEPT":
					insertPos = i
					goto done
				case "GROUP", "ORDER":
					nextPos := skipWhitespaceAndComments(j)
					if nextPos+2 <= n && strings.EqualFold(rawSQL[nextPos:nextPos+2], "BY") &&
						(nextPos+2 == n || !isIdentChar(rawSQL[nextPos+2])) {
						insertPos = i
						goto done
					}
				}
			}
			i = j - 1
		}
	}

done:
	joined := strings.Join(predicates, " AND ")
	tail := ""
	if insertPos < n {
		tail = " " + strings.TrimLeft(rawSQL[insertPos:], " \t\r\n")
	}

	if whereIdx >= 0 {
		cond := strings.TrimSpace(rawSQL[whereEnd:insertPos])
		if hasTopLevelOR && cond != "" {
			cond = "(" + cond + ")"
		}
		prefix := strings.TrimRight(rawSQL[:whereEnd], " \t\r\n")
		if cond == "" {
			return prefix + " " + joined + tail, nil
		}
		return prefix + " " + cond + " AND " + joined + tail, nil
	}

	prefix := strings.TrimRight(rawSQL[:insertPos], " \t\r\n")
	return prefix + " WHERE " + joined + tail, nil
}
