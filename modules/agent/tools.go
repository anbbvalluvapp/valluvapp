package agent

import (
	"context"
	"fmt"
	"io/fs"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"valluvapp/core"
	"valluvapp/dmodelcore"
	"valluvapp/dmodels/agentmodel"
	"valluvapp/dmodels/coremodel"
	"valluvapp/modules"
	"valluvapp/persistence"
)

const (
	ActionGet    = "get"
	ActionCreate = "create"
	ActionUpdate = "update"
	ActionDelete = "delete"
	ActionSearch = "search"
)

// Tool is the common base descriptor shared by DataTool and AnalyticTool.
type Tool struct {
	Name        string         `json:"name"`
	Module      string         `json:"module,omitempty"`
	Category    string         `json:"category,omitempty"`
	Description string         `json:"description"`
	Parameters  map[string]any `json:"parameters,omitempty"`
	Examples    []string       `json:"examples,omitempty"`
	Endpoint    string         `json:"endpoint,omitempty"`
	Method      string         `json:"method,omitempty"`
}

// DataTool represents a per-module OLTP domain operation tool.
type DataTool struct {
	Tool
}

// AnalyticToolParamMeta captures optional semantic and validation metadata for an OLAP tool parameter.
type AnalyticToolParamMeta struct {
	Role   string   `json:"role,omitempty"`
	Type   string   `json:"type,omitempty"`
	Values []string `json:"values,omitempty"`
	Desc   string   `json:"desc,omitempty"`
}

// OLAPExecOptions carries optional deterministic resolver inputs alongside explicit tool args.
type OLAPExecOptions struct {
	PeriodExpr string `json:"period_expr,omitempty"`
	GeoExpr    string `json:"geo_expr,omitempty"`
	RoleHint   string `json:"role_hint,omitempty"`
}

// AnalyticTool represents a read-only OLAP SQL analytical tool or composable cube loaded from unified JSON catalogs (with legacy .properties fallback).
type AnalyticTool struct {
	Tool
	Kind             string                           `json:"kind,omitempty"`
	Title            string                           `json:"title,omitempty"`
	SamplePrompt     string                           `json:"sample_prompt,omitempty"`
	SQL              string                           `json:"-"`
	Cube             *OLAPCubeSpec                    `json:"-"`
	UIRepresentation string                           `json:"ui_representation"`
	UIConfig         map[string]string                `json:"ui_config,omitempty"`
	UserParams       []string                         `json:"parameters"`
	SystemParams     []string                         `json:"-"`
	AllowedRoles     []string                         `json:"-"`
	Defaults         map[string]string                `json:"defaults,omitempty"`
	ScopeBindings    map[string]string                `json:"scope_bindings,omitempty"`
	Tags             []string                         `json:"tags,omitempty"`
	Grain            string                           `json:"grain,omitempty"`
	PeriodPolicy     string                           `json:"period_policy,omitempty"`
	PeriodKind       string                           `json:"period_kind,omitempty"`
	PeriodColumn     string                           `json:"period_column,omitempty"`
	Entity           string                           `json:"entity,omitempty"`
	ScopeColumns     map[string]string                `json:"scope_columns,omitempty"`
	ScopeNormalized  bool                             `json:"-"`
	DynamicPeriod    bool                             `json:"-"`
	DynamicScopeCols map[string][][]string            `json:"-"`
	ParamMeta        map[string]AnalyticToolParamMeta `json:"param_meta,omitempty"`
}

// ServiceMetadata groups DataTools by domain module.
type ServiceMetadata struct {
	Name  string     `json:"name"`
	Tools []DataTool `json:"tools"`
	URL   string     `json:"url,omitempty"`
}

// RemoteServiceConfig allows executing DataTools against a remote HTTP module endpoint.
type RemoteServiceConfig struct {
	BaseURL string
}

// AgentTool provides common module-scoped tool discovery and execution across DataAgent and AnalyticAgent.
type AgentTool struct{}

