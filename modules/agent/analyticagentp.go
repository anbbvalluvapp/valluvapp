package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"valluvapp/core"
	"valluvapp/dmodels/agentmodel"
	"valluvapp/dmodels/coremodel"
	"valluvapp/modules"
	"valluvapp/shared"
)

const (
	maxLLMHistoryTurns = 12
	maxOLAPToolCalls   = 3
)

func (m *AgentModule) handleAnalyticChat(ctx context.Context, req *modules.Request) *modules.Response {
	if m.analyticAgent == nil {
		return modules.CreateResponse(http.StatusInternalServerError, core.AsErr(ErrBackendUnavailable, "AnalyticAgent not initialized", nil))
	}
	if req.Method != http.MethodPost {
		return modules.CreateResponse(http.StatusMethodNotAllowed, nil)
	}
	var chatReq ChatRequest
	if err := json.Unmarshal(req.Body, &chatReq); err != nil {
		return modules.CreateResponse(http.StatusBadRequest, core.AsErr(ErrInvalidPrompt, err.Error()))
	}
	if strings.TrimSpace(chatReq.Prompt) == "" {
		return modules.CreateResponse(http.StatusBadRequest, core.AsErr(ErrInvalidPrompt, "prompt is required"))
	}

	resp, toolDetails, cerr := m.analyticAgent.Chat(ctx, chatReq)
	if cerr != nil {
		return modules.CreateResponse(core.ResolveHttpStatus(cerr.Code()), cerr)
	}

	var turnSteps []string
	var turnDurationMs, turnTotalTokens int64
	var turnDenied bool
	var turnThinking, turnRawResp string
	if resp.Turn != nil {
		turnSteps = resp.Turn.Steps
		turnDurationMs = resp.Turn.DurationMs
		turnTotalTokens = resp.Turn.TotalTokens
		turnDenied = resp.Turn.Denied
		turnThinking = resp.Turn.Thinking
		turnRawResp = resp.Turn.RawResponse
	}
	olapSteps := coremodel.JSON{
		"steps":        turnSteps,
		"thinking":     turnThinking,
		"duration_ms":  turnDurationMs,
		"total_tokens": turnTotalTokens,
		"denied":       turnDenied,
	}
	if err := m.saveConversationTurn(ctx, resp.ConversationID, resp.Title, chatReq.Prompt, resp.Reply, olapSteps, turnRawResp, agentmodel.AgentKindOLAP, toolDetails); err != nil {
		logger.Warning(MODULE_NAME, "olap.conversation.persist_failed", ctx, resp.ConversationID, err)
	}

	return modules.CreateResponse(http.StatusOK, resp)
}

func (m *AgentModule) handleAnalyticTools(ctx context.Context, req *modules.Request) *modules.Response {
	if m.analyticAgent == nil {
		return modules.CreateResponse(http.StatusInternalServerError, core.AsErr(ErrBackendUnavailable, "AnalyticAgent not initialized", nil))
	}
	var moduleFilter string
	if req.Params != nil {
		if mods, ok := req.Params["module"]; ok && len(mods) > 0 {
			moduleFilter = mods[0]
		}
	}
	tools, dialect, entitlements, cerr := m.analyticAgent.ListTools(ctx, moduleFilter)
	if cerr != nil {
		return modules.CreateResponse(core.ResolveHttpStatus(cerr.Code()), cerr)
	}
	return modules.CreateResponse(http.StatusOK, map[string]any{
		"agent_name":   m.analyticAgent.Name,
		"dialect":      dialect,
		"entitlements": entitlements,
		"tools":        tools,
	})
}

func (m *AgentModule) handleAnalyticExecute(ctx context.Context, req *modules.Request) *modules.Response {
	if m.analyticAgent == nil {
		return modules.CreateResponse(http.StatusInternalServerError, core.AsErr(ErrBackendUnavailable, "AnalyticAgent not initialized", nil))
	}
	if req.Method != http.MethodPost {
		return modules.CreateResponse(http.StatusMethodNotAllowed, nil)
	}
	var execReq struct {
		ToolName   string         `json:"tool_name"`
		Args       map[string]any `json:"args"`
		PeriodExpr string         `json:"period_expr,omitempty"`
		GeoExpr    string         `json:"geo_expr,omitempty"`
		RoleHint   string         `json:"role_hint,omitempty"`
	}
	if err := json.Unmarshal(req.Body, &execReq); err != nil || strings.TrimSpace(execReq.ToolName) == "" {
		return modules.CreateResponse(http.StatusBadRequest, core.AsErr(ErrPathInvalid, "tool_name is required"))
	}
	artifact, ted, cerr := m.analyticAgent.ExecuteToolWithOptions(ctx, execReq.ToolName, execReq.Args, OLAPExecOptions{
		PeriodExpr: execReq.PeriodExpr,
		GeoExpr:    execReq.GeoExpr,
		RoleHint:   execReq.RoleHint,
	})
	if cerr != nil {
		return modules.CreateResponse(core.ResolveHttpStatus(cerr.Code()), cerr)
	}
	return modules.CreateResponse(http.StatusOK, map[string]any{
		"artifact":              artifact,
		"tool_execution_detail": ted,
	})
}

