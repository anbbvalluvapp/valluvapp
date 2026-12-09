package agent

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"math/big"
	"net/http"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"time"
	"valluvapp/core"
	"valluvapp/dmodelcore"
	"valluvapp/dmodels/agentmodel"
	"valluvapp/dmodels/coremodel"
	"valluvapp/modules"
	"valluvapp/shared"
)

func listSelfCareDataTools(ctx context.Context, scope core.SelfCareScope, moduleFilter ...string) ([]ServiceMetadata, error) {
	graph, cerr := modules.ResolveSelfCareGraph(ctx, scope)
	if cerr != nil {
		return nil, cerr
	}
	targetModule := ""
	if len(moduleFilter) > 0 && strings.TrimSpace(moduleFilter[0]) != "" {
		targetModule = strings.ToLower(strings.TrimSpace(moduleFilter[0]))
	}

	var out []ServiceMetadata

	// 1. Bound domain module (read-only across allowed Tier 1 & Tier 2 entities)
	if targetModule == "" || targetModule == graph.Topology.RootModule {
		var domainRead []string
		for _, ent := range graph.Topology.Tier1Order {
			domainRead = append(domainRead, strings.ToLower(ent))
		}
		for _, ent := range graph.Topology.Tier2Order {
			if len(graph.Tier2List[ent]) > 0 {
				domainRead = append(domainRead, strings.ToLower(ent))
			}
		}
		sort.Strings(domainRead)
		if len(domainRead) > 0 {
			out = append(out, ServiceMetadata{
				Name:  graph.Topology.RootModule,
				Tools: buildModuleDataTools(graph.Topology.RootModule, domainRead, nil, nil, nil),
			})
		}
	}

	// 2. Core module (scoped ServiceRequest / Note / Address / Attachment / Lookups, plus optional SR Create)
	if targetModule == "" || targetModule == "core" {
		coreRead := []string{
			strings.ToLower(reflect.TypeFor[coremodel.Address]().Name()),
			strings.ToLower(reflect.TypeFor[coremodel.Attachment]().Name()),
			strings.ToLower(reflect.TypeFor[coremodel.Category]().Name()),
			strings.ToLower(reflect.TypeFor[coremodel.ReferenceData]().Name()),
			strings.ToLower(reflect.TypeFor[coremodel.ServiceRequest]().Name()),
			strings.ToLower(reflect.TypeFor[coremodel.ServiceRequestNote]().Name()),
			strings.ToLower(reflect.TypeFor[coremodel.SubCategory]().Name()),
		}
		var coreCreate []string
		if scope.Config.IsChatSRCreateAllowed() {
			coreCreate = []string{
				strings.ToLower(reflect.TypeFor[coremodel.ServiceRequest]().Name()),
				strings.ToLower(reflect.TypeFor[coremodel.ServiceRequestNote]().Name()),
			}
		}
		out = append(out, ServiceMetadata{
			Name:  "core",
			Tools: buildModuleDataTools("core", coreRead, coreCreate, nil, nil),
		})
	}

	return out, nil
}