// ListDataTools discovers per-module OLTP DataTools for the active tenant (optionally filtered by module).
func (AgentTool) ListDataTools(ctx context.Context, moduleFilter ...string) ([]ServiceMetadata, error) {
	if scope, ok := core.GetSelfCareScope(ctx); ok {
		return listSelfCareDataTools(ctx, scope, moduleFilter...)
	}
	services := core.GetRegisteredObjects(modules.NAMESPACE)
	var discovered []ServiceMetadata

	targetModule := ""
	if len(moduleFilter) > 0 && moduleFilter[0] != "" {
		targetModule = strings.ToLower(strings.TrimSpace(moduleFilter[0]))
	}
	effPerms, enforcePerms := modules.EffectivePermissionsForSchema(ctx)

	for _, obj := range services {
		mod, ok := obj.(modules.DomainModule)
		if !ok {
			continue
		}
		meta := mod.GetModuleInfo()
		modNameLower := strings.ToLower(meta.Name)

		if !isModuleEnabledForTenant(ctx, meta.Name) {
			continue
		}
		if targetModule != "" && modNameLower != targetModule {
			continue
		}

		schema := mod.GetSchema()
		if schema == nil {
			continue
		}
		entitiesMap := mod.GetEntitiesMap()

		entitySet := make(map[string]bool)
		tableByName := make(map[string]*dmodelcore.Table)
		addByPerm := func(alias string, authMod, authEnt string, rList, cList, uList, dList *[]string) {
			if enforcePerms && effPerms != nil {
				if effPerms.Allows(authMod, authEnt, modules.ActionRead) {
					*rList = append(*rList, alias)
				}
				if effPerms.Allows(authMod, authEnt, modules.ActionCreate) {
					*cList = append(*cList, alias)
				}
				if effPerms.Allows(authMod, authEnt, modules.ActionUpdate) {
					*uList = append(*uList, alias)
				}
				if effPerms.Allows(authMod, authEnt, modules.ActionDelete) {
					*dList = append(*dList, alias)
				}
				return
			}
			*rList = append(*rList, alias)
			*cList = append(*cList, alias)
			*uList = append(*uList, alias)
			*dList = append(*dList, alias)
		}

		var readEntities, createEntities, updateEntities, deleteEntities []string
		for _, table := range schema.GetTables() {
			if table != nil && table.TypeName != "" {
				name := strings.ToLower(table.TypeName)
				tableByName[name] = table
				if !entitySet[name] {
					entitySet[name] = true
					authMod, authEnt := modules.ResolveTableAuthzTarget(table, meta.Name)
					addByPerm(name, authMod, authEnt, &readEntities, &createEntities, &updateEntities, &deleteEntities)
				}
			}
		}
		for alias, realName := range entitiesMap {
			lower := strings.ToLower(alias)
			if !entitySet[lower] {
				entitySet[lower] = true
				authMod, authEnt := meta.Name, realName
				if tbl := tableByName[strings.ToLower(realName)]; tbl != nil {
					authMod, authEnt = modules.ResolveTableAuthzTarget(tbl, meta.Name)
				}
				addByPerm(lower, authMod, authEnt, &readEntities, &createEntities, &updateEntities, &deleteEntities)
			}
		}
		sort.Strings(readEntities)
		sort.Strings(createEntities)
		sort.Strings(updateEntities)
		sort.Strings(deleteEntities)
		if len(readEntities) == 0 {
			continue
		}

		toolDescribeEntity := DataTool{
			Tool: Tool{
				Name:     fmt.Sprintf("execute_%s_describe_entity", meta.Name),
				Module:   meta.Name,
				Category: "schema",
				Description: fmt.Sprintf("Returns the schema, PascalCase attributes, and navigable relations for 1 or up to 5 entities in the '%s' module.\n"+
					"Use 'entities' to inspect up to 5 related entities in a single call when planning multi-table queries.", meta.Name),
				Examples: []string{
					`{"entity": "subscriber"}`,
					`{"entities": ["subscriber", "enrollment", "policy"]}`,
				},
				Method:   http.MethodGet,
				Endpoint: "/agent/da/describe",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"entity": map[string]any{
							"type":        "string",
							"enum":        readEntities,
							"description": fmt.Sprintf("Single target entity in %s to inspect.", meta.Name),
						},
						"entities": map[string]any{
							"type":        "array",
							"maxItems":    5,
							"items":       map[string]any{"type": "string", "enum": readEntities},
							"description": fmt.Sprintf("Batch of up to 5 target entities in %s to inspect together.", meta.Name),
						},
					},
				},
			},
		}

		toolFetchByID := DataTool{
			Tool: Tool{
				Name:     fmt.Sprintf("execute_%s_fetch_by_id", meta.Name),
				Module:   meta.Name,
				Category: "query",
				Description: fmt.Sprintf("Fetches a single record by primary key ID in the '%s' module, with optional child relation traversal.\n"+
					"NOTE: Fetches may return 0 matches (Payload: null) if the record does not exist; treat this as a valid query response and do not repeat.", meta.Name),
				Examples: []string{
					`{"entity": "subscriber", "id": "1"}`,
					`{"entity": "subscriber", "id": "1", "child_path": "dependent"}`,
				},
				Method:   http.MethodGet,
				Endpoint: fmt.Sprintf("/%s", meta.Name),
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"entity": map[string]any{
							"type":        "string",
							"enum":        readEntities,
							"description": fmt.Sprintf("Target root entity in the %s module.", meta.Name),
						},
						"id": map[string]any{
							"type":        "string",
							"description": "Primary key ID of the target record (e.g., '1', '102').",
						},
						"child_path": map[string]any{
							"type":        "string",
							"description": "Optional child relational sub-path to traverse (e.g., 'dependent', 'enrollment', 'dependent/2/claim').",
						},
					},
					"required": []string{"entity", "id"},
				},
			},
		}

		toolFetchByCriteria := DataTool{
			Tool: Tool{
				Name:     fmt.Sprintf("execute_%s_fetch_by_criteria", meta.Name),
				Module:   meta.Name,
				Category: "query",
				Description: fmt.Sprintf("Queries single-entity records directly matching filter criteria in the '%s' module.\n"+
					"WHEN TO USE: Direct queries filtering a SINGLE table by its own attributes.\n"+
					"WHEN NOT TO USE: Do NOT use for indirect searches across 2+ tables; use 'execute_%s_search_library' instead.\n"+
					"CRITICAL: Criteria MUST use PascalCase attribute names (call 'execute_%s_describe_entity' if unsure).", meta.Name, meta.Name, meta.Name),
				Examples: []string{
					`{"entity": "subscriber", "criteria": "LastName=jakubowski"}`,
					`{"entity": "policy", "criteria": "PlanName=Mozio Health Plan"}`,
					`{"entity": "subscriber", "criteria": "DateOfBirth>=2009-01-01&DateOfBirth<=2013-01-31"}`,
				},
				Method:   http.MethodGet,
				Endpoint: fmt.Sprintf("/%s", meta.Name),
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"entity": map[string]any{
							"type":        "string",
							"enum":        readEntities,
							"description": fmt.Sprintf("Target root entity in the %s module.", meta.Name),
						},
						"criteria": map[string]any{
							"type":        "string",
							"description": "Filter criteria using PascalCase attributes (e.g., 'LastName=jakubowski', 'DateOfBirth>=2009-01-01&DateOfBirth<=2013-01-31').",
						},
						"child_path": map[string]any{
							"type":        "string",
							"description": "Optional child sub-path (only when parent criteria matches 1 row).",
						},
						"page": map[string]any{
							"type":        "integer",
							"description": "Optional 1-based page number (default: 1).",
						},
						"page_size": map[string]any{
							"type":        "integer",
							"description": "Optional records per page (default: 200).",
						},
						"limit": map[string]any{
							"type":        "integer",
							"description": "Optional maximum records to fetch (default: 200).",
						},
						"sort": map[string]any{
							"type":        "string",
							"description": "Optional sort expression (e.g. 'LastName', '-CreatedAt').",
						},
					},
					"required": []string{"entity", "criteria"},
				},
			},
		}

		toolSearchLibrary := DataTool{
			Tool: Tool{
				Name:     fmt.Sprintf("execute_%s_search_library", meta.Name),
				Module:   meta.Name,
				Category: "query",
				Description: fmt.Sprintf("Executes multi-entity joins, cross-table relational searches, or compound predicate queries across '%s' via /library/.\n"+
					"STRUCTURE OF 'search_spec': {'root': {'type': '<Entity>', 'projection': [...], 'where': {...}, 'joins': {...}}}.\n"+
					"OPERATORS: 'eq', 'ne', 'gt', 'gte', 'lt', 'lte', 'like', 'in', 'isnull', 'isnotnull', plus 'and' / 'or' arrays.", meta.Name),
				Examples: []string{
					`{"search_spec": {"root": {"type": "Subscriber", "projection": ["Id", "FirstName", "LastName", "DateOfBirth"], "where": {"and": [{"field": "DateOfBirth", "op": "gte", "value": "2009-01-01"}, {"field": "DateOfBirth", "op": "lte", "value": "2013-01-31"}]}}}}`,
					`{"search_spec": {"root": {"type": "Subscriber", "projection": ["Id", "FirstName", "LastName"], "joins": {"enr": {"type": "Enrollment", "joins": {"pol": {"type": "Policy", "projection": ["PolicyNumber", "PlanName"], "where": {"field": "PlanName", "op": "eq", "value": "Mozio Health Plan"}}}}}}}}`,
				},
				Method:   "DYNAMIC",
				Endpoint: fmt.Sprintf("/%s/library", meta.Name),
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"search_spec": map[string]any{
							"type":        "object",
							"description": "Structured multi-table join and search specification JSON object.",
						},
						"criteria": map[string]any{
							"type":        "string",
							"description": "Simple criteria query string for library search when search_spec is omitted.",
						},
						"page": map[string]any{
							"type":        "integer",
							"description": "Optional 1-based page number.",
						},
						"page_size": map[string]any{
							"type":        "integer",
							"description": "Optional records per page.",
						},
						"limit": map[string]any{
							"type":        "integer",
							"description": "Optional maximum records to fetch.",
						},
						"sort": map[string]any{
							"type":        "string",
							"description": "Optional multi-table alias sort expression.",
						},
					},
					"required": []string{"search_spec"},
				},
			},
		}

		toolCreate := DataTool{
			Tool: Tool{
				Name:        fmt.Sprintf("execute_%s_create", meta.Name),
				Module:      meta.Name,
				Category:    "mutation",
				Description: fmt.Sprintf("Creates a new record for an entity in the '%s' module using PascalCase attribute names.", meta.Name),
				Examples: []string{
					`{"entity": "subscriber", "payload": {"FirstName": "John", "LastName": "Doe"}}`,
				},
				Method:   http.MethodPost,
				Endpoint: fmt.Sprintf("/%s", meta.Name),
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"entity": map[string]any{
							"type":        "string",
							"enum":        createEntities,
							"description": fmt.Sprintf("Target entity to create in %s.", meta.Name),
						},
						"payload": map[string]any{
							"type":        "object",
							"description": "JSON object with PascalCase attribute names for the new record.",
						},
					},
					"required": []string{"entity", "payload"},
				},
			},
		}

		toolUpdate := DataTool{
			Tool: Tool{
				Name:        fmt.Sprintf("execute_%s_update", meta.Name),
				Module:      meta.Name,
				Category:    "mutation",
				Description: fmt.Sprintf("Updates an existing record by primary key ID in the '%s' module using PascalCase attribute names.", meta.Name),
				Examples: []string{
					`{"entity": "subscriber", "id": "1", "payload": {"Email": "updated@example.com"}}`,
				},
				Method:   http.MethodPost,
				Endpoint: fmt.Sprintf("/%s", meta.Name),
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"entity": map[string]any{
							"type":        "string",
							"enum":        updateEntities,
							"description": fmt.Sprintf("Target entity to update in %s.", meta.Name),
						},
						"id": map[string]any{
							"type":        "string",
							"description": "Primary key ID of the record to update.",
						},
						"payload": map[string]any{
							"type":        "object",
							"description": "JSON object with PascalCase attribute names to update.",
						},
					},
					"required": []string{"entity", "id", "payload"},
				},
			},
		}

		toolDelete := DataTool{
			Tool: Tool{
				Name:        fmt.Sprintf("execute_%s_delete", meta.Name),
				Module:      meta.Name,
				Category:    "mutation",
				Description: fmt.Sprintf("Deletes a record by primary key ID in the '%s' module.", meta.Name),
				Examples: []string{
					`{"entity": "subscriber", "id": "1"}`,
				},
				Method:   http.MethodDelete,
				Endpoint: fmt.Sprintf("/%s", meta.Name),
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"entity": map[string]any{
							"type":        "string",
							"enum":        deleteEntities,
							"description": fmt.Sprintf("Target entity to delete in %s.", meta.Name),
						},
						"id": map[string]any{
							"type":        "string",
							"description": "Primary key ID of the record to delete.",
						},
					},
					"required": []string{"entity", "id"},
				},
			},
		}

		modTools := []DataTool{
			toolDescribeEntity,
			toolFetchByID,
			toolFetchByCriteria,
			toolSearchLibrary,
		}
		if len(createEntities) > 0 {
			modTools = append(modTools, toolCreate)
		}
		if len(updateEntities) > 0 {
			modTools = append(modTools, toolUpdate)
		}
		if len(deleteEntities) > 0 {
			modTools = append(modTools, toolDelete)
		}
		discovered = append(discovered, ServiceMetadata{
			Name:  meta.Name,
			Tools: modTools,
		})
	}

	return discovered, nil
}