func (m *AgentModule) handleAnalyticReload(ctx context.Context, _ *modules.Request) *modules.Response {
	if m.analyticAgent == nil {
		return modules.CreateResponse(http.StatusInternalServerError, core.AsErr(ErrBackendUnavailable, "AnalyticAgent not initialized", nil))
	}
	entitlements := m.analyticAgent.ResolveUserEntitlements(ctx)
	roles := extractStringSlice(entitlements, "roles")
	isAdmin := false
	for _, r := range roles {
		if normalizeRoleCode(r) == coremodel.UserRoleAdmin {
			isAdmin = true
			break
		}
	}
	if !isAdmin {
		return modules.CreateResponse(http.StatusForbidden, core.AsErr(ErrAnalyticsAccessDenied, "admin role required to reload OLAP catalogs"))
	}

	m.analyticAgent.Registry.Invalidate()
	m.analyticAgent.clearEmbedCache()
	VerifyEmbeddedDialectParity(ctx)
	tools, dialect, _, cerr := m.analyticAgent.ListTools(ctx)
	if cerr != nil {
		return modules.CreateResponse(core.ResolveHttpStatus(cerr.Code()), cerr)
	}
	return modules.CreateResponse(http.StatusOK, map[string]any{
		"status":     "reloaded",
		"dialect":    dialect,
		"tool_count": len(tools),
	})
}

func (a *AnalyticAgent) enabledDomainModules(ctx context.Context) []string {
	out := []string{"core", "agent"}
	seen := map[string]bool{
		"core":  true,
		"agent": true,
	}
	cfg, ok := core.GetTenantConfig(ctx)
	if !ok || len(cfg.Modules) == 0 {
		return out
	}
	for _, m := range cfg.Modules {
		name := strings.ToLower(strings.TrimSpace(m.Name))
		switch name {
		case "", "core", "agent", "batch":
			continue
		default:
			if !seen[name] {
				seen[name] = true
				out = append(out, name)
			}
		}
	}
	return out
}

func buildOLAPToolSelectionPrompt(tools []*AnalyticTool, entitlementsJSON string, activeCtx *OLAPFilterContext, now time.Time, canBroaden bool) string {
	var sb strings.Builder
	sb.WriteString("You are Jeeboombaa Analytics, an enterprise OLAP Analytical Assistant.\n")
	sb.WriteString(fmt.Sprintf("Current Date: %s\n", now.Format("2006-01-02")))
	sb.WriteString("ENTITLEMENTS (authoritative user roles, temporal tenures [since..till], and scopes): ")
	sb.WriteString(entitlementsJSON)
	if activeCtx != nil {
		if b, err := json.Marshal(activeCtx); err == nil {
			sb.WriteString("\nACTIVE_CONTEXT (carry forward period/geo on follow-ups unless overridden or reset): ")
			sb.Write(b)
		}
	}
	sb.WriteString("\nRULES:\n")
	sb.WriteString("1. MULTI-ASK SELECTION (1 to max 3 tools): If the user asks for multiple distinct metrics, select up to 3 complementary tools in tool_calls. Never exceed 3.\n")
	sb.WriteString("2. PERIOD & GEO EXTRACTION: Only provide start_date/end_date in args OR period_expr when the user explicitly requests a time period; omit them for open-ended/all-time queries so only role tenure constraints apply dynamically (one-sided start_date or end_date is supported). For geography, pass geo_expr (e.g. \"SOUTH\", \"TN\") or narrowed states/branches/facilities in args; Go resolvers expand and enforce scope deterministically.\n")
	sb.WriteString("3. TENURE FITMENT: Evaluate role_grants [since..till] and scopes. If a requested period or metric exceeds entitled roles/tenures/scopes, return action \"deny\" explaining why.\n")
	if canBroaden {
		sb.WriteString("4. Reply with optional <thought>...</thought> followed by raw JSON (no markdown): ")
		sb.WriteString(`{"action":"call_tools"|"broaden"|"respond"|"deny","tool_calls":[{"tool_name":"...","args":{...},"period_expr":"...","geo_expr":"...","role_hint":"..."}],"message":"..."}` + "\n")
		sb.WriteString("   Use action \"broaden\" ONLY if none of the listed TOOLS match the requested metric(s).\n\nTOOLS:\n")
	} else {
		sb.WriteString("4. Reply with optional <thought>...</thought> followed by raw JSON (no markdown): ")
		sb.WriteString(`{"action":"call_tools"|"respond"|"deny","tool_calls":[{"tool_name":"...","args":{...},"period_expr":"...","geo_expr":"...","role_hint":"..."}],"message":"..."}` + "\n\nTOOLS:\n")
	}

	for _, t := range tools {
		var hdr []string
		if t.Module != "" {
			hdr = append(hdr, "mod:"+t.Module)
		}
		if t.Category != "" {
			hdr = append(hdr, "cat:"+t.Category)
		}
		if t.Grain != "" {
			hdr = append(hdr, "grain:"+t.Grain)
		}
		if t.UIRepresentation != "" {
			hdr = append(hdr, "viz:"+t.UIRepresentation)
		}
		sb.WriteString(fmt.Sprintf("- %s [%s]\n  desc: %s\n", t.Name, strings.Join(hdr, " "), t.Description))
		if t.SamplePrompt != "" {
			sb.WriteString(fmt.Sprintf("  sample: %s\n", t.SamplePrompt))
		}
		if len(t.UserParams) > 0 {
			pParts := make([]string, 0, len(t.UserParams))
			for _, up := range t.UserParams {
				pStr := up
				if pm, ok := t.ParamMeta[up]; ok {
					var metaTags []string
					if len(pm.Values) > 0 {
						metaTags = append(metaTags, "enum:"+strings.Join(pm.Values, "|"))
					} else if pm.Type != "" {
						metaTags = append(metaTags, pm.Type)
					}
					if def, hasDef := t.Defaults[up]; hasDef && def != "" {
						metaTags = append(metaTags, "def="+def)
					}
					if len(metaTags) > 0 {
						pStr += "(" + strings.Join(metaTags, ",") + ")"
					}
				} else if def, hasDef := t.Defaults[up]; hasDef && def != "" {
					pStr += "(def=" + def + ")"
				}
				pParts = append(pParts, pStr)
			}
			sb.WriteString(fmt.Sprintf("  params: %s\n", strings.Join(pParts, ", ")))
		}
	}
	return sb.String()
}

