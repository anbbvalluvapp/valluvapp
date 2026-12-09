package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"runtime/debug"
	"strings"
	"sync"
	"time"
	"valluvapp/core"
	"valluvapp/dmodels/agentmodel"
	"valluvapp/dmodels/coremodel"
	"valluvapp/modules"
	modbase "valluvapp/modules/base"
	"valluvapp/shared"
)

// OLAPToolCall represents a single structured OLAP tool invocation requested by the planner.
type OLAPToolCall struct {
	ToolName   string         `json:"tool_name"`
	Args       map[string]any `json:"args,omitempty"`
	PeriodExpr string         `json:"period_expr,omitempty"`
	GeoExpr    string         `json:"geo_expr,omitempty"`
	RoleHint   string         `json:"role_hint,omitempty"`
	SubQuery   string         `json:"sub_query,omitempty"`
}

// OLAPLLMDecision represents the planner's structured next-step decision in AnalyticAgent.
type OLAPLLMDecision struct {
	Action    string         `json:"action"` // "call_tools" | "call_tool" | "broaden" | "respond" | "deny"
	ToolCalls []OLAPToolCall `json:"tool_calls,omitempty"`
	ToolName  string         `json:"tool_name,omitempty"`
	Args      map[string]any `json:"args,omitempty"`
	Message   string         `json:"message,omitempty"`
}

// OLAPDisplayConfig provides explicit, server-resolved display parameters (axes, labels,
// dimensions, measures, series fields, and columns) so the UI can render any chart or grid without guessing.
type OLAPDisplayConfig struct {
	Type         string   `json:"type"`
	Title        string   `json:"title,omitempty"`
	LabelField   string   `json:"label_field,omitempty"`
	ValueField   string   `json:"value_field,omitempty"`
	XField       string   `json:"x_field,omitempty"`
	YField       string   `json:"y_field,omitempty"`
	XLabel       string   `json:"x_label,omitempty"`
	YLabel       string   `json:"y_label,omitempty"`
	Dimensions   []string `json:"dimensions,omitempty"`
	Measures     []string `json:"measures,omitempty"`
	SeriesFields []string `json:"series_fields,omitempty"`
	Columns      []string `json:"columns,omitempty"`
	Stacked      bool     `json:"stacked,omitempty"`
}

// OLAPVisualizationArtifact carries full data and display metadata needed to render a chart or grid.
type OLAPVisualizationArtifact struct {
	ToolName         string             `json:"tool_name"`
	Module           string             `json:"module,omitempty"`
	Category         string             `json:"category,omitempty"`
	Description      string             `json:"description,omitempty"`
	UIRepresentation string             `json:"ui_representation"`
	UIConfig         map[string]string  `json:"ui_config,omitempty"`
	Display          *OLAPDisplayConfig `json:"display,omitempty"`
	Columns          []string            `json:"columns"`
	ColumnMeta       []shared.GridColumn `json:"column_meta,omitempty"`
	Rows             []map[string]any    `json:"rows"`
	RowCount         int                `json:"row_count"`
	Truncated        bool               `json:"truncated"`
	DurationMs       int64              `json:"duration_ms"`
	AppliedParams    map[string]any     `json:"applied_params"`
}

// OLAPChatTurn represents a turn inside an OLAP analytical conversation.
type OLAPChatTurn struct {
	ID          string                       `json:"id"`
	Role        string                       `json:"role"` // "user" | "assistant"
	Content     string                       `json:"content"`
	Thinking    string                       `json:"thinking,omitempty"`
	RawResponse string                       `json:"-"` // Audit-only; never serialized to UI
	Steps       []string                     `json:"steps,omitempty"`
	DurationMs  int64                        `json:"duration_ms,omitempty"`
	TotalTokens int64                        `json:"total_tokens,omitempty"`
	Artifact    *OLAPVisualizationArtifact   `json:"artifact,omitempty"`
	Artifacts   []*OLAPVisualizationArtifact `json:"artifacts,omitempty"`
	Denied      bool                         `json:"denied,omitempty"`
	CreatedAt   time.Time                    `json:"created_at"`
}