// ToolExecutor is the shared execution base embedded by DataToolExecutor and AnalyticToolExecutor.
// Tool execution always runs on the server inside authenticated tenant boundaries (never on vappu.exe clients).
type ToolExecutor struct {
	httpClient *http.Client
}

// DataToolExecutor executes OLTP DataTools against registered DomainModules or remote HTTP endpoints.
type DataToolExecutor struct {
	ToolExecutor
}

func NewDataToolExecutor(client *http.Client) *DataToolExecutor {
	return &DataToolExecutor{
		ToolExecutor: ToolExecutor{httpClient: client},
	}
}

// Execute runs a DataTool and returns the structured StepResult, ToolExecutionDetail, and raw payload bytes.
func (e *DataToolExecutor) Execute(ctx context.Context, serviceName string, tool DataTool, args map[string]any) (StepResult, agentmodel.ToolExecutionDetail, []byte, error) {
	if scope, ok := core.GetSelfCareScope(ctx); ok {
		return e.executeSelfCareTool(ctx, scope, serviceName, tool, args)
	}
	obj, found := core.GetItem(core.PrefixString(modules.NAMESPACE, serviceName))
	if !found {
		return StepResult{}, agentmodel.ToolExecutionDetail{}, nil, core.AsErr(ErrBackendUnavailable, fmt.Sprintf("service %s not found in registry", serviceName))
	}

	step := PlanStep{ServiceName: serviceName, ToolName: tool.Name, Args: args}
	bullet := formatStepBullet(step)

	var resBytes []byte
	var data any
	var execErr error

	if module, ok := obj.(modules.DomainModule); ok {
		resBytes, data, execErr = executeDataToolLocal(ctx, module, tool, args)
	} else if cfg, ok := obj.(RemoteServiceConfig); ok {
		resBytes, data, execErr = executeDataToolRemote(ctx, e.httpClient, cfg, tool, args)
	} else {
		return StepResult{}, agentmodel.ToolExecutionDetail{}, nil, core.AsErr(ErrBackendUnavailable, fmt.Sprintf("service %s does not implement DomainModule or RemoteServiceConfig", serviceName), nil)
	}

	if execErr != nil {
		sr := StepResult{
			ServiceName: serviceName,
			ToolName:    tool.Name,
			Args:        args,
			Error:       execErr.Error(),
			Bullet:      bullet,
		}
		return sr, e.buildExecutionDetail(serviceName, tool.Name, args, sr, false, 0), nil, execErr
	}

	sr := buildDataStepResult(step, data, bullet, 0)
	return sr, e.buildExecutionDetail(serviceName, tool.Name, args, sr, true, 0), resBytes, nil
}