func buildModuleDataTools(modName string, readEntities, createEntities, updateEntities, deleteEntities []string) []DataTool {
	toolDescribeEntity := DataTool{
		Tool: Tool{
			Name:     fmt.Sprintf("execute_%s_describe_entity", modName),
			Module:   modName,
			Category: "schema",
			Description: fmt.Sprintf("Returns the schema, PascalCase attributes, and navigable relations for 1 or up to 5 entities in '%s'.", modName),
			Method:   http.MethodGet,
			Endpoint: "/agent/da/describe",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"entity": map[string]any{"type": "string", "enum": readEntities},
					"entities": map[string]any{
						"type":     "array",
						"maxItems": 5,
						"items":    map[string]any{"type": "string", "enum": readEntities},
					},
				},
			},
		},
	}
	toolFetchByID := DataTool{
		Tool: Tool{
			Name:     fmt.Sprintf("execute_%s_fetch_by_id", modName),
			Module:   modName,
			Category: "query",
			Description: fmt.Sprintf("Fetches a single owned/linked record by ID in '%s'.", modName),
			Method:   http.MethodGet,
			Endpoint: "/" + modName,
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"entity": map[string]any{"type": "string", "enum": readEntities},
					"id":     map[string]any{"type": "string"},
				},
				"required": []string{"entity", "id"},
			},
		},
	}
	toolFetchByCriteria := DataTool{
		Tool: Tool{
			Name:     fmt.Sprintf("execute_%s_fetch_by_criteria", modName),
			Module:   modName,
			Category: "query",
			Description: fmt.Sprintf("Queries records in '%s' automatically scoped to your own customer account.", modName),
			Method:   http.MethodGet,
			Endpoint: "/" + modName,
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"entity":   map[string]any{"type": "string", "enum": readEntities},
					"criteria": map[string]any{"type": "string"},
					"limit":    map[string]any{"type": "integer"},
					"sort":     map[string]any{"type": "string"},
				},
				"required": []string{"entity", "criteria"},
			},
		},
	}
	toolSearchLibrary := DataTool{
		Tool: Tool{
			Name:     fmt.Sprintf("execute_%s_search_library", modName),
			Module:   modName,
			Category: "query",
			Description: fmt.Sprintf("Executes structured multi-entity queries in '%s' automatically scoped to your customer account.", modName),
			Method:   "DYNAMIC",
			Endpoint: fmt.Sprintf("/%s/library", modName),
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"search_spec": map[string]any{"type": "object"},
					"limit":       map[string]any{"type": "integer"},
					"sort":        map[string]any{"type": "string"},
				},
				"required": []string{"search_spec"},
			},
		},
	}

	tools := []DataTool{toolDescribeEntity, toolFetchByID, toolFetchByCriteria, toolSearchLibrary}
	if len(createEntities) > 0 {
		tools = append(tools, DataTool{
			Tool: Tool{
				Name:        fmt.Sprintf("execute_%s_create", modName),
				Module:      modName,
				Category:    "mutation",
				Description: fmt.Sprintf("Creates a new record for an allowed entity in '%s'.", modName),
				Method:      http.MethodPost,
				Endpoint:    "/" + modName,
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"entity":  map[string]any{"type": "string", "enum": createEntities},
						"payload": map[string]any{"type": "object"},
					},
					"required": []string{"entity", "payload"},
				},
			},
		})
	}
	_ = updateEntities
	_ = deleteEntities
	return tools
}

func (e *DataToolExecutor) executeSelfCareTool(
	ctx context.Context,
	scope core.SelfCareScope,
	serviceName string,
	tool DataTool,
	args map[string]any,
) (StepResult, agentmodel.ToolExecutionDetail, []byte, error) {
	step := PlanStep{ServiceName: serviceName, ToolName: tool.Name, Args: args}
	bullet := formatStepBullet(step)
	start := time.Now()

	modLower := strings.ToLower(strings.TrimSpace(serviceName))
	if modLower != strings.ToLower(strings.TrimSpace(scope.RootModule)) && modLower != "core" {
		err := core.AsErr(core.ErrAuthorization, fmt.Sprintf("module %q is not accessible in self-care", serviceName))
		sr := StepResult{ServiceName: serviceName, ToolName: tool.Name, Args: args, Error: err.Error(), Bullet: bullet}
		return sr, e.buildExecutionDetail(serviceName, tool.Name, args, sr, false, 0), nil, err
	}

	graph, gerr := modules.ResolveSelfCareGraph(ctx, scope)
	if gerr != nil {
		sr := StepResult{ServiceName: serviceName, ToolName: tool.Name, Args: args, Error: gerr.Error(), Bullet: bullet}
		return sr, e.buildExecutionDetail(serviceName, tool.Name, args, sr, false, 0), nil, gerr
	}

	mod, merr := modules.GetModule(modLower)
	if merr != nil || mod == nil {
		err := core.AsErr(ErrBackendUnavailable, fmt.Sprintf("service %s not found", serviceName))
		sr := StepResult{ServiceName: serviceName, ToolName: tool.Name, Args: args, Error: err.Error(), Bullet: bullet}
		return sr, e.buildExecutionDetail(serviceName, tool.Name, args, sr, false, 0), nil, err
	}

	execCtx := core.WithAuthChannel(ctx, core.ChannelInternal)
	toolName := strings.ToLower(tool.Name)

	var resBytes []byte
	var data any
	var execErr error

	switch {
	case strings.HasSuffix(toolName, "_describe_entity"):
		resBytes, data, execErr = executeSelfDescribe(execCtx, graph, mod, args)

	case strings.HasSuffix(toolName, "_fetch_by_id"):
		resBytes, data, execErr = executeSelfFetchByID(execCtx, graph, mod, args)

	case strings.HasSuffix(toolName, "_fetch_by_criteria"):
		resBytes, data, execErr = executeSelfFetchByCriteria(execCtx, graph, mod, args)

	case strings.HasSuffix(toolName, "_search_library"):
		resBytes, data, execErr = executeSelfSearchLibrary(execCtx, graph, mod, args)

	case strings.HasSuffix(toolName, "_create"):
		resBytes, data, execErr = executeSelfCreate(execCtx, scope, graph, mod, args)

	default:
		execErr = core.AsErr(core.ErrAuthorization, fmt.Sprintf("operation %q is not permitted in self-care", tool.Name))
	}

	durationMs := time.Since(start).Milliseconds()
	if execErr != nil {
		sr := StepResult{
			ServiceName: serviceName,
			ToolName:    tool.Name,
			Args:        args,
			Error:       execErr.Error(),
			Bullet:      bullet,
			DurationMs:  durationMs,
		}
		return sr, e.buildExecutionDetail(serviceName, tool.Name, args, sr, false, durationMs), nil, execErr
	}

	sr := buildDataStepResult(step, data, bullet, durationMs)
	return sr, e.buildExecutionDetail(serviceName, tool.Name, args, sr, true, durationMs), resBytes, nil
}

