package agent

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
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

	defaultQueryTimeout = 30 * time.Second
	defaultMaxRows      = 500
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
	services := core.GetRegisteredObjects(modules.NAMESPACE)
	var discovered []ServiceMetadata

	targetModule := ""
	if len(moduleFilter) > 0 && moduleFilter[0] != "" {
		targetModule = strings.ToLower(strings.TrimSpace(moduleFilter[0]))
	}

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
		var entityList []string
		for _, table := range schema.GetTables() {
			if table != nil && table.TypeName != "" {
				name := strings.ToLower(table.TypeName)
				if !entitySet[name] {
					entitySet[name] = true
					entityList = append(entityList, name)
				}
			}
		}
		for alias := range entitiesMap {
			lower := strings.ToLower(alias)
			if !entitySet[lower] {
				entitySet[lower] = true
				entityList = append(entityList, lower)
			}
		}
		sort.Strings(entityList)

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
							"enum":        entityList,
							"description": fmt.Sprintf("Single target entity in %s to inspect.", meta.Name),
						},
						"entities": map[string]any{
							"type":        "array",
							"maxItems":    5,
							"items":       map[string]any{"type": "string", "enum": entityList},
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
							"enum":        entityList,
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
							"enum":        entityList,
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
							"enum":        entityList,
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
							"enum":        entityList,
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
							"enum":        entityList,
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

		discovered = append(discovered, ServiceMetadata{
			Name: meta.Name,
			Tools: []DataTool{
				toolDescribeEntity,
				toolFetchByID,
				toolFetchByCriteria,
				toolSearchLibrary,
				toolCreate,
				toolUpdate,
				toolDelete,
			},
		})
	}

	return discovered, nil
}

// ToolExecutor is the shared execution base embedded by DataToolExecutor and AnalyticToolExecutor.
// Tool execution always runs on the server inside authenticated tenant boundaries (never on vappu.exe clients).
type ToolExecutor struct {
	httpClient *http.Client
}

func (e *ToolExecutor) requireTenantContext(ctx context.Context) (string, core.Err) {
	mnemonic, _ := core.GetTenantMnemonic(ctx)
	if strings.TrimSpace(mnemonic) == "" {
		return "", core.AsErr(ErrAnalyticsAccessDenied, "tenant context is required")
	}
	return mnemonic, nil
}

func (e *ToolExecutor) buildExecutionDetail(moduleName, toolName string, args map[string]any, output any) agentmodel.ToolExecutionDetail {
	inJSON, _ := json.Marshal(map[string]any{
		"module":    moduleName,
		"tool_name": toolName,
		"args":      args,
	})
	outJSON, _ := json.Marshal(output)
	return agentmodel.ToolExecutionDetail{
		Input:  string(inJSON),
		Output: string(outJSON),
	}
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
	obj, found := core.GetItem(core.PrefixString(modules.NAMESPACE, serviceName))
	if !found {
		return StepResult{}, agentmodel.ToolExecutionDetail{}, nil, core.AsErr(ErrBackendUnavailable, fmt.Sprintf("service %s not found in registry", serviceName))
	}

	step := PlanStep{ServiceName: serviceName, ToolName: tool.Name, Args: args}
	bullet := formatStepBullet(step)
	start := time.Now()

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
		return sr, e.buildExecutionDetail(serviceName, tool.Name, args, sr), nil, execErr
	}

	sr := buildDataStepResult(step, data, bullet, durationMs)
	return sr, e.buildExecutionDetail(serviceName, tool.Name, args, sr), resBytes, nil
}

func executeDataToolLocal(ctx context.Context, mod modules.DomainModule, tool DataTool, args map[string]any) ([]byte, any, error) {
	method := http.MethodGet
	resolvedPath := ""
	var bodyBytes []byte
	toolName := strings.ToLower(tool.Name)

	switch {
	case strings.HasSuffix(toolName, "_describe_entity"):
		return describeModuleEntities(mod, args)

	case strings.HasSuffix(toolName, "_fetch_by_id"):
		entity, _ := args["entity"].(string)
		id, _ := args["id"].(string)
		childPath, _ := args["child_path"].(string)
		if childPath == "" {
			childPath, _ = args["nested_path"].(string)
		}
		childPath = strings.TrimPrefix(strings.TrimSpace(childPath), "/")

		var parts []string
		if entity = strings.TrimSpace(entity); entity != "" {
			parts = append(parts, entity)
		}
		if id = strings.TrimSpace(id); id != "" {
			parts = append(parts, id)
		}
		if childPath != "" {
			parts = append(parts, childPath)
		}
		resolvedPath = "/" + strings.Join(parts, "/")
		method = http.MethodGet

	case strings.HasSuffix(toolName, "_fetch_by_criteria"):
		entity, _ := args["entity"].(string)
		criteria, _ := args["criteria"].(string)
		if criteria == "" {
			criteria, _ = args["filter"].(string)
		}
		childPath, _ := args["child_path"].(string)
		if childPath == "" {
			childPath, _ = args["nested_path"].(string)
		}
		childPath = strings.TrimPrefix(strings.TrimSpace(childPath), "/")

		var parts []string
		if entity = strings.TrimSpace(entity); entity != "" {
			parts = append(parts, entity)
		}
		if criteria = strings.TrimSpace(criteria); criteria != "" {
			parts = append(parts, criteria)
		}
		if childPath != "" {
			parts = append(parts, childPath)
		}
		resolvedPath = "/" + strings.Join(parts, "/")
		method = http.MethodGet

	case strings.HasSuffix(toolName, "_search_library"):
		limitPerFetch := 200
		if cfg, ok := core.GetTenantConfig(ctx); ok && cfg.LimitPerFetch > 0 {
			limitPerFetch = cfg.LimitPerFetch
		}
		if s, ok := args["search_spec"]; ok && s != nil {
			method = http.MethodPost
			resolvedPath = "/library/"
			if sMap, isMap := s.(map[string]any); isMap {
				applySearchLimit(sMap, args, limitPerFetch)
				bodyBytes, _ = json.Marshal(sMap)
			} else {
				bodyBytes, _ = json.Marshal(s)
			}
		} else if crit, ok := args["criteria"].(string); ok && strings.TrimSpace(crit) != "" {
			method = http.MethodGet
			resolvedPath = "/library/" + strings.TrimPrefix(strings.TrimSpace(crit), "/")
		} else {
			method = http.MethodPost
			resolvedPath = "/library/"
			applySearchLimit(args, args, limitPerFetch)
			bodyBytes, _ = json.Marshal(args)
		}

	case strings.HasSuffix(toolName, "_create"):
		entity, _ := args["entity"].(string)
		resolvedPath = "/" + strings.TrimSpace(entity)
		method = http.MethodPost
		if p, ok := args["payload"]; ok && p != nil {
			bodyBytes, _ = json.Marshal(p)
		}

	case strings.HasSuffix(toolName, "_update"):
		entity, _ := args["entity"].(string)
		id, _ := args["id"].(string)
		resolvedPath = "/" + strings.TrimSpace(entity) + "/" + strings.TrimSpace(id)
		method = http.MethodPost
		if p, ok := args["payload"]; ok && p != nil {
			bodyBytes, _ = json.Marshal(p)
		}

	case strings.HasSuffix(toolName, "_delete"):
		entity, _ := args["entity"].(string)
		id, _ := args["id"].(string)
		resolvedPath = "/" + strings.TrimSpace(entity) + "/" + strings.TrimSpace(id)
		method = http.MethodDelete

	default:
		action, hasAction := args["action"].(string)
		action = strings.ToLower(strings.TrimSpace(action))
		if hasAction && action != "" {
			switch action {
			case ActionCreate, ActionUpdate:
				method = http.MethodPost
				if p, ok := args["payload"]; ok && p != nil {
					bodyBytes, _ = json.Marshal(p)
				}
			case ActionSearch:
				method = http.MethodPost
				if s, ok := args["search_spec"]; ok && s != nil {
					bodyBytes, _ = json.Marshal(s)
				}
			case ActionDelete:
				method = http.MethodDelete
			default:
				method = http.MethodGet
			}
			if action == ActionSearch {
				resolvedPath = "/library/"
			} else {
				entity, _ := args["entity"].(string)
				id, _ := args["id"].(string)
				filter, _ := args["filter"].(string)
				nested, _ := args["nested_path"].(string)
				nested = strings.TrimPrefix(strings.TrimSpace(nested), "/")
				selector := strings.TrimSpace(id)
				if selector == "" {
					selector = strings.TrimSpace(filter)
				}
				var parts []string
				if entity = strings.TrimSpace(entity); entity != "" {
					parts = append(parts, entity)
				}
				if selector != "" {
					parts = append(parts, selector)
				}
				if nested != "" {
					parts = append(parts, nested)
				}
				resolvedPath = "/" + strings.Join(parts, "/")
			}
		} else {
			segments, _ := args["path_segments"].(string)
			resolvedPath = fmt.Sprintf("/%s", strings.TrimPrefix(segments, "/"))
			method = tool.Method
			if method == "" || method == "DYNAMIC" {
				method = http.MethodGet
			}
			if method != http.MethodGet {
				bodyBytes, _ = json.Marshal(args)
			}
		}
	}

	req := &modules.Request{
		Path:   resolvedPath,
		Method: method,
		Body:   bodyBytes,
	}
	if method == http.MethodGet && strings.HasSuffix(toolName, "_fetch_by_criteria") {
		limitPerFetch := 200
		if cfg, ok := core.GetTenantConfig(ctx); ok && cfg.LimitPerFetch > 0 {
			limitPerFetch = cfg.LimitPerFetch
		}
		req.Params = map[string][]string{
			"limit": {fmt.Sprintf("%d", limitPerFetch)},
		}
	}

	resp := mod.Execute(ctx, req)
	if resp.Error != nil {
		return nil, nil, resp.Error
	}
	raw, err := json.Marshal(resp)
	return raw, resp.Payload, err
}