// IsRoleAllowed returns true if the tool allows any role in userRoles (or declares no role restriction).
func (t *AnalyticTool) IsRoleAllowed(userRoles []string) bool {
	if t == nil || len(t.AllowedRoles) == 0 {
		return true
	}
	for _, r := range t.AllowedRoles {
		if r == "*" {
			return true
		}
	}
	for _, ur := range userRoles {
		normUser := normalizeRoleCode(ur)
		if normUser == "" {
			continue
		}
		for _, ar := range t.AllowedRoles {
			if normalizeRoleCode(ar) == normUser {
				return true
			}
		}
	}
	return false
}

// ToolRegistry caches parsed module+dialect .properties catalogs per tenant+modules+dialect.
type ToolRegistry struct {
	mu    sync.RWMutex
	cache map[string]map[string]*AnalyticTool
}

func NewToolRegistry() *ToolRegistry {
	return &ToolRegistry{
		cache: make(map[string]map[string]*AnalyticTool),
	}
}

func (r *ToolRegistry) Invalidate() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.cache = make(map[string]map[string]*AnalyticTool)
}

// GetTools returns the ordered AnalyticTool catalog for the given tenant, enabled domain modules, and OLAP SQL dialect.
func (r *ToolRegistry) GetTools(tenantMnemonic, dialectName string, enabledModules []string) ([]*AnalyticTool, map[string]*AnalyticTool, core.Err) {
	normDialect := normalizeDialectName(dialectName)
	mods := normalizeModuleList(enabledModules)
	cacheKey := strings.ToLower(strings.TrimSpace(tenantMnemonic)) + "|" + normDialect + "|" + strings.Join(mods, ",")

	r.mu.RLock()
	if cached, ok := r.cache[cacheKey]; ok {
		r.mu.RUnlock()
		return sortedAnalyticToolList(cached), cached, nil
	}
	r.mu.RUnlock()

	targetDialect, _ := persistence.NewDialectForName(normDialect)
	toolsMap := make(map[string]*AnalyticTool)
	rawProps := make(map[string]string)
	toolModules := make(map[string]string)

	loadJSONCatalogFile := func(f fs.File, modName, srcLabel string) core.Err {
		defer f.Close()
		specs, cerr := parseOLAPCatalogJSON(f, modName)
		if cerr != nil {
			return core.AsErr(cerr.Code(), fmt.Sprintf("%s: %s", srcLabel, cerr.Error()))
		}
		parsedTools, cerr := buildAnalyticToolsFromJSONSpecs(specs, normDialect, targetDialect)
		if cerr != nil {
			return core.AsErr(cerr.Code(), fmt.Sprintf("%s: %s", srcLabel, cerr.Error()))
		}
		for k, t := range parsedTools {
			toolsMap[k] = t
		}
		return nil
	}

	loadPropertiesFile := func(f fs.File, modName, srcLabel string) core.Err {
		defer f.Close()
		fileProps := make(map[string]string)
		if pErr := parseProperties(f, fileProps); pErr != nil {
			return core.AsErr(ErrAnalyticsToolInvalid, fmt.Sprintf("%s: %v", srcLabel, pErr))
		}
		for k, v := range fileProps {
			rawProps[k] = v
			if modName != "" {
				if dot := strings.LastIndex(k, "."); dot > 0 {
					toolModules[strings.TrimSpace(k[:dot])] = modName
				}
			}
		}
		return nil
	}

	for _, mod := range mods {
		embeddedJSON := fmt.Sprintf("resources/olap_catalog_%s.json", mod)
		if f, err := embeddedResources.Open(embeddedJSON); err == nil {
			if cerr := loadJSONCatalogFile(f, mod, "embedded "+embeddedJSON); cerr != nil {
				return nil, nil, cerr
			}
			continue
		}
		embeddedProps := fmt.Sprintf("resources/olap_tool_%s_%s.properties", mod, normDialect)
		if f, err := embeddedResources.Open(embeddedProps); err == nil {
			if cerr := loadPropertiesFile(f, mod, "embedded "+embeddedProps); cerr != nil {
				return nil, nil, cerr
			}
		}
	}

	if strings.TrimSpace(tenantMnemonic) != "" {
		tenantRoot := strings.TrimSpace(core.GetEnv(core.ENV_TENANT_DIR, "tenants"))
		olapDir := filepath.Join(tenantRoot, tenantMnemonic, "olap")
		for _, mod := range mods {
			jp := filepath.Join(olapDir, fmt.Sprintf("olap_catalog_%s.json", mod))
			if f, err := os.Open(jp); err == nil {
				if cerr := loadJSONCatalogFile(f, mod, jp); cerr != nil {
					return nil, nil, cerr
				}
			}
			pp := filepath.Join(olapDir, fmt.Sprintf("olap_tool_%s_%s.properties", mod, normDialect))
			if f, err := os.Open(pp); err == nil {
				if cerr := loadPropertiesFile(f, mod, pp); cerr != nil {
					return nil, nil, cerr
				}
			}
		}
		if f, err := os.Open(filepath.Join(olapDir, "olap_catalog.json")); err == nil {
			if cerr := loadJSONCatalogFile(f, "", filepath.Join(olapDir, "olap_catalog.json")); cerr != nil {
				return nil, nil, cerr
			}
		}
		for _, candidate := range []string{
			filepath.Join(olapDir, fmt.Sprintf("olap_tools_%s.properties", normDialect)),
			filepath.Join(olapDir, fmt.Sprintf("%s.properties", normDialect)),
		} {
			if f, err := os.Open(candidate); err == nil {
				if cerr := loadPropertiesFile(f, "", candidate); cerr != nil {
					return nil, nil, cerr
				}
			}
		}
	}

	if len(rawProps) > 0 {
		propTools, cerr := buildValidatedAnalyticTools(rawProps, toolModules, targetDialect)
		if cerr != nil {
			return nil, nil, cerr
		}
		for k, t := range propTools {
			toolsMap[k] = t
		}
	}

	r.mu.Lock()
	r.cache[cacheKey] = toolsMap
	r.mu.Unlock()

	return sortedAnalyticToolList(toolsMap), toolsMap, nil
}