func executeSelfDescribe(ctx context.Context, graph *modules.SelfCareGraph, mod modules.DomainModule, args map[string]any) ([]byte, any, error) {
	modName := strings.ToLower(mod.GetModuleInfo().Name)
	var requested []string
	seen := make(map[string]bool)
	addEnt := func(raw string) {
		clean := strings.TrimSpace(raw)
		if clean != "" && !seen[strings.ToLower(clean)] && len(requested) < 5 {
			seen[strings.ToLower(clean)] = true
			requested = append(requested, clean)
		}
	}
	if rawList, ok := args["entities"].([]any); ok {
		for _, item := range rawList {
			if s, ok := item.(string); ok {
				addEnt(s)
			}
		}
	} else if strList, ok := args["entities"].([]string); ok {
		for _, s := range strList {
			addEnt(s)
		}
	}
	if single, _ := args["entity"].(string); single != "" {
		addEnt(single)
	}
	if len(requested) == 0 {
		return nil, nil, core.AsErr(dmodelcore.ErrEntityNotFound, "entity or entities is required")
	}

	var allowedTables []*dmodelcore.Table
	for _, r := range requested {
		resolvedMod, tbl, ok := graph.ResolveAllowedTable(modName, r)
		if !ok || tbl == nil || resolvedMod != modName {
			return nil, nil, core.AsErr(core.ErrAuthorization, fmt.Sprintf("entity %q is not accessible", r))
		}
		allowedTables = append(allowedTables, tbl)
	}

	describeTable := func(tbl *dmodelcore.Table) map[string]any {
		var attrs []string
		for _, col := range tbl.Columns {
			if col.FieldName == "" || strings.HasPrefix(col.FieldName, "_") || col.FieldName == "TenantId" {
				continue
			}
			if graph.IsFieldHidden(tbl.TypeName, col.FieldName) {
				continue
			}
			attrs = append(attrs, col.FieldName)
		}
		sort.Strings(attrs)

		var rels []string
		for _, rel := range tbl.Relations {
			if strings.EqualFold(rel.TargetTypeName, "Tenant") || graph.IsFieldHidden(tbl.TypeName, rel.FieldName) {
				continue
			}
			if _, tgtTbl, ok := graph.ResolveAllowedTable(modName, rel.TargetTypeName); ok && tgtTbl != nil {
				rels = append(rels, fmt.Sprintf("%s (%s -> %s)", strings.ToLower(rel.FieldName), string(rel.RelType), strings.ToLower(tgtTbl.TypeName)))
			}
		}
		sort.Strings(rels)

		return map[string]any{
			"entity":                 tbl.TypeName,
			"attributes_pascal_case": attrs,
			"relations":              rels,
		}
	}

	if len(allowedTables) == 1 && args["entities"] == nil {
		d := describeTable(allowedTables[0])
		b, _ := json.Marshal(d)
		return b, d, nil
	}
	list := make([]map[string]any, 0, len(allowedTables))
	for _, tbl := range allowedTables {
		list = append(list, describeTable(tbl))
	}
	b, _ := json.Marshal(list)
	return b, list, nil
}