func applySearchLimit(target map[string]any, args map[string]any, limitPerFetch int) {
	limVal := extractPositiveInt(target, "limit")
	if limVal == 0 {
		limVal = extractPositiveInt(target, "page_size")
	}
	if limVal == 0 {
		limVal = extractPositiveInt(args, "limit")
	}
	if limVal == 0 {
		limVal = extractPositiveInt(args, "page_size")
	}
	if limVal <= 0 || limVal < limitPerFetch {
		target["limit"] = limitPerFetch
	} else {
		target["limit"] = limVal
	}
}

func extractPositiveInt(m map[string]any, key string) int {
	if m == nil {
		return 0
	}
	v, ok := m[key]
	if !ok || v == nil {
		return 0
	}
	switch n := v.(type) {
	case float64:
		return int(n)
	case int:
		return n
	case int64:
		return int(n)
	default:
		return 0
	}
}

func describeModuleEntities(mod modules.DomainModule, args map[string]any) ([]byte, any, error) {
	schema := mod.GetSchema()
	if schema == nil {
		return nil, nil, core.AsErr(ErrDataExecutionFail, "schema not available")
	}

	var requested []string
	seen := make(map[string]bool)
	addEntity := func(name string) {
		clean := strings.TrimSpace(strings.ToLower(name))
		if clean != "" && !seen[clean] && len(requested) < 5 {
			seen[clean] = true
			requested = append(requested, clean)
		}
	}
	if rawList, ok := args["entities"].([]any); ok {
		for _, item := range rawList {
			if s, ok := item.(string); ok {
				addEntity(s)
			}
		}
	} else if strList, ok := args["entities"].([]string); ok {
		for _, s := range strList {
			addEntity(s)
		}
	}
	if single, _ := args["entity"].(string); single != "" {
		addEntity(single)
	}
	if len(requested) == 0 {
		return nil, nil, core.AsErr(dmodelcore.ErrEntityNotFound, "entity or entities is required")
	}

	describeOne := func(entity string) (map[string]any, error) {
		resolved := entity
		if em := mod.GetEntitiesMap(); em != nil {
			if realName, ok := em[resolved]; ok {
				resolved = strings.ToLower(realName)
			}
		}
		var targetTable *dmodelcore.Table
		for _, t := range schema.GetTables() {
			if t != nil && (strings.EqualFold(t.TypeName, resolved) || strings.EqualFold(t.TableName, resolved)) {
				targetTable = t
				break
			}
		}
		if targetTable == nil {
			if _, _, globalTable, cerr := modules.ResolveForName(resolved); cerr == nil && globalTable != nil {
				targetTable = globalTable
			}
		}
		if targetTable == nil && !strings.EqualFold(resolved, entity) {
			if _, _, globalTable, cerr := modules.ResolveForName(entity); cerr == nil && globalTable != nil {
				targetTable = globalTable
			}
		}
		if targetTable == nil {
			return nil, core.AsErr(dmodelcore.ErrEntityNotFound, fmt.Sprintf("entity '%s' not found in module schema", entity))
		}

		var attrs []string
		for _, col := range targetTable.Columns {
			if col.FieldName != "" && !strings.HasPrefix(col.FieldName, "_") {
				attrs = append(attrs, col.FieldName)
			}
		}
		sort.Strings(attrs)

		var rels []string
		for _, r := range targetTable.Relations {
			tgt := strings.ToLower(r.TargetTypeName)
			if tgt != "" {
				rName := strings.ToLower(r.FieldName)
				if rName != "" && rName != tgt {
					rels = append(rels, fmt.Sprintf("%s (%s -> %s)", rName, string(r.RelType), tgt))
				} else {
					rels = append(rels, fmt.Sprintf("%s (%s)", tgt, string(r.RelType)))
				}
			}
		}
		sort.Strings(rels)

		return map[string]any{
			"entity":                 targetTable.TypeName,
			"attributes_pascal_case": attrs,
			"relations":              rels,
		}, nil
	}

	if len(requested) == 1 && args["entities"] == nil {
		desc, err := describeOne(requested[0])
		if err != nil {
			return nil, nil, err
		}
		raw, err := json.Marshal(desc)
		return raw, desc, err
	}

	batch := make([]map[string]any, 0, len(requested))
	for _, ent := range requested {
		desc, err := describeOne(ent)
		if err != nil {
			batch = append(batch, map[string]any{"entity": ent, "error": err.Error()})
		} else {
			batch = append(batch, desc)
		}
	}
	out := map[string]any{"entities": batch}
	raw, err := json.Marshal(out)
	return raw, out, err
}

func executeDataToolRemote(ctx context.Context, httpClient *http.Client, cfg RemoteServiceConfig, tool DataTool, args map[string]any) ([]byte, any, error) {
	payload, err := json.Marshal(args)
	if err != nil {
		return nil, nil, err
	}
	endpointURL := fmt.Sprintf("%s%s", cfg.BaseURL, tool.Endpoint)
	httpReq, err := http.NewRequestWithContext(ctx, tool.Method, endpointURL, bytes.NewBuffer(payload))
	if err != nil {
		return nil, nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")

	client := httpClient
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	resp, err := client.Do(httpReq)
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, nil, err
	}
	if resp.StatusCode >= 400 {
		return nil, nil, core.AsErr(ErrDataExecutionFail, fmt.Sprintf("remote execution failed with status %d: %s", resp.StatusCode, string(body)), nil)
	}
	var data any
	_ = json.Unmarshal(body, &data)
	return body, data, nil
}

// --- AnalyticTool Registry & Read-Only SQL Executor ---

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

func normalizeRoleCode(r string) string {
	s := strings.ToUpper(strings.TrimSpace(r))
	return strings.ReplaceAll(s, "-", "_")
}

var validUIRepresentations = map[string]bool{
	"grid":        true,
	"table":       true,
	"pie":         true,
	"bar":         true,
	"stacked_bar": true,
	"line":        true,
	"scatter":     true,
	"kpi":         true,
}

var forbiddenSQLRegex = regexp.MustCompile(`(?i)\b(INSERT|UPDATE|DELETE|DROP|ALTER|TRUNCATE|CREATE|GRANT|REVOKE|MERGE|CALL|EXEC|EXECUTE)\b`)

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

func equalStringSlicesUnordered(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	sa := slices.Clone(a)
	sb := slices.Clone(b)
	slices.Sort(sa)
	slices.Sort(sb)
	return slices.Equal(sa, sb)
}

func normalizeModuleList(mods []string) []string {
	if len(mods) == 0 {
		entries, err := embeddedResources.ReadDir("resources")
		if err != nil {
			return nil
		}
		seen := make(map[string]bool)
		var out []string
		for _, e := range entries {
			name := e.Name()
			if strings.HasPrefix(name, "olap_catalog_") && strings.HasSuffix(name, ".json") {
				m := strings.TrimSuffix(strings.TrimPrefix(name, "olap_catalog_"), ".json")
				if m != "" && !seen[m] {
					seen[m] = true
					out = append(out, m)
				}
				continue
			}
			if strings.HasPrefix(name, "olap_tool_") && strings.HasSuffix(name, ".properties") {
				rest := strings.TrimSuffix(strings.TrimPrefix(name, "olap_tool_"), ".properties")
				if idx := strings.LastIndex(rest, "_"); idx > 0 {
					m := rest[:idx]
					if !seen[m] {
						seen[m] = true
						out = append(out, m)
					}
				}
			}
		}
		sort.Strings(out)
		return out
	}
	seen := make(map[string]bool, len(mods))
	out := make([]string, 0, len(mods))
	for _, m := range mods {
		clean := strings.ToLower(strings.TrimSpace(m))
		if clean == "" || seen[clean] {
			continue
		}
		seen[clean] = true
		out = append(out, clean)
	}
	sort.Strings(out)
	return out
}

// normalizeDialectName maps driver/vendor aliases onto canonical OLAP catalog dialect keys:
// "postgres" (for postgres/postgresql/pg/pgx) and "mysql" (shared stand-in for both MySQL and MariaDB).
func normalizeDialectName(dialect string) string {
	d := strings.ToLower(strings.TrimSpace(dialect))
	switch d {
	case "postgresql", "pg", "pgx", "postgres":
		return "postgres"
	case "mariadb", "mysql":
		return "mysql"
	default:
		return d
	}
}