// VerifyEmbeddedDialectParity checks that each embedded module catalog defines identical
// tool names, parameters, and ui_representation across postgres and mysql (which also covers mariadb) dialects.
func VerifyEmbeddedDialectParity(ctx context.Context) {
	entries, err := embeddedResources.ReadDir("resources")
	if err != nil {
		return
	}
	modulesSet := make(map[string]bool)
	for _, e := range entries {
		name := e.Name()
		if strings.HasPrefix(name, "olap_catalog_") && strings.HasSuffix(name, ".json") {
			mod := strings.TrimSuffix(strings.TrimPrefix(name, "olap_catalog_"), ".json")
			if mod != "" {
				modulesSet[mod] = true
			}
			continue
		}
		if strings.HasPrefix(name, "olap_tool_") && strings.HasSuffix(name, ".properties") {
			rest := strings.TrimSuffix(strings.TrimPrefix(name, "olap_tool_"), ".properties")
			if idx := strings.LastIndex(rest, "_"); idx > 0 {
				modulesSet[rest[:idx]] = true
			}
		}
	}
	reg := NewToolRegistry()
	for mod := range modulesSet {
		pgList, _, pgErr := reg.GetTools("", "postgres", []string{mod})
		myList, _, myErr := reg.GetTools("", "mysql", []string{mod})
		if pgErr != nil || myErr != nil {
			logger.Warning(MODULE_NAME, "olap.catalog.parity_error", ctx, mod, pgErr, myErr)
			continue
		}
		if len(pgList) != len(myList) {
			logger.Warning(MODULE_NAME, "olap.catalog.parity_count", ctx, mod, len(pgList), len(myList))
			continue
		}
		for i := range pgList {
			p, m := pgList[i], myList[i]
			if p.Name != m.Name || p.Kind != m.Kind || p.Title != m.Title || p.Entity != m.Entity || p.PeriodKind != m.PeriodKind || p.PeriodColumn != m.PeriodColumn || !maps.Equal(p.ScopeColumns, m.ScopeColumns) || p.UIRepresentation != m.UIRepresentation || !equalStringSlicesUnordered(p.UserParams, m.UserParams) {
				logger.Warning(MODULE_NAME, "olap.catalog.parity_mismatch", ctx, mod, p.Name, m.Name)
			}
		}
	}
}