// OLAPScopeNode represents a conceptual node in the ScopeGroup hierarchy (e.g., WORLD -> SUBCONTINENT -> INDIA -> ZONE -> STATE -> SUB_REGION)
// so Jeeboombaa Analytics' LLM can map natural-language geographical terms to concrete states, branches, and facilities.
type OLAPScopeNode struct {
	Kind       string   `json:"kind,omitempty"`
	Code       string   `json:"code"`
	Name       string   `json:"name,omitempty"`
	ParentCode string   `json:"parent_code,omitempty"`
	States     []string `json:"states,omitempty"`
	Branches   []string `json:"branches,omitempty"`
	Facilities []string `json:"facilities,omitempty"`
}

// OLAPRoleGrant represents an effective-dated, geo/org-scoped role entitlement for a user.
type OLAPRoleGrant struct {
	Role       string          `json:"role"`
	Since      string          `json:"since,omitempty"`
	Till       string          `json:"till,omitempty"`
	ScopeCode  string          `json:"scope_code,omitempty"`
	ScopeName  string          `json:"scope_name,omitempty"`
	ScopeMode  string          `json:"scope_mode,omitempty"`
	States     []string        `json:"states,omitempty"`
	Branches   []string        `json:"branches,omitempty"`
	Facilities []string        `json:"facilities,omitempty"`
	SubScopes  []OLAPScopeNode `json:"sub_scopes,omitempty"`
}

// AnalyticAgent coordinates OLAP tool discovery, entitlements resolution, LLM planning, and SQL execution.
type AnalyticAgent struct {
	Agent
	Registry   *ToolRegistry
	Executor   *AnalyticToolExecutor
	embedMu    sync.RWMutex
	embedCache map[string][][]float32
}

func NewAnalyticAgent() *AnalyticAgent {
	base := initAgent("Jeeboombaa Analytics", agentmodel.AgentKindOLAP, "VAPP_OLAP_")
	return &AnalyticAgent{
		Agent:      base,
		Registry:   NewToolRegistry(),
		Executor:   NewAnalyticToolExecutor(base.httpClient),
		embedCache: make(map[string][][]float32),
	}
}

// ListTools lists entitled AnalyticTools for the active tenant, dialect, and optional module filter.
func (a *AnalyticAgent) ListTools(ctx context.Context, moduleFilter ...string) ([]*AnalyticTool, string, map[string]any, core.Err) {
	dialect, cerr := a.Executor.DialectName(ctx)
	if cerr != nil {
		return nil, "", nil, cerr
	}
	mnemonic, _ := core.GetTenantMnemonic(ctx)
	entitlements := a.ResolveUserEntitlements(ctx)

	targetMod := ""
	if len(moduleFilter) > 0 {
		targetMod = strings.ToLower(strings.TrimSpace(moduleFilter[0]))
	}
	mods := a.enabledDomainModules(ctx)
	if targetMod != "" {
		mods = []string{targetMod}
	}

	allTools, _, cerr := a.Registry.GetTools(mnemonic, dialect, mods)
	if cerr != nil {
		return nil, "", nil, cerr
	}
	allowed := filterToolsByRoles(allTools, extractStringSlice(entitlements, "roles"))
	return allowed, dialect, entitlements, nil
}

func (a *AnalyticAgent) clearEmbedCache() {
	a.embedMu.Lock()
	a.embedCache = make(map[string][][]float32)
	a.embedMu.Unlock()
}

// ExecuteTool directly executes a named AnalyticTool with entitlement enforcement and returns the visualization artifact.
func (a *AnalyticAgent) ExecuteTool(ctx context.Context, toolName string, args map[string]any) (*OLAPVisualizationArtifact, *agentmodel.ToolExecutionDetail, core.Err) {
	return a.ExecuteToolWithOptions(ctx, toolName, args, OLAPExecOptions{})
}