func executeSelfFetchByID(ctx context.Context, graph *modules.SelfCareGraph, mod modules.DomainModule, args map[string]any) ([]byte, any, error) {
	modName := strings.ToLower(mod.GetModuleInfo().Name)
	entRaw, _ := args["entity"].(string)
	idRaw, _ := args["id"].(string)
	if childPath, _ := args["child_path"].(string); strings.TrimSpace(childPath) != "" {
		return nil, nil, core.AsErr(core.ErrAuthorization, "use search_library for relational queries in self-care")
	}

	resolvedMod, tbl, ok := graph.ResolveAllowedTable(modName, entRaw)
	if !ok || tbl == nil || resolvedMod != modName {
		return nil, nil, core.AsErr(core.ErrAuthorization, fmt.Sprintf("entity %q is not accessible", entRaw))
	}
	id, err := strconv.ParseUint(strings.TrimSpace(idRaw), 10, 64)
	if err != nil || id == 0 {
		return nil, nil, core.AsErr(dmodelcore.ErrInvalidInput, "valid positive id is required")
	}
	accessOK, aerr := graph.VerifyRecordAccess(ctx, modName, tbl.TypeName, id)
	if aerr != nil {
		return nil, nil, aerr
	}
	if !accessOK {
		return []byte("null"), nil, nil
	}

	resp := mod.Execute(ctx, &modules.Request{
		Path:         fmt.Sprintf("/%s/%d", tbl.TypeName, id),
		Method:       http.MethodGet,
		Params:       map[string][]string{"depth": {"1"}},
		HydrateDepth: 1,
	})
	if resp == nil || resp.Error != nil {
		if resp != nil && resp.Error != nil {
			return nil, nil, resp.Error
		}
		return []byte("null"), nil, nil
	}

	if modName == "core" && tbl.TypeName == "ServiceRequest" {
		srs, _, _ := modules.Extract[coremodel.ServiceRequest](resp.Payload)
		if len(srs) == 0 || !graph.CanAccessServiceRequest(ctx, srs[0]) {
			return []byte("null"), nil, nil
		}
		san := modules.SanitizeServiceRequestForCustomer(srs[0])
		raw, _ := json.Marshal(san)
		return raw, san, nil
	}

	redacted := redactSelfCarePayload(graph, tbl.TypeName, resp.Payload)
	raw, _ := json.Marshal(redacted)
	return raw, redacted, nil
}

func executeSelfFetchByCriteria(ctx context.Context, graph *modules.SelfCareGraph, mod modules.DomainModule, args map[string]any) ([]byte, any, error) {
	modName := strings.ToLower(mod.GetModuleInfo().Name)
	entRaw, _ := args["entity"].(string)
	critRaw, _ := args["criteria"].(string)
	if critRaw == "" {
		critRaw, _ = args["filter"].(string)
	}
	if childPath, _ := args["child_path"].(string); strings.TrimSpace(childPath) != "" {
		return nil, nil, core.AsErr(core.ErrAuthorization, "use search_library for multi-table queries in self-care")
	}

	resolvedMod, tbl, ok := graph.ResolveAllowedTable(modName, entRaw)
	if !ok || tbl == nil || resolvedMod != modName {
		return nil, nil, core.AsErr(core.ErrAuthorization, fmt.Sprintf("entity %q is not accessible", entRaw))
	}

	// Special handling for ServiceRequest: fetch & strictly filter via CanAccessServiceRequest (with Notes sanitized)
	if modName == "core" && tbl.TypeName == "ServiceRequest" {
		path := "/sr"
		if strings.TrimSpace(critRaw) != "" {
			path += "/" + strings.TrimSpace(critRaw)
		}
		resp := mod.Execute(ctx, &modules.Request{
			Path:         path,
			Method:       http.MethodGet,
			Params:       map[string][]string{"depth": {"1"}, "limit": {"200"}},
			HydrateDepth: 1,
		})
		if resp == nil || resp.Error != nil {
			if resp != nil && resp.StatusCode == http.StatusNotFound {
				return []byte("[]"), []any{}, nil
			}
			if resp != nil && resp.Error != nil {
				return nil, nil, resp.Error
			}
			return []byte("[]"), []any{}, nil
		}
		srs, _, _ := modules.Extract[coremodel.ServiceRequest](resp.Payload)
		out := make([]map[string]any, 0)
		for _, sr := range srs {
			if graph.CanAccessServiceRequest(ctx, sr) {
				out = append(out, modules.SanitizeServiceRequestForCustomer(sr))
			}
		}
		raw, _ := json.Marshal(out)
		return raw, out, nil
	}

	// Translate criteria into scoped search_library AST so ownership predicates run inside SQL
	var andPreds []any
	if strings.TrimSpace(critRaw) != "" {
		parsedPreds, perr := parseCriteriaToWhereList(tbl, critRaw)
		if perr != nil {
			return nil, nil, perr
		}
		andPreds = append(andPreds, parsedPreds...)
	}

	var proj []string
	for _, col := range tbl.Columns {
		if col.IsFK || col.ColumnName == "type_name" || col.ColumnName == "type_version" ||
			col.ColumnName == "tenant_id" || col.ColumnName == "active" || col.ColumnName == "deactivated_on" ||
			graph.IsFieldHidden(tbl.TypeName, col.FieldName) {
			continue
		}
		proj = append(proj, col.FieldName)
	}
	if len(proj) == 0 {
		proj = []string{"Id"}
	}

	rootNode := map[string]any{
		shared.QueryKeyType:       tbl.TypeName,
		shared.QueryKeyProjection: proj,
	}
	if len(andPreds) > 0 {
		rootNode[shared.QueryKeyWhere] = map[string]any{shared.QueryKeyAnd: andPreds}
	}
	spec := map[string]any{shared.QueryKeyRoot: rootNode}
	if sortExpr, _ := args[shared.ParamSort].(string); strings.TrimSpace(sortExpr) != "" {
		spec[shared.QueryKeySort] = strings.TrimSpace(sortExpr)
	}
	if lim := extractPositiveInt(args, shared.ParamLimit); lim > 0 {
		spec[shared.ParamLimit] = lim
	} else {
		spec[shared.ParamLimit] = 50
	}

	return executeSelfSearchLibrary(ctx, graph, mod, map[string]any{"search_spec": spec})
}