// OLAPQueryResult holds structured tabular output returned by executing an AnalyticTool.
type OLAPQueryResult struct {
	Columns     []string         `json:"columns"`
	Rows        []map[string]any `json:"rows"`
	RowCount    int              `json:"row_count"`
	Truncated   bool             `json:"truncated"`
	DurationMs  int64            `json:"duration_ms"`
	BoundParams map[string]any   `json:"bound_params"`
}

// AnalyticToolExecutor executes read-only OLAP AnalyticTools via persistence.DBContext.QueryReadOnly,
// enforcing role authorization and temporal/geo scope bindings on the central server.
type AnalyticToolExecutor struct {
	ToolExecutor
	mu      sync.Mutex
	olapCtx *persistence.DBContext
}

func NewAnalyticToolExecutor(client *http.Client) *AnalyticToolExecutor {
	return &AnalyticToolExecutor{
		ToolExecutor: ToolExecutor{httpClient: client},
	}
}

// DialectName returns the active OLAP database dialect name ("postgres", "mysql", etc.).
func (e *AnalyticToolExecutor) DialectName(ctx context.Context) (string, core.Err) {
	olapCtx, cerr := e.getOLAPContext(ctx)
	if cerr != nil {
		return "", cerr
	}
	return olapCtx.Dialect.Name(), nil
}