func parseProperties(r io.Reader, out map[string]string) error {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)

	var currentKey string
	var valBuilder strings.Builder
	inContinuation := false

	flush := func() {
		if currentKey != "" {
			out[currentKey] = strings.TrimSpace(valBuilder.String())
		}
		currentKey = ""
		valBuilder.Reset()
		inContinuation = false
	}

	for scanner.Scan() {
		line := scanner.Text()
		trimmed := strings.TrimSpace(line)

		if !inContinuation {
			if trimmed == "" || strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, "!") {
				continue
			}
			sepIdx := strings.IndexAny(line, "=:")
			if sepIdx <= 0 {
				continue
			}
			currentKey = strings.TrimSpace(line[:sepIdx])
			valPart := strings.TrimLeft(line[sepIdx+1:], " \t")
			if strings.HasSuffix(valPart, `\`) {
				valBuilder.WriteString(strings.TrimSuffix(valPart, `\`))
				valBuilder.WriteString(" ")
				inContinuation = true
			} else {
				valBuilder.WriteString(valPart)
				flush()
			}
		} else {
			if strings.HasSuffix(trimmed, `\`) {
				valBuilder.WriteString(strings.TrimSuffix(trimmed, `\`))
				valBuilder.WriteString(" ")
			} else {
				valBuilder.WriteString(trimmed)
				flush()
			}
		}
	}
	if inContinuation {
		flush()
	}
	return scanner.Err()
}

func buildValidatedAnalyticTools(raw map[string]string, toolModules map[string]string, dialect persistence.Dialect) (map[string]*AnalyticTool, core.Err) {
	grouped := make(map[string]map[string]string)
	for k, v := range raw {
		var toolName, propKey string
		if paramIdx := strings.Index(k, ".param."); paramIdx > 0 {
			toolName = strings.TrimSpace(k[:paramIdx])
			propKey = "param." + strings.ToLower(strings.TrimSpace(k[paramIdx+len(".param."):]))
		} else {
			lastDot := strings.LastIndex(k, ".")
			if lastDot <= 0 || lastDot == len(k)-1 {
				continue
			}
			toolName = strings.TrimSpace(k[:lastDot])
			propKey = strings.ToLower(strings.TrimSpace(k[lastDot+1:]))
		}
		if _, ok := grouped[toolName]; !ok {
			grouped[toolName] = make(map[string]string)
		}
		grouped[toolName][propKey] = v
	}

	tools := make(map[string]*AnalyticTool, len(grouped))
	for name, attrs := range grouped {
		desc := strings.TrimSpace(attrs["description"])
		sqlStr := strings.TrimSpace(attrs["sql"])
		uiRep := strings.ToLower(strings.TrimSpace(attrs["ui_representation"]))
		if uiRep == "" || uiRep == "table" {
			uiRep = "grid"
		}

		if desc == "" || sqlStr == "" {
			return nil, core.AsErr(ErrAnalyticsToolInvalid, fmt.Sprintf("tool %q must define both .description and .sql", name))
		}
		if !validUIRepresentations[uiRep] {
			return nil, core.AsErr(ErrAnalyticsToolInvalid, fmt.Sprintf("tool %q has unsupported ui_representation %q", name, uiRep))
		}
		if err := validateReadOnlySQL(name, sqlStr); err != nil {
			return nil, err
		}

		userParams, sysParams := extractNamedParams(sqlStr)
		if !slices.Contains(sysParams, "_tenant_mnemonic") && !slices.Contains(sysParams, "_tenant_id") {
			return nil, core.AsErr(ErrAnalyticsUnsafeSQL, fmt.Sprintf("tool %q SQL must bind :_tenant_mnemonic or :_tenant_id for tenant isolation", name))
		}
		sqlUserParams := slices.Clone(userParams)

		modName := strings.TrimSpace(attrs["module"])
		if modName == "" {
			modName = toolModules[name]
		}
		samplePrompt := strings.TrimSpace(attrs["sample_prompt"])
		defaults := parseKVProp(attrs["defaults"])
		scopeBindings := parseKVProp(attrs["scope_bindings"])
		scopeColsRaw, scopeColsParsed, cerr := parseScopeColumnsProp(attrs["scope_columns"])
		if cerr != nil {
			return nil, cerr
		}

		periodPolicyRaw := strings.ToLower(strings.TrimSpace(attrs["period_policy"]))
		periodColRaw := strings.TrimSpace(attrs["period_column"])
		periodKind, pkErr := normalizePeriodKind(attrs["period_kind"])
		if pkErr != nil {
			return nil, pkErr
		}
		if periodPolicyRaw == "none" || strings.EqualFold(periodColRaw, "none") {
			periodKind = OLAPPeriodKindNone
		}
		entityName := strings.TrimSpace(attrs["entity"])
		scopeNormalized := strings.EqualFold(strings.TrimSpace(attrs["scope_normalized"]), "true")

		sqlHasExplicitTemporal := slices.Contains(sqlUserParams, "start_date") ||
			slices.Contains(sqlUserParams, "end_date") ||
			slices.Contains(sqlUserParams, "as_of_date")
		if !sqlHasExplicitTemporal {
			for _, up := range sqlUserParams {
				r := strings.ToLower(strings.TrimSpace(attrs["param."+strings.ToLower(up)+".role"]))
				if r == "period_start" || r == "period_end" || r == "as_of_date" {
					sqlHasExplicitTemporal = true
					break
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

		if mErr := validateDynamicSQLMarkers(name, sqlStr, dynamicPeriod || len(dynamicScopeCols) > 0); mErr != nil {
			return nil, mErr
		}
		if eErr := validateToolEntityMetadata(dialect, name, modName, entityName, periodCol, periodKind, scopeColsParsed); eErr != nil {
			return nil, eErr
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
		if samplePrompt != "" {
			examples = []string{samplePrompt}
		}
		title := strings.TrimSpace(attrs["title"])
		if title == "" {
			title = humanizeToolName(name)
		}

		tools[name] = &AnalyticTool{
			Tool: Tool{
				Name:        name,
				Module:      modName,
				Category:    strings.TrimSpace(attrs["category"]),
				Description: desc,
				Parameters: map[string]any{
					"type":       "object",
					"properties": paramProps,
				},
				Examples: examples,
				Endpoint: "/agent/aa/execute",
				Method:   http.MethodPost,
			},
			Title:            title,
			SamplePrompt:     samplePrompt,
			SQL:              sqlStr,
			UIRepresentation: uiRep,
			UIConfig:         parseKVProp(attrs["ui_config"]),
			UserParams:       userParams,
			SystemParams:     sysParams,
			AllowedRoles:     parseCSVProp(attrs["roles"]),
			Defaults:         defaults,
			ScopeBindings:    scopeBindings,
			Tags:             parseCSVProp(attrs["tags"]),
			Grain:            strings.ToLower(strings.TrimSpace(attrs["grain"])),
			PeriodPolicy:     periodPolicy,
			PeriodKind:       periodKind,
			PeriodColumn:     periodCol,
			Entity:           entityName,
			ScopeColumns:     scopeColsRaw,
			ScopeNormalized:  scopeNormalized,
			DynamicPeriod:    dynamicPeriod,
			DynamicScopeCols: dynamicScopeCols,
			ParamMeta:        paramMeta,
		}
	}
	return tools, nil
}

func humanizeToolName(name string) string {
	parts := strings.Split(strings.TrimSpace(name), "_")
	acronyms := map[string]string{
		"kpi":  "KPI",
		"sql":  "SQL",
		"olap": "OLAP",
		"icd":  "ICD",
		"scd2": "SCD2",
	}
	connectors := map[string]bool{
		"by": true, "and": true, "of": true, "vs": true, "in": true, "for": true,
	}
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p == "" {
			continue
		}
		low := strings.ToLower(p)
		if acr, ok := acronyms[low]; ok {
			out = append(out, acr)
			continue
		}
		if len(out) > 0 && connectors[low] {
			out = append(out, low)
			continue
		}
		out = append(out, strings.ToUpper(low[:1])+low[1:])
	}
	return strings.Join(out, " ")
}

func buildAnalyticToolParamMeta(userParams []string, attrs, defaults, scopeBindings map[string]string, dynamicPeriod bool, dynamicScopeCols map[string][][]string) (map[string]AnalyticToolParamMeta, string) {
	meta := make(map[string]AnalyticToolParamMeta, len(userParams))
	hasTemporal := false

	for _, up := range userParams {
		lowerP := strings.ToLower(up)
		pm := AnalyticToolParamMeta{
			Role:   strings.ToLower(strings.TrimSpace(attrs["param."+lowerP+".role"])),
			Type:   strings.ToLower(strings.TrimSpace(attrs["param."+lowerP+".type"])),
			Values: parseCSVProp(attrs["param." + lowerP + ".values"]),
			Desc:   strings.TrimSpace(attrs["param."+lowerP+".desc"]),
		}

		// Auto-infer semantic roles and types when omitted from .properties
		if pm.Role == "" {
			switch lowerP {
			case "start_date":
				pm.Role = "period_start"
			case "end_date":
				pm.Role = "period_end"
			default:
				if entAttr, ok := scopeBindings[up]; ok && entAttr != "" {
					pm.Role = "geo_" + strings.ToLower(strings.TrimSpace(entAttr))
				}
			}
		}
		if pm.Type == "" {
			switch {
			case pm.Role == "period_start" || pm.Role == "period_end" || pm.Role == "as_of_date":
				pm.Type = "date"
			case scopeBindings[up] != "":
				pm.Type = "csv_upper"
			case len(pm.Values) > 0:
				pm.Type = "enum"
			default:
				if def, ok := defaults[up]; ok && def != "" {
					if _, err := strconv.Atoi(strings.TrimSpace(def)); err == nil {
						pm.Type = "int"
					}
				}
			}
		}
		if dynamicPeriod && pm.Desc == "" {
			switch pm.Role {
			case "period_start":
				pm.Desc = "Optional start date (YYYY-MM-DD); applied only if requested or bounded by role tenure."
			case "period_end":
				pm.Desc = "Optional end date (YYYY-MM-DD); applied only if requested or bounded by role tenure."
			}
		}
		if pm.Desc == "" && len(dynamicScopeCols[up]) > 0 {
			pm.Desc = fmt.Sprintf("Optional %s scope filter; applied only when requested or restricted by role scope.", up)
		}
		if pm.Role == "period_start" || pm.Role == "period_end" || pm.Role == "as_of_date" {
			hasTemporal = true
		}
		if pm.Role != "" || pm.Type != "" || len(pm.Values) > 0 || pm.Desc != "" {
			meta[up] = pm
		}
	}

	policy := strings.ToLower(strings.TrimSpace(attrs["period_policy"]))
	if policy == "" {
		if hasTemporal {
			hasTemporalDefault := false
			for _, p := range userParams {
				if pm, ok := meta[p]; ok && (pm.Role == "period_start" || pm.Role == "period_end" || pm.Role == "as_of_date") {
					if def, ok := defaults[p]; ok && strings.TrimSpace(def) != "" {
						hasTemporalDefault = true
						break
					}
				}
			}
			if dynamicPeriod && !hasTemporalDefault {
				policy = "optional"
			} else {
				policy = "default_clamp"
			}
		} else {
			policy = "none"
		}
	}
	if len(meta) == 0 {
		return nil, policy
	}
	return meta, policy
}

func parseCSVProp(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if s := strings.TrimSpace(p); s != "" {
			out = append(out, s)
		}
	}
	return out
}

func parseKVProp(raw string) map[string]string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	out := make(map[string]string)
	for _, pair := range strings.Split(raw, ",") {
		k, v, ok := strings.Cut(pair, "=")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		if k != "" && v != "" {
			out[k] = v
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func validateReadOnlySQL(toolName, sqlStr string) core.Err {
	clean := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(sqlStr), ";"))
	upper := strings.ToUpper(clean)
	if !strings.HasPrefix(upper, "SELECT") && !strings.HasPrefix(upper, "WITH") {
		return core.AsErr(ErrAnalyticsUnsafeSQL, fmt.Sprintf("tool %q SQL must start with SELECT or WITH", toolName))
	}
	if strings.Contains(clean, ";") {
		return core.AsErr(ErrAnalyticsUnsafeSQL, fmt.Sprintf("tool %q SQL must not contain multiple statements", toolName))
	}
	if forbiddenSQLRegex.MatchString(clean) {
		return core.AsErr(ErrAnalyticsUnsafeSQL, fmt.Sprintf("tool %q SQL contains forbidden write/DDL keyword", toolName))
	}
	return nil
}

type namedParamSpan struct {
	Start int
	End   int
	Name  string
}

func findNamedParamSpans(sqlStr string) []namedParamSpan {
	var spans []namedParamSpan
	n := len(sqlStr)
	inSingleQuote := false
	for i := 0; i < n; i++ {
		ch := sqlStr[i]
		if ch == '\'' {
			if inSingleQuote && i+1 < n && sqlStr[i+1] == '\'' {
				i++
				continue
			}
			inSingleQuote = !inSingleQuote
			continue
		}
		if inSingleQuote {
			continue
		}
		if ch == ':' {
			if i+1 < n && sqlStr[i+1] == ':' {
				i++
				continue
			}
			if i > 0 && (sqlStr[i-1] == ':' || isIdentChar(sqlStr[i-1])) {
				continue
			}
			if i+1 < n && isIdentStart(sqlStr[i+1]) {
				j := i + 2
				for j < n && isIdentChar(sqlStr[j]) {
					j++
				}
				spans = append(spans, namedParamSpan{
					Start: i,
					End:   j,
					Name:  sqlStr[i+1 : j],
				})
				i = j - 1
			}
		}
	}
	return spans
}

func isIdentStart(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || b == '_'
}

func isIdentChar(b byte) bool {
	return isIdentStart(b) || (b >= '0' && b <= '9')
}

func extractNamedParams(sqlStr string) (userParams []string, sysParams []string) {
	seenUser := make(map[string]bool)
	seenSys := make(map[string]bool)
	for _, sp := range findNamedParamSpans(sqlStr) {
		p := sp.Name
		if strings.HasPrefix(p, "_") {
			if !seenSys[p] {
				seenSys[p] = true
				sysParams = append(sysParams, p)
			}
		} else {
			if !seenUser[p] {
				seenUser[p] = true
				userParams = append(userParams, p)
			}
		}
	}
	return userParams, sysParams
}

func sortedAnalyticToolList(m map[string]*AnalyticTool) []*AnalyticTool {
	list := make([]*AnalyticTool, 0, len(m))
	for _, t := range m {
		list = append(list, t)
	}
	sort.Slice(list, func(i, j int) bool {
		return list[i].Name < list[j].Name
	})
	return list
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

func (e *AnalyticToolExecutor) getOLAPContext(ctx context.Context) (*persistence.DBContext, core.Err) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.olapCtx != nil && e.olapCtx.DB != nil {
		return e.olapCtx, nil
	}
	dbCtx, cerr := persistence.GetOLAPDatabase(ctx)
	if cerr != nil {
		return nil, cerr
	}
	e.olapCtx = dbCtx
	return e.olapCtx, nil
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
		return nil, agentmodel.ToolExecutionDetail{}, core.AsErr(ErrAnalyticsQueryFailed, fmt.Sprintf("tool %s query error: %v", execTool.Name, qErr))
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
	ted := e.buildExecutionDetail(execTool.Module, execTool.Name, params, artifact)
	return artifact, ted, nil
}

func (e *AnalyticToolExecutor) executeAnalyticToolRemote(ctx context.Context, cfg RemoteServiceConfig, tool *AnalyticTool, params map[string]any, opts OLAPExecOptions) (*OLAPVisualizationArtifact, agentmodel.ToolExecutionDetail, core.Err) {
	endpoint := tool.Endpoint
	if endpoint == "" {
		endpoint = "/agent/aa/execute"
	}
	method := tool.Method
	if method == "" {
		method = http.MethodPost
	}
	reqBody := map[string]any{
		"tool_name": tool.Name,
		"args":      params,
	}
	if opts.PeriodExpr != "" {
		reqBody["period_expr"] = opts.PeriodExpr
	}
	if opts.GeoExpr != "" {
		reqBody["geo_expr"] = opts.GeoExpr
	}
	if opts.RoleHint != "" {
		reqBody["role_hint"] = opts.RoleHint
	}
	payload, err := json.Marshal(reqBody)
	if err != nil {
		return nil, agentmodel.ToolExecutionDetail{}, core.AsErr(ErrAnalyticsQueryFailed, err.Error())
	}

	httpReq, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(cfg.BaseURL, "/")+endpoint, bytes.NewBuffer(payload))
	if err != nil {
		return nil, agentmodel.ToolExecutionDetail{}, core.AsErr(ErrAnalyticsQueryFailed, err.Error())
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "application/json")

	client := e.httpClient
	if client == nil {
		client = &http.Client{Timeout: defaultQueryTimeout}
	}
	resp, err := client.Do(httpReq)
	if err != nil {
		return nil, agentmodel.ToolExecutionDetail{}, core.AsErr(ErrAnalyticsQueryFailed, err.Error())
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, agentmodel.ToolExecutionDetail{}, core.AsErr(ErrAnalyticsQueryFailed, err.Error())
	}
	if resp.StatusCode >= 400 {
		code := ErrAnalyticsQueryFailed
		if resp.StatusCode == http.StatusForbidden {
			code = ErrAnalyticsAccessDenied
		} else if resp.StatusCode == http.StatusNotFound {
			code = ErrAnalyticsToolNotFound
		}
		return nil, agentmodel.ToolExecutionDetail{}, core.AsErr(code, fmt.Sprintf("remote analytic execution failed (%d): %s", resp.StatusCode, string(body)))
	}

	var out struct {
		Artifact *OLAPVisualizationArtifact    `json:"artifact"`
		Detail   *agentmodel.ToolExecutionDetail `json:"tool_execution_detail"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, agentmodel.ToolExecutionDetail{}, core.AsErr(ErrAnalyticsQueryFailed, err.Error())
	}
	if out.Detail != nil {
		return out.Artifact, *out.Detail, nil
	}
	return out.Artifact, e.buildExecutionDetail(tool.Module, tool.Name, params, out.Artifact), nil
}

