package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"valluvapp/core"
	"valluvapp/dmodelcore"
	"valluvapp/dmodels/agentmodel"
	"valluvapp/modules"
)

// DataAgent orchestrates OLTP conversational ReAct reasoning, schema discovery, and tool execution.
type DataAgent struct {
	Agent
	Tools    AgentTool
	Executor *DataToolExecutor
}

func NewDataAgent() *DataAgent {
	base := initAgent("Jeeboombaa Query", agentmodel.AgentKindOLTP, "VAPP_DATA_")
	return &DataAgent{
		Agent:    base,
		Executor: NewDataToolExecutor(base.httpClient),
	}
}

// Chat executes a DataAgent conversational turn and returns the response, metrics, step results,
// and persisted ToolExecutionDetail entries.
func (a *DataAgent) Chat(ctx context.Context, req ChatRequest) (*ChatResponse, []agentmodel.ToolExecutionDetail, error) {
	reply, metrics, results, toolDetails, convID, err := a.processQueryFlow(ctx, req.ConversationID, req.Prompt, req.Module)
	if err != nil {
		return nil, nil, err
	}

	effectiveTitle := strings.TrimSpace(req.Title)
	if isDefaultTitlePlaceholder(effectiveTitle, convID) {
		effectiveTitle = DefaultConversationTitle(req.Prompt)
	}
	metrics.Title = effectiveTitle

	return &ChatResponse{
		ConversationID: convID,
		Title:          effectiveTitle,
		Reply:          reply,
		Metrics:        metrics,
		Results:        results,
	}, toolDetails, nil
}

// ListTools discovers DataTools per module for the active tenant.
func (a *DataAgent) ListTools(ctx context.Context, moduleFilter ...string) ([]ServiceMetadata, error) {
	return a.Tools.ListDataTools(ctx, moduleFilter...)
}

// ExecuteTool executes a single registered DataTool (used by both ReAct loops and vappu.exe local mode).
func (a *DataAgent) ExecuteTool(ctx context.Context, moduleName, toolName string, args map[string]any) (StepResult, agentmodel.ToolExecutionDetail, []byte, error) {
	services, err := a.ListTools(ctx, moduleName)
	if err != nil {
		return StepResult{}, agentmodel.ToolExecutionDetail{}, nil, core.AsErr(ErrDataToolDiscoveryFail, err.Error(), nil)
	}

	var targetTool DataTool
	found := false
	for _, svc := range services {
		if strings.EqualFold(svc.Name, moduleName) {
			for _, tl := range svc.Tools {
				if strings.EqualFold(tl.Name, toolName) {
					targetTool = tl
					found = true
					break
				}
			}
		}
	}
	if !found {
		return StepResult{}, agentmodel.ToolExecutionDetail{}, nil, core.AsErr(ErrDataExecutionFail, fmt.Sprintf("tool %s.%s not found", moduleName, toolName), nil)
	}

	return a.Executor.Execute(ctx, moduleName, targetTool, args)
}

// DescribeEntity inspects 1 or up to 5 entities in a domain module.
func (a *DataAgent) DescribeEntity(ctx context.Context, moduleName string, args map[string]any) (any, error) {
	toolName := fmt.Sprintf("execute_%s_describe_entity", moduleName)
	_, _, resBytes, err := a.ExecuteTool(ctx, moduleName, toolName, args)
	if err != nil {
		return nil, err
	}
	var decoded any
	if len(resBytes) > 0 {
		_ = json.Unmarshal(resBytes, &decoded)
	}
	return decoded, nil
}