func parseOLAPLLMDecision(raw string) (OLAPLLMDecision, string, error) {
	thought, cleaned := ExtractThought(raw)
	cleaned = strings.TrimSpace(cleaned)
	cleaned = strings.TrimPrefix(cleaned, "```json")
	cleaned = strings.TrimPrefix(cleaned, "```")
	cleaned = strings.TrimSuffix(cleaned, "```")
	cleaned = strings.TrimSpace(cleaned)

	candidates := findBalancedJsonObjects(cleaned)
	for i := len(candidates) - 1; i >= 0; i-- {
		var dec OLAPLLMDecision
		if err := json.Unmarshal([]byte(candidates[i]), &dec); err == nil && strings.TrimSpace(dec.Action) != "" {
			return dec, thought, nil
		}
	}

	var dec OLAPLLMDecision
	if err := json.Unmarshal([]byte(cleaned), &dec); err != nil {
		return OLAPLLMDecision{}, thought, err
	}
	return dec, thought, nil
}

func cleanOLAPErrorMessage(err core.Err) string {
	if err == nil {
		return ""
	}
	msg := strings.TrimSpace(err.Error())
	if strings.HasPrefix(msg, "|") && strings.HasSuffix(msg, "|") {
		msg = strings.TrimSuffix(strings.TrimPrefix(msg, "|"), "|")
	}
	if idx := strings.Index(msg, "["); idx > 0 && strings.HasSuffix(msg, "]") {
		return strings.TrimSpace(msg[idx+1 : len(msg)-1])
	}
	return msg
}

func buildOLAPRoleGrantFromAssignment(
	ura *coremodel.UserRoleAssignment,
	scopeGroupsByID map[uint64]*coremodel.ScopeGroup,
	childrenByParentID map[uint64][]*coremodel.ScopeGroup,
) OLAPRoleGrant {
	rCode := strings.ToUpper(strings.TrimSpace(ura.Role.Code))
	mode := strings.ToUpper(strings.TrimSpace(ura.ScopeMode))
	if mode == "" {
		mode = coremodel.ScopeModeAny
	}

	states := parseCSVUpperSlice(ura.States)
	branches := parseCSVUpperSlice(ura.Branches)
	facilities := parseCSVUpperSlice(ura.Facilities)
	scopeCode := "CUSTOM"
	scopeName := "Scoped Assignment"

	var subScopes []OLAPScopeNode
	if ura.ScopeGroup != nil && ura.ScopeGroup.Id > 0 {
		sg := ura.ScopeGroup
		if hydrated, ok := scopeGroupsByID[sg.Id]; ok {
			sg = hydrated
		}
		scopeCode = strings.ToUpper(strings.TrimSpace(sg.Code))
		scopeName = strings.TrimSpace(sg.Name)
		if scopeName == "" {
			scopeName = scopeCode
		}
		sgStates, sgBranches, sgFacilities, sgNodes := expandScopeGroupTreeWithNodes(sg, childrenByParentID)
		states = mergeUniqueUpperSlices(states, sgStates)
		branches = mergeUniqueUpperSlices(branches, sgBranches)
		facilities = mergeUniqueUpperSlices(facilities, sgFacilities)
		subScopes = sgNodes
	} else if len(states) == 0 && len(branches) == 0 && len(facilities) == 0 {
		scopeCode = "ALL"
		scopeName = "Tenant-Wide"
	}

	if len(states) == 0 {
		states = []string{"ALL"}
	}
	if len(branches) == 0 {
		branches = []string{"ALL"}
	}
	if len(facilities) == 0 {
		facilities = []string{"ALL"}
	}

	return OLAPRoleGrant{
		Role:       rCode,
		Since:      formatOptDate(ura.Since),
		Till:       formatOptDatePtr(ura.Till),
		ScopeCode:  scopeCode,
		ScopeName:  scopeName,
		ScopeMode:  mode,
		States:     states,
		Branches:   branches,
		Facilities: facilities,
		SubScopes:  subScopes,
	}
}

func expandScopeGroupTree(root *coremodel.ScopeGroup, childrenByParentID map[uint64][]*coremodel.ScopeGroup) (states, branches, facilities []string) {
	states, branches, facilities, _ = expandScopeGroupTreeWithNodes(root, childrenByParentID)
	return states, branches, facilities
}

func expandScopeGroupTreeWithNodes(root *coremodel.ScopeGroup, childrenByParentID map[uint64][]*coremodel.ScopeGroup) (states, branches, facilities []string, subScopes []OLAPScopeNode) {
	if root == nil {
		return nil, nil, nil, nil
	}
	visited := make(map[uint64]bool)
	var collect func(curr *coremodel.ScopeGroup, parentCode string) ([]string, []string, []string)
	collect = func(curr *coremodel.ScopeGroup, parentCode string) ([]string, []string, []string) {
		if curr == nil || (curr.Id > 0 && visited[curr.Id]) {
			return nil, nil, nil
		}
		if curr.Id > 0 {
			visited[curr.Id] = true
		}
		cStates := parseCSVUpperSlice(curr.States)
		cBranches := parseCSVUpperSlice(curr.Branches)
		cFacilities := parseCSVUpperSlice(curr.Facilities)
		cCode := strings.ToUpper(strings.TrimSpace(curr.Code))

		if curr.Id > 0 {
			for _, child := range childrenByParentID[curr.Id] {
				if child != nil && !visited[child.Id] {
					chS, chB, chF := collect(child, cCode)
					cStates = mergeUniqueUpperSlices(cStates, chS)
					cBranches = mergeUniqueUpperSlices(cBranches, chB)
					cFacilities = mergeUniqueUpperSlices(cFacilities, chF)
				}
			}
		}

		if curr != root && cCode != "" {
			subScopes = append(subScopes, OLAPScopeNode{
				Kind:       strings.ToUpper(strings.TrimSpace(curr.Kind)),
				Code:       cCode,
				Name:       strings.TrimSpace(curr.Name),
				ParentCode: parentCode,
				States:     cStates,
				Branches:   cBranches,
				Facilities: cFacilities,
			})
		}
		return cStates, cBranches, cFacilities
	}

	rootCode := strings.ToUpper(strings.TrimSpace(root.Code))
	states, branches, facilities = collect(root, rootCode)
	return states, branches, facilities, subScopes
}