func parseCriteriaToWhereList(tbl *dmodelcore.Table, criteria string) ([]any, error) {
	var preds []any
	for _, rawTok := range strings.Split(criteria, "&") {
		tok := strings.TrimSpace(rawTok)
		if tok == "" {
			continue
		}
		var op shared.PredicateOp
		var field, val string
		switch {
		case strings.Contains(tok, ">="):
			parts := strings.SplitN(tok, ">=", 2)
			op, field, val = shared.OpGte, parts[0], parts[1]
		case strings.Contains(tok, "<="):
			parts := strings.SplitN(tok, "<=", 2)
			op, field, val = shared.OpLte, parts[0], parts[1]
		case strings.Contains(tok, "!="):
			parts := strings.SplitN(tok, "!=", 2)
			op, field, val = shared.OpNe, parts[0], parts[1]
		case strings.Contains(tok, ">"):
			parts := strings.SplitN(tok, ">", 2)
			op, field, val = shared.OpGt, parts[0], parts[1]
		case strings.Contains(tok, "<"):
			parts := strings.SplitN(tok, "<", 2)
			op, field, val = shared.OpLt, parts[0], parts[1]
		case strings.Contains(tok, "="):
			parts := strings.SplitN(tok, "=", 2)
			op, field, val = shared.OpEq, parts[0], parts[1]
		default:
			return nil, core.AsErr(dmodelcore.ErrInvalidInput, fmt.Sprintf("invalid criteria token %q", tok))
		}
		field = strings.TrimSpace(field)
		val = strings.TrimSpace(val)
		if strings.Contains(val, "*") || strings.Contains(val, "%") {
			if op == shared.OpEq {
				op = shared.OpLike
				val = strings.ReplaceAll(val, "*", "%")
			}
		}
		if col, ok := tbl.GetColumn(field, ""); ok {
			field = col.FieldName
		}
		preds = append(preds, map[string]any{
			shared.QueryKeyOp:    string(op),
			shared.QueryKeyField: field,
			shared.QueryKeyValue: val,
		})
	}
	return preds, nil
}