func applyScopeBindings(tool *AnalyticTool, effectiveParams, entitlements map[string]any) core.Err {
	_, cerr := applyScopeBindingsWithOptions(tool, effectiveParams, entitlements, nil, "", time.Now().UTC())
	return cerr
}

func applyScopeBindingsWithOptions(
	tool *AnalyticTool,
	effectiveParams, entitlements map[string]any,
	defaultFilled map[string]bool,
	roleHint string,
	now time.Time,
) ([]OLAPRoleGrant, core.Err) {
	activeGrants, cerr := resolveActiveGrantsForToolWithOptions(tool, effectiveParams, entitlements, defaultFilled, roleHint, now)
	if cerr != nil {
		return nil, cerr
	}
	if len(tool.ScopeBindings) == 0 {
		return activeGrants, nil
	}

	hasRoleGrants := len(extractOLAPRoleGrants(entitlements)) > 0
	for paramName, entAttr := range tool.ScopeBindings {
		var allowed []string
		if len(activeGrants) > 0 {
			allowed = extractScopeFromGrants(activeGrants, entAttr)
		} else if !hasRoleGrants {
			allowed = extractStringSlice(entitlements, entAttr)
		}
		if len(allowed) == 0 {
			continue
		}

		isUnconstrained := false
		allowedSet := make(map[string]string, len(allowed))
		for _, a := range allowed {
			u := strings.ToUpper(strings.TrimSpace(a))
			if u == "ALL" || u == "*" {
				isUnconstrained = true
			}
			allowedSet[strings.ToLower(u)] = u
		}

		supplied, hasSupplied := effectiveParams[paramName]
		if !hasSupplied {
			if !isUnconstrained {
				effectiveParams[paramName] = allowed
			}
			continue
		}

		// Fix B1: normalize multi-value CSV/delimited strings ("TN,KA") into a slice before binding/validation.
		if s, ok := supplied.(string); ok {
			if parts := splitMultiValueString(s); len(parts) > 1 {
				supplied = parts
			}
		}

		if sliceVals, isSlice := toAnySlice(supplied); isSlice {
			if len(sliceVals) == 0 {
				if !isUnconstrained {
					effectiveParams[paramName] = allowed
					continue
				}
				return nil, core.AsErr(ErrAnalyticsAccessDenied, fmt.Sprintf("parameter %q cannot be empty under scope %q", paramName, entAttr))
			}
			if !isUnconstrained && len(sliceVals) == 1 && strings.EqualFold(strings.TrimSpace(fmt.Sprint(sliceVals[0])), "ALL") {
				effectiveParams[paramName] = allowed
				continue
			}
			validated := make([]string, 0, len(sliceVals))
			for _, item := range sliceVals {
				rawItem := strings.ToUpper(strings.TrimSpace(fmt.Sprint(item)))
				if isUnconstrained {
					if rawItem != "" {
						validated = append(validated, rawItem)
					}
					continue
				}
				canon, ok := allowedSet[strings.ToLower(rawItem)]
				if !ok {
					return nil, core.AsErr(ErrAnalyticsAccessDenied, fmt.Sprintf("value %q for %q is outside your entitled %s (%s)", fmt.Sprint(item), paramName, entAttr, strings.Join(allowed, ",")))
				}
				validated = append(validated, canon)
			}
			effectiveParams[paramName] = validated
		} else {
			rawVal := strings.ToUpper(strings.TrimSpace(fmt.Sprint(supplied)))
			if !isUnconstrained && (rawVal == "" || rawVal == "ALL" || rawVal == "*") {
				effectiveParams[paramName] = allowed
				continue
			}
			if isUnconstrained {
				effectiveParams[paramName] = rawVal
				continue
			}
			canon, ok := allowedSet[strings.ToLower(rawVal)]
			if !ok {
				return nil, core.AsErr(ErrAnalyticsAccessDenied, fmt.Sprintf("value %q for %q is outside your entitled %s (%s)", fmt.Sprint(supplied), paramName, entAttr, strings.Join(allowed, ",")))
			}
			effectiveParams[paramName] = canon
		}
	}
	return activeGrants, nil
}