func parseCSVUpperSlice(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	seen := make(map[string]bool, len(parts))
	for _, p := range parts {
		v := strings.ToUpper(strings.TrimSpace(p))
		if v != "" && !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	return out
}

func mergeUniqueUpperSlices(a, b []string) []string {
	if len(b) == 0 {
		return a
	}
	seen := make(map[string]bool, len(a)+len(b))
	out := make([]string, 0, len(a)+len(b))
	for _, v := range a {
		u := strings.ToUpper(strings.TrimSpace(v))
		if u != "" && !seen[u] {
			seen[u] = true
			out = append(out, u)
		}
	}
	for _, v := range b {
		u := strings.ToUpper(strings.TrimSpace(v))
		if u != "" && !seen[u] {
			seen[u] = true
			out = append(out, u)
		}
	}
	return out
}

func unionGrantScopeValues(grants []OLAPRoleGrant, getter func(OLAPRoleGrant) []string) []string {
	var out []string
	for _, g := range grants {
		vals := getter(g)
		for _, v := range vals {
			if strings.EqualFold(v, "ALL") {
				return []string{"ALL"}
			}
		}
		out = mergeUniqueUpperSlices(out, vals)
	}
	if len(out) == 0 {
		return []string{"ALL"}
	}
	return out
}

func formatOptDate(t time.Time) string {
	if t.IsZero() || t.Year() <= 1900 {
		return ""
	}
	return t.UTC().Format("2006-01-02")
}

func formatOptDatePtr(t *time.Time) string {
	if t == nil || t.IsZero() || t.Year() >= 9999 {
		return ""
	}
	return t.UTC().Format("2006-01-02")
}

func filterToolsByRoles(tools []*AnalyticTool, roles []string) []*AnalyticTool {
	out := make([]*AnalyticTool, 0, len(tools))
	for _, t := range tools {
		if t.IsRoleAllowed(roles) {
			out = append(out, t)
		}
	}
	return out
}

func (a *AnalyticAgent) summarizeResult(ctx context.Context, convID, userPrompt string, artifact *OLAPVisualizationArtifact) (string, string, int64) {
	return a.summarizeResults(ctx, convID, userPrompt, []*OLAPVisualizationArtifact{artifact}, nil)
}

func (a *AnalyticAgent) summarizeResults(ctx context.Context, convID, userPrompt string, artifacts []*OLAPVisualizationArtifact, denialNotes []string) (string, string, int64) {
	if len(artifacts) == 0 {
		return strings.Join(denialNotes, " "), "", 0
	}
	previews := make([]map[string]any, 0, len(artifacts))
	for _, art := range artifacts {
		if art == nil {
			continue
		}
		sampleRows := art.Rows
		if len(sampleRows) > 10 {
			sampleRows = sampleRows[:10]
		}
		previews = append(previews, map[string]any{
			"tool":   art.ToolName,
			"params": art.AppliedParams,
			"rows":   art.RowCount,
			"sample": sampleRows,
		})
	}
	payload := map[string]any{"results": previews}
	if len(denialNotes) > 0 {
		payload["notes"] = denialNotes
	}
	previewJSON, _ := json.Marshal(payload)

	sysPrompt := "Summarize the OLAP result(s) in 2-4 concise, factual sentences, highlighting cross-metric insights when multiple results are present and noting any access notes. No JSON or markdown tables; charts/grids render below."
	start := time.Now().UTC()
	cfg := a.resolveLLMConfig(ctx)
	if logger.IsDetailEnabledCtx(ctx, MODULE_NAME) {
		logger.Detail(MODULE_NAME, "olap.llm.synth_in", ctx, convID, len(artifacts), truncateUTF8Bytes(string(previewJSON), 4096))
	}
	res, provName, err := GenerateSystemText(ctx, cfg, sysPrompt, []Message{
		{Role: "user", Content: fmt.Sprintf("Q: %s\nData: %s", userPrompt, string(previewJSON))},
	})
	if logger.IsDetailEnabledCtx(ctx, MODULE_NAME) {
		logger.Detail(MODULE_NAME, "olap.llm.synth_out", ctx, convID, provName, res.TokenUsage.InputTokens, res.TokenUsage.OutputTokens, truncateUTF8Bytes(strings.TrimSpace(res.Content), 4096))
	}
	recordLLMCallUsage(ctx, "SYNTHESIS", "AnalyticAgent.Synthesis", convID, cfg, provName, cfg.Model, start, time.Now().UTC(), res.TokenUsage, 1, "SYNTHESIS", err)
	if err != nil || strings.TrimSpace(res.Content) == "" {
		if len(artifacts) == 1 {
			return fmt.Sprintf("Executed %s and returned %d row(s).", artifacts[0].ToolName, artifacts[0].RowCount), res.Content, int64(res.TokenUsage.TotalTokens)
		}
		return fmt.Sprintf("Executed %d analytical metrics.", len(artifacts)), res.Content, int64(res.TokenUsage.TotalTokens)
	}
	return strings.TrimSpace(res.Content), res.Content, int64(res.TokenUsage.TotalTokens)
}

func buildOLAPLLMHistory(turns []OLAPChatTurn) []Message {
	start := 0
	if len(turns) > maxLLMHistoryTurns {
		start = len(turns) - maxLLMHistoryTurns
	}
	window := turns[start:]
	msgs := make([]Message, 0, len(window))
	for _, t := range window {
		content := t.Content
		if t.Role == "assistant" {
			arts := t.Artifacts
			if len(arts) == 0 && t.Artifact != nil {
				arts = []*OLAPVisualizationArtifact{t.Artifact}
			}
			for _, art := range arts {
				if art == nil {
					continue
				}
				paramsJSON, _ := json.Marshal(art.AppliedParams)
				content += fmt.Sprintf("\n[Digest: tool=%s params=%s rows=%d]", art.ToolName, string(paramsJSON), art.RowCount)
			}
		}
		msgs = append(msgs, Message{Role: t.Role, Content: content})
	}
	return msgs
}

func tokenizeForSearch(s string) []string {
	s = strings.ToLower(s)
	replacer := strings.NewReplacer("_", " ", "-", " ", ",", " ", ".", " ", ":", " ", "(", " ", ")", " ", "/", " ")
	s = replacer.Replace(s)
	fields := strings.Fields(s)
	out := make([]string, 0, len(fields))
	for _, f := range fields {
		if len(f) >= 2 {
			out = append(out, f)
		}
	}
	return out
}

func lexicalToolScore(queryTokens []string, t *AnalyticTool) float64 {
	if len(queryTokens) == 0 || t == nil {
		return 0
	}
	nameText := strings.ToLower(t.Name + " " + t.Category + " " + t.Module + " " + strings.Join(t.Tags, " "))
	descText := strings.ToLower(t.Description + " " + t.SamplePrompt + " " + strings.Join(t.UserParams, " "))
	var score float64
	for _, qt := range queryTokens {
		if strings.Contains(nameText, qt) {
			score += 3.0
		} else if strings.Contains(descText, qt) {
			score += 1.0
		}
	}
	return score / float64(len(queryTokens)*3)
}

func (a *AnalyticAgent) getToolEmbeddings(ctx context.Context, cfg LLMConfig, tools []*AnalyticTool) [][]float32 {
	h := sha256.New()
	for _, t := range tools {
		_, _ = fmt.Fprintf(h, "%s|%s|%s|%s|%s|%s\n", t.Name, t.Module, t.Category, t.Description, t.SamplePrompt, strings.Join(t.Tags, ","))
	}
	cacheKey := strings.Join(cfg.ProviderPreference, ",") + "|" + hex.EncodeToString(h.Sum(nil))

	a.embedMu.RLock()
	if vecs, ok := a.embedCache[cacheKey]; ok && len(vecs) == len(tools) {
		a.embedMu.RUnlock()
		return vecs
	}
	a.embedMu.RUnlock()

	docs := make([]string, len(tools))
	for i, t := range tools {
		docs[i] = fmt.Sprintf("%s | %s | %s | %s | %s", t.Name, t.Category, strings.Join(t.Tags, ","), t.Description, t.SamplePrompt)
	}
	vecs, err := EmbedTexts(ctx, cfg, docs)
	if err != nil || len(vecs) != len(tools) {
		return nil
	}

	a.embedMu.Lock()
	a.embedCache[cacheKey] = vecs
	a.embedMu.Unlock()
	return vecs
}

func splitMultiClausePrompt(prompt string) []string {
	norm := strings.TrimSpace(prompt)
	for _, sep := range []string{";", " vs ", " compare ", " also ", " and "} {
		norm = strings.ReplaceAll(norm, sep, "\n")
	}
	var clauses []string
	for _, part := range strings.Split(norm, "\n") {
		p := strings.TrimSpace(part)
		if len(tokenizeForSearch(p)) >= 2 {
			clauses = append(clauses, p)
		}
	}
	return clauses
}

func (a *AnalyticAgent) selectCandidateTools(ctx context.Context, tools []*AnalyticTool, turns []OLAPChatTurn, prompt string, limit int, entitlements map[string]any) []*AnalyticTool {
	if len(tools) <= limit || limit <= 0 {
		return tools
	}

	recentTools := make(map[string]bool)
	recentCats := make(map[string]bool)
	var prevUserMsgs []string
	for _, t := range turns {
		if t.Role == "user" && strings.TrimSpace(t.Content) != "" && strings.TrimSpace(t.Content) != strings.TrimSpace(prompt) {
			prevUserMsgs = append(prevUserMsgs, t.Content)
		}
		if t.Artifact != nil && t.Artifact.ToolName != "" {
			recentTools[t.Artifact.ToolName] = true
			if t.Artifact.Category != "" {
				recentCats[strings.ToLower(t.Artifact.Category)] = true
			}
		}
	}
	enrichedQuery := prompt
	if len(prevUserMsgs) > 0 {
		start := len(prevUserMsgs) - 2
		if start < 0 {
			start = 0
		}
		enrichedQuery = prompt + " " + strings.Join(prevUserMsgs[start:], " ")
	}

	today := resolveTenantNow(ctx).Format("2006-01-02")
	activeRoles := make(map[string]bool)
	for _, g := range extractOLAPRoleGrants(entitlements) {
		s := displayBound(g.Since, "0001-01-01")
		e := displayBound(g.Till, "9999-12-31")
		if s <= today && e >= today {
			activeRoles[strings.ToUpper(strings.TrimSpace(g.Role))] = true
		}
	}

	clauses := splitMultiClausePrompt(prompt)
	fullTokens := tokenizeForSearch(enrichedQuery)
	clauseTokens := make([][]string, len(clauses))
	for i, c := range clauses {
		clauseTokens[i] = tokenizeForSearch(c)
	}

	cfg := a.resolveLLMConfig(ctx)
	var queryVec []float32
	var clauseVecs [][]float32
	toolVecs := a.getToolEmbeddings(ctx, cfg, tools)
	if toolVecs != nil {
		embedInputs := append([]string{enrichedQuery}, clauses...)
		if qvs, err := EmbedTexts(ctx, cfg, embedInputs); err == nil && len(qvs) == len(embedInputs) {
			queryVec = qvs[0]
			clauseVecs = qvs[1:]
		}
	}

	type scoredTool struct {
		tool  *AnalyticTool
		score float64
	}
	scored := make([]scoredTool, len(tools))
	for i, t := range tools {
		lex := lexicalToolScore(fullTokens, t)
		s := lex
		if queryVec != nil && i < len(toolVecs) {
			sem := CosineSimilarity(queryVec, toolVecs[i])
			s = 0.7*sem + 0.3*lex
		}
		for ci := range clauses {
			cLex := lexicalToolScore(clauseTokens[ci], t)
			cScore := cLex
			if ci < len(clauseVecs) && i < len(toolVecs) {
				cSem := CosineSimilarity(clauseVecs[ci], toolVecs[i])
				cScore = 0.7*cSem + 0.3*cLex
			}
			if 0.9*cScore > s {
				s = 0.9 * cScore
			}
		}
		if recentTools[t.Name] {
			s += 0.25
		} else if recentCats[strings.ToLower(t.Category)] {
			s += 0.1
		}
		if len(activeRoles) > 0 {
			for _, ar := range t.AllowedRoles {
				if activeRoles[strings.ToUpper(strings.TrimSpace(ar))] {
					s += 0.05
					break
				}
			}
		}
		scored[i] = scoredTool{tool: t, score: s}
	}

	for i := 0; i < len(scored)-1; i++ {
		for j := i + 1; j < len(scored); j++ {
			if scored[j].score > scored[i].score {
				scored[i], scored[j] = scored[j], scored[i]
			}
		}
	}

	out := make([]*AnalyticTool, 0, limit)
	for i := 0; i < len(scored) && i < limit; i++ {
		out = append(out, scored[i].tool)
	}
	return out
}

func compactEntitlementsForPrompt(entitlements map[string]any) map[string]any {
	if entitlements == nil {
		return nil
	}
	out := make(map[string]any, len(entitlements))
	for k, v := range entitlements {
		if k == "role_grants" {
			grants := extractOLAPRoleGrants(entitlements)
			compact := make([]OLAPRoleGrant, 0, len(grants))
			for _, g := range grants {
				gCopy := g
				gCopy.SubScopes = nil
				compact = append(compact, gCopy)
			}
			out[k] = compact
			continue
		}
		out[k] = v
	}
	return out
}

func normalizeOLAPToolCalls(dec OLAPLLMDecision) ([]OLAPToolCall, bool) {
	raw := dec.ToolCalls
	if len(raw) == 0 && strings.TrimSpace(dec.ToolName) != "" {
		raw = []OLAPToolCall{{ToolName: dec.ToolName, Args: dec.Args}}
	}
	seen := make(map[string]bool, len(raw))
	deduped := make([]OLAPToolCall, 0, len(raw))
	for _, c := range raw {
		name := strings.TrimSpace(c.ToolName)
		if name == "" {
			continue
		}
		c.ToolName = name
		argBytes, _ := json.Marshal(c.Args)
		key := strings.ToLower(name) + "|" + string(argBytes) + "|" + strings.ToLower(strings.TrimSpace(c.PeriodExpr)) + "|" + strings.ToLower(strings.TrimSpace(c.GeoExpr))
		if seen[key] {
			continue
		}
		seen[key] = true
		deduped = append(deduped, c)
	}
	if len(deduped) > maxOLAPToolCalls {
		return deduped[:maxOLAPToolCalls], true
	}
	return deduped, false
}

func prepareOLAPCallWithContext(tool *AnalyticTool, call OLAPToolCall, activeCtx *OLAPFilterContext) (map[string]any, OLAPExecOptions) {
	merged := make(map[string]any, len(call.Args)+4)
	for k, v := range call.Args {
		merged[k] = v
	}
	opts := OLAPExecOptions{
		PeriodExpr: strings.TrimSpace(call.PeriodExpr),
		GeoExpr:    strings.TrimSpace(call.GeoExpr),
		RoleHint:   strings.TrimSpace(call.RoleHint),
	}
	if activeCtx == nil {
		return merged, opts
	}

	sKey, eKey, aKey := findTemporalParamKeys(tool)
	hasExplicitPeriod := opts.PeriodExpr != "" ||
		(sKey != "" && merged[sKey] != nil) ||
		(eKey != "" && merged[eKey] != nil) ||
		(aKey != "" && merged[aKey] != nil)
	if !hasExplicitPeriod {
		if activeCtx.PeriodExpr != "" {
			opts.PeriodExpr = activeCtx.PeriodExpr
		} else {
			if sKey != "" && activeCtx.StartDate != "" {
				merged[sKey] = activeCtx.StartDate
			}
			if eKey != "" && activeCtx.EndDate != "" {
				merged[eKey] = activeCtx.EndDate
			}
			if aKey != "" && activeCtx.EndDate != "" {
				merged[aKey] = activeCtx.EndDate
			}
		}
	}

	if opts.GeoExpr == "" && activeCtx.GeoExpr != "" {
		hasExplicitGeo := false
		for p := range tool.ScopeBindings {
			if merged[p] != nil {
				hasExplicitGeo = true
				break
			}
		}
		if !hasExplicitGeo {
			opts.GeoExpr = activeCtx.GeoExpr
		}
	}

	if opts.RoleHint == "" && activeCtx.Role != "" {
		opts.RoleHint = activeCtx.Role
	}

	// Carry forward dimension filters only when the target tool declares them and any enum allows the value.
	for dimKey, dimVal := range activeCtx.Dims {
		if merged[dimKey] != nil || !slices.Contains(tool.UserParams, dimKey) {
			continue
		}
		if pm, ok := tool.ParamMeta[dimKey]; ok && len(pm.Values) > 0 {
			allowed := false
			for _, v := range pm.Values {
				if strings.EqualFold(v, dimVal) {
					allowed = true
					break
				}
			}
			if !allowed {
				continue
			}
		}
		merged[dimKey] = dimVal
	}
	return merged, opts
}

func buildNextActiveContext(prev *OLAPFilterContext, artifacts []*OLAPVisualizationArtifact, dec OLAPLLMDecision) *OLAPFilterContext {
	if len(artifacts) == 0 || artifacts[0] == nil {
		return prev
	}
	art := artifacts[0]
	next := &OLAPFilterContext{
		Dims: make(map[string]string),
	}
	if prev != nil && len(prev.Dims) > 0 {
		for k, v := range prev.Dims {
			next.Dims[k] = v
		}
	}
	hasExplicitPeriod := false
	for _, tc := range dec.ToolCalls {
		if strings.TrimSpace(tc.PeriodExpr) != "" || tc.Args["start_date"] != nil || tc.Args["end_date"] != nil {
			hasExplicitPeriod = true
			break
		}
	}
	if !hasExplicitPeriod && prev != nil && (prev.PeriodExpr != "" || prev.StartDate != "" || prev.EndDate != "") {
		hasExplicitPeriod = true
	}
	if hasExplicitPeriod {
		if s, ok := art.AppliedParams["start_date"].(string); ok {
			next.StartDate = s
		}
		if e, ok := art.AppliedParams["end_date"].(string); ok {
			next.EndDate = e
		}
	}
	if len(dec.ToolCalls) > 0 {
		if dec.ToolCalls[0].PeriodExpr != "" {
			next.PeriodExpr = dec.ToolCalls[0].PeriodExpr
		}
		if dec.ToolCalls[0].GeoExpr != "" {
			next.GeoExpr = dec.ToolCalls[0].GeoExpr
		}
		if dec.ToolCalls[0].RoleHint != "" {
			next.Role = dec.ToolCalls[0].RoleHint
		}
	}
	for k, v := range art.AppliedParams {
		switch k {
		case "start_date", "end_date", "limit", "top_n", "group_by", "measures":
			continue
		case "states":
			next.States = extractStringSlice(art.AppliedParams, "states")
		case "branches":
			next.Branches = extractStringSlice(art.AppliedParams, "branches")
		case "facilities":
			next.Facilities = extractStringSlice(art.AppliedParams, "facilities")
		default:
			if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
				next.Dims[k] = strings.TrimSpace(s)
			}
		}
	}
	return next
}