func executeSelfSearchLibrary(ctx context.Context, graph *modules.SelfCareGraph, mod modules.DomainModule, args map[string]any) ([]byte, any, error) {
	modName := strings.ToLower(mod.GetModuleInfo().Name)
	rawSpec, hasSpec := args["search_spec"]
	if !hasSpec || rawSpec == nil {
		return nil, nil, core.AsErr(dmodelcore.ErrInvalidInput, "search_spec is required")
	}
	specMap, ok := rawSpec.(map[string]any)
	if !ok {
		return nil, nil, core.AsErr(dmodelcore.ErrInvalidInput, "search_spec must be an object")
	}

	// Deep clone via JSON round-trip so caller maps are never mutated unexpectedly
	rawJSON, merr := json.Marshal(specMap)
	if merr != nil {
		return nil, nil, merr
	}
	var cloned map[string]any
	if uerr := json.Unmarshal(rawJSON, &cloned); uerr != nil {
		return nil, nil, uerr
	}

	rootNode, hasRoot := cloned[shared.QueryKeyRoot].(map[string]any)
	if !hasRoot {
		return nil, nil, core.AsErr(dmodelcore.ErrInvalidInput, "search_spec.root is required")
	}
	if err := scopeLibraryNodeRecursive(graph, modName, rootNode); err != nil {
		return nil, nil, err
	}

	if lim := extractPositiveInt(cloned, shared.ParamLimit); lim <= 0 || lim > 50 {
		cloned[shared.ParamLimit] = 50
	}

	scopedBytes, _ := json.Marshal(cloned)
	resp := mod.Execute(ctx, &modules.Request{
		Path:   "/" + shared.PathLibrary + "/",
		Method: http.MethodPost,
		Body:   scopedBytes,
	})
	if resp == nil || resp.Error != nil {
		if resp != nil && resp.Error != nil {
			return nil, nil, resp.Error
		}
		return []byte("[]"), []any{}, nil
	}

	rootEnt, _ := rootNode[shared.QueryKeyType].(string)
	redacted := redactSelfCarePayload(graph, rootEnt, resp.Payload)
	outBytes, _ := json.Marshal(redacted)
	return outBytes, redacted, nil
}

func scopeLibraryNodeRecursive(graph *modules.SelfCareGraph, modName string, node map[string]any) error {
	if node == nil {
		return nil
	}
	entRaw, _ := node[shared.QueryKeyType].(string)
	if strings.TrimSpace(entRaw) == "" {
		return core.AsErr(dmodelcore.ErrInvalidInput, "search node missing entity type")
	}
	resolvedMod, tbl, ok := graph.ResolveAllowedTable(modName, entRaw)
	if !ok || tbl == nil || resolvedMod != modName {
		return core.AsErr(core.ErrAuthorization, fmt.Sprintf("entity %q is not accessible in self-care", entRaw))
	}
	node[shared.QueryKeyType] = tbl.TypeName

	// Filter projections against hidden fields
	if projRaw, hasProj := node[shared.QueryKeyProjection].([]any); hasProj {
		var cleanProj []any
		for _, p := range projRaw {
			ps, isStr := p.(string)
			if !isStr || ps == "*" || graph.IsFieldHidden(tbl.TypeName, ps) || strings.EqualFold(ps, core.TENANT_ID_ATTR_NAME) {
				continue
			}
			cleanProj = append(cleanProj, ps)
		}
		if len(cleanProj) == 0 {
			cleanProj = []any{core.ID_ATTR_NAME}
		}
		node[shared.QueryKeyProjection] = cleanProj
	}

	// Reject subqueries unless validated recursively — keep YAGNI & safe by disallowing arbitrary subqueries
	if whereMap, ok := node[shared.QueryKeyWhere].(map[string]any); ok {
		if err := validateSelfWhereNoHiddenOrSubquery(graph, tbl.TypeName, whereMap); err != nil {
			return err
		}
	}

	// Force-inject mandatory ownership predicate onto this node
	scopePred, hasScope := graph.BuildScopeWherePredicate(modName, tbl.TypeName)
	if !hasScope {
		return core.AsErr(core.ErrAuthorization, fmt.Sprintf("entity %q has no customer scope", tbl.TypeName))
	}
	if existingWhere, ok := node[shared.QueryKeyWhere].(map[string]any); ok && len(existingWhere) > 0 {
		node[shared.QueryKeyWhere] = map[string]any{
			shared.QueryKeyAnd: []any{scopePred, existingWhere},
		}
	} else {
		node[shared.QueryKeyWhere] = scopePred
	}

	if joins, ok := node[shared.QueryKeyJoins].(map[string]any); ok {
		for jAlias, jv := range joins {
			if graph.Topology.HiddenEntities[modules.NormalizeEntityKey(jAlias)] {
				return core.AsErr(core.ErrAuthorization, fmt.Sprintf("join %q is not accessible", jAlias))
			}
			jm, ok := jv.(map[string]any)
			if !ok {
				return core.AsErr(dmodelcore.ErrInvalidInput, fmt.Sprintf("join %q must be an object", jAlias))
			}
			if err := scopeLibraryNodeRecursive(graph, modName, jm); err != nil {
				return err
			}
		}
	}
	return nil
}