// BuildSchema returns complete domain metadata and virtual projections for all tenant-enabled modules.
func (a *DataAgent) BuildSchema(ctx context.Context) map[string]any {
	type ColDTO struct {
		FieldName   string `json:"fieldName"`
		ColumnName  string `json:"columnName"`
		GoType      string `json:"goType"`
		Temporality string `json:"temporality,omitempty"`
		Size        int    `json:"size,omitempty"`
		Min         string `json:"min,omitempty"`
		Max         string `json:"max,omitempty"`
		Precision   int    `json:"precision,omitempty"`
		Scale       int    `json:"scale,omitempty"`
		Nullable    bool   `json:"nullable"`
		IsPK        bool   `json:"isPK"`
		Default     string `json:"default,omitempty"`
		Comment     string `json:"comment,omitempty"`
	}
	type RelDTO struct {
		FieldName      string `json:"fieldName"`
		TargetTypeName string `json:"targetTypeName"`
		RelType        string `json:"relType"`
	}
	type TableDTO struct {
		TypeName      string                            `json:"typeName"`
		TableName     string                            `json:"tableName"`
		Module        string                            `json:"module"`
		Comment       string                            `json:"comment,omitempty"`
		Columns       []ColDTO                          `json:"columns"`
		Relations     []RelDTO                          `json:"relations"`
		DisplayFields []string                          `json:"display_fields,omitempty"`
		DisplayFormat string                            `json:"display_format,omitempty"`
		SearchParams  []string                          `json:"searchParams,omitempty"`
		VirtualFields []dmodelcore.ReadOnlyVirtualField `json:"virtualFields,omitempty"`
		IsDeletable   bool                              `json:"isDeletable"`
		Actions       []string                          `json:"actions,omitempty"`
	}

	effPerms, enforcePerms := modules.EffectivePermissionsForSchema(ctx)

	result := make(map[string]any)
	result["_system"] = map[string][]string{
		"Creatable":   dmodelcore.GetCreatableFields(),
		"Updatable":   dmodelcore.GetUpdatableFields(),
		"Deletable":   dmodelcore.GetDeletableFields(),
		"Effective":   dmodelcore.GetEffectiveFields(),
		"Tenant":      dmodelcore.GetTenantFields(),
		"Polymorphic": dmodelcore.GetPolymorphicFields(),
	}

	linkedToMap := make(map[string]map[string]any)
	for _, obj := range core.GetRegisteredObjects(modules.NAMESPACE) {
		mod, ok := obj.(modules.DomainModule)
		if !ok {
			continue
		}
		modInfo := mod.GetModuleInfo()
		if !isModuleEnabledForTenant(ctx, modInfo.Name) {
			continue
		}
		schema := mod.GetSchema()
		if schema == nil {
			continue
		}
		for _, tbl := range schema.GetTables() {
			if tbl == nil || tbl.TypeName == "" {
				continue
			}
			authMod, authEntity := modules.ResolveTableAuthzTarget(tbl, modInfo.Name)
			var allowedActions []string
			if enforcePerms && effPerms != nil {
				if !effPerms.Allows(authMod, authEntity, modules.ActionRead) {
					continue
				}
				allowedActions = effPerms.AllowedActions(authMod, authEntity)
			}
			var cols []ColDTO
			for _, c := range tbl.Columns {
				goTypeName := ""
				temporality := ""
				if c.GoType != nil {
					base := core.UnwrapType(c.GoType)
					if base == dmodelcore.TIME_TYPE {
						temporality = string(c.Temporality)
					}
					if base != nil && base.PkgPath() != "" &&
						base.Kind() != reflect.Struct && base.Kind() != reflect.Slice &&
						base.Kind() != reflect.Map && base.Kind() != reflect.Array {
						goTypeName = base.Kind().String()
					} else {
						goTypeName = c.GoType.String()
					}
				}
				cols = append(cols, ColDTO{
					FieldName:   c.FieldName,
					ColumnName:  c.ColumnName,
					GoType:      goTypeName,
					Temporality: temporality,
					Size:        c.Size,
					Min:         c.Min,
					Max:         c.Max,
					Precision:   c.Precision,
					Scale:       c.Scale,
					Nullable:    c.Nullable,
					IsPK:        c.IsPK,
					Default:     c.Default,
					Comment:     c.Comment,
				})
			}
			var rels []RelDTO
			for _, r := range tbl.Relations {
				rels = append(rels, RelDTO{
					FieldName:      r.FieldName,
					TargetTypeName: r.TargetTypeName,
					RelType:        string(r.RelType),
				})
			}
			isDeletable := false
			if tbl.Type != nil {
				isDeletable = reflect.PointerTo(tbl.Type).Implements(reflect.TypeFor[dmodelcore.IsDeletable]())
			}
			qualifiedTypeName := tbl.TypeName
			if tbl.Type != nil {
				if _, _, qn := core.GetQualifiedName(tbl.Type); qn != "" {
					qualifiedTypeName = qn
				}
			}
			dto := TableDTO{
				TypeName:      qualifiedTypeName,
				TableName:     tbl.TableName,
				Module:        modInfo.Name,
				Comment:       tbl.Comment,
				Columns:       cols,
				Relations:     rels,
				DisplayFields: tbl.DisplayFields,
				DisplayFormat: tbl.DisplayFormat,
				SearchParams:  tbl.SearchParams,
				VirtualFields: tbl.VirtualFields,
				IsDeletable:   isDeletable,
				Actions:       allowedActions,
			}
			result[qualifiedTypeName] = dto
			result[tbl.TypeName] = dto
			result[tbl.TableName] = dto
			parts := strings.Split(qualifiedTypeName, ".")
			if len(parts) > 1 {
				result[parts[len(parts)-1]] = dto
			}

			if tbl.IsPolymorphic() || dmodelcore.IsPolymorphic(tbl.Type) {
				targetName := tbl.TypeName
				if _, exists := linkedToMap[targetName]; !exists {
					typeName := qualifiedTypeName
					if typeName == tbl.TypeName {
						typeName = fmt.Sprintf("%smodel.%s", tbl.SchemaName, tbl.TypeName)
					}
					linkedToMap[targetName] = map[string]any{
						"typeName":     typeName,
						"typeVersion":  uint16(1),
						"module":       modInfo.Name,
						"targetEntity": strings.ToLower(targetName),
					}
				}
			}
			for _, rel := range tbl.Relations {
				if rel.RelType == dmodelcore.LinkedTo {
					targetName := rel.TargetTypeName
					if _, exists := linkedToMap[targetName]; !exists {
						typeName := rel.TargetTypeName
						moduleName := "core"
						for _, otherSchema := range dmodelcore.GetSchemas() {
							if targetTbl, found := otherSchema.GetTableForName(rel.TargetTypeName); found {
								if _, _, qn := core.GetQualifiedName(targetTbl.Type); qn != "" {
									typeName = qn
								} else {
									typeName = fmt.Sprintf("%smodel.%s", targetTbl.SchemaName, targetTbl.TypeName)
								}
								moduleName = targetTbl.SchemaName
								break
							}
						}
						linkedToMap[targetName] = map[string]any{
							"typeName":     typeName,
							"typeVersion":  uint16(1),
							"module":       moduleName,
							"targetEntity": strings.ToLower(targetName),
						}
					}
				}
			}
		}
	}

	if _, ok := linkedToMap["Attachment"]; !ok {
		linkedToMap["Attachment"] = map[string]any{
			"typeName":     "coremodel.Attachment",
			"typeVersion":  uint16(1),
			"module":       "core",
			"targetEntity": "attachment",
		}
	}
	result["_linked_to"] = linkedToMap
	return result
}