func isOLAPNumericValue(v any) bool {
	switch n := v.(type) {
	case int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64, float32, float64:
		return true
	case string:
		s := strings.TrimSpace(n)
		if s == "" {
			return false
		}
		_, err := strconv.ParseFloat(s, 64)
		return err == nil
	default:
		return false
	}
}

func containsString(list []string, target string) bool {
	for _, item := range list {
		if item == target {
			return true
		}
	}
	return false
}

func buildVisualizationArtifact(tool *AnalyticTool, qRes *OLAPQueryResult) *OLAPVisualizationArtifact {
	displayCfg, resolvedUIConfig := buildOLAPDisplayConfig(tool, qRes.Columns, qRes.Rows)
	return &OLAPVisualizationArtifact{
		ToolName:         tool.Name,
		Module:           tool.Module,
		Category:         tool.Category,
		Description:      tool.Description,
		UIRepresentation: tool.UIRepresentation,
		UIConfig:         resolvedUIConfig,
		Display:          displayCfg,
		Columns:          qRes.Columns,
		ColumnMeta:       inferOLAPColumnMeta(tool, qRes.Columns, qRes.Rows),
		Rows:             qRes.Rows,
		RowCount:         qRes.RowCount,
		Truncated:        qRes.Truncated,
		DurationMs:       qRes.DurationMs,
		AppliedParams:    qRes.BoundParams,
	}
}