func validateSelfWhereNoHiddenOrSubquery(graph *modules.SelfCareGraph, entityName string, v any) error {
	switch node := v.(type) {
	case map[string]any:
		if _, hasSub := node[shared.QueryKeySubquery]; hasSub {
			return core.AsErr(core.ErrAuthorization, "subqueries are not permitted in self-care queries")
		}
		if fs, ok := node[shared.QueryKeyField].(string); ok {
			parts := strings.Split(fs, ".")
			leaf := parts[len(parts)-1]
			if graph.IsFieldHidden(entityName, leaf) {
				return core.AsErr(core.ErrAuthorization, fmt.Sprintf("field %q is not accessible", fs))
			}
		}
		for _, child := range node {
			if err := validateSelfWhereNoHiddenOrSubquery(graph, entityName, child); err != nil {
				return err
			}
		}
	case []any:
		for _, item := range node {
			if err := validateSelfWhereNoHiddenOrSubquery(graph, entityName, item); err != nil {
				return err
			}
		}
	}
	return nil
}

func executeSelfCreate(ctx context.Context, scope core.SelfCareScope, graph *modules.SelfCareGraph, mod modules.DomainModule, args map[string]any) ([]byte, any, error) {
	if !scope.Config.IsChatSRCreateAllowed() {
		return nil, nil, core.AsErr(core.ErrAuthorization, "creating requests from chat is disabled")
	}
	modName := strings.ToLower(mod.GetModuleInfo().Name)
	if modName != "core" {
		return nil, nil, core.AsErr(core.ErrAuthorization, "domain entities are read-only in self-care")
	}

	entRaw, _ := args["entity"].(string)
	_, tbl, ok := graph.ResolveAllowedTable("core", entRaw)
	if !ok || tbl == nil {
		return nil, nil, core.AsErr(core.ErrAuthorization, fmt.Sprintf("entity %q cannot be created in self-care", entRaw))
	}
	payloadMap, ok := args["payload"].(map[string]any)
	if !ok || payloadMap == nil {
		return nil, nil, core.AsErr(dmodelcore.ErrInvalidInput, "payload object is required")
	}

	switch tbl.TypeName {
	case "ServiceRequest":
		title := strings.TrimSpace(fmt.Sprint(payloadMap["Title"]))
		if payloadMap["Title"] == nil || title == "" || title == "<nil>" {
			return nil, nil, core.AsErr(dmodelcore.ErrInvalidInput, "Title is required")
		}
		desc := ""
		if payloadMap["Description"] != nil {
			desc = strings.TrimSpace(fmt.Sprint(payloadMap["Description"]))
		}
		targetType := ""
		if payloadMap["EntityTypeName"] != nil {
			targetType = strings.TrimSpace(fmt.Sprint(payloadMap["EntityTypeName"]))
		}
		targetID := core.Extract[uint64](payloadMap["EntityId"])
		if targetType == "" || targetID == 0 {
			targetType = scope.RootEntity
			targetID = scope.RootID
		} else if !graph.ContainsOwnedPolymorphicTarget(ctx, targetType, targetID) {
			return nil, nil, core.AsErr(core.ErrAuthorization, "cannot link service request to an unowned record")
		}
		_, linkTbl, okLink := graph.ResolveAllowedTable(scope.RootModule, targetType)
		if okLink && linkTbl != nil && linkTbl.Type != nil {
			if _, _, qn := core.GetQualifiedName(linkTbl.Type); qn != "" {
				targetType = qn
			}
		}

		n, _ := rand.Int(rand.Reader, big.NewInt(900000))
		seq := int64(100000)
		if n != nil {
			seq += n.Int64()
		}
		reqNum := fmt.Sprintf("SC-%s-%06d", time.Now().UTC().Format("20060102"), seq)

		kind := strings.ToUpper(strings.TrimSpace(fmt.Sprint(payloadMap["Kind"])))
		if payloadMap["Kind"] == nil || kind == "" || kind == "<NIL>" {
			kind = "REQUEST"
		}
		sev := strings.ToUpper(strings.TrimSpace(fmt.Sprint(payloadMap["Severity"])))
		if payloadMap["Severity"] == nil || sev == "" || sev == "<NIL>" {
			sev = "MEDIUM"
		}
		pri := strings.ToUpper(strings.TrimSpace(fmt.Sprint(payloadMap["Priority"])))
		if payloadMap["Priority"] == nil || pri == "" || pri == "<NIL>" {
			pri = "P3"
		}

		safeBody := map[string]any{
			"RequestNumber":     reqNum,
			"OpeningDate":       time.Now().UTC().Format(time.RFC3339),
			"Kind":              kind,
			"Status":            "OPEN",
			"Severity":          sev,
			"Priority":          pri,
			"Title":             title,
			"Description":       desc,
			"EntityTypeName":    targetType,
			"EntityTypeVersion": 1,
			"EntityId":          targetID,
		}
		if cat, ok := payloadMap["Category"]; ok {
			safeBody["Category"] = cat
		}
		if scat, ok := payloadMap["SubCategory"]; ok {
			safeBody["SubCategory"] = scat
		}
		b, _ := json.Marshal(safeBody)
		resp := mod.Execute(ctx, &modules.Request{Path: "/sr", Method: http.MethodPost, Body: b})
		if resp == nil || resp.Error != nil {
			if resp != nil && resp.Error != nil {
				return nil, nil, resp.Error
			}
			return nil, nil, core.AsErr(ErrDataExecutionFail, "failed creating service request")
		}
		srs, _, _ := modules.Extract[coremodel.ServiceRequest](resp.Payload)
		if len(srs) > 0 && srs[0] != nil {
			san := modules.SanitizeServiceRequestForCustomer(srs[0])
			out, _ := json.Marshal(san)
			return out, san, nil
		}
		out, _ := json.Marshal(resp.Payload)
		return out, resp.Payload, nil

	case "ServiceRequestNote":
		srID := uint64(0)
		if srMap, ok := payloadMap["ServiceRequest"].(map[string]any); ok {
			srID = core.Extract[uint64](srMap["Id"])
		}
		if srID == 0 {
			srID = core.Extract[uint64](payloadMap["ServiceRequestId"])
		}
		if srID == 0 {
			return nil, nil, core.AsErr(dmodelcore.ErrInvalidInput, "ServiceRequest.Id is required")
		}
		accessOK, aerr := graph.VerifyRecordAccess(ctx, "core", "ServiceRequest", srID)
		if aerr != nil || !accessOK {
			return nil, nil, core.AsErr(core.ErrAuthorization, "service request not accessible")
		}
		noteText := strings.TrimSpace(fmt.Sprint(payloadMap["NoteText"]))
		if payloadMap["NoteText"] == nil || noteText == "" || noteText == "<nil>" {
			return nil, nil, core.AsErr(dmodelcore.ErrInvalidInput, "NoteText is required")
		}
		safeBody, _ := json.Marshal(map[string]any{
			"ServiceRequest": map[string]any{"Id": srID},
			"NoteText":       noteText,
		})
		resp := mod.Execute(ctx, &modules.Request{Path: fmt.Sprintf("/sr/%d/notes", srID), Method: http.MethodPost, Body: safeBody})
		if resp == nil || resp.Error != nil {
			if resp != nil && resp.Error != nil {
				return nil, nil, resp.Error
			}
			return nil, nil, core.AsErr(ErrDataExecutionFail, "failed creating note")
		}
		out, _ := json.Marshal(resp.Payload)
		return out, resp.Payload, nil

	default:
		return nil, nil, core.AsErr(core.ErrAuthorization, fmt.Sprintf("creating %q is not allowed in self-care", tbl.TypeName))
	}
}

func redactSelfCarePayload(graph *modules.SelfCareGraph, entityName string, payload any) any {
	if payload == nil {
		return nil
	}
	rawBytes, err := json.Marshal(payload)
	if err != nil {
		return payload
	}
	var decoded any
	if err := json.Unmarshal(rawBytes, &decoded); err != nil {
		return payload
	}
	switch v := decoded.(type) {
	case map[string]any:
		if recs, ok := v["records"].([]any); ok {
			out := make([]any, 0, len(recs))
			for _, item := range recs {
				if rm, ok := item.(map[string]any); ok {
					out = append(out, graph.RedactMap(entityName, rm))
				} else {
					out = append(out, item)
				}
			}
			v["records"] = out
			return v
		}
		return graph.RedactMap(entityName, v)
	case []any:
		out := make([]any, 0, len(v))
		for _, item := range v {
			if rm, ok := item.(map[string]any); ok {
				out = append(out, graph.RedactMap(entityName, rm))
			} else {
				out = append(out, item)
			}
		}
		return out
	default:
		return decoded
	}
}
