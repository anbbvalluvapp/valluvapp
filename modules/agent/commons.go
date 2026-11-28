package agent

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"reflect"
	"sort"
	"strings"
	"sync"
	"time"
	"valluvapp/core"
	"valluvapp/dmodelcore"
	"valluvapp/dmodels/agentmodel"
	"valluvapp/dmodels/coremodel"
	"valluvapp/modules"
	modbase "valluvapp/modules/base"
)

const (
	maxMemoryConversations       = 500
	maxConversationHistory       = 50
	defaultTitleMaxRunes         = 64
	maxPersistedResponseBytes    = 32 * 1024        // 32 KB UI response cap
	maxPersistedRawResponseBytes = 32 * 1024 * 1024 // 32 MB audit raw_response cap
)

// ChatRequest represents the unified payload sent to both /agent/da and /agent/aa.
type ChatRequest struct {
	ConversationID string `json:"conversation_id"`
	Title          string `json:"title,omitempty"`
	Prompt         string `json:"prompt"`
	Module         string `json:"module,omitempty"`
}

// OLAPFilterContext holds structured active period, geography, role, and dimension filters for multi-turn OLAP carry-forward.
type OLAPFilterContext struct {
	StartDate  string            `json:"start_date,omitempty"`
	EndDate    string            `json:"end_date,omitempty"`
	PeriodExpr string            `json:"period_expr,omitempty"`
	GeoExpr    string            `json:"geo_expr,omitempty"`
	States     []string          `json:"states,omitempty"`
	Branches   []string          `json:"branches,omitempty"`
	Facilities []string          `json:"facilities,omitempty"`
	Role       string            `json:"role,omitempty"`
	Dims       map[string]string `json:"dims,omitempty"`
}

// ChatResponse represents the unified response payload returned by both agents.
type ChatResponse struct {
	ConversationID string                       `json:"conversation_id"`
	Title          string                       `json:"title"`
	Reply          string                       `json:"reply"`
	Metrics        AgentMetrics                 `json:"metrics"`
	Results        []StepResult                 `json:"results,omitempty"`
	Entitlements   map[string]any               `json:"entitlements,omitempty"`
	Turn           *OLAPChatTurn                `json:"turn,omitempty"`
	Artifact       *OLAPVisualizationArtifact   `json:"artifact,omitempty"`
	Artifacts      []*OLAPVisualizationArtifact `json:"artifacts,omitempty"`
}

// Message represents a single LLM chat message in an in-memory conversation state.
type Message struct {
	Role    string `json:"role"` // "user", "assistant", "tool"
	Content string `json:"content"`
}

// PlanStep describes a single tool call planned by the LLM.
type PlanStep struct {
	ServiceName string         `json:"service_name"`
	ToolName    string         `json:"tool_name"`
	Args        map[string]any `json:"args"`
}

// StepResult captures structured execution output for a DataAgent tool step.
type StepResult struct {
	ServiceName string         `json:"service_name"`
	ToolName    string         `json:"tool_name"`
	Args        map[string]any `json:"args"`
	Entity      string         `json:"entity,omitempty"`
	Data        any            `json:"data,omitempty"`
	Error       string         `json:"error,omitempty"`
	Kind        string         `json:"kind,omitempty"` // "schema" | "query" | "mutation"
	IsResult    bool           `json:"is_result"`
	Bullet      string         `json:"bullet,omitempty"`
	DurationMs  int64          `json:"duration_ms,omitempty"`
}

// ConversationState holds thread-safe in-memory state for a single active conversation.
type ConversationState struct {
	ConversationID string
	TenantID       string
	UserID         string
	AgentKind      string
	Title          string
	Entitlements   map[string]any
	History        []Message
	Turns          []OLAPChatTurn
	ActiveContext  *OLAPFilterContext
	PromptSequence uint64
	UpdatedAt      time.Time
	mu             sync.Mutex
}

func (s *ConversationState) addMessage(msg Message) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.History = append(s.History, msg)
	if len(s.History) > maxConversationHistory {
		s.History = s.History[len(s.History)-maxConversationHistory:]
	}
	s.UpdatedAt = time.Now().UTC()
}

func (s *ConversationState) historySnapshot() []Message {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Message, len(s.History))
	copy(out, s.History)
	return out
}

func (s *ConversationState) appendTurn(turn OLAPChatTurn) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.Turns = append(s.Turns, turn)
	s.UpdatedAt = turn.CreatedAt
}

func (s *ConversationState) turnsSnapshot() []OLAPChatTurn {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]OLAPChatTurn, len(s.Turns))
	copy(out, s.Turns)
	return out
}

func (s *ConversationState) nextPromptSequence() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.PromptSequence++
	return s.PromptSequence
}

func (s *ConversationState) activeContextSnapshot() *OLAPFilterContext {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ActiveContext == nil {
		return nil
	}
	cp := *s.ActiveContext
	if len(s.ActiveContext.States) > 0 {
		cp.States = append([]string(nil), s.ActiveContext.States...)
	}
	if len(s.ActiveContext.Branches) > 0 {
		cp.Branches = append([]string(nil), s.ActiveContext.Branches...)
	}
	if len(s.ActiveContext.Facilities) > 0 {
		cp.Facilities = append([]string(nil), s.ActiveContext.Facilities...)
	}
	if len(s.ActiveContext.Dims) > 0 {
		cp.Dims = make(map[string]string, len(s.ActiveContext.Dims))
		for k, v := range s.ActiveContext.Dims {
			cp.Dims[k] = v
		}
	}
	return &cp
}

func (s *ConversationState) setActiveContext(ctx *OLAPFilterContext) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ActiveContext = ctx
	s.UpdatedAt = time.Now().UTC()
}