// ExecuteToolWithOptions executes a named AnalyticTool with deterministic period, geography, and role-hint options.
func (a *AnalyticAgent) ExecuteToolWithOptions(ctx context.Context, toolName string, args map[string]any, opts OLAPExecOptions) (*OLAPVisualizationArtifact, *agentmodel.ToolExecutionDetail, core.Err) {
	toolsList, _, entitlements, cerr := a.ListTools(ctx)
	if cerr != nil {
		return nil, nil, cerr
	}
	var target *AnalyticTool
	for _, tl := range toolsList {
		if strings.EqualFold(tl.Name, strings.TrimSpace(toolName)) {
			target = tl
			break
		}
	}
	if target == nil {
		return nil, nil, core.AsErr(ErrAnalyticsToolNotFound, toolName)
	}

	artifact, ted, qErr := a.Executor.ExecuteWithOptions(ctx, target, args, entitlements, opts)
	if qErr != nil {
		return nil, nil, qErr
	}
	return artifact, &ted, nil
}

// Chat executes an AnalyticAgent conversational turn and returns the unified ChatResponse + ToolExecutionDetails.
func (a *AnalyticAgent) Chat(ctx context.Context, req ChatRequest) (*ChatResponse, []agentmodel.ToolExecutionDetail, core.Err) {
	chatStart := time.Now()
	mnemonic, _ := core.GetTenantMnemonic(ctx)
	userID, _ := core.GetUserId(ctx)
	var steps []string
	var totalTokens int64
	emitStep := func(bullet string) {
		steps = append(steps, bullet)
		a.emitStep(ctx, bullet, 0, 0)
	}

	dialect, cerr := a.Executor.DialectName(ctx)
	if cerr != nil {
		return nil, nil, cerr
	}

	emitStep("Resolving entitlements and analytical catalog")

	entitlements := a.ResolveUserEntitlements(ctx)
	userRoles := extractStringSlice(entitlements, "roles")

	allTools, _, cerr := a.Registry.GetTools(mnemonic, dialect, a.enabledDomainModules(ctx))
	if cerr != nil {
		return nil, nil, cerr
	}
	toolsList := filterToolsByRoles(allTools, userRoles)
	toolsMap := make(map[string]*AnalyticTool, len(toolsList))
	for _, t := range toolsList {
		toolsMap[t.Name] = t
	}

	state := a.getOrCreateState(ctx, req.ConversationID, req.Prompt)
	state.mu.Lock()
	state.Entitlements = entitlements
	if !isDefaultTitlePlaceholder(req.Title, state.ConversationID) {
		state.Title = strings.TrimSpace(req.Title)
	} else if isDefaultTitlePlaceholder(state.Title, state.ConversationID) {
		state.Title = DefaultConversationTitle(req.Prompt)
	}
	convTitle := state.Title
	state.mu.Unlock()

	ctx = modbase.WithUsageCorrelationID(ctx, state.ConversationID)
	now := resolveTenantNow(ctx)

	userTurn := OLAPChatTurn{
		ID:        fmt.Sprintf("u-%d", time.Now().UTC().UnixNano()),
		Role:      "user",
		Content:   strings.TrimSpace(req.Prompt),
		CreatedAt: time.Now().UTC(),
	}
	state.appendTurn(userTurn)

	history := buildOLAPLLMHistory(state.turnsSnapshot())
	compactEntBytes, _ := json.Marshal(compactEntitlementsForPrompt(entitlements))
	activeCtx := state.activeContextSnapshot()

	candidateTools := toolsList
	if len(toolsList) > 15 {
		emitStep("Filtering top 12 matching analytical metrics")
		candidateTools = a.selectCandidateTools(ctx, toolsList, state.turnsSnapshot(), req.Prompt, 12, entitlements)
	}

	assistantTurn := OLAPChatTurn{
		ID:        fmt.Sprintf("a-%d", time.Now().UTC().UnixNano()),
		Role:      "assistant",
		CreatedAt: time.Now().UTC(),
	}

	var toolDetails []agentmodel.ToolExecutionDetail
	var rawChunks []string
	var thoughts []string
	maxAnalyticLoops := a.resolveMaxLoops(ctx, 3)
	if maxAnalyticLoops > 3 {
		maxAnalyticLoops = 3
	}
	broadened := false
	var lastAction string

	for loop := 1; loop <= maxAnalyticLoops; loop++ {
		emitStep(fmt.Sprintf("Selecting analytical metric and parameters (step %d)", loop))
		sysPrompt := buildOLAPToolSelectionPrompt(candidateTools, string(compactEntBytes), activeCtx, now, len(toolsList) > len(candidateTools) && !broadened)

		planStart := time.Now().UTC()
		planCfg := a.resolveLLMConfig(ctx)
		if logger.IsDetailEnabledCtx(ctx, MODULE_NAME) {
			logger.Detail(MODULE_NAME, "olap.llm.plan_in", ctx, state.ConversationID, loop, len(candidateTools), len(history), strings.TrimSpace(req.Prompt))
		}
		planRes, planProv, err := GenerateSystemText(ctx, planCfg, sysPrompt, history)
		var callErr core.Err
		if err != nil {
			if ce, ok := err.(core.Err); ok {
				callErr = ce
			} else {
				callErr = core.AsErr(ErrAnalyticsLLMUnavailable, err.Error())
			}
		}
		recordLLMCallUsage(ctx, "PLAN", "AnalyticAgent.Plan", state.ConversationID, planCfg, planProv, planCfg.Model, planStart, time.Now().UTC(), planRes.TokenUsage, loop, "PLAN", err)
		if callErr != nil {
			return nil, nil, callErr
		}
		totalTokens += int64(planRes.TokenUsage.TotalTokens)
		if planRes.Content != "" {
			rawChunks = append(rawChunks, fmt.Sprintf("=== [Loop %d PLAN] ===\n%s", loop, planRes.Content))
		}

		decision, thought, parseErr := parseOLAPLLMDecision(planRes.Content)
		if parseErr != nil {
			decision = OLAPLLMDecision{Action: "respond", Message: strings.TrimSpace(planRes.Content)}
		}
		if logger.IsDetailEnabledCtx(ctx, MODULE_NAME) {
			decJSON, _ := json.Marshal(decision)
			logger.Detail(MODULE_NAME, "olap.llm.plan_out", ctx, state.ConversationID, loop, planProv, planRes.TokenUsage.InputTokens, planRes.TokenUsage.OutputTokens, string(decJSON))
		}
		if thought != "" {
			thoughts = append(thoughts, thought)
		}
		lastAction = decision.Action

		switch strings.ToLower(strings.TrimSpace(decision.Action)) {
		case "broaden":
			if !broadened && loop < maxAnalyticLoops {
				broadened = true
				if len(toolsList) <= 40 {
					candidateTools = toolsList
				} else {
					candidateTools = a.selectCandidateTools(ctx, toolsList, state.turnsSnapshot(), req.Prompt, 25, entitlements)
				}
				history = append(history, Message{Role: "assistant", Content: planRes.Content})
				history = append(history, Message{Role: "user", Content: "[Observation: Broadened analytical tool catalog provided. Select up to 3 matching tools or respond.]"})
				continue
			}
			assistantTurn.Content = "Could you clarify which analytical metric or time period you would like to inspect?"
			goto finalize

		case "deny":
			assistantTurn.Denied = true
			assistantTurn.Content = decision.Message
			if assistantTurn.Content == "" {
				assistantTurn.Content = "Your current role or data entitlements do not permit this analytical query."
			}
			goto finalize

		case "call_tool", "call_tools":
			plannedCalls, wasCapped := normalizeOLAPToolCalls(decision)
			if len(plannedCalls) == 0 {
				if loop < maxAnalyticLoops {
					history = append(history, Message{Role: "assistant", Content: planRes.Content})
					history = append(history, Message{Role: "user", Content: "[Observation: No tool_calls provided. Specify 1 to 3 valid tools from TOOLS.]"})
					continue
				}
				assistantTurn.Content = "Could you clarify which analytical metric or time period you would like to inspect?"
				goto finalize
			}

			type resolvedCall struct {
				call OLAPToolCall
				tool *AnalyticTool
				args map[string]any
				opts OLAPExecOptions
			}
			var validCalls []resolvedCall
			var missingTools []string
			var denialNotes []string

			for _, c := range plannedCalls {
				tName := strings.TrimSpace(c.ToolName)
				tool, ok := toolsMap[tName]
				if !ok {
					roleDenied := false
					for _, t := range allTools {
						if t.Name == tName {
							roleDenied = true
							break
						}
					}
					if roleDenied {
						denialNotes = append(denialNotes, fmt.Sprintf("Access denied: your role does not permit executing %q.", tName))
					} else {
						missingTools = append(missingTools, tName)
					}
					continue
				}
				mergedArgs, opts := prepareOLAPCallWithContext(tool, c, activeCtx)
				validCalls = append(validCalls, resolvedCall{call: c, tool: tool, args: mergedArgs, opts: opts})
			}

			if len(validCalls) == 0 && len(missingTools) > 0 && loop < maxAnalyticLoops {
				if !broadened && len(toolsList) > len(candidateTools) {
					broadened = true
					candidateTools = toolsList
				}
				history = append(history, Message{Role: "assistant", Content: planRes.Content})
				history = append(history, Message{Role: "user", Content: fmt.Sprintf("[Observation: Tool(s) %s not found. Choose available tools from TOOLS.]", strings.Join(missingTools, ", "))})
				continue
			}
			if len(validCalls) == 0 && len(denialNotes) > 0 {
				assistantTurn.Denied = true
				assistantTurn.Content = strings.Join(denialNotes, " ")
				goto finalize
			}
			if len(validCalls) == 0 {
				return nil, nil, core.AsErr(ErrAnalyticsToolNotFound, strings.Join(missingTools, ", "))
			}

			for idx, vc := range validCalls {
				if len(validCalls) == 1 {
					emitStep(fmt.Sprintf("Querying OLAP store (%s)", vc.tool.Name))
				} else {
					emitStep(fmt.Sprintf("Querying OLAP (%d/%d: %s)", idx+1, len(validCalls), vc.tool.Name))
				}
			}

			type callOutcome struct {
				artifact *OLAPVisualizationArtifact
				ted      agentmodel.ToolExecutionDetail
				err      core.Err
			}
			outcomes := make([]callOutcome, len(validCalls))
			var wg sync.WaitGroup
			for idx, vc := range validCalls {
				wg.Add(1)
				go func(i int, item resolvedCall) {
					defer wg.Done()
					defer func() {
						if r := recover(); r != nil {
							stack := debug.Stack()
							_, _ = fmt.Fprintf(os.Stderr, "[olap] tool %s panic recovered: %v\n%s\n", item.tool.Name, r, stack)
							if logger != nil {
								logger.Error(MODULE_NAME, "olap.tool.panic", ctx, item.tool.Name, r, string(stack))
							}
							outcomes[i].err = core.AsErr(core.ErrSystem, fmt.Sprintf("tool %s panicked: %v", item.tool.Name, r))
						}
					}()
					art, ted, qErr := a.Executor.ExecuteWithOptions(ctx, item.tool, item.args, entitlements, item.opts)
					outcomes[i] = callOutcome{artifact: art, ted: ted, err: qErr}
				}(idx, vc)
			}
			wg.Wait()

			var artifacts []*OLAPVisualizationArtifact
			var retryErrors []string
			var lastErr core.Err
			for idx, out := range outcomes {
				vc := validCalls[idx]
				if out.err != nil {
					lastErr = out.err
					if out.ted.ToolName != "" {
						toolDetails = append(toolDetails, out.ted)
					}
					if out.err.Code() == ErrAnalyticsAccessDenied {
						denialNotes = append(denialNotes, fmt.Sprintf("%s: %s", vc.tool.Name, cleanOLAPErrorMessage(out.err)))
					} else {
						retryErrors = append(retryErrors, fmt.Sprintf("%s: %s", vc.tool.Name, cleanOLAPErrorMessage(out.err)))
					}
					continue
				}
				if out.artifact != nil {
					artifacts = append(artifacts, out.artifact)
					toolDetails = append(toolDetails, out.ted)
				}
			}

			if len(artifacts) == 0 && len(retryErrors) > 0 && loop < maxAnalyticLoops {
				history = append(history, Message{Role: "assistant", Content: planRes.Content})
				history = append(history, Message{Role: "user", Content: fmt.Sprintf("[Observation: Tool execution failed (%s). Adjust parameters and retry, or respond.]", strings.Join(retryErrors, "; "))})
				continue
			}
			if len(artifacts) == 0 && len(denialNotes) > 0 {
				assistantTurn.Denied = true
				assistantTurn.Content = strings.Join(denialNotes, " ")
				goto finalize
			}
			if len(artifacts) == 0 && lastErr != nil {
				return nil, nil, lastErr
			}

			assistantTurn.Artifacts = artifacts
			if len(artifacts) > 0 {
				assistantTurn.Artifact = artifacts[0]
			}
			state.setActiveContext(buildNextActiveContext(activeCtx, artifacts, decision))

			if wasCapped {
				denialNotes = append(denialNotes, "Note: Executed the top 3 requested metrics (maximum 3 per turn).")
			}

			allEmpty := true
			for _, art := range artifacts {
				if art.RowCount > 0 {
					allEmpty = false
					break
				}
			}
			if allEmpty {
				assistantTurn.Content = fmt.Sprintf("No matching records were found across %d queried metric(s) with the selected filters.", len(artifacts))
				if len(denialNotes) > 0 {
					assistantTurn.Content += " " + strings.Join(denialNotes, " ")
				}
			} else {
				emitStep("Synthesizing analytical summary")
				summaryText, synthRaw, synthTokens := a.summarizeResults(ctx, state.ConversationID, req.Prompt, artifacts, denialNotes)
				totalTokens += synthTokens
				assistantTurn.Content = summaryText
				if synthRaw != "" {
					rawChunks = append(rawChunks, fmt.Sprintf("=== [SYNTHESIS] ===\n%s", synthRaw))
				}
			}
			goto finalize

		default:
			assistantTurn.Content = decision.Message
			if assistantTurn.Content == "" {
				assistantTurn.Content = "Could you clarify which analytical metric or time period you would like to inspect?"
			}
			goto finalize
		}
	}

finalize:
	assistantTurn.Thinking = strings.Join(thoughts, "\n---\n")
	assistantTurn.RawResponse = strings.Join(rawChunks, "\n")
	assistantTurn.Steps = steps
	assistantTurn.DurationMs = time.Since(chatStart).Milliseconds()
	assistantTurn.TotalTokens = totalTokens
	state.appendTurn(assistantTurn)
	logger.Info(MODULE_NAME, "olap.chat.completed", ctx, mnemonic, userID, state.ConversationID, lastAction)

	return &ChatResponse{
		ConversationID: state.ConversationID,
		Title:          convTitle,
		Reply:          assistantTurn.Content,
		Metrics: AgentMetrics{
			TotalTokens: int(totalTokens),
			DurationMs:  assistantTurn.DurationMs,
			Title:       convTitle,
			Thinking:    assistantTurn.Thinking,
			RawReply:    assistantTurn.RawResponse,
		},
		Entitlements: entitlements,
		Turn:         &assistantTurn,
		Artifact:     assistantTurn.Artifact,
		Artifacts:    assistantTurn.Artifacts,
	}, toolDetails, nil
}