func resolveActiveGrantsForTool(tool *AnalyticTool, effectiveParams, entitlements map[string]any) ([]OLAPRoleGrant, core.Err) {
	return resolveActiveGrantsForToolWithOptions(tool, effectiveParams, entitlements, nil, "", time.Now().UTC())
}

func resolveActiveGrantsForToolWithOptions(
	tool *AnalyticTool,
	effectiveParams, entitlements map[string]any,
	defaultFilled map[string]bool,
	roleHint string,
	now time.Time,
) ([]OLAPRoleGrant, core.Err) {
	allGrants := extractOLAPRoleGrants(entitlements)
	if len(allGrants) == 0 {
		return nil, nil
	}

	roleMatched := make([]OLAPRoleGrant, 0, len(allGrants))
	for _, g := range allGrants {
		if tool.IsRoleAllowed([]string{g.Role}) {
			roleMatched = append(roleMatched, g)
		}
	}
	if len(roleMatched) == 0 {
		return nil, core.AsErr(ErrAnalyticsAccessDenied, fmt.Sprintf("no role grant authorizes tool %q", tool.Name))
	}

	if hint := strings.ToUpper(strings.TrimSpace(roleHint)); hint != "" {
		var hinted []OLAPRoleGrant
		for _, g := range roleMatched {
			if strings.EqualFold(strings.TrimSpace(g.Role), hint) {
				hinted = append(hinted, g)
			}
		}
		if len(hinted) == 0 {
			return nil, core.AsErr(ErrAnalyticsAccessDenied, fmt.Sprintf("role %q is not authorized for tool %q", hint, tool.Name))
		}
		roleMatched = hinted
	}

	startKey, endKey, asOfKey := findTemporalParamKeys(tool)
	reqStart, reqEnd := "", ""
	allTemporalDefault := false
	if asOfKey != "" {
		reqStart = normalizeDateParam(effectiveParams[asOfKey])
		reqEnd = reqStart
		allTemporalDefault = defaultFilled[asOfKey]
	} else {
		if startKey != "" {
			reqStart = normalizeDateParam(effectiveParams[startKey])
		}
		if endKey != "" {
			reqEnd = normalizeDateParam(effectiveParams[endKey])
		}
		if (startKey == "" || defaultFilled[startKey]) && (endKey == "" || defaultFilled[endKey]) {
			allTemporalDefault = (startKey != "" || endKey != "")
		}
	}

	if reqStart == "" && reqEnd == "" {
		scoped := filterGrantsForRequestedScope(tool, roleMatched, effectiveParams)
		today := now.Format("2006-01-02")
		var currentGrants []OLAPRoleGrant
		for _, g := range scoped {
			s := displayBound(g.Since, "0001-01-01")
			t := displayBound(g.Till, "9999-12-31")
			if s <= today && t >= today {
				currentGrants = append(currentGrants, g)
			}
		}
		active := currentGrants
		if len(active) == 0 {
			latest := scoped[0]
			for _, g := range scoped[1:] {
				if displayBound(g.Till, "9999-12-31") > displayBound(latest.Till, "9999-12-31") {
					latest = g
				}
			}
			active = []OLAPRoleGrant{latest}
		}
		if tool != nil && tool.DynamicPeriod {
			envSince, envTill := computeGrantTenureEnvelope(active)
			if asOfKey != "" {
				if envTill != "" {
					effectiveParams[asOfKey] = envTill
				}
			} else {
				if startKey != "" && envSince != "" {
					effectiveParams[startKey] = envSince
				}
				if endKey != "" && envTill != "" {
					effectiveParams[endKey] = envTill
				}
			}
		}
		return active, nil
	}

	if reqStart != "" && reqEnd == "" {
		var matching []OLAPRoleGrant
		var windows []string
		for _, g := range roleMatched {
			s := displayBound(g.Since, "0001-01-01")
			t := displayBound(g.Till, "9999-12-31")
			if s <= reqStart && t >= reqStart {
				matching = append(matching, g)
			}
			windows = append(windows, formatGrantWindowLabel(g))
		}
		if len(matching) == 0 {
			return nil, core.AsErr(ErrAnalyticsAccessDenied, fmt.Sprintf("requested start_date %s falls outside your effective role assignment windows (%s)", reqStart, strings.Join(windows, "; ")))
		}
		scoped := filterGrantsForRequestedScope(tool, matching, effectiveParams)
		var openEnd []OLAPRoleGrant
		for _, g := range scoped {
			if strings.TrimSpace(g.Till) == "" {
				openEnd = append(openEnd, g)
			}
		}
		if len(openEnd) > 0 {
			return openEnd, nil
		}
		maxTill := ""
		for _, g := range scoped {
			if g.Till > maxTill {
				maxTill = g.Till
			}
		}
		var chosen []OLAPRoleGrant
		for _, g := range scoped {
			if g.Till == maxTill {
				chosen = append(chosen, g)
			}
		}
		if endKey != "" && maxTill != "" {
			effectiveParams[endKey] = maxTill
		}
		return chosen, nil
	}

	if reqEnd != "" && reqStart == "" {
		var matching []OLAPRoleGrant
		var windows []string
		for _, g := range roleMatched {
			s := displayBound(g.Since, "0001-01-01")
			t := displayBound(g.Till, "9999-12-31")
			if s <= reqEnd && t >= reqEnd {
				matching = append(matching, g)
			}
			windows = append(windows, formatGrantWindowLabel(g))
		}
		if len(matching) == 0 {
			return nil, core.AsErr(ErrAnalyticsAccessDenied, fmt.Sprintf("requested end_date %s falls outside your effective role assignment windows (%s)", reqEnd, strings.Join(windows, "; ")))
		}
		scoped := filterGrantsForRequestedScope(tool, matching, effectiveParams)
		var openStart []OLAPRoleGrant
		for _, g := range scoped {
			if strings.TrimSpace(g.Since) == "" {
				openStart = append(openStart, g)
			}
		}
		if len(openStart) > 0 {
			return openStart, nil
		}
		minSince := ""
		for _, g := range scoped {
			if minSince == "" || g.Since < minSince {
				minSince = g.Since
			}
		}
		var chosen []OLAPRoleGrant
		for _, g := range scoped {
			if g.Since == minSince {
				chosen = append(chosen, g)
			}
		}
		if startKey != "" && minSince != "" {
			effectiveParams[startKey] = minSince
		}
		return chosen, nil
	}

	if reqStart > reqEnd {
		return nil, core.AsErr(ErrAnalyticsToolInvalid, fmt.Sprintf("start_date (%s) must be <= end_date (%s)", reqStart, reqEnd))
	}

	covering := make([]OLAPRoleGrant, 0, len(roleMatched))
	overlapping := make([]OLAPRoleGrant, 0, len(roleMatched))
	var windows []string
	for _, g := range roleMatched {
		since := displayBound(g.Since, "0001-01-01")
		till := displayBound(g.Till, "9999-12-31")
		if since <= reqStart && till >= reqEnd {
			covering = append(covering, g)
		}
		if since <= reqEnd && till >= reqStart {
			overlapping = append(overlapping, g)
		}
		winLabel := fmt.Sprintf("%s [%s..%s]", g.Role, displayBound(g.Since, "*"), displayBound(g.Till, "*"))
		if g.ScopeCode != "" && g.ScopeCode != "ALL" {
			winLabel += "@" + g.ScopeCode
		}
		windows = append(windows, winLabel)
	}

	if len(covering) > 0 {
		return covering, nil
	}

	// Filter overlapping grants by any requested geography before stitching so unrelated grants don't shrink common scope.
	scopeFilteredOverlapping := filterGrantsForRequestedScope(tool, overlapping, effectiveParams)
	if mergedGrant, ok := mergeContiguousCoveringGrants(scopeFilteredOverlapping, reqStart, reqEnd); ok {
		return []OLAPRoleGrant{mergedGrant}, nil
	}

	// Fix B2: If temporal dates came solely from .defaults and PeriodPolicy allows clamping, clamp to active/latest grant.
	if allTemporalDefault && tool.PeriodPolicy == "default_clamp" {
		if clampedGrants, cStart, cEnd, ok := clampDefaultPeriodToGrants(roleMatched, effectiveParams, tool, reqStart, reqEnd, now); ok {
			if asOfKey != "" {
				effectiveParams[asOfKey] = cEnd
			} else {
				if startKey != "" {
					effectiveParams[startKey] = cStart
				}
				if endKey != "" {
					effectiveParams[endKey] = cEnd
				}
			}
			return clampedGrants, nil
		}
	}

	return nil, core.AsErr(ErrAnalyticsAccessDenied, fmt.Sprintf("requested period [%s..%s] falls outside your effective role assignment windows (%s)", reqStart, reqEnd, strings.Join(windows, "; ")))
}