// Agent is the shared base embedded by both DataAgent and AnalyticAgent.
type Agent struct {
	Name       string
	Kind       string
	EnvPrefix  string
	Config     LLMConfig
	httpClient *http.Client

	mu       sync.RWMutex
	sessions map[string]*ConversationState
}

func initAgent(name, kind, envPrefix string) Agent {
	return Agent{
		Name:       name,
		Kind:       kind,
		EnvPrefix:  envPrefix,
		Config:     DefaultLLMConfig(),
		httpClient: &http.Client{Timeout: 15 * time.Second},
		sessions:   make(map[string]*ConversationState),
	}
}

func (a *Agent) resolveLLMConfig(ctx context.Context) LLMConfig {
	return ResolveLLMConfig(ctx, a.Config, a.EnvPrefix)
}

func (a *Agent) resolveMaxLoops(ctx context.Context, fallback int) int {
	if tCfg, ok := core.GetTenantConfig(ctx); ok && tCfg.AgentMaxLoops > 0 {
		return tCfg.AgentMaxLoops
	}
	if a.Config.MaxLoops > 0 {
		return a.Config.MaxLoops
	}
	return fallback
}

func (a *Agent) getOrCreateState(ctx context.Context, conversationID, firstPrompt string) *ConversationState {
	tenant, _ := core.GetTenantMnemonic(ctx)
	user, _ := core.GetUserId(ctx)
	cid := strings.TrimSpace(conversationID)
	if cid == "" {
		prefix := "data"
		if a.Kind == agentmodel.AgentKindOLAP {
			prefix = "olap"
		}
		cid = GenerateConversationID(prefix, tenant, user, time.Now().UTC().UnixMilli())
	}

	key := tenant + ":" + cid
	a.mu.Lock()
	defer a.mu.Unlock()

	if st, ok := a.sessions[key]; ok {
		st.UpdatedAt = time.Now().UTC()
		return st
	}

	if len(a.sessions) >= maxMemoryConversations {
		now := time.Now().UTC()
		for k, s := range a.sessions {
			if now.Sub(s.UpdatedAt) > 2*time.Hour {
				delete(a.sessions, k)
			}
		}
	}

	st := &ConversationState{
		ConversationID: cid,
		TenantID:       tenant,
		UserID:         user,
		AgentKind:      a.Kind,
		Title:          DefaultConversationTitle(firstPrompt),
		History:        make([]Message, 0),
		Turns:          make([]OLAPChatTurn, 0),
		UpdatedAt:      time.Now().UTC(),
	}
	a.sessions[key] = st
	return st
}