func inferOLAPColumnMeta(tool *AnalyticTool, columns []string, rows []map[string]any) []shared.GridColumn {
	if len(columns) == 0 {
		return nil
	}
	toolName := ""
	if tool != nil {
		toolName = strings.ToLower(strings.TrimSpace(tool.Name))
	}
	meta := make([]shared.GridColumn, 0, len(columns))
	for _, col := range columns {
		i18nKey := ""
		if toolName != "" {
			i18nKey = "olap." + toolName + "." + col
		}
		meta = append(meta, shared.GridColumn{
			Field:   col,
			I18nKey: i18nKey,
			GoType:  inferOLAPColumnGoType(col, rows),
		})
	}
	return meta
}

func inferOLAPColumnGoType(col string, rows []map[string]any) string {
	for _, r := range rows {
		v, ok := r[col]
		if !ok || v == nil {
			continue
		}
		switch tv := v.(type) {
		case bool:
			return "bool"
		case int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64:
			return "int64"
		case float32, float64:
			return "float64"
		case time.Time:
			return "date"
		case string:
			s := strings.TrimSpace(tv)
			if s == "" {
				continue
			}
			if _, err := time.Parse("2006-01-02", s); err == nil {
				return "date"
			}
			if _, err := time.Parse(time.RFC3339, s); err == nil {
				return "date"
			}
			if _, err := strconv.ParseInt(s, 10, 64); err == nil {
				return "int64"
			}
			if _, err := strconv.ParseFloat(s, 64); err == nil {
				return "float64"
			}
			return "string"
		default:
			return "string"
		}
	}
	lc := strings.ToLower(strings.TrimSpace(col))
	switch {
	case lc == "cnt" || lc == "count" || strings.HasSuffix(lc, "_count") || strings.HasPrefix(lc, "count_"):
		return "int64"
	case strings.Contains(lc, "amount") || strings.Contains(lc, "total_") || strings.Contains(lc, "avg_") || strings.Contains(lc, "pct"):
		return "float64"
	default:
		return "string"
	}
}