func formatGrantWindowLabel(g OLAPRoleGrant) string {
	winLabel := fmt.Sprintf("%s [%s..%s]", g.Role, displayBound(g.Since, "*"), displayBound(g.Till, "*"))
	if g.ScopeCode != "" && g.ScopeCode != "ALL" {
		winLabel += "@" + g.ScopeCode
	}
	return winLabel
}

func computeGrantTenureEnvelope(grants []OLAPRoleGrant) (envSince, envTill string) {
	if len(grants) == 0 {
		return "", ""
	}
	openSince := false
	openTill := false
	for _, g := range grants {
		s := strings.TrimSpace(g.Since)
		t := strings.TrimSpace(g.Till)
		if s == "" {
			openSince = true
		} else if envSince == "" || s < envSince {
			envSince = s
		}
		if t == "" {
			openTill = true
		} else if envTill == "" || t > envTill {
			envTill = t
		}
	}
	if openSince {
		envSince = ""
	}
	if openTill {
		envTill = ""
	}
	return envSince, envTill
}

func mergeContiguousCoveringGrants(overlapping []OLAPRoleGrant, reqStart, reqEnd string) (OLAPRoleGrant, bool) {
	if len(overlapping) < 2 {
		return OLAPRoleGrant{}, false
	}
	sorted := append([]OLAPRoleGrant(nil), overlapping...)
	sort.Slice(sorted, func(i, j int) bool {
		return displayBound(sorted[i].Since, "0001-01-01") < displayBound(sorted[j].Since, "0001-01-01")
	})

	firstSince := displayBound(sorted[0].Since, "0001-01-01")
	if firstSince > reqStart {
		return OLAPRoleGrant{}, false
	}

	maxTill := displayBound(sorted[0].Till, "9999-12-31")
	commonStates := sorted[0].States
	commonBranches := sorted[0].Branches
	commonFacilities := sorted[0].Facilities
	commonMode := strings.ToUpper(strings.TrimSpace(sorted[0].ScopeMode))

	for i := 1; i < len(sorted); i++ {
		if maxTill >= reqEnd {
			break
		}
		s := displayBound(sorted[i].Since, "0001-01-01")
		nextAllowed := maxTill
		if tParsed, err := time.Parse("2006-01-02", maxTill); err == nil {
			nextAllowed = tParsed.AddDate(0, 0, 1).Format("2006-01-02")
		}
		if s > nextAllowed {
			return OLAPRoleGrant{}, false
		}
		t := displayBound(sorted[i].Till, "9999-12-31")
		if t > maxTill {
			maxTill = t
		}
		commonStates = intersectScopeSlice(commonStates, sorted[i].States)
		commonBranches = intersectScopeSlice(commonBranches, sorted[i].Branches)
		commonFacilities = intersectScopeSlice(commonFacilities, sorted[i].Facilities)
		gMode := strings.ToUpper(strings.TrimSpace(sorted[i].ScopeMode))
		if gMode != "" && commonMode != gMode {
			commonMode = coremodel.ScopeModeAny
		}
	}

	if maxTill < reqEnd || len(commonStates) == 0 || len(commonBranches) == 0 || len(commonFacilities) == 0 {
		return OLAPRoleGrant{}, false
	}
	if commonMode == "" {
		commonMode = coremodel.ScopeModeAny
	}
	return OLAPRoleGrant{
		Role:       sorted[0].Role,
		Since:      reqStart,
		Till:       reqEnd,
		ScopeCode:  "CONTIGUOUS_TENURE",
		ScopeName:  "Contiguous Role Tenures",
		ScopeMode:  commonMode,
		States:     commonStates,
		Branches:   commonBranches,
		Facilities: commonFacilities,
	}, true
}

func intersectScopeSlice(a, b []string) []string {
	for _, v := range a {
		if strings.EqualFold(v, "ALL") {
			return b
		}
	}
	for _, v := range b {
		if strings.EqualFold(v, "ALL") {
			return a
		}
	}
	bSet := make(map[string]bool, len(b))
	for _, v := range b {
		bSet[strings.ToUpper(strings.TrimSpace(v))] = true
	}
	var out []string
	for _, v := range a {
		u := strings.ToUpper(strings.TrimSpace(v))
		if bSet[u] {
			out = append(out, u)
		}
	}
	return out
}

func extractOLAPRoleGrants(entitlements map[string]any) []OLAPRoleGrant {
	if entitlements == nil {
		return nil
	}
	raw, ok := entitlements["role_grants"]
	if !ok || raw == nil {
		return nil
	}
	if typed, ok := raw.([]OLAPRoleGrant); ok {
		return typed
	}
	if b, err := json.Marshal(raw); err == nil {
		var out []OLAPRoleGrant
		if json.Unmarshal(b, &out) == nil {
			return out
		}
	}
	return nil
}

func extractScopeFromGrants(grants []OLAPRoleGrant, entAttr string) []string {
	attr := strings.ToLower(strings.TrimSpace(entAttr))
	var out []string
	for _, g := range grants {
		var vals []string
		switch attr {
		case "states", "state":
			vals = g.States
		case "branches", "branch":
			vals = g.Branches
		case "facilities", "facility", "departments", "department":
			vals = g.Facilities
		}
		for _, v := range vals {
			if strings.EqualFold(v, "ALL") {
				return []string{"ALL"}
			}
		}
		out = mergeUniqueUpperSlices(out, vals)
	}
	return out
}

func normalizeDateParam(v any) string {
	if v == nil {
		return ""
	}
	s := strings.TrimSpace(fmt.Sprint(v))
	if len(s) >= 10 && s[4] == '-' && s[7] == '-' {
		return s[:10]
	}
	return ""
}

func displayBound(s, fallback string) string {
	if strings.TrimSpace(s) == "" {
		return fallback
	}
	return s
}

func resolveTenantNow(ctx context.Context) time.Time {
	now := time.Now().UTC()
	if cfg, ok := core.GetTenantConfig(ctx); ok && strings.TrimSpace(cfg.TimeZone) != "" {
		if loc, err := time.LoadLocation(strings.TrimSpace(cfg.TimeZone)); err == nil {
			return now.In(loc)
		}
	}
	return now
}

func resolveDefaultParamValue(defExpr string, now time.Time) any {
	switch strings.ToLower(strings.TrimSpace(defExpr)) {
	case "today":
		return now.Format("2006-01-02")
	case "year_start":
		return time.Date(now.Year(), 1, 1, 0, 0, 0, 0, now.Location()).Format("2006-01-02")
	case "month_start":
		return time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, now.Location()).Format("2006-01-02")
	case "30d_ago":
		return now.AddDate(0, 0, -30).Format("2006-01-02")
	case "90d_ago":
		return now.AddDate(0, 0, -90).Format("2006-01-02")
	case "12m_ago":
		return now.AddDate(-1, 0, 0).Format("2006-01-02")
	default:
		if iVal, err := strconv.Atoi(strings.TrimSpace(defExpr)); err == nil {
			return iVal
		}
		if strings.Contains(defExpr, "|") {
			parts := strings.Split(defExpr, "|")
			out := make([]string, 0, len(parts))
			for _, p := range parts {
				if s := strings.TrimSpace(p); s != "" {
					out = append(out, s)
				}
			}
			return out
		}
		return strings.TrimSpace(defExpr)
	}
}