// TriageServiceRequest performs a single-shot LLM classification to route a newly created
// ServiceRequest to the most appropriate active UserGroup.
func (a *DataAgent) TriageServiceRequest(ctx context.Context, input modules.SRTriageInput) (*modules.SRTriageResult, error) {
	if len(input.Candidates) == 0 {
		return nil, fmt.Errorf("no candidate groups available for triage")
	}

	llmCfg := a.resolveLLMConfig(ctx)
	provider, err := LLMFactory(llmCfg)
	if err != nil {
		return nil, err
	}

	triageCtx, cancel := context.WithTimeout(ctx, srTriageTimeout)
	defer cancel()

	candidatesJSON, _ := json.MarshalIndent(input.Candidates, "", "  ")
	prompt := fmt.Sprintf(`You are an enterprise service request triage router.
Your task is to select the single best operational group from the candidate groups below to handle the incoming Service Request.

Candidate Operational Groups:
%s

Incoming Service Request:
- Kind: %s
- Priority: %s
- Severity: %s
- Category: %s
- SubCategory: %s
- Linked Entity Type: %s
- Title: %s
- Description: %s

Respond ONLY with a valid JSON object in the exact format below (no markdown fences, no commentary):
{"group_code": "<EXACT_CODE_FROM_CANDIDATES>", "reason": "<concise 1-sentence reason>"}`,
		string(candidatesJSON),
		input.Kind,
		input.Priority,
		input.Severity,
		input.Category,
		input.SubCategory,
		input.EntityTypeName,
		input.Title,
		input.Description,
	)

	resp, err := provider.Generate(triageCtx, []Message{{Role: "user", Content: prompt}}, nil)
	if err != nil {
		return nil, err
	}

	raw := strings.TrimSpace(CleanAgentReply(resp.Content))
	startIdx := strings.Index(raw, "{")
	endIdx := strings.LastIndex(raw, "}")
	if startIdx >= 0 && endIdx > startIdx {
		raw = raw[startIdx : endIdx+1]
	}

	var result modules.SRTriageResult
	if err := json.Unmarshal([]byte(raw), &result); err != nil {
		return nil, fmt.Errorf("failed to parse triage JSON response %q: %w", raw, err)
	}

	chosen := strings.TrimSpace(result.GroupCode)
	for _, cand := range input.Candidates {
		if strings.EqualFold(cand.Code, chosen) || strings.EqualFold(cand.Name, chosen) {
			result.GroupCode = cand.Code
			result.Provider = provider.Name()
			if logger.IsDetailEnabledCtx(ctx, MODULE_NAME) {
				logger.Detail(MODULE_NAME, "agent.triage.success", ctx, result.Provider, result.GroupCode, result.Reason)
			}
			return &result, nil
		}
	}

	return nil, fmt.Errorf("LLM selected unknown group code %q", chosen)
}

// Compile-time guard against unused http import
var _ = http.MethodGet