// ResolveUserEntitlements builds an authoritative entitlements JSON from server context,
// core.User roles, temporal core.UserRoleAssignment records, and hierarchical core.ScopeGroup rollups.
func (a *AnalyticAgent) ResolveUserEntitlements(ctx context.Context) map[string]any {
	mnemonic, _ := core.GetTenantMnemonic(ctx)
	userID, _ := core.GetUserId(ctx)
	mods := a.enabledDomainModules(ctx)

	roles := make([]string, 0, 4)
	roleSeen := make(map[string]bool)
	addRole := func(code string) {
		c := strings.ToUpper(strings.TrimSpace(code))
		if c != "" && !roleSeen[c] {
			roleSeen[c] = true
			roles = append(roles, c)
		}
	}

	grants := make([]OLAPRoleGrant, 0, 4)
	displayName := userID

	if coreMod, cerr := modules.GetCoreModule(); cerr == nil && coreMod != nil && strings.TrimSpace(userID) != "" {
		// Internal entitlement lookup must bypass caller CRUD RBAC since business roles
		// cannot directly read core.ScopeGroup, core.Role, or core.UserRoleAssignment.
		internalCtx := core.WithAuthChannel(ctx, core.ChannelInternal)
		scopeGroupsByID := make(map[uint64]*coremodel.ScopeGroup)
		childrenByParentID := make(map[uint64][]*coremodel.ScopeGroup)
		sgResp := coreMod.Execute(internalCtx, &modules.Request{
			Path:         "sg",
			Method:       http.MethodGet,
			Params:       map[string][]string{"depth": {"1"}, "pageSize": {"500"}, "limit": {"500"}},
			HydrateDepth: 1,
		})
		if sgResp != nil && sgResp.StatusCode == http.StatusOK && sgResp.Payload != nil {
			if sgs, _, sgErr := modules.Extract[coremodel.ScopeGroup](sgResp.Payload); sgErr == nil {
				for _, sg := range sgs {
					if sg != nil && sg.IsActive() && sg.Id > 0 {
						scopeGroupsByID[sg.Id] = sg
						if sg.Parent != nil && sg.Parent.Id > 0 {
							childrenByParentID[sg.Parent.Id] = append(childrenByParentID[sg.Parent.Id], sg)
						}
					}
				}
			}
		}

		resp := coreMod.Execute(internalCtx, &modules.Request{
			Path:         fmt.Sprintf("u/UserId=%s", url.QueryEscape(userID)),
			Method:       http.MethodGet,
			Params:       map[string][]string{"depth": {"2"}},
			HydrateDepth: 2,
		})
		if resp != nil && resp.StatusCode == http.StatusOK && resp.Payload != nil {
			if users, _, uerr := modules.Extract[coremodel.User](resp.Payload); uerr == nil && len(users) > 0 && users[0] != nil {
				u := users[0]
				if full := strings.TrimSpace(u.FirstName + " " + u.LastName); full != "" {
					displayName = full
				}

				assignedRoles := make(map[string]bool)
				for _, ura := range u.RoleAssignments {
					if ura == nil || !ura.Active || ura.Role == nil {
						continue
					}
					rCode := strings.ToUpper(strings.TrimSpace(ura.Role.Code))
					if rCode == "" {
						continue
					}
					addRole(rCode)
					assignedRoles[rCode] = true
					grants = append(grants, buildOLAPRoleGrantFromAssignment(ura, scopeGroupsByID, childrenByParentID))
				}

				for _, r := range u.Roles {
					if r == nil || !r.Active || strings.TrimSpace(r.Code) == "" {
						continue
					}
					rCode := strings.ToUpper(strings.TrimSpace(r.Code))
					addRole(rCode)
					if !assignedRoles[rCode] && (len(grants) == 0 || rCode == coremodel.UserRoleAdmin) {
						grants = append(grants, OLAPRoleGrant{
							Role:       rCode,
							Since:      formatOptDate(r.Since),
							Till:       formatOptDatePtr(r.Till),
							ScopeCode:  "ALL",
							ScopeName:  "Tenant-Wide",
							ScopeMode:  coremodel.ScopeModeAny,
							States:     []string{"ALL"},
							Branches:   []string{"ALL"},
							Facilities: []string{"ALL"},
						})
					}
				}
			}
		}
	}

	if len(roles) == 0 {
		defRole := coremodel.UserRoleUser
		if strings.EqualFold(strings.TrimSpace(userID), strings.TrimSpace(mnemonic)) {
			defRole = coremodel.UserRoleAdmin
		}
		roles = append(roles, defRole)
		grants = append(grants, OLAPRoleGrant{
			Role:       defRole,
			ScopeCode:  "ALL",
			ScopeName:  "Tenant-Wide",
			ScopeMode:  coremodel.ScopeModeAny,
			States:     []string{"ALL"},
			Branches:   []string{"ALL"},
			Facilities: []string{"ALL"},
		})
	}

	statesUnion := unionGrantScopeValues(grants, func(g OLAPRoleGrant) []string { return g.States })
	branchesUnion := unionGrantScopeValues(grants, func(g OLAPRoleGrant) []string { return g.Branches })
	facilitiesUnion := unionGrantScopeValues(grants, func(g OLAPRoleGrant) []string { return g.Facilities })

	return map[string]any{
		"tenant":      mnemonic,
		"user_id":     userID,
		"name":        displayName,
		"roles":       roles,
		"role_grants": grants,
		"states":      statesUnion,
		"branches":    branchesUnion,
		"facilities":  facilitiesUnion,
		"modules":     mods,
	}
}