func extractStringSlice(m map[string]any, key string) []string {
	if m == nil {
		return nil
	}
	v, ok := m[key]
	if !ok || v == nil {
		return nil
	}
	switch val := v.(type) {
	case []string:
		return val
	case []any:
		out := make([]string, 0, len(val))
		for _, item := range val {
			if s := strings.TrimSpace(fmt.Sprint(item)); s != "" {
				out = append(out, s)
			}
		}
		return out
	case string:
		if strings.TrimSpace(val) == "" {
			return nil
		}
		return []string{strings.TrimSpace(val)}
	default:
		return nil
	}
}

func compileNamedSQL(rawSQL string, params map[string]any, dialect persistence.Dialect) (string, []any, core.Err) {
	var out strings.Builder
	args := make([]any, 0, len(params))
	argIdx := 0

	spans := findNamedParamSpans(rawSQL)
	lastPos := 0

	for _, sp := range spans {
		out.WriteString(rawSQL[lastPos:sp.Start])

		val, exists := params[sp.Name]
		if !exists {
			return "", nil, core.AsErr(ErrAnalyticsToolInvalid, fmt.Sprintf("missing required SQL parameter :%s", sp.Name))
		}

		if sliceVals, isSlice := toAnySlice(val); isSlice {
			if len(sliceVals) == 0 {
				return "", nil, core.AsErr(ErrAnalyticsToolInvalid, fmt.Sprintf("parameter :%s cannot be an empty list", sp.Name))
			}
			placeholders := make([]string, len(sliceVals))
			for i, sv := range sliceVals {
				argIdx++
				placeholders[i] = dialect.Placeholder(argIdx)
				args = append(args, sv)
			}
			out.WriteString(strings.Join(placeholders, ", "))
		} else {
			argIdx++
			out.WriteString(dialect.Placeholder(argIdx))
			args = append(args, val)
		}

		lastPos = sp.End
	}
	out.WriteString(rawSQL[lastPos:])
	return out.String(), args, nil
}

func toAnySlice(v any) ([]any, bool) {
	if v == nil {
		return nil, false
	}
	rv := reflect.ValueOf(v)
	if rv.Kind() != reflect.Slice {
		return nil, false
	}
	if _, isBytes := v.([]byte); isBytes {
		return nil, false
	}
	out := make([]any, rv.Len())
	for i := 0; i < rv.Len(); i++ {
		out[i] = rv.Index(i).Interface()
	}
	return out, true
}

var (
	rePeriodLastN = regexp.MustCompile(`^last\s+(\d+)\s+(day|days|week|weeks|month|months|quarter|quarters|year|years)$`)
	rePeriodQ     = regexp.MustCompile(`^q([1-4])(?:\s+(\d{4}))?$`)
	rePeriodH     = regexp.MustCompile(`^h([1-2])(?:\s+(\d{4}))?$`)
	rePeriodFY    = regexp.MustCompile(`^fy\s*(\d{4})$`)
	rePeriodYear  = regexp.MustCompile(`^(\d{4})$`)
)

func findTemporalParamKeys(tool *AnalyticTool) (startKey, endKey, asOfKey string) {
	if tool != nil {
		for p, pm := range tool.ParamMeta {
			switch pm.Role {
			case "period_start":
				startKey = p
			case "period_end":
				endKey = p
			case "as_of_date":
				asOfKey = p
			}
		}
	}
	if startKey == "" && tool != nil && slices.Contains(tool.UserParams, "start_date") {
		startKey = "start_date"
	}
	if endKey == "" && tool != nil && slices.Contains(tool.UserParams, "end_date") {
		endKey = "end_date"
	}
	return startKey, endKey, asOfKey
}

func hasSuppliedTemporalParam(tool *AnalyticTool, effectiveParams map[string]any) bool {
	s, e, a := findTemporalParamKeys(tool)
	if s != "" && normalizeDateParam(effectiveParams[s]) != "" {
		return true
	}
	if e != "" && normalizeDateParam(effectiveParams[e]) != "" {
		return true
	}
	if a != "" && normalizeDateParam(effectiveParams[a]) != "" {
		return true
	}
	return false
}

func applyResolvedPeriodExpr(tool *AnalyticTool, effectiveParams map[string]any, expr string, now time.Time) {
	pStart, pEnd, ok := resolvePeriodExpr(expr, now)
	if !ok {
		return
	}
	sKey, eKey, aKey := findTemporalParamKeys(tool)
	if aKey != "" {
		if _, exists := effectiveParams[aKey]; !exists && pEnd != "" {
			effectiveParams[aKey] = pEnd
		}
		return
	}
	if sKey != "" {
		if _, exists := effectiveParams[sKey]; !exists && pStart != "" {
			effectiveParams[sKey] = pStart
		}
	}
	if eKey != "" {
		if _, exists := effectiveParams[eKey]; !exists && pEnd != "" {
			effectiveParams[eKey] = pEnd
		}
	}
}

// resolvePeriodExpr deterministically translates natural-language period expressions
// (YTD, MTD, Q1..Q4, H1..H2, FY<yyyy>, last N days/weeks/months/quarters/years, previous month/quarter/year, YYYY)
// into concrete YYYY-MM-DD bounds relative to now.
func resolvePeriodExpr(expr string, now time.Time) (string, string, bool) {
	norm := strings.ToLower(strings.TrimSpace(expr))
	norm = strings.Join(strings.Fields(norm), " ")
	if norm == "" {
		return "", "", false
	}
	loc := now.Location()
	today := now.Format("2006-01-02")

	switch norm {
	case "all", "all time", "all_time", "unrestricted", "full history":
		return "", "", false
	case "ytd", "year to date", "this year":
		return time.Date(now.Year(), 1, 1, 0, 0, 0, 0, loc).Format("2006-01-02"), today, true
	case "mtd", "month to date", "this month":
		return time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, loc).Format("2006-01-02"), today, true
	case "qtd", "quarter to date", "this quarter":
		qStartMonth := ((int(now.Month()) - 1) / 3)*3 + 1
		return time.Date(now.Year(), time.Month(qStartMonth), 1, 0, 0, 0, 0, loc).Format("2006-01-02"), today, true
	case "today":
		return today, today, true
	case "yesterday":
		y := now.AddDate(0, 0, -1).Format("2006-01-02")
		return y, y, true
	case "previous month", "last month":
		firstThis := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, loc)
		firstPrev := firstThis.AddDate(0, -1, 0)
		lastPrev := firstThis.AddDate(0, 0, -1)
		return firstPrev.Format("2006-01-02"), lastPrev.Format("2006-01-02"), true
	case "previous quarter", "last quarter":
		qStartMonth := ((int(now.Month()) - 1) / 3)*3 + 1
		firstThisQ := time.Date(now.Year(), time.Month(qStartMonth), 1, 0, 0, 0, 0, loc)
		firstPrevQ := firstThisQ.AddDate(0, -3, 0)
		lastPrevQ := firstThisQ.AddDate(0, 0, -1)
		return firstPrevQ.Format("2006-01-02"), lastPrevQ.Format("2006-01-02"), true
	case "previous year", "last year":
		y := now.Year() - 1
		return fmt.Sprintf("%04d-01-01", y), fmt.Sprintf("%04d-12-31", y), true
	}

	if m := rePeriodLastN.FindStringSubmatch(norm); len(m) == 3 {
		n, err := strconv.Atoi(m[1])
		if err == nil && n > 0 {
			unit := m[2]
			var start time.Time
			switch {
			case strings.HasPrefix(unit, "day"):
				start = now.AddDate(0, 0, -n)
			case strings.HasPrefix(unit, "week"):
				start = now.AddDate(0, 0, -n*7)
			case strings.HasPrefix(unit, "month"):
				start = now.AddDate(0, -n, 0)
			case strings.HasPrefix(unit, "quarter"):
				start = now.AddDate(0, -n*3, 0)
			case strings.HasPrefix(unit, "year"):
				start = now.AddDate(-n, 0, 0)
			}
			return start.Format("2006-01-02"), today, true
		}
	}

	if m := rePeriodQ.FindStringSubmatch(norm); len(m) == 3 {
		q, _ := strconv.Atoi(m[1])
		y := now.Year()
		if m[2] != "" {
			y, _ = strconv.Atoi(m[2])
		}
		startMonth := time.Month((q-1)*3 + 1)
		s := time.Date(y, startMonth, 1, 0, 0, 0, 0, loc)
		e := s.AddDate(0, 3, -1)
		return s.Format("2006-01-02"), e.Format("2006-01-02"), true
	}

	if m := rePeriodH.FindStringSubmatch(norm); len(m) == 3 {
		h, _ := strconv.Atoi(m[1])
		y := now.Year()
		if m[2] != "" {
			y, _ = strconv.Atoi(m[2])
		}
		if h == 1 {
			return fmt.Sprintf("%04d-01-01", y), fmt.Sprintf("%04d-06-30", y), true
		}
		return fmt.Sprintf("%04d-07-01", y), fmt.Sprintf("%04d-12-31", y), true
	}

	if m := rePeriodFY.FindStringSubmatch(norm); len(m) == 2 {
		y, _ := strconv.Atoi(m[1])
		return fmt.Sprintf("%04d-01-01", y), fmt.Sprintf("%04d-12-31", y), true
	}

	if m := rePeriodYear.FindStringSubmatch(norm); len(m) == 2 {
		y, _ := strconv.Atoi(m[1])
		return fmt.Sprintf("%04d-01-01", y), fmt.Sprintf("%04d-12-31", y), true
	}

	return "", "", false
}