func buildOLAPDisplayConfig(tool *AnalyticTool, columns []string, rows []map[string]any) (*OLAPDisplayConfig, map[string]string) {
	uiType := strings.ToLower(strings.TrimSpace(tool.UIRepresentation))
	if uiType == "" || uiType == "table" {
		uiType = "grid"
	}

	resolvedUIConfig := make(map[string]string, len(tool.UIConfig)+5)
	for k, v := range tool.UIConfig {
		resolvedUIConfig[k] = v
	}
	resolvedUIConfig["type"] = uiType

	title := resolvedUIConfig["title"]
	if title == "" {
		title = tool.Description
	}

	display := &OLAPDisplayConfig{
		Type:    uiType,
		Title:   title,
		XLabel:  resolvedUIConfig["x_label"],
		YLabel:  resolvedUIConfig["y_label"],
		Columns: append([]string(nil), columns...),
		Stacked: uiType == "stacked_bar",
	}

	if len(columns) == 0 {
		return display, resolvedUIConfig
	}

	var numericCols []string
	var nonNumericCols []string
	for _, col := range columns {
		isNum := false
		for _, r := range rows {
			val, exists := r[col]
			if !exists || val == nil {
				continue
			}
			if s, ok := val.(string); ok && strings.TrimSpace(s) == "" {
				continue
			}
			isNum = isOLAPNumericValue(val)
			break
		}
		if isNum {
			numericCols = append(numericCols, col)
		} else {
			nonNumericCols = append(nonNumericCols, col)
		}
	}

	display.Dimensions = append([]string(nil), nonNumericCols...)
	display.Measures = append([]string(nil), numericCols...)

	preferredLabel := ""
	for _, k := range []string{"label", "x"} {
		if c := resolvedUIConfig[k]; c != "" && containsString(columns, c) {
			preferredLabel = c
			break
		}
	}
	if preferredLabel == "" {
		if len(nonNumericCols) > 0 {
			preferredLabel = nonNumericCols[0]
		} else {
			preferredLabel = columns[0]
		}
	}

	preferredValue := ""
	for _, k := range []string{"value", "y"} {
		if c := resolvedUIConfig[k]; c != "" && containsString(columns, c) {
			preferredValue = c
			break
		}
	}

	orderedNums := make([]string, 0, len(numericCols))
	if preferredValue != "" {
		orderedNums = append(orderedNums, preferredValue)
	}
	for _, c := range numericCols {
		if c != preferredValue {
			orderedNums = append(orderedNums, c)
		}
	}
	if len(orderedNums) == 0 && len(columns) > 1 {
		for _, c := range columns {
			if c != preferredLabel {
				orderedNums = append(orderedNums, c)
			}
		}
	}

	switch uiType {
	case "pie":
		display.LabelField = preferredLabel
		if len(orderedNums) > 0 {
			display.ValueField = orderedNums[0]
			display.SeriesFields = []string{orderedNums[0]}
		}
	case "scatter":
		display.LabelField = preferredLabel
		xField := resolvedUIConfig["x"]
		if xField == "" || !containsString(columns, xField) {
			if len(orderedNums) > 0 {
				xField = orderedNums[0]
			} else {
				xField = preferredLabel
			}
		}
		yField := resolvedUIConfig["y"]
		if yField == "" || !containsString(columns, yField) {
			if len(orderedNums) > 1 {
				yField = orderedNums[1]
			} else if len(orderedNums) > 0 {
				yField = orderedNums[0]
			} else {
				yField = xField
			}
		}
		display.XField = xField
		display.YField = yField
		display.ValueField = yField
		display.SeriesFields = []string{xField, yField}
	case "bar", "stacked_bar", "line":
		display.LabelField = preferredLabel
		display.XField = preferredLabel
		if len(orderedNums) > 0 {
			display.YField = orderedNums[0]
			display.ValueField = orderedNums[0]
			if uiType == "stacked_bar" {
				display.SeriesFields = orderedNums
			} else {
				display.SeriesFields = []string{orderedNums[0]}
			}
		}
	case "kpi":
		if len(orderedNums) > 0 {
			display.SeriesFields = orderedNums
			display.ValueField = orderedNums[0]
		} else {
			display.SeriesFields = append([]string(nil), columns...)
		}
	default: // grid
		display.LabelField = preferredLabel
	}

	if display.XLabel == "" {
		display.XLabel = display.XField
		if display.XLabel == "" {
			display.XLabel = display.LabelField
		}
	}
	if display.YLabel == "" {
		display.YLabel = display.YField
		if display.YLabel == "" {
			display.YLabel = display.ValueField
		}
	}

	if display.XField != "" && resolvedUIConfig["x"] == "" {
		resolvedUIConfig["x"] = display.XField
	}
	if display.YField != "" && resolvedUIConfig["y"] == "" {
		resolvedUIConfig["y"] = display.YField
	}
	if display.LabelField != "" && resolvedUIConfig["label"] == "" {
		resolvedUIConfig["label"] = display.LabelField
	}
	if display.ValueField != "" && resolvedUIConfig["value"] == "" {
		resolvedUIConfig["value"] = display.ValueField
	}

	return display, resolvedUIConfig
}