func (a *Agent) clearState(tenantID, conversationID string) {
	cid := strings.TrimSpace(conversationID)
	if cid == "" {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	delete(a.sessions, tenantID+":"+cid)
}

func (a *Agent) setStateTitle(tenantID, conversationID, title string) {
	cid := strings.TrimSpace(conversationID)
	if cid == "" || strings.TrimSpace(title) == "" {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if st, ok := a.sessions[tenantID+":"+cid]; ok {
		st.Title = strings.TrimSpace(title)
		st.UpdatedAt = time.Now().UTC()
	}
}

func (a *Agent) emitStep(ctx context.Context, bullet string, durationMs int64, totalTokens int) {
	evt := map[string]any{
		"type":   "step",
		"bullet": bullet,
	}
	if durationMs > 0 {
		evt["duration_ms"] = durationMs
	}
	if totalTokens > 0 {
		evt["total_tokens"] = totalTokens
	}
	modules.EmitStreamEvent(ctx, evt)
}

// GenerateConversationID generates a deterministic-format conversation ID:
// <prefix>_<base64url(tenant_id:user_id:timestamp)> matching the UI algorithm.
func GenerateConversationID(prefix, tenantID, userID string, tsMillis int64) string {
	p := strings.TrimSpace(prefix)
	if p == "" {
		p = "data"
	}
	raw := fmt.Sprintf("%s:%s:%d", strings.TrimSpace(tenantID), strings.TrimSpace(userID), tsMillis)
	return p + "_" + base64.RawURLEncoding.EncodeToString([]byte(raw))
}

// DefaultConversationTitle builds the default conversation title using the first 64 runes
// of the prompt followed by "...".
func DefaultConversationTitle(prompt string) string {
	clean := strings.Join(strings.Fields(strings.TrimSpace(prompt)), " ")
	if clean == "" {
		return "New Conversation..."
	}
	runes := []rune(clean)
	if len(runes) > defaultTitleMaxRunes {
		runes = runes[:defaultTitleMaxRunes]
	}
	return string(runes) + "..."
}

func isDefaultTitlePlaceholder(title, conversationID string) bool {
	t := strings.TrimSpace(title)
	if t == "" {
		return true
	}
	if strings.EqualFold(t, "new conversation") || strings.EqualFold(t, "new conversation...") {
		return true
	}
	cid := strings.TrimSpace(conversationID)
	if cid != "" && strings.EqualFold(t, cid) {
		return true
	}
	return false
}

func truncateUTF8Bytes(s string, maxBytes int) string {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s
	}
	suffix := "\n...[truncated]"
	limit := maxBytes - len(suffix)
	if limit <= 0 {
		return s[:maxBytes]
	}
	for limit > 0 && (s[limit]&0xC0) == 0x80 {
		limit--
	}
	return s[:limit] + suffix
}

func isModuleEnabledForTenant(ctx context.Context, moduleName string) bool {
	if strings.EqualFold(moduleName, "core") || strings.EqualFold(moduleName, "agent") {
		return true
	}
	if ctx == nil {
		return false
	}
	cfg, ok := core.GetTenantConfig(ctx)
	if !ok || len(cfg.Modules) == 0 {
		return false
	}
	for _, m := range cfg.Modules {
		if strings.EqualFold(m.Name, moduleName) {
			return true
		}
	}
	return false
}

func recordLLMCallUsage(
	ctx context.Context,
	operation string,
	targetName string,
	correlationKey string,
	llmCfg LLMConfig,
	providerName string,
	modelName string,
	occurredAt time.Time,
	occurredTill time.Time,
	usage TokenUsage,
	loopIndex int,
	phase string,
	callErr error,
) {
	statusCode := http.StatusOK
	if callErr != nil {
		if cerr, ok := callErr.(core.Err); ok {
			statusCode = core.ResolveHttpStatus(cerr.Code())
		} else {
			statusCode = http.StatusInternalServerError
		}
	}

	var targetPtr, corrPtr, provPtr, modelPtr, phasePtr *string
	if targetName != "" {
		v := targetName
		targetPtr = &v
	}
	if correlationKey != "" {
		v := correlationKey
		corrPtr = &v
	}
	if providerName != "" {
		v := providerName
		provPtr = &v
	}
	if modelName == "" {
		modelName = strings.TrimSpace(llmCfg.Model)
	}
	if modelName != "" {
		v := modelName
		modelPtr = &v
	}
	if phase != "" {
		v := phase
		phasePtr = &v
	}

	var inTokPtr, outTokPtr, totTokPtr *int64
	if callErr == nil || usage.InputTokens > 0 || usage.OutputTokens > 0 || usage.TotalTokens > 0 {
		inTok := int64(usage.InputTokens)
		outTok := int64(usage.OutputTokens)
		totTok := int64(usage.TotalTokens)
		inTokPtr = &inTok
		outTokPtr = &outTok
		totTokPtr = &totTok
	}
	loops := loopIndex
	isTenantKey := llmCfg.IsTenantAPIKey

	modbase.RecordUsage(ctx, &coremodel.UsageLedger{
		OccurredAt:     occurredAt.UTC(),
		OccurredTill:   occurredTill.UTC(),
		Category:       modbase.UsageCategoryLLM,
		ModuleName:     MODULE_NAME,
		Operation:      operation,
		TargetName:     targetPtr,
		CorrelationId:  corrPtr,
		StatusCode:     statusCode,
		Success:        callErr == nil,
		DurationUs:     occurredTill.Sub(occurredAt).Microseconds(),
		Provider:       provPtr,
		Model:          modelPtr,
		IsTenantAPIKey: &isTenantKey,
		InputTokens:    inTokPtr,
		OutputTokens:   outTokPtr,
		TotalTokens:    totTokPtr,
		LoopsExecuted:  &loops,
		StopReason:     phasePtr,
	})
}

// AgentModule implements modules.DomainModule for /agent/*, /agent/da/*, and /agent/aa/*.
type AgentModule struct {
	modules.BaseModule
	dataAgent     *DataAgent
	analyticAgent *AnalyticAgent
}

// Execute routes all agent HTTP/service requests across /agent/da/*, /agent/aa/*, /agent/*, and model CRUD.
func (m *AgentModule) Execute(ctx context.Context, req *modules.Request) *modules.Response {
	if m.dataAgent == nil {
		return modules.CreateResponse(http.StatusInternalServerError, core.AsErr(ErrBackendUnavailable, "DataAgent not initialized", nil))
	}

	path := strings.Trim(strings.TrimSpace(req.Path), "/")
	switch {
	// DataAgent routes (/agent/da/*)
	case path == "da":
		return m.handleDataChat(ctx, req)
	case path == "da/tools":
		return m.handleDataTools(ctx, req)
	case path == "da/execute":
		return m.handleDataExecute(ctx, req)
	case path == "da/describe":
		return m.handleDataDescribe(ctx, req)
	case path == "da/schema":
		return m.handleDataSchema(ctx, req)

	// AnalyticAgent routes (/agent/aa/*)
	case path == "aa":
		return m.handleAnalyticChat(ctx, req)
	case path == "aa/tools":
		return m.handleAnalyticTools(ctx, req)
	case path == "aa/execute":
		return m.handleAnalyticExecute(ctx, req)
	case path == "aa/reload":
		return m.handleAnalyticReload(ctx, req)

	// Common Agent routes (/agent/*)
	case path == "session":
		return m.handleSessionClear(ctx, req)
	case path == "title":
		return m.handleTitleUpdate(ctx, req)
	case path == "audit":
		return m.handleAudit(ctx, req)
	case path == "conversations":
		return m.handleListConversations(ctx, req)
	case strings.HasPrefix(path, "conversations/"):
		convKey := strings.TrimPrefix(path, "conversations/")
		if convKey == "" || strings.Contains(convKey, "/") {
			return modules.CreateResponse(http.StatusBadRequest, core.AsErr(ErrPathInvalid, path))
		}
		switch strings.ToUpper(strings.TrimSpace(req.Method)) {
		case http.MethodGet:
			return m.handleGetConversation(ctx, convKey)
		case http.MethodPost:
			return m.handleRenameConversation(ctx, convKey, req)
		case http.MethodDelete:
			return m.handleDeleteConversation(ctx, convKey)
		default:
			return modules.CreateResponse(http.StatusMethodNotAllowed, nil)
		}

	// Standard model-driven CRUD (/agent/c/*, /agent/pr/*, /agent/ted/*, /agent/library/*)
	default:
		scopedReq, errResp := scopeConversationRequestToUser(ctx, req)
		if errResp != nil {
			return errResp
		}
		resp := modbase.Process(ctx, m, scopedReq)
		if req != nil && req.Method == http.MethodGet {
			stripRawResponseFromPayload(resp)
		}
		return resp
	}
}

func (m *AgentModule) handleSessionClear(ctx context.Context, req *modules.Request) *modules.Response {
	var body struct {
		ConversationID string `json:"conversation_id"`
	}
	_ = json.Unmarshal(req.Body, &body)
	if body.ConversationID == "" && req.Params != nil {
		if vals := req.Params["conversation_id"]; len(vals) > 0 {
			body.ConversationID = vals[0]
		}
	}
	if req.Method == http.MethodDelete || req.Method == http.MethodPost {
		tenant, _ := core.GetTenantMnemonic(ctx)
		if m.dataAgent != nil {
			m.dataAgent.clearState(tenant, body.ConversationID)
		}
		if m.analyticAgent != nil {
			m.analyticAgent.clearState(tenant, body.ConversationID)
		}
	}
	return modules.CreateResponse(http.StatusOK, map[string]any{"status": "session cleared"})
}

func (m *AgentModule) handleTitleUpdate(ctx context.Context, req *modules.Request) *modules.Response {
	if req.Method != http.MethodPost {
		return modules.CreateResponse(http.StatusMethodNotAllowed, nil)
	}
	var titleReq struct {
		ConversationID string `json:"conversation_id"`
		Title          string `json:"title"`
		AgentKind      string `json:"agent_kind,omitempty"`
	}
	if err := json.Unmarshal(req.Body, &titleReq); err != nil {
		return modules.CreateResponse(http.StatusBadRequest, core.AsErr(ErrInvalidPrompt, "invalid JSON payload"))
	}
	return m.applyTitleUpdate(ctx, titleReq.ConversationID, titleReq.Title, titleReq.AgentKind)
}

func (m *AgentModule) applyTitleUpdate(ctx context.Context, convKey, rawTitle, agentKind string) *modules.Response {
	convKey = strings.TrimSpace(convKey)
	newTitle := strings.TrimSpace(rawTitle)
	if convKey == "" || newTitle == "" {
		return modules.CreateResponse(http.StatusBadRequest, core.AsErr(ErrPathInvalid, "conversation_id and title are required"))
	}
	if len([]rune(newTitle)) > 128 {
		newTitle = string([]rune(newTitle)[:125]) + "..."
	}

	actor := resolveActorFromContext(ctx)
	tenant, _ := core.GetTenantMnemonic(ctx)
	if strings.TrimSpace(agentKind) == "" {
		if strings.HasPrefix(convKey, "olap_") {
			agentKind = agentmodel.AgentKindOLAP
		} else {
			agentKind = agentmodel.AgentKindOLTP
		}
	}

	conv, err := m.findUserConversation(ctx, convKey)
	if err != nil {
		return modules.CreateResponse(http.StatusInternalServerError, err)
	}

	var convDBID uint64
	effectiveConvID := convKey
	if conv != nil {
		convDBID = conv.Id
		effectiveConvID = conv.ConversationId
		if conv.Title != newTitle {
			updateReq := &modules.Request{
				Path:   fmt.Sprintf("/c/%d", convDBID),
				Method: http.MethodPost,
				Body:   []byte(fmt.Sprintf(`{"Title": %q}`, newTitle)),
			}
			updateResp := modbase.Process(ctx, m, updateReq)
			if updateResp == nil || (updateResp.StatusCode != http.StatusOK && updateResp.StatusCode != http.StatusCreated) {
				return modules.CreateResponse(http.StatusInternalServerError, core.AsErr(ErrDataExecutionFail, "failed to update conversation title in DB"))
			}
		}
	} else {
		newConv, cerr := dmodelcore.New(actor, func(c *agentmodel.Conversation) core.Err {
			c.ConversationId = convKey
			c.Title = newTitle
			c.AgentKind = agentKind
			return nil
		})
		if cerr != nil {
			return modules.CreateResponse(http.StatusInternalServerError, cerr)
		}
		convBytes, merr := json.Marshal(newConv)
		if merr != nil {
			return modules.CreateResponse(http.StatusInternalServerError, merr)
		}
		createResp := modbase.Process(ctx, m, &modules.Request{
			Path:   "/c",
			Method: http.MethodPost,
			Body:   convBytes,
		})
		if createResp == nil || (createResp.StatusCode != http.StatusOK && createResp.StatusCode != http.StatusCreated) {
			return modules.CreateResponse(http.StatusInternalServerError, core.AsErr(ErrDataExecutionFail, "failed to save conversation title in DB"))
		}
		if ent, ok := createResp.Payload.(core.EntityType); ok {
			convDBID = ent.GetId()
		}
	}

	if m.dataAgent != nil {
		m.dataAgent.setStateTitle(tenant, effectiveConvID, newTitle)
	}
	if m.analyticAgent != nil {
		m.analyticAgent.setStateTitle(tenant, effectiveConvID, newTitle)
	}

	return modules.CreateResponse(http.StatusOK, map[string]any{
		"status":          "ok",
		"id":              effectiveConvID,
		"conversation_id": effectiveConvID,
		"db_id":           convDBID,
		"title":           newTitle,
	})
}

func (m *AgentModule) handleAudit(ctx context.Context, req *modules.Request) *modules.Response {
	if req.Method != http.MethodPost {
		return modules.CreateResponse(http.StatusMethodNotAllowed, nil)
	}
	var auditEntry struct {
		ConversationID string                         `json:"conversation_id"`
		Title          string                         `json:"title"`
		Prompt         string                         `json:"prompt"`
		Response       string                         `json:"response"`
		Steps          coremodel.JSON                 `json:"steps,omitempty"`
		Thinking       string                         `json:"thinking,omitempty"`
		RawResponse    string                         `json:"raw_response,omitempty"`
		AgentKind      string                         `json:"agent_kind,omitempty"`
		ToolExecutions []agentmodel.ToolExecutionDetail `json:"tool_executions,omitempty"`
	}
	if err := json.Unmarshal(req.Body, &auditEntry); err != nil {
		return modules.CreateResponse(http.StatusBadRequest, err)
	}
	rawResp := auditEntry.RawResponse
	if rawResp == "" && auditEntry.Thinking != "" {
		rawResp = auditEntry.Thinking
	}
	kind := strings.TrimSpace(auditEntry.AgentKind)
	if kind == "" {
		kind = agentmodel.AgentKindOLTP
	}
	if err := m.saveConversationTurn(ctx, auditEntry.ConversationID, auditEntry.Title, auditEntry.Prompt, auditEntry.Response, auditEntry.Steps, rawResp, kind, auditEntry.ToolExecutions); err != nil {
		logger.Error(MODULE_NAME, "agent.audit.persistence_failed", ctx, auditEntry.ConversationID, err)
		return modules.CreateResponse(http.StatusInternalServerError, err)
	}
	logger.Info(MODULE_NAME, "agent.audit.persisted", ctx, auditEntry.ConversationID, auditEntry.Title)
	return modules.CreateResponse(http.StatusOK, map[string]any{"status": "recorded"})
}

func (m *AgentModule) handleListConversations(ctx context.Context, req *modules.Request) *modules.Response {
	userID, ok := core.GetUserId(ctx)
	userID = strings.TrimSpace(userID)
	if !ok || userID == "" {
		return modules.CreateResponse(http.StatusBadRequest, core.AsErr(core.ErrInvalidValue, "user id required in context to list conversations"))
	}

	agentKind := ""
	if req.Params != nil {
		if vals := req.Params["agent_kind"]; len(vals) > 0 {
			agentKind = strings.TrimSpace(vals[0])
		}
	}

	criteria := "CreatedBy=" + url.QueryEscape(userID)
	if agentKind != "" {
		criteria += "&AgentKind=" + url.QueryEscape(agentKind)
	}

	params := map[string][]string{
		"sort":      {"-CreatedAt"},
		"page_size": {"100"},
	}
	for k, v := range req.Params {
		if k != "agent_kind" {
			params[k] = v
		}
	}

	listResp := modbase.Process(ctx, m, &modules.Request{
		Path:   "/c/" + criteria,
		Method: http.MethodGet,
		Params: params,
	})
	if listResp == nil {
		return modules.CreateResponse(http.StatusOK, map[string]any{"conversations": []any{}, "records": []any{}})
	}
	if listResp.StatusCode == http.StatusNotFound {
		return modules.CreateResponse(http.StatusOK, map[string]any{"conversations": []any{}, "records": []any{}})
	}
	if listResp.Error != nil {
		return listResp
	}

	convs, _, _ := modules.Extract[agentmodel.Conversation](listResp.Payload)
	summaries := make([]map[string]any, 0, len(convs))
	for _, c := range convs {
		if c == nil {
			continue
		}
		summaries = append(summaries, map[string]any{
			"id":              c.ConversationId,
			"db_id":           c.Id,
			"conversation_id": c.ConversationId,
			"title":           c.Title,
			"agent_kind":      c.AgentKind,
			"updated_at":      c.CreatedAt,
			"created_at":      c.CreatedAt,
		})
	}
	sort.Slice(summaries, func(i, j int) bool {
		ti, _ := summaries[i]["updated_at"].(time.Time)
		tj, _ := summaries[j]["updated_at"].(time.Time)
		return ti.After(tj)
	})

	return modules.CreateResponse(http.StatusOK, map[string]any{
		"conversations": summaries,
		"records":       convs,
	})
}

func (m *AgentModule) handleGetConversation(ctx context.Context, convKey string) *modules.Response {
	conv, err := m.findUserConversation(ctx, convKey)
	if err != nil {
		return modules.CreateResponse(http.StatusInternalServerError, err)
	}
	if conv == nil {
		return modules.CreateResponse(http.StatusNotFound, core.AsErr(ErrConvNotFound, convKey))
	}

	pnrsResp := modbase.Process(ctx, m, &modules.Request{
		Path:         fmt.Sprintf("/c/%d/pr", conv.Id),
		Method:       http.MethodGet,
		Params:       map[string][]string{"depth": {"2"}, "sort": {"CreatedAt"}, "page_size": {"200"}},
		HydrateDepth: 2,
	})
	var pnrs []*agentmodel.PromptAndResponse
	if pnrsResp != nil && pnrsResp.StatusCode == http.StatusOK && pnrsResp.Payload != nil {
		pnrs, _, _ = modules.Extract[agentmodel.PromptAndResponse](pnrsResp.Payload)
	}

	sort.Slice(pnrs, func(i, j int) bool {
		return pnrs[i].CreatedAt.Before(pnrs[j].CreatedAt)
	})

	// Ensure ToolExecutions are loaded and scrub audit-only RawResponse.
	for _, p := range pnrs {
		if p == nil {
			continue
		}
		p.RawResponse = ""
		if len(p.ToolExecutions) == 0 {
			tedResp := modbase.Process(ctx, m, &modules.Request{
				Path:   fmt.Sprintf("/pr/%d/ted", p.Id),
				Method: http.MethodGet,
				Params: map[string][]string{"sort": {"CreatedAt"}, "page_size": {"100"}},
			})
			if tedResp != nil && tedResp.StatusCode == http.StatusOK && tedResp.Payload != nil {
				teds, _, _ := modules.Extract[agentmodel.ToolExecutionDetail](tedResp.Payload)
				p.ToolExecutions = teds
			}
		}
	}
	conv.Contents = pnrs

	// Reconstruct OLAP turns for AnalyticAgent replay and rehydrate in-memory state.
	turns := make([]OLAPChatTurn, 0, len(pnrs)*2)
	for _, p := range pnrs {
		if p == nil {
			continue
		}
		if strings.TrimSpace(p.Prompt) != "" {
			turns = append(turns, OLAPChatTurn{
				ID:        fmt.Sprintf("u-%d", p.Id),
				Role:      "user",
				Content:   p.Prompt,
				CreatedAt: p.CreatedAt,
			})
		}
		if strings.TrimSpace(p.Response) != "" || len(p.ToolExecutions) > 0 {
			turn := OLAPChatTurn{
				ID:        fmt.Sprintf("a-%d", p.Id),
				Role:      "assistant",
				Content:   p.Response,
				CreatedAt: p.CreatedAt,
			}
			if p.Steps != nil {
				if rawSteps, ok := p.Steps["steps"].([]any); ok {
					for _, rs := range rawSteps {
						if s, ok := rs.(string); ok {
							turn.Steps = append(turn.Steps, s)
						}
					}
				}
				if th, ok := p.Steps["thinking"].(string); ok {
					turn.Thinking = th
				}
				if d, ok := toInt64(p.Steps["duration_ms"]); ok {
					turn.DurationMs = d
				}
				if tok, ok := toInt64(p.Steps["total_tokens"]); ok {
					turn.TotalTokens = tok
				}
				if den, ok := p.Steps["denied"].(bool); ok {
					turn.Denied = den
				}
			}
			if len(p.ToolExecutions) > 0 {
				for _, ted := range p.ToolExecutions {
					if ted == nil || strings.TrimSpace(ted.Output) == "" {
						continue
					}
					var art OLAPVisualizationArtifact
					if json.Unmarshal([]byte(ted.Output), &art) == nil && art.ToolName != "" {
						turn.Artifact = &art
						break
					}
				}
			}
			turns = append(turns, turn)
		}
	}

	// Rehydrate in-memory state if missing so follow-up prompts preserve history context.
	if conv.AgentKind == agentmodel.AgentKindOLAP && m.analyticAgent != nil {
		st := m.analyticAgent.getOrCreateState(ctx, conv.ConversationId, conv.Title)
		st.mu.Lock()
		if len(st.Turns) == 0 && len(turns) > 0 {
			st.Turns = turns
			st.Title = conv.Title
		}
		st.mu.Unlock()
	} else if m.dataAgent != nil {
		st := m.dataAgent.getOrCreateState(ctx, conv.ConversationId, conv.Title)
		st.mu.Lock()
		if len(st.History) == 0 && len(pnrs) > 0 {
			for _, p := range pnrs {
				if p == nil {
					continue
				}
				if strings.TrimSpace(p.Prompt) != "" {
					st.History = append(st.History, Message{Role: "user", Content: p.Prompt})
				}
				if strings.TrimSpace(p.Response) != "" {
					st.History = append(st.History, Message{Role: "assistant", Content: p.Response})
				}
			}
			st.Title = conv.Title
		}
		st.mu.Unlock()
	}

	result := map[string]any{
		"id":              conv.ConversationId,
		"db_id":           conv.Id,
		"conversation_id": conv.ConversationId,
		"title":           conv.Title,
		"agent_kind":      conv.AgentKind,
		"contents":        pnrs,
		"turns":           turns,
	}
	if conv.AgentKind == agentmodel.AgentKindOLAP && m.analyticAgent != nil {
		result["entitlements"] = m.analyticAgent.ResolveUserEntitlements(ctx)
	}
	return modules.CreateResponse(http.StatusOK, result)
}

func (m *AgentModule) handleRenameConversation(ctx context.Context, convKey string, req *modules.Request) *modules.Response {
	var body struct {
		Title     string `json:"title"`
		AgentKind string `json:"agent_kind,omitempty"`
	}
	if err := json.Unmarshal(req.Body, &body); err != nil || strings.TrimSpace(body.Title) == "" {
		return modules.CreateResponse(http.StatusBadRequest, core.AsErr(ErrInvalidPrompt, "title is required"))
	}
	return m.applyTitleUpdate(ctx, convKey, body.Title, body.AgentKind)
}

func (m *AgentModule) handleDeleteConversation(ctx context.Context, convKey string) *modules.Response {
	tenant, _ := core.GetTenantMnemonic(ctx)
	conv, err := m.findUserConversation(ctx, convKey)
	if err != nil {
		return modules.CreateResponse(http.StatusInternalServerError, err)
	}
	effectiveKey := convKey
	if conv != nil {
		effectiveKey = conv.ConversationId
	}
	if m.dataAgent != nil {
		m.dataAgent.clearState(tenant, effectiveKey)
		m.dataAgent.clearState(tenant, convKey)
	}
	if m.analyticAgent != nil {
		m.analyticAgent.clearState(tenant, effectiveKey)
		m.analyticAgent.clearState(tenant, convKey)
	}
	if conv == nil {
		return modules.CreateResponse(http.StatusNotFound, core.AsErr(ErrConvNotFound, convKey))
	}
	return modules.CreateResponse(http.StatusOK, map[string]any{"deleted": effectiveKey})
}

func (m *AgentModule) findUserConversation(ctx context.Context, convKey string) (*agentmodel.Conversation, error) {
	convKey = strings.TrimSpace(convKey)
	if convKey == "" {
		return nil, nil
	}
	userID, ok := core.GetUserId(ctx)
	userID = strings.TrimSpace(userID)

	buildSelector := func(sel string) string {
		if ok && userID != "" {
			return sel + "&CreatedBy=" + url.QueryEscape(userID)
		}
		return sel
	}

	searchReq := &modules.Request{
		Path:   "/c/" + buildSelector("ConversationId="+url.QueryEscape(convKey)),
		Method: http.MethodGet,
	}
	resp := modbase.Process(ctx, m, searchReq)
	if resp != nil && resp.StatusCode == http.StatusOK && resp.Payload != nil {
		if convs, _, _ := modules.Extract[agentmodel.Conversation](resp.Payload); len(convs) > 0 && convs[0] != nil {
			return convs[0], nil
		}
	}

	// Fallback if numeric DB primary key was passed
	isNumeric := true
	for _, r := range convKey {
		if r < '0' || r > '9' {
			isNumeric = false
			break
		}
	}
	if isNumeric {
		byIDReq := &modules.Request{
			Path:   "/c/" + buildSelector("Id="+convKey),
			Method: http.MethodGet,
		}
		byIDResp := modbase.Process(ctx, m, byIDReq)
		if byIDResp != nil && byIDResp.StatusCode == http.StatusOK && byIDResp.Payload != nil {
			if convs, _, _ := modules.Extract[agentmodel.Conversation](byIDResp.Payload); len(convs) > 0 && convs[0] != nil {
				return convs[0], nil
			}
		}
	}

	if resp != nil && resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusNotFound {
		if resp.Error != nil {
			return nil, resp.Error
		}
		return nil, fmt.Errorf("conversation lookup failed with status %d", resp.StatusCode)
	}
	return nil, nil
}

func (m *AgentModule) saveConversationTurn(
	ctx context.Context,
	conversationID string,
	title string,
	prompt string,
	response string,
	steps coremodel.JSON,
	rawResponse string,
	agentKind string,
	toolDetails []agentmodel.ToolExecutionDetail,
) error {
	if strings.TrimSpace(agentKind) == "" {
		agentKind = agentmodel.AgentKindOLTP
	}
	if strings.TrimSpace(prompt) == "" && strings.TrimSpace(response) == "" {
		return nil
	}
	actor := resolveActorFromContext(ctx)
	tenant, _ := core.GetTenantMnemonic(ctx)

	cid := strings.TrimSpace(conversationID)
	if cid == "" {
		prefix := "data"
		if agentKind == agentmodel.AgentKindOLAP {
			prefix = "olap"
		}
		cid = GenerateConversationID(prefix, tenant, actor, time.Now().UTC().UnixMilli())
	}

	conv, err := m.findUserConversation(ctx, cid)
	if err != nil {
		logger.Error(MODULE_NAME, "agent.conversation.search_failed", ctx, cid, err)
		return err
	}

	var convDBID uint64
	if conv == nil {
		convTitle := strings.TrimSpace(title)
		if isDefaultTitlePlaceholder(convTitle, cid) {
			convTitle = DefaultConversationTitle(prompt)
		}
		if len([]rune(convTitle)) > 128 {
			convTitle = string([]rune(convTitle)[:125]) + "..."
		}

		newConv, cerr := dmodelcore.New(actor, func(c *agentmodel.Conversation) core.Err {
			c.ConversationId = cid
			c.Title = convTitle
			c.AgentKind = agentKind
			return nil
		})
		if cerr != nil {
			return fmt.Errorf("failed to instantiate conversation: %w", cerr)
		}
		convBytes, merr := json.Marshal(newConv)
		if merr != nil {
			return fmt.Errorf("failed to marshal conversation: %w", merr)
		}
		createResp := modbase.Process(ctx, m, &modules.Request{
			Path:   "/c",
			Method: http.MethodPost,
			Body:   convBytes,
		})
		if createResp == nil || (createResp.StatusCode != http.StatusOK && createResp.StatusCode != http.StatusCreated) {
			errMsg := extractRespError(createResp)
			logger.Error(MODULE_NAME, "agent.conversation.create_failed", ctx, cid, errMsg)
			return fmt.Errorf("failed to persist conversation: %s", errMsg)
		}
		convDBID = extractCreatedID(createResp.Payload)
		if convDBID == 0 {
			logger.Error(MODULE_NAME, "agent.conversation.id_missing", ctx, cid)
			return fmt.Errorf("conversation created but failed to obtain entity id")
		}
	} else {
		convDBID = conv.Id
		if !isDefaultTitlePlaceholder(title, cid) && strings.TrimSpace(title) != conv.Title {
			cleanTitle := strings.TrimSpace(title)
			_ = modbase.Process(ctx, m, &modules.Request{
				Path:   fmt.Sprintf("/c/%d", convDBID),
				Method: http.MethodPost,
				Body:   []byte(fmt.Sprintf(`{"Title": %q}`, cleanTitle)),
			})
		}
	}

	pnr, cerr := dmodelcore.New(actor, func(p *agentmodel.PromptAndResponse) core.Err {
		p.Prompt = truncateUTF8Bytes(prompt, 8192)
		p.Response = truncateUTF8Bytes(response, maxPersistedResponseBytes)
		p.Steps = steps
		p.RawResponse = truncateUTF8Bytes(rawResponse, maxPersistedRawResponseBytes)
		p.Conversation = &agentmodel.Conversation{}
		p.Conversation.Id = convDBID
		return nil
	})
	if cerr != nil {
		return fmt.Errorf("failed to instantiate prompt and response: %w", cerr)
	}
	pnrBytes, merr := json.Marshal(pnr)
	if merr != nil {
		return fmt.Errorf("failed to marshal prompt and response: %w", merr)
	}
	pnrResp := modbase.Process(ctx, m, &modules.Request{
		Path:   fmt.Sprintf("/c/%d/pr", convDBID),
		Method: http.MethodPost,
		Body:   pnrBytes,
	})
	if pnrResp == nil || (pnrResp.StatusCode != http.StatusOK && pnrResp.StatusCode != http.StatusCreated) {
		errMsg := extractRespError(pnrResp)
		logger.Error(MODULE_NAME, "agent.pnr.create_failed", ctx, cid, convDBID, errMsg)
		return fmt.Errorf("failed to persist prompt and response: %s", errMsg)
	}

	pnrID := extractCreatedID(pnrResp.Payload)
	if pnrID > 0 && len(toolDetails) > 0 {
		for _, td := range toolDetails {
			ted, terr := dmodelcore.New(actor, func(d *agentmodel.ToolExecutionDetail) core.Err {
				d.PromptAndResponse = &agentmodel.PromptAndResponse{}
				d.PromptAndResponse.Id = pnrID
				d.Input = td.Input
				d.Output = td.Output
				return nil
			})
			if terr != nil {
				continue
			}
			tedBytes, merr := json.Marshal(ted)
			if merr != nil {
				continue
			}
			tedResp := modbase.Process(ctx, m, &modules.Request{
				Path:   fmt.Sprintf("/c/%d/pr/%d/ted", convDBID, pnrID),
				Method: http.MethodPost,
				Body:   tedBytes,
			})
			if tedResp == nil || (tedResp.StatusCode != http.StatusOK && tedResp.StatusCode != http.StatusCreated) {
				logger.Warning(MODULE_NAME, "agent.ted.create_failed", ctx, cid, pnrID, extractRespError(tedResp))
			}
		}
	}
	return nil
}

func resolveActorFromContext(ctx context.Context) string {
	actor, ok := core.GetUserId(ctx)
	if !ok || strings.TrimSpace(actor) == "" {
		return "system"
	}
	return strings.TrimSpace(actor)
}

func extractCreatedID(payload any) uint64 {
	if payload == nil {
		return 0
	}
	if ent, ok := payload.(core.EntityType); ok {
		return ent.GetId()
	}
	v := reflect.ValueOf(payload)
	if v.Kind() == reflect.Pointer {
		if v.IsNil() {
			return 0
		}
		v = v.Elem()
	}
	if v.Kind() == reflect.Struct {
		if idField := v.FieldByName("Id"); idField.IsValid() && idField.Kind() == reflect.Uint64 {
			return idField.Uint()
		}
	}
	return 0
}

func extractRespError(resp *modules.Response) string {
	if resp == nil {
		return "nil response"
	}
	if resp.Error != nil {
		return fmt.Sprintf("status %d: %v", resp.StatusCode, resp.Error)
	}
	if resp.Payload != nil {
		return fmt.Sprintf("status %d: %v", resp.StatusCode, resp.Payload)
	}
	return fmt.Sprintf("status %d", resp.StatusCode)
}

func toInt64(v any) (int64, bool) {
	switch n := v.(type) {
	case int64:
		return n, true
	case int:
		return int64(n), true
	case float64:
		return int64(n), true
	case json.Number:
		parsed, err := n.Int64()
		return parsed, err == nil
	default:
		return 0, false
	}
}

func stripRawResponseFromPayload(resp *modules.Response) {
	if resp == nil || resp.Payload == nil {
		return
	}
	var scrub func(v any)
	scrub = func(v any) {
		switch x := v.(type) {
		case *agentmodel.PromptAndResponse:
			if x != nil {
				x.RawResponse = ""
			}
		case *agentmodel.Conversation:
			if x != nil {
				for _, p := range x.Contents {
					if p != nil {
						p.RawResponse = ""
					}
				}
			}
		case []*agentmodel.Conversation:
			for _, c := range x {
				scrub(c)
			}
		case []*agentmodel.PromptAndResponse:
			for _, p := range x {
				scrub(p)
			}
		case []any:
			for _, item := range x {
				scrub(item)
			}
		case *modules.PagedResult:
			if x != nil && x.Records != nil {
				scrub(x.Records)
			}
		}
	}
	scrub(resp.Payload)
}

func scopeConversationRequestToUser(ctx context.Context, req *modules.Request) (*modules.Request, *modules.Response) {
	if req == nil || req.Method != http.MethodGet {
		return req, nil
	}
	cleanPath := strings.Trim(req.Path, "/")
	parts := strings.Split(cleanPath, "/")
	if len(parts) == 0 {
		return req, nil
	}
	entitySeg := strings.ToLower(strings.TrimSpace(parts[0]))
	if entitySeg != "conversation" && entitySeg != "c" {
		return req, nil
	}

	userID, ok := core.GetUserId(ctx)
	userID = strings.TrimSpace(userID)
	if !ok || userID == "" {
		return nil, modules.CreateResponse(http.StatusBadRequest, core.AsErr(core.ErrInvalidValue, "user id required in context to access conversations"))
	}

	reqCopy := *req
	if len(parts) == 1 {
		reqCopy.Path = parts[0] + "/CreatedBy=" + userID
		return &reqCopy, nil
	}
	if sel := strings.TrimSpace(parts[1]); sel != "" {
		if strings.ContainsAny(sel, "=<>!") {
			parts[1] = sel + "&CreatedBy=" + userID
		} else {
			parts[1] = "Id=" + sel + "&CreatedBy=" + userID
		}
		reqCopy.Path = strings.Join(parts, "/")
	}
	return &reqCopy, nil
}