func applyResolvedGeoExpr(tool *AnalyticTool, effectiveParams, entitlements map[string]any, geoExpr string) {
	if tool == nil || len(tool.ScopeBindings) == 0 {
		return
	}
	target := strings.ToUpper(strings.TrimSpace(geoExpr))
	if target == "" {
		return
	}

	grants := extractOLAPRoleGrants(entitlements)
	var matchedStates, matchedBranches, matchedFacilities []string

	for _, g := range grants {
		if strings.EqualFold(g.ScopeCode, target) || strings.EqualFold(g.ScopeName, geoExpr) {
			matchedStates = mergeUniqueUpperSlices(matchedStates, g.States)
			matchedBranches = mergeUniqueUpperSlices(matchedBranches, g.Branches)
			matchedFacilities = mergeUniqueUpperSlices(matchedFacilities, g.Facilities)
		}
		for _, sub := range g.SubScopes {
			if strings.EqualFold(sub.Code, target) || strings.EqualFold(sub.Name, geoExpr) {
				matchedStates = mergeUniqueUpperSlices(matchedStates, sub.States)
				matchedBranches = mergeUniqueUpperSlices(matchedBranches, sub.Branches)
				matchedFacilities = mergeUniqueUpperSlices(matchedFacilities, sub.Facilities)
			}
		}
	}

	for paramName, entAttr := range tool.ScopeBindings {
		if _, exists := effectiveParams[paramName]; exists {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(entAttr)) {
		case "states", "state":
			if len(matchedStates) > 0 && !slices.Contains(matchedStates, "ALL") {
				effectiveParams[paramName] = matchedStates
			}
		case "branches", "branch":
			if len(matchedBranches) > 0 && !slices.Contains(matchedBranches, "ALL") {
				effectiveParams[paramName] = matchedBranches
			}
		case "facilities", "facility", "departments", "department":
			if len(matchedFacilities) > 0 && !slices.Contains(matchedFacilities, "ALL") {
				effectiveParams[paramName] = matchedFacilities
			}
		}
	}
}

func splitMultiValueString(raw string) []string {
	if !strings.ContainsAny(raw, ",;|") {
		return nil
	}
	parts := strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == ';' || r == '|'
	})
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if s := strings.TrimSpace(p); s != "" {
			out = append(out, s)
		}
	}
	return out
}

func filterGrantsForRequestedScope(tool *AnalyticTool, grants []OLAPRoleGrant, effectiveParams map[string]any) []OLAPRoleGrant {
	if tool == nil || len(tool.ScopeBindings) == 0 || len(grants) == 0 {
		return grants
	}
	out := make([]OLAPRoleGrant, 0, len(grants))
	for _, g := range grants {
		matches := true
		for paramName, entAttr := range tool.ScopeBindings {
			supplied, ok := effectiveParams[paramName]
			if !ok {
				continue
			}
			allowed := extractScopeFromGrants([]OLAPRoleGrant{g}, entAttr)
			if len(allowed) == 0 || slices.Contains(allowed, "ALL") || slices.Contains(allowed, "*") {
				continue
			}
			allowedSet := make(map[string]bool, len(allowed))
			for _, a := range allowed {
				allowedSet[strings.ToUpper(strings.TrimSpace(a))] = true
			}
			reqVals := extractStringSlice(map[string]any{paramName: supplied}, paramName)
			if s, isStr := supplied.(string); isStr {
				if parts := splitMultiValueString(s); len(parts) > 0 {
					reqVals = parts
				}
			}
			for _, rv := range reqVals {
				u := strings.ToUpper(strings.TrimSpace(rv))
				if u != "" && u != "ALL" && !allowedSet[u] {
					matches = false
					break
				}
			}
			if !matches {
				break
			}
		}
		if matches {
			out = append(out, g)
		}
	}
	if len(out) == 0 {
		return grants
	}
	return out
}

func clampDefaultPeriodToGrants(grants []OLAPRoleGrant, effectiveParams map[string]any, tool *AnalyticTool, defStart, defEnd string, now time.Time) ([]OLAPRoleGrant, string, string, bool) {
	filtered := filterGrantsForRequestedScope(tool, grants, effectiveParams)
	if len(filtered) == 0 {
		return nil, "", "", false
	}
	today := now.Format("2006-01-02")

	var best []OLAPRoleGrant
	bestStart, bestEnd := "", ""

	for _, g := range filtered {
		gSince := displayBound(g.Since, "0001-01-01")
		gTill := displayBound(g.Till, today)
		if g.Till == "" {
			gTill = today
		}
		iStart := defStart
		if gSince > iStart {
			iStart = gSince
		}
		iEnd := defEnd
		if gTill < iEnd {
			iEnd = gTill
		}
		if iStart <= iEnd {
			if len(best) == 0 || iEnd > bestEnd {
				best = []OLAPRoleGrant{g}
				bestStart = iStart
				bestEnd = iEnd
			}
		}
	}
	if len(best) > 0 {
		return best, bestStart, bestEnd, true
	}

	// If default window had zero overlap with historical grants, clamp to the most recent grant window.
	latest := filtered[0]
	for _, g := range filtered[1:] {
		if displayBound(g.Till, today) > displayBound(latest.Till, today) {
			latest = g
		}
	}
	cStart := displayBound(latest.Since, defStart)
	cEnd := displayBound(latest.Till, today)
	if latest.Till == "" {
		cEnd = today
	}
	if cStart <= cEnd {
		return []OLAPRoleGrant{latest}, cStart, cEnd, true
	}
	return nil, "", "", false
}

func coerceAndValidateParams(tool *AnalyticTool, effectiveParams map[string]any) core.Err {
	for k, v := range effectiveParams {
		if f, ok := v.(float64); ok && f == float64(int64(f)) {
			effectiveParams[k] = int64(f)
			v = effectiveParams[k]
		}
		pm, hasMeta := tool.ParamMeta[k]
		if !hasMeta {
			if s, ok := v.(string); ok && (k == "limit" || k == "top_n") {
				if n, err := strconv.Atoi(strings.TrimSpace(s)); err == nil {
					effectiveParams[k] = n
				}
			}
			continue
		}

		switch pm.Type {
		case "int":
			if s, ok := v.(string); ok {
				n, err := strconv.Atoi(strings.TrimSpace(s))
				if err != nil {
					return core.AsErr(ErrAnalyticsToolInvalid, fmt.Sprintf("parameter %q expects an integer (got %q)", k, s))
				}
				effectiveParams[k] = n
			}
		case "float":
			if s, ok := v.(string); ok {
				f, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
				if err != nil {
					return core.AsErr(ErrAnalyticsToolInvalid, fmt.Sprintf("parameter %q expects a number (got %q)", k, s))
				}
				effectiveParams[k] = f
			}
		case "upper_string":
			if s, ok := v.(string); ok {
				effectiveParams[k] = strings.ToUpper(strings.TrimSpace(s))
			}
		case "csv_upper":
			if s, ok := v.(string); ok {
				if parts := splitMultiValueString(s); len(parts) > 0 {
					for i := range parts {
						parts[i] = strings.ToUpper(parts[i])
					}
					effectiveParams[k] = parts
				} else {
					effectiveParams[k] = strings.ToUpper(strings.TrimSpace(s))
				}
			}
		case "enum":
			if len(pm.Values) > 0 {
				raw := strings.TrimSpace(fmt.Sprint(v))
				matched := ""
				for _, allowed := range pm.Values {
					if strings.EqualFold(raw, allowed) {
						matched = allowed
						break
					}
				}
				if matched == "" {
					return core.AsErr(ErrAnalyticsToolInvalid, fmt.Sprintf("invalid value %q for %q; allowed values: %s", raw, k, strings.Join(pm.Values, ", ")))
				}
				effectiveParams[k] = matched
			}
		}
	}
	return nil
}

func resolveEffectiveScopeMode(grants []OLAPRoleGrant) string {
	mode := ""
	for _, g := range grants {
		m := strings.ToUpper(strings.TrimSpace(g.ScopeMode))
		if m == "" {
			m = coremodel.ScopeModeAny
		}
		if mode == "" {
			mode = m
		} else if mode != m {
			return coremodel.ScopeModeAny
		}
	}
	if mode == "" {
		return coremodel.ScopeModeAny
	}
	return mode
}

func extractUniqueRolesFromGrants(grants []OLAPRoleGrant) []string {
	if len(grants) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(grants))
	out := make([]string, 0, len(grants))
	for _, g := range grants {
		r := strings.ToUpper(strings.TrimSpace(g.Role))
		if r != "" && !seen[r] {
			seen[r] = true
			out = append(out, r)
		}
	}
	return out
}