// Execute compiles named parameters into dialect-native placeholders, enforces entitlements,
// dispatches either to a registered RemoteServiceConfig endpoint or persistence.DBContext.QueryReadOnly,
// and returns the visualization artifact and ToolExecutionDetail.
func (e *AnalyticToolExecutor) Execute(ctx context.Context, tool *AnalyticTool, params map[string]any, entitlements map[string]any) (*OLAPVisualizationArtifact, agentmodel.ToolExecutionDetail, core.Err) {
	return e.ExecuteWithOptions(ctx, tool, params, entitlements, OLAPExecOptions{})
}

// ExecuteWithOptions applies optional deterministic period, geography, and role-hint resolvers
// before entitlement enforcement, type coercion, and SQL compilation.
func (e *AnalyticToolExecutor) ExecuteWithOptions(ctx context.Context, tool *AnalyticTool, params map[string]any, entitlements map[string]any, opts OLAPExecOptions) (*OLAPVisualizationArtifact, agentmodel.ToolExecutionDetail, core.Err) {
	mnemonic, cerr := e.requireTenantContext(ctx)
	if cerr != nil {
		return nil, agentmodel.ToolExecutionDetail{}, cerr
	}

	userRoles := extractStringSlice(entitlements, "roles")
	if !tool.IsRoleAllowed(userRoles) {
		return nil, agentmodel.ToolExecutionDetail{}, core.AsErr(ErrAnalyticsAccessDenied, fmt.Sprintf("role not authorized for tool %q", tool.Name))
	}

	if tool.Module != "" {
		if obj, found := core.GetItem(core.PrefixString(modules.NAMESPACE, tool.Module)); found {
			if cfg, ok := obj.(RemoteServiceConfig); ok {
				return e.executeAnalyticToolRemote(ctx, cfg, tool, params, opts)
			}
		}
	}

	olapCtx, cerr := e.getOLAPContext(ctx)
	if cerr != nil {
		return nil, agentmodel.ToolExecutionDetail{}, cerr
	}

	effectiveParams := make(map[string]any, len(params)+len(tool.Defaults)+6)
	for k, v := range params {
		if !strings.HasPrefix(k, "_") && v != nil {
			if s, ok := v.(string); ok && strings.TrimSpace(s) == "" {
				continue
			}
			effectiveParams[k] = v
		}
	}

	now := resolveTenantNow(ctx)
	if strings.TrimSpace(opts.PeriodExpr) != "" {
		applyResolvedPeriodExpr(tool, effectiveParams, opts.PeriodExpr, now)
	}
	if strings.TrimSpace(opts.GeoExpr) != "" {
		applyResolvedGeoExpr(tool, effectiveParams, entitlements, opts.GeoExpr)
	}

	if tool.PeriodPolicy == "required" && !hasSuppliedTemporalParam(tool, effectiveParams) {
		return nil, agentmodel.ToolExecutionDetail{}, core.AsErr(ErrAnalyticsToolInvalid, fmt.Sprintf("tool %q requires an explicit time period", tool.Name))
	}

	defaultFilled := make(map[string]bool)
	for k, defExpr := range tool.Defaults {
		if _, isScoped := tool.ScopeBindings[k]; isScoped {
			continue
		}
		if _, exists := effectiveParams[k]; !exists {
			effectiveParams[k] = resolveDefaultParamValue(defExpr, now)
			defaultFilled[k] = true
		}
	}

	activeGrants, cerr := applyScopeBindingsWithOptions(tool, effectiveParams, entitlements, defaultFilled, opts.RoleHint, now)
	if cerr != nil {
		return nil, agentmodel.ToolExecutionDetail{}, cerr
	}

	for k, defExpr := range tool.Defaults {
		if _, exists := effectiveParams[k]; !exists {
			effectiveParams[k] = resolveDefaultParamValue(defExpr, now)
		}
	}

	if cerr := coerceAndValidateParams(tool, effectiveParams); cerr != nil {
		return nil, agentmodel.ToolExecutionDetail{}, cerr
	}

	effectiveParams["_tenant_mnemonic"] = mnemonic
	effectiveParams["_user_id"], _ = core.GetUserId(ctx)
	if t, ok := core.GetValue(ctx, coremodel.TenantKey); ok && t.GetId() > 0 {
		effectiveParams["_tenant_id"] = t.GetId()
	}
	effectiveParams["_scope_mode"] = resolveEffectiveScopeMode(activeGrants)
	if resolvedRoles := extractUniqueRolesFromGrants(activeGrants); len(resolvedRoles) > 0 {
		effectiveParams["_resolved_roles"] = resolvedRoles
	} else {
		effectiveParams["_resolved_roles"] = userRoles
	}

	execTool := tool
	var cubeDims []string
	if tool.Cube != nil {
		cubeSQL, cubeViz, cubeUICfg, dims, cErr := compileCubeSQL(tool, effectiveParams, olapCtx.Dialect)
		if cErr != nil {
			return nil, agentmodel.ToolExecutionDetail{}, cErr
		}
		cloned := *tool
		cloned.SQL = cubeSQL
		cloned.UIRepresentation = cubeViz
		cloned.UIConfig = cubeUICfg
		execTool = &cloned
		cubeDims = dims
	}

	rawSQL, cerr := buildDynamicOLAPSQL(execTool, effectiveParams, olapCtx.Dialect)
	if cerr != nil {
		return nil, agentmodel.ToolExecutionDetail{}, cerr
	}
	compiledSQL, args, cerr := compileNamedSQL(rawSQL, effectiveParams, olapCtx.Dialect)
	if cerr != nil {
		return nil, agentmodel.ToolExecutionDetail{}, cerr
	}
	if logger.IsDetailEnabledCtx(ctx, MODULE_NAME) {
		logger.Detail(MODULE_NAME, "olap.sql.compiled", ctx, execTool.Name, compiledSQL, fmt.Sprint(args))
	}

	cols, resultRows, truncated, durationMs, qErr := olapCtx.QueryReadOnly(ctx, compiledSQL, args, defaultMaxRows, defaultQueryTimeout)
	if qErr != nil {
		ted := e.buildExecutionDetail(execTool.Module, execTool.Name, params, map[string]any{"error": qErr.Error()}, false, durationMs)
		return nil, ted, core.AsErr(ErrAnalyticsQueryFailed, fmt.Sprintf("tool %s query error: %v", execTool.Name, qErr))
	}
	periodMode, activeScopes := summarizeOLAPQueryFingerprint(execTool, effectiveParams)
	fpToolLabel := execTool.Name
	if len(cubeDims) > 0 {
		fpToolLabel = fmt.Sprintf("%s[%s]", execTool.Name, strings.Join(cubeDims, ","))
	}
	logger.Info(MODULE_NAME, "olap.sql.fingerprint", ctx, fpToolLabel, olapCtx.Dialect.Name(), execTool.PeriodKind, periodMode, activeScopes, durationMs, len(resultRows))

	publicBound := make(map[string]any, len(effectiveParams))
	for k, v := range effectiveParams {
		if !strings.HasPrefix(k, "_") {
			publicBound[k] = v
		}
	}

	qRes := &OLAPQueryResult{
		Columns:     cols,
		Rows:        resultRows,
		RowCount:    len(resultRows),
		Truncated:   truncated,
		DurationMs:  durationMs,
		BoundParams: publicBound,
	}
	artifact := buildVisualizationArtifact(execTool, qRes)
	ted := e.buildExecutionDetail(execTool.Module, execTool.Name, params, artifact, true, durationMs)
	return artifact, ted, nil
}
