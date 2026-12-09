package agent

import (
	"context"
	"encoding/base64"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"
	"valluvapp/core"
	"valluvapp/modules"
	modbase "valluvapp/modules/base"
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
	UserType       string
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
	if core.IsSelfCareContext(ctx) {
		switch {
		case path == "da", path == "conversations", strings.HasPrefix(path, "conversations/"):
			// Allowed for self-care plane
		default:
			return modules.CreateResponse(http.StatusForbidden, core.AsErr(core.ErrAuthorization, "agent endpoint not permitted in self-care"))
		}
	}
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
