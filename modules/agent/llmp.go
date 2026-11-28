package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
	"valluvapp/core"
)

// LLMConfig holds backend engine configuration resolved from VAPP_* env vars and tenant config.
type LLMConfig struct {
	ProviderPreference []string          // Fixed auto-detection priority: ["gemini", "claude", "chatgpt", "ollama"]
	APIKeys            map[string]string // Keyed by provider name ("gemini", "claude", "chatgpt")
	BaseURLs           map[string]string // Custom endpoints (e.g. "ollama" -> VAPP_LOCAL_INFERENCE_URL)
	Model              string            // Model override from agent env, tenant config, or VAPP_LLM_MODEL
	IsTenantAPIKey     bool              // True when the active cloud API key originated from TenantConfig
	MaxLoops           int
	MaxTokens          int
}

const (
	defaultLocalInferenceURL = "http://localhost:11434"
	defaultOllamaModel       = "gemma4:26b"
	defaultLLMHTTPTimeout    = 120 * time.Second
)

func redactSecret(msg, secret string) string {
	if secret == "" {
		return msg
	}
	return strings.ReplaceAll(msg, secret, "[REDACTED]")
}

var defaultProviderOrder = []string{"gemini", "claude", "chatgpt", "ollama"}

// DefaultLLMConfig loads server-side default configuration strictly from VAPP_-prefixed env vars.
// Provider selection is purely key-driven: gemini > claude > chatgpt > ollama (local inference).
func DefaultLLMConfig() LLMConfig {
	maxLoops := 5
	maxTokens := 8192 * 2 * 2

	return LLMConfig{
		ProviderPreference: append([]string(nil), defaultProviderOrder...),
		APIKeys: map[string]string{
			"gemini":  strings.TrimSpace(os.Getenv("VAPP_GEMINI_API_KEY")),
			"claude":  strings.TrimSpace(os.Getenv("VAPP_CLAUDE_API_KEY")),
			"chatgpt": strings.TrimSpace(os.Getenv("VAPP_OPENAI_API_KEY")),
		},
		BaseURLs: map[string]string{
			"ollama": getEnvWithDefault("VAPP_LOCAL_INFERENCE_URL", defaultLocalInferenceURL),
		},
		Model:     strings.TrimSpace(os.Getenv("VAPP_LLM_MODEL")),
		MaxLoops:  maxLoops,
		MaxTokens: maxTokens,
	}
}

func getEnvWithDefault(key, fallback string) string {
	if val := strings.TrimSpace(os.Getenv(key)); val != "" {
		return val
	}
	return fallback
}

// ResolveLLMConfig resolves the effective LLMConfig for an agent using strictly VAPP_-prefixed env vars
// and tenant config. Provider selection is auto-detected by API key presence (gemini > claude > chatgpt > ollama).
// Precedence (highest to lowest):
// 1. TenantConfig (GeminiAPIKey, ClaudeAPIKey, OpenAIAPIKey, LocalInferenceURL, LLMModel)
// 2. Agent-specific env overrides (<agentEnvPrefix>{GEMINI,CLAUDE,OPENAI}_API_KEY, <agentEnvPrefix>LOCAL_INFERENCE_URL, <agentEnvPrefix>LLM_MODEL)
// 3. Global VAPP_* env defaults (VAPP_{GEMINI,CLAUDE,OPENAI}_API_KEY, VAPP_LOCAL_INFERENCE_URL, VAPP_LLM_MODEL)
func ResolveLLMConfig(ctx context.Context, baseCfg LLMConfig, agentEnvPrefix string) LLMConfig {
	// Tier 3 (lowest): Global VAPP_* env defaults.
	cfg := DefaultLLMConfig()
	if baseCfg.MaxLoops > 0 {
		cfg.MaxLoops = baseCfg.MaxLoops
	}
	if baseCfg.MaxTokens > 0 {
		cfg.MaxTokens = baseCfg.MaxTokens
	}

	// Tier 2: Agent-specific env overrides (VAPP_DATA_* / VAPP_OLAP_*) override global VAPP_* defaults.
	if prefix := strings.TrimSpace(agentEnvPrefix); prefix != "" {
		aGemini := strings.TrimSpace(os.Getenv(prefix + "GEMINI_API_KEY"))
		aClaude := strings.TrimSpace(os.Getenv(prefix + "CLAUDE_API_KEY"))
		aOpenAI := strings.TrimSpace(os.Getenv(prefix + "OPENAI_API_KEY"))
		aLocalURL := strings.TrimSpace(os.Getenv(prefix + "LOCAL_INFERENCE_URL"))

		if aGemini != "" || aClaude != "" || aOpenAI != "" {
			cfg.APIKeys = map[string]string{
				"gemini":  aGemini,
				"claude":  aClaude,
				"chatgpt": aOpenAI,
			}
			cfg.IsTenantAPIKey = false
		} else if aLocalURL != "" {
			cfg.APIKeys = map[string]string{}
			cfg.BaseURLs["ollama"] = aLocalURL
			cfg.IsTenantAPIKey = false
		}
		if aLocalURL != "" {
			cfg.BaseURLs["ollama"] = aLocalURL
		}
		if m := strings.TrimSpace(os.Getenv(prefix + "LLM_MODEL")); m != "" {
			cfg.Model = m
		}
	}

	// Tier 1 (highest): Tenant-provided configuration overrides both agent-specific and global env vars.
	if tCfg, ok := core.GetTenantConfig(ctx); ok {
		tGemini := strings.TrimSpace(tCfg.GeminiAPIKey)
		tClaude := strings.TrimSpace(tCfg.ClaudeAPIKey)
		tOpenAI := strings.TrimSpace(tCfg.OpenAIAPIKey)
		tLocalURL := strings.TrimSpace(tCfg.LocalInferenceURL)

		if tGemini != "" || tClaude != "" || tOpenAI != "" {
			cfg.APIKeys = map[string]string{
				"gemini":  tGemini,
				"claude":  tClaude,
				"chatgpt": tOpenAI,
			}
			cfg.IsTenantAPIKey = true
		} else if tLocalURL != "" {
			cfg.APIKeys = map[string]string{}
			cfg.BaseURLs["ollama"] = tLocalURL
			cfg.IsTenantAPIKey = false
		}
		if tLocalURL != "" {
			cfg.BaseURLs["ollama"] = tLocalURL
		}
		if m := strings.TrimSpace(tCfg.LLMModel); m != "" {
			cfg.Model = m
		}
	}

	return cfg
}

var reThoughtTags = regexp.MustCompile(`(?is)<(thought|thinking)>(.*?)</(thought|thinking)>`)

// ExtractThought extracts and strips <thought>...</thought> or <thinking>...</thinking> blocks.
func ExtractThought(raw string) (string, string) {
	matches := reThoughtTags.FindAllStringSubmatch(raw, -1)
	if len(matches) == 0 {
		return "", raw
	}
	parts := make([]string, 0, len(matches))
	for _, m := range matches {
		if len(m) >= 3 {
			if s := strings.TrimSpace(m[2]); s != "" {
				parts = append(parts, s)
			}
		}
	}
	return strings.Join(parts, "\n"), reThoughtTags.ReplaceAllString(raw, "")
}

// TokenUsage captures the economics of an LLM call.
type TokenUsage struct {
	InputTokens  int `json:"input_tokens"`
	OutputTokens int `json:"output_tokens"`
	TotalTokens  int `json:"total_tokens"`
}

// StepMetric captures execution and economic telemetry for a single reasoning or execution phase.
type StepMetric struct {
	LoopIndex    int      `json:"loop_index"`
	Phase        string   `json:"phase"` // "plan", "execute", "synthesis"
	DurationMs   int64    `json:"duration_ms"`
	InputTokens  int      `json:"input_tokens,omitempty"`
	OutputTokens int      `json:"output_tokens,omitempty"`
	TotalTokens  int      `json:"total_tokens,omitempty"`
	ToolCalls    []string `json:"tool_calls,omitempty"`
	Thinking     string   `json:"thinking,omitempty"` // Captured reasoning trace during this step
}

// StepBullet captures a lightweight UI-facing progress bullet and its timing/tokens.
type StepBullet struct {
	Text        string `json:"text"`
	DurationMs  int64  `json:"duration_ms,omitempty"`
	TotalTokens int    `json:"total_tokens,omitempty"`
}

// AgentMetrics tracks performance, economics, and safety limits per agent invocation.
type AgentMetrics struct {
	LoopsExecuted int           `json:"loops_executed"`
	InputTokens   int           `json:"input_tokens"`
	OutputTokens  int           `json:"output_tokens"`
	TotalTokens   int           `json:"total_tokens"`
	Duration      time.Duration `json:"duration"`
	DurationMs    int64         `json:"duration_ms"`
	StopReason    string        `json:"stop_reason"` // "final_answer", "max_loops_reached", "max_tokens_reached", "error", "lack_of_clarity", "clarification"
	Provider      string        `json:"provider,omitempty"`
	ToolCalls     []string      `json:"tool_calls,omitempty"`
	StepMetrics   []StepMetric  `json:"step_metrics,omitempty"`
	Bullets       []StepBullet  `json:"bullets,omitempty"`
	Title         string        `json:"title,omitempty"`     // Auto-generated conversation title from LLM
	Thinking      string        `json:"thinking,omitempty"`  // Accumulated thought and reasoning traces across all loops
	RawReply      string        `json:"raw_reply,omitempty"` // Un-sanitized raw completion from LLM
}

// LLMResponse is the standardized output from any inference engine.
type LLMResponse struct {
	Content    string     `json:"content"`
	Thinking   string     `json:"thinking,omitempty"`
	PlanSteps  []PlanStep `json:"plan_steps,omitempty"`
	TokenUsage TokenUsage `json:"token_usage"`
}

// LLMProvider abstracts the underlying inference engine.
type LLMProvider interface {
	Generate(ctx context.Context, history []Message, tools []ServiceMetadata) (LLMResponse, error)
	Name() string
}

// LLMFactory resolves the first available provider from the preference order configured on the server.
func LLMFactory(cfg LLMConfig) (LLMProvider, error) {
	for _, provider := range cfg.ProviderPreference {
		switch strings.ToLower(provider) {
		case "gemini":
			if key := cfg.APIKeys["gemini"]; key != "" {
				return &GeminiProvider{apiKey: key, model: cfg.Model}, nil
			}
		case "claude":
			if key := cfg.APIKeys["claude"]; key != "" {
				return &ClaudeProvider{apiKey: key, model: cfg.Model}, nil
			}
		case "chatgpt":
			if key := cfg.APIKeys["chatgpt"]; key != "" {
				return &ChatGPTProvider{apiKey: key, model: cfg.Model}, nil
			}
		case "ollama":
			url := cfg.BaseURLs["ollama"]
			if url == "" {
				url = defaultLocalInferenceURL
			}
			model := cfg.Model
			if model == "" {
				model = defaultOllamaModel
			}
			return &OllamaProvider{baseURL: url, model: model}, nil
		}
	}
	return nil, core.AsErr(ErrBackendUnavailable, fmt.Sprintf("no valid LLM provider configured from preference list: %v", cfg.ProviderPreference), nil)
}

// GenerateSystemText invokes LLMFactory with an explicit system prompt prepended to history.
// Shared across Data and Analytic agents so neither duplicates provider resolution or HTTP logic.
func GenerateSystemText(ctx context.Context, cfg LLMConfig, systemPrompt string, history []Message) (LLMResponse, string, error) {
	provider, err := LLMFactory(cfg)
	if err != nil {
		return LLMResponse{}, "", err
	}
	msgs := make([]Message, 0, len(history)+1)
	if strings.TrimSpace(systemPrompt) != "" {
		msgs = append(msgs, Message{Role: "system", Content: systemPrompt})
	}
	msgs = append(msgs, history...)
	resp, genErr := provider.Generate(ctx, msgs, nil)
	return resp, provider.Name(), genErr
}

func logLLMInteractionIn(ctx context.Context, providerName, modelName, endpoint string, history []Message, toolCount int) {
	if !logger.IsDetailEnabledCtx(ctx, MODULE_NAME) {
		return
	}
	parts := make([]string, 0, len(history))
	for _, m := range history {
		parts = append(parts, fmt.Sprintf("[%s] %s", m.Role, m.Content))
	}
	payload := truncateUTF8Bytes(strings.Join(parts, "\n---\n"), 16384)
	logger.Detail(MODULE_NAME, "agent.llm.in", ctx, providerName, modelName, endpoint, len(history), toolCount, payload)
}

func logLLMInteractionOut(ctx context.Context, providerName, modelName string, statusCode int, elapsed time.Duration, resp LLMResponse, callErr error) {
	if !logger.IsDetailEnabledCtx(ctx, MODULE_NAME) {
		return
	}
	if callErr != nil {
		logger.Detail(MODULE_NAME, "agent.llm.out_error", ctx, providerName, modelName, statusCode, elapsed.Round(time.Millisecond).String(), callErr)
		return
	}
	var outSb strings.Builder
	if strings.TrimSpace(resp.Thinking) != "" {
		outSb.WriteString("<thinking>\n")
		outSb.WriteString(resp.Thinking)
		outSb.WriteString("\n</thinking>\n")
	}
	outSb.WriteString(resp.Content)
	payload := truncateUTF8Bytes(outSb.String(), 16384)
	logger.Detail(
		MODULE_NAME,
		"agent.llm.out",
		ctx,
		providerName,
		modelName,
		statusCode,
		elapsed.Round(time.Millisecond).String(),
		resp.TokenUsage.InputTokens,
		resp.TokenUsage.OutputTokens,
		resp.TokenUsage.TotalTokens,
		payload,
	)
}

// EmbedTexts computes dense embedding vectors for one or more texts using the active provider.
// Defaults to "embeddinggemma-2:570m" on Ollama (configurable via VAPP_EMBEDDING_MODEL).
func EmbedTexts(ctx context.Context, cfg LLMConfig, texts []string) ([][]float32, error) {
	if len(texts) == 0 {
		return nil, nil
	}
	embedModel := strings.TrimSpace(os.Getenv("VAPP_EMBEDDING_MODEL"))
	for _, p := range cfg.ProviderPreference {
		switch strings.ToLower(strings.TrimSpace(p)) {
		case "ollama":
			baseURL := strings.TrimRight(cfg.BaseURLs["ollama"], "/")
			if baseURL == "" {
				baseURL = "http://localhost:11434"
			}
			model := embedModel
			if model == "" {
				model = "embeddinggemma-2:570m"
			}
			return embedOllama(ctx, baseURL, model, texts)
		case "gemini":
			if key := cfg.APIKeys["gemini"]; key != "" {
				model := embedModel
				if model == "" {
					model = "text-embedding-004"
				}
				return embedGemini(ctx, key, model, texts)
			}
		case "chatgpt":
			if key := cfg.APIKeys["chatgpt"]; key != "" {
				model := embedModel
				if model == "" {
					model = "text-embedding-3-small"
				}
				return embedOpenAI(ctx, key, model, texts)
			}
		}
	}
	return nil, core.AsErr(ErrBackendUnavailable, "no embedding-capable provider configured")
}

func embedOllama(ctx context.Context, baseURL, model string, texts []string) ([][]float32, error) {
	payload := map[string]any{"model": model, "input": texts}
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/api/embed", bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("ollama embed status %d: %s", resp.StatusCode, string(body))
	}
	var out struct {
		Embeddings [][]float32 `json:"embeddings"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, err
	}
	if len(out.Embeddings) != len(texts) {
		return nil, fmt.Errorf("ollama embed returned %d vectors for %d inputs", len(out.Embeddings), len(texts))
	}
	return out.Embeddings, nil
}

func embedGemini(ctx context.Context, apiKey, model string, texts []string) ([][]float32, error) {
	reqs := make([]map[string]any, len(texts))
	modelPath := "models/" + model
	for i, txt := range texts {
		reqs[i] = map[string]any{
			"model":   modelPath,
			"content": map[string]any{"parts": []map[string]string{{"text": txt}}},
		}
	}
	raw, err := json.Marshal(map[string]any{"requests": reqs})
	if err != nil {
		return nil, err
	}
	url := fmt.Sprintf("https://generativelanguage.googleapis.com/v1beta/models/%s:batchEmbedContents?key=%s", model, apiKey)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("gemini embed status %d: %s", resp.StatusCode, string(body))
	}
	var out struct {
		Embeddings []struct {
			Values []float32 `json:"values"`
		} `json:"embeddings"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, err
	}
	if len(out.Embeddings) != len(texts) {
		return nil, fmt.Errorf("gemini embed returned %d vectors for %d inputs", len(out.Embeddings), len(texts))
	}
	vecs := make([][]float32, len(out.Embeddings))
	for i, e := range out.Embeddings {
		vecs[i] = e.Values
	}
	return vecs, nil
}

func embedOpenAI(ctx context.Context, apiKey, model string, texts []string) ([][]float32, error) {
	raw, err := json.Marshal(map[string]any{"model": model, "input": texts})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://api.openai.com/v1/embeddings", bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+apiKey)
	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("openai embed status %d: %s", resp.StatusCode, string(body))
	}
	var out struct {
		Data []struct {
			Index     int       `json:"index"`
			Embedding []float32 `json:"embedding"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, err
	}
	vecs := make([][]float32, len(texts))
	for _, d := range out.Data {
		if d.Index >= 0 && d.Index < len(vecs) {
			vecs[d.Index] = d.Embedding
		}
	}
	return vecs, nil
}

// CosineSimilarity computes cosine similarity in [0, 1] (clamped at 0 for negative values).
func CosineSimilarity(a, b []float32) float64 {
	if len(a) == 0 || len(a) != len(b) {
		return 0
	}
	var dot, normA, normB float64
	for i := range a {
		fa, fb := float64(a[i]), float64(b[i])
		dot += fa * fb
		normA += fa * fa
		normB += fb * fb
	}
	if normA == 0 || normB == 0 {
		return 0
	}
	sim := dot / (math.Sqrt(normA) * math.Sqrt(normB))
	if sim < 0 {
		return 0
	}
	return sim
}

// helper to serialize tools into text instructions for plain HTTP LLM backends
func formatToolsContext(tools []ServiceMetadata) string {
	if len(tools) == 0 {
		return ""
	}
	toolsBytes, err := json.MarshalIndent(tools, "", "  ")
	if err != nil {
		return ""
	}
	return fmt.Sprintf(`

Current Date: %s

Available Tools & Services Specification:
%s

TOOL CALLING PROTOCOL & QUERY ROUTING RULES:
- Anchor all relative dates (e.g., "past 1 month", "this quarter", "last year") to the Current Date above.
- Batch all required entity schemas (including cross-schema entities like Address) into a SINGLE 'execute_<module>_describe_entity' call with "entities": [...], then IMMEDIATELY execute the data query ('search_library' or 'fetch_by_criteria') on the very next step. Do NOT spend multiple loops repeating 'describe_entity' once schemas are returned.
- If you need to invoke tools to retrieve or manipulate data, you MUST respond ONLY with a raw JSON array of plan step(s) matching the chosen tool's parameters.
- Format:
[
  {
    "service_name": "<service_name>",
    "tool_name": "<tool_name>",
    "args": { ... tool parameters ... }
  }
]
- STRICT OUTPUT PROTOCOL (CRITICAL):
  * When invoking tools, your entire output MUST be ONLY the raw JSON array.
  * DO NOT include chain-of-thought, internal reasoning, "Wait, ...", scratchpad deliberation, or commentary before or after the JSON.
  * DO NOT output channel markers (e.g. <channel|...>) or thought tags (<thought>...</thought>).
  * Only when you have the final answer without further tools, output your direct, professional natural language answer. NEVER include internal monologue, scratchpad text, or tool call JSON in your final answer.
- ENTERPRISE WORKSPACE ARCHITECTURE & UI STAGING (MANDATORY OPERATING CONTEXT):
  * You are operating inside the Valluvapp Enterprise Workspace alongside the user.
  * When a query or search tool ('execute_<module>_search_library' or 'execute_<module>_fetch_by_criteria') matches multiple records, the backend engine automatically stages and renders the entire result set—including all projected columns—directly into the interactive UI table on the user's active screen.
  * When an observation states: "Matched N record(s). All matching records are staged in the workspace.", this is a COMPLETE, SUCCESSFUL FINAL RESULT. It is NOT an omission, truncation, or placeholder.
  * The user is ALREADY viewing the complete projected data table on their screen. The raw records are intentionally presented in the workspace table to avoid flooding the chat stream.
  * You DO NOT need raw record rows in the prompt to answer questions about staged collections. Even if the user asks "what are the names...", "which ones...", or "list them...", you MUST NOT repeat the search trying to pull rows into chat.
  * When records are staged in the workspace, you have fulfilled the search: immediately formulate your final conversational response confirming the match count and criteria (e.g., "Found 17 subscribers with dependents born between 1981 and 1984. All matching records are staged and displayed in your workspace table.").
- ROUTING DECISION RULES:
  1. DIRECT SINGLE-TABLE QUERIES: If the user query filters a single entity table by its own attributes (e.g. "Find subscriber with last name Smith" or date-of-birth range "born between 2009 and 2013"), use 'execute_<module>_fetch_by_criteria' with 'criteria'. Supports =, !=, >, >=, <, <= chained with '&' (e.g. "LastName=Smith" or "DateOfBirth>=2009-01-01&DateOfBirth<=2013-01-31").
  2. MULTI-TABLE JOINS & COMPLEX PREDICATES: If the user query requires finding or filtering entities across 2+ related tables (e.g. "Subscribers enrolled in Mozio health plan" or "Dependents with claims") OR requires compound logic (AND / OR / nested groups / multi-table projections), use 'execute_<module>_search_library' with 'search_spec'. DO NOT attempt multi-step child_path chaining with fetch_by_criteria because child_path strictly fails when multiple parent records exist!
     * Structure of 'search_spec':
       - 'root': Primary table node { "type": "<Entity>", "projection": [...], "where": { ... }, "joins": { ... } }
       - 'where' syntax (supported identically on 'root' and on any table in 'joins'):
         a) Single condition: { "field": "Status", "op": "eq", "value": "Active" }
         b) Compound AND (e.g. ranges or multiple fields): { "and": [ { "field": "DateOfBirth", "op": "gte", "value": "2009-01-01" }, { "field": "DateOfBirth", "op": "lte", "value": "2013-01-31" } ] }
         c) Compound OR: { "or": [ { "field": "Status", "op": "eq", "value": "Active" }, { "field": "Status", "op": "eq", "value": "Pending" } ] }
         d) Arbitrary nesting of 'and' and 'or' groups.
       - 'joins': Map of table alias -> joined table node { "type": "<Entity>", "projection": [...], "where": { ... }, "joins": { ... } }
  3. VIEW / OPEN / INSPECT INTENT: When the user requests to "view", "open", "show", or "inspect" a specific record or entity (e.g. "let's view the subscriber record", "open subscriber 1"), you MUST call 'execute_<module>_fetch_by_id' or 'execute_<module>_fetch_by_criteria' for that entity even if the record details were already mentioned in previous conversation messages. The workspace UI relies on tool execution results to deterministically load and render the entity tab in the central panel.
  4. COMPLETION & DEDUPLICATION (NEVER REPEAT QUERIES): Do not execute redundant or duplicate tool queries with identical or equivalent arguments. When an observation reports "Matched N record(s). All matching records are staged in the workspace", the data is already on the user's screen. Proceed immediately to your final conversational response. DO NOT loop or re-query for staged data.
  5. HANDLING ZERO MATCHES (EMPTY RESULTS): When a valid query ('execute_<module>_search_library', 'execute_<module>_fetch_by_criteria', or 'execute_<module>_fetch_by_id') returns 0 matching records, that is a COMPLETE, VALID FINAL RESULT — NOT an error. You MUST NOT retry the same query, relax/alter filters, or switch to a different root entity (e.g., switching from Account to Customer) once schema fields are verified. Immediately formulate your final natural-language response stating that no matching records were found for the requested criteria. Only issue another tool call if a previous step returned an explicit Error (such as an invalid field name or ErrTooManyMatches).
  6. RESULT PRESENTATION & CONCISENESS: Query collections are automatically rendered in the workspace UI table. For multi-record query results, state the outcome concisely with the total match count and criteria (e.g., "Found 17 matching subscribers with dependents born between 1981-01-01 and 1984-12-31. All matching records are staged in your workspace table."). For single-record lookups or inspections (where 1 record matched and entity details are returned), answer the user's specific query using the returned entity fields.
- Usage Examples:
  - Introspect schema (single or batch up to 5 entities): { "service_name": "hcpayer", "tool_name": "execute_hcpayer_describe_entity", "args": { "entities": ["subscriber", "enrollment", "policy"] } }
  - Fetch by ID: { "service_name": "hcpayer", "tool_name": "execute_hcpayer_fetch_by_id", "args": { "entity": "subscriber", "id": "1" } }
  - Fetch by Criteria (Single table scalar filter): { "service_name": "hcpayer", "tool_name": "execute_hcpayer_fetch_by_criteria", "args": { "entity": "policy", "criteria": "PlanName=Mozio Health Plan" } }
  - Fetch by Criteria (Single table date range): { "service_name": "hcpayer", "tool_name": "execute_hcpayer_fetch_by_criteria", "args": { "entity": "subscriber", "criteria": "DateOfBirth>=2009-01-01&DateOfBirth<=2013-01-31" } }
  - Search Library (Range / Compound AND query on single or joined table): { "service_name": "hcpayer", "tool_name": "execute_hcpayer_search_library", "args": { "search_spec": { "root": { "type": "Subscriber", "projection": ["Id", "FirstName", "LastName", "DateOfBirth", "MemberNumber"], "where": { "and": [ { "field": "DateOfBirth", "op": "gte", "value": "2009-01-01" }, { "field": "DateOfBirth", "op": "lte", "value": "2013-01-31" } ] } } } } }
  - Search Library (Multi-table Relational Join across Subscriber -> Enrollment -> Policy -> Dependent -> Claim): { "service_name": "hcpayer", "tool_name": "execute_hcpayer_search_library", "args": { "search_spec": { "root": { "type": "Subscriber", "projection": ["Id", "FirstName", "LastName", "MemberNumber"], "where": { "field": "Active", "op": "eq", "value": true }, "joins": { "enr": { "type": "Enrollment", "joins": { "pol": { "type": "Policy", "projection": ["PolicyNumber", "PlanName"], "where": { "field": "PlanName", "op": "eq", "value": "Mozio Health Plan" } } } }, "dep": { "type": "Dependent", "projection": ["FirstName", "Relationship"], "joins": { "clm": { "type": "Claim", "projection": ["ClaimNumber", "TotalAmount"], "where": { "field": "TotalAmount", "op": "gt", "value": 5000.0 } } } } } } } } }
- TOKEN EFFICIENCY: Be optimal with tokens. State answers directly and concisely with minimum tokens.
- When you have the final answer, output the direct natural language response.
`, time.Now().UTC().Format(time.DateOnly), string(toolsBytes))
}

// --- Plain HTTP Provider Implementations ---

// 1. Gemini Provider
type GeminiProvider struct {
	apiKey string
	model  string
}

func (p *GeminiProvider) Name() string { return "gemini" }

func (p *GeminiProvider) Generate(ctx context.Context, history []Message, tools []ServiceMetadata) (LLMResponse, error) {
	modelName := p.model
	if modelName == "" {
		modelName = "gemini-2.5-flash"
	}

	url := fmt.Sprintf("https://generativelanguage.googleapis.com/v1beta/models/%s:generateContent?key=%s", modelName, p.apiKey)

	toolContext := formatToolsContext(tools)
	var contents []map[string]any
	var systemParts []string
	for i, msg := range history {
		if msg.Role == "system" {
			if s := strings.TrimSpace(msg.Content); s != "" {
				systemParts = append(systemParts, s)
			}
			continue
		}
		role := msg.Role
		if role == "assistant" {
			role = "model"
		}
		contentStr := msg.Content
		if role == "tool" {
			role = "user"
			contentStr = fmt.Sprintf("[Observation from tool execution]:\n%s", contentStr)
		}
		// Inject tool context into the final user prompt instruction block
		if i == len(history)-1 && toolContext != "" && role == "user" {
			contentStr += toolContext
		}
		contents = append(contents, map[string]any{
			"role": role,
			"parts": []map[string]any{
				{"text": contentStr},
			},
		})
	}

	reqBody := map[string]any{
		"contents": contents,
		"generationConfig": map[string]any{
			"temperature": 0.1,
			"topP":        0.9,
		},
	}
	if len(systemParts) > 0 {
		reqBody["system_instruction"] = map[string]any{
			"parts": []map[string]any{{"text": strings.Join(systemParts, "\n\n")}},
		}
	}

	jsonBytes, err := json.Marshal(reqBody)
	if err != nil {
		return LLMResponse{}, core.AsErr(ErrBackendUnavailable, fmt.Sprintf("gemini marshal error: %v", err), nil)
	}

	httpReq, err := http.NewRequestWithContext(ctx, "POST", url, bytes.NewBuffer(jsonBytes))
	if err != nil {
		return LLMResponse{}, core.AsErr(ErrBackendUnavailable, fmt.Sprintf("gemini request error: %v", err), nil)
	}
	httpReq.Header.Set("Content-Type", "application/json")

	safeURL := fmt.Sprintf("https://generativelanguage.googleapis.com/v1beta/models/%s:generateContent", modelName)
	logLLMInteractionIn(ctx, p.Name(), modelName, safeURL, history, len(tools))

	reqStart := time.Now()
	client := &http.Client{Timeout: defaultLLMHTTPTimeout}
	resp, err := client.Do(httpReq)
	if err != nil {
		safeErr := fmt.Errorf("%s", redactSecret(err.Error(), p.apiKey))
		logLLMInteractionOut(ctx, p.Name(), modelName, 0, time.Since(reqStart), LLMResponse{}, safeErr)
		return LLMResponse{}, core.AsErr(ErrBackendUnavailable, fmt.Sprintf("gemini network error: %v", safeErr), nil)
	}
	defer resp.Body.Close()

	bodyBytes, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		apiErr := core.AsErr(ErrBackendUnavailable, fmt.Sprintf("gemini api error (status %d): %s", resp.StatusCode, string(bodyBytes)), nil)
		logLLMInteractionOut(ctx, p.Name(), modelName, resp.StatusCode, time.Since(reqStart), LLMResponse{}, apiErr)
		return LLMResponse{}, apiErr
	}

	var geminiResp struct {
		Candidates []struct {
			Content struct {
				Parts []struct {
					Text string `json:"text"`
				} `json:"parts"`
			} `json:"content"`
		} `json:"candidates"`
		UsageMetadata struct {
			PromptTokenCount     int `json:"promptTokenCount"`
			CandidatesTokenCount int `json:"candidatesTokenCount"`
			TotalTokenCount      int `json:"totalTokenCount"`
		} `json:"usageMetadata"`
	}

	if err := json.Unmarshal(bodyBytes, &geminiResp); err != nil {
		logLLMInteractionOut(ctx, p.Name(), modelName, resp.StatusCode, time.Since(reqStart), LLMResponse{}, err)
		return LLMResponse{}, core.AsErr(ErrBackendUnavailable, fmt.Sprintf("gemini unmarshal error: %v", err), nil)
	}

	var sb strings.Builder
	if len(geminiResp.Candidates) > 0 {
		for _, part := range geminiResp.Candidates[0].Content.Parts {
			sb.WriteString(part.Text)
		}
	}

	contentStr := sb.String()
	planSteps := ExtractPlanSteps(contentStr)

	llmResp := LLMResponse{
		Content:   contentStr,
		PlanSteps: planSteps,
		TokenUsage: TokenUsage{
			InputTokens:  geminiResp.UsageMetadata.PromptTokenCount,
			OutputTokens: geminiResp.UsageMetadata.CandidatesTokenCount,
			TotalTokens:  geminiResp.UsageMetadata.TotalTokenCount,
		},
	}
	logLLMInteractionOut(ctx, p.Name(), modelName, resp.StatusCode, time.Since(reqStart), llmResp, nil)
	return llmResp, nil
}

// 2. Claude Provider
type ClaudeProvider struct {
	apiKey string
	model  string
}

func (p *ClaudeProvider) Name() string { return "claude" }

func (p *ClaudeProvider) Generate(ctx context.Context, history []Message, tools []ServiceMetadata) (LLMResponse, error) {
	modelName := p.model
	if modelName == "" {
		modelName = "claude-3-5-sonnet-20241022"
	}

	url := "https://api.anthropic.com/v1/messages"

	toolContext := formatToolsContext(tools)
	var messages []map[string]string
	var systemPrompt string

	for i, msg := range history {
		if msg.Role == "system" {
			systemPrompt = msg.Content
			continue
		}
		role := msg.Role
		contentStr := msg.Content
		if role == "tool" {
			role = "user"
			contentStr = fmt.Sprintf("[Observation from tool execution]:\n%s", contentStr)
		}
		if i == len(history)-1 && toolContext != "" && role == "user" {
			contentStr += toolContext
		}
		messages = append(messages, map[string]string{
			"role":    role,
			"content": contentStr,
		})
	}

	reqBody := map[string]any{
		"model":       modelName,
		"max_tokens":  4096,
		"temperature": 0.1,
		"messages":    messages,
	}
	if systemPrompt != "" {
		reqBody["system"] = systemPrompt
	} else if toolContext != "" {
		reqBody["system"] = "You have access to tool registries. Use them when necessary via structured plan arrays."
	}

	jsonBytes, err := json.Marshal(reqBody)
	if err != nil {
		return LLMResponse{}, core.AsErr(ErrBackendUnavailable, fmt.Sprintf("claude marshal error: %v", err), nil)
	}

	httpReq, err := http.NewRequestWithContext(ctx, "POST", url, bytes.NewBuffer(jsonBytes))
	if err != nil {
		return LLMResponse{}, core.AsErr(ErrBackendUnavailable, fmt.Sprintf("claude request error: %v", err), nil)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("x-api-key", p.apiKey)
	httpReq.Header.Set("anthropic-version", "2023-06-01")

	logLLMInteractionIn(ctx, p.Name(), modelName, url, history, len(tools))

	reqStart := time.Now()
	client := &http.Client{Timeout: defaultLLMHTTPTimeout}
	resp, err := client.Do(httpReq)
	if err != nil {
		logLLMInteractionOut(ctx, p.Name(), modelName, 0, time.Since(reqStart), LLMResponse{}, err)
		return LLMResponse{}, core.AsErr(ErrBackendUnavailable, fmt.Sprintf("claude network error: %v", err), nil)
	}
	defer resp.Body.Close()

	bodyBytes, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		apiErr := core.AsErr(ErrBackendUnavailable, fmt.Sprintf("claude api error (status %d): %s", resp.StatusCode, string(bodyBytes)), nil)
		logLLMInteractionOut(ctx, p.Name(), modelName, resp.StatusCode, time.Since(reqStart), LLMResponse{}, apiErr)
		return LLMResponse{}, apiErr
	}

	var claudeResp struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		Usage struct {
			InputTokens  int `json:"input_tokens"`
			OutputTokens int `json:"output_tokens"`
		} `json:"usage"`
	}

	if err := json.Unmarshal(bodyBytes, &claudeResp); err != nil {
		logLLMInteractionOut(ctx, p.Name(), modelName, resp.StatusCode, time.Since(reqStart), LLMResponse{}, err)
		return LLMResponse{}, core.AsErr(ErrBackendUnavailable, fmt.Sprintf("claude unmarshal error: %v", err), nil)
	}

	var sb strings.Builder
	for _, block := range claudeResp.Content {
		if block.Type == "text" {
			sb.WriteString(block.Text)
		}
	}

	contentStr := sb.String()
	planSteps := ExtractPlanSteps(contentStr)

	llmResp := LLMResponse{
		Content:   contentStr,
		PlanSteps: planSteps,
		TokenUsage: TokenUsage{
			InputTokens:  claudeResp.Usage.InputTokens,
			OutputTokens: claudeResp.Usage.OutputTokens,
			TotalTokens:  claudeResp.Usage.InputTokens + claudeResp.Usage.OutputTokens,
		},
	}
	logLLMInteractionOut(ctx, p.Name(), modelName, resp.StatusCode, time.Since(reqStart), llmResp, nil)
	return llmResp, nil
}

// 3. ChatGPT Provider
type ChatGPTProvider struct {
	apiKey string
	model  string
}

func (p *ChatGPTProvider) Name() string { return "chatgpt" }

func (p *ChatGPTProvider) Generate(ctx context.Context, history []Message, tools []ServiceMetadata) (LLMResponse, error) {
	modelName := p.model
	if modelName == "" {
		modelName = "gpt-4o"
	}

	url := "https://api.openai.com/v1/chat/completions"

	toolContext := formatToolsContext(tools)
	var messages []map[string]string
	for i, msg := range history {
		role := msg.Role
		contentStr := msg.Content
		if role == "tool" {
			role = "user"
			contentStr = fmt.Sprintf("[Observation from tool execution]:\n%s", contentStr)
		}
		if i == len(history)-1 && toolContext != "" && role == "user" {
			contentStr += toolContext
		}
		messages = append(messages, map[string]string{
			"role":    role,
			"content": contentStr,
		})
	}

	reqBody := map[string]any{
		"model":       modelName,
		"temperature": 0.1,
		"messages":    messages,
	}

	jsonBytes, err := json.Marshal(reqBody)
	if err != nil {
		return LLMResponse{}, core.AsErr(ErrBackendUnavailable, fmt.Sprintf("openai marshal error: %v", err), nil)
	}

	httpReq, err := http.NewRequestWithContext(ctx, "POST", url, bytes.NewBuffer(jsonBytes))
	if err != nil {
		return LLMResponse{}, core.AsErr(ErrBackendUnavailable, fmt.Sprintf("openai request error: %v", err), nil)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Authorization", "Bearer "+p.apiKey)

	logLLMInteractionIn(ctx, p.Name(), modelName, url, history, len(tools))

	reqStart := time.Now()
	client := &http.Client{Timeout: defaultLLMHTTPTimeout}
	resp, err := client.Do(httpReq)
	if err != nil {
		logLLMInteractionOut(ctx, p.Name(), modelName, 0, time.Since(reqStart), LLMResponse{}, err)
		return LLMResponse{}, core.AsErr(ErrBackendUnavailable, fmt.Sprintf("openai network error: %v", err), nil)
	}
	defer resp.Body.Close()

	bodyBytes, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		apiErr := core.AsErr(ErrBackendUnavailable, fmt.Sprintf("openai api error (status %d): %s", resp.StatusCode, string(bodyBytes)), nil)
		logLLMInteractionOut(ctx, p.Name(), modelName, resp.StatusCode, time.Since(reqStart), LLMResponse{}, apiErr)
		return LLMResponse{}, apiErr
	}

	var openaiResp struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
		Usage struct {
			PromptTokens     int `json:"prompt_tokens"`
			CompletionTokens int `json:"completion_tokens"`
			TotalTokens      int `json:"total_tokens"`
		} `json:"usage"`
	}

	if err := json.Unmarshal(bodyBytes, &openaiResp); err != nil {
		logLLMInteractionOut(ctx, p.Name(), modelName, resp.StatusCode, time.Since(reqStart), LLMResponse{}, err)
		return LLMResponse{}, core.AsErr(ErrBackendUnavailable, fmt.Sprintf("openai unmarshal error: %v", err), nil)
	}

	content := ""
	if len(openaiResp.Choices) > 0 {
		content = openaiResp.Choices[0].Message.Content
	}

	planSteps := ExtractPlanSteps(content)

	llmResp := LLMResponse{
		Content:   content,
		PlanSteps: planSteps,
		TokenUsage: TokenUsage{
			InputTokens:  openaiResp.Usage.PromptTokens,
			OutputTokens: openaiResp.Usage.CompletionTokens,
			TotalTokens:  openaiResp.Usage.TotalTokens,
		},
	}
	logLLMInteractionOut(ctx, p.Name(), modelName, resp.StatusCode, time.Since(reqStart), llmResp, nil)
	return llmResp, nil
}

// 4. Ollama Provider
type OllamaProvider struct {
	baseURL string
	model   string
}

func (p *OllamaProvider) Name() string { return "ollama" }

func (p *OllamaProvider) Generate(ctx context.Context, history []Message, tools []ServiceMetadata) (LLMResponse, error) {
	modelName := p.model
	if modelName == "" {
		modelName = defaultOllamaModel
	}

	url := strings.TrimRight(p.baseURL, "/") + "/api/chat"

	toolContext := formatToolsContext(tools)
	var messages []map[string]string
	if toolContext != "" {
		messages = append(messages, map[string]string{
			"role":    "system",
			"content": "You are Jeeboombaa Query, an AI assistant orchestrating backend service tools.\n" + toolContext,
		})
	}

	for _, msg := range history {
		role := msg.Role
		contentStr := msg.Content
		if role == "tool" {
			role = "user"
			contentStr = fmt.Sprintf("[Observation from tool execution]:\n%s", contentStr)
		}
		messages = append(messages, map[string]string{
			"role":    role,
			"content": contentStr,
		})
	}

	reqBody := map[string]any{
		"model":    modelName,
		"messages": messages,
		"stream":   false,
		"options": map[string]any{
			"temperature": 0.1,
			"top_p":       0.9,
		},
	}
	if thinkEnv := os.Getenv("VAPP_OLLAMA_THINK"); thinkEnv != "" {
		if val, err := strconv.ParseBool(thinkEnv); err == nil {
			reqBody["think"] = val
		}
	}

	jsonBytes, err := json.Marshal(reqBody)
	if err != nil {
		return LLMResponse{}, core.AsErr(ErrBackendUnavailable, fmt.Sprintf("ollama marshal error: %v", err), nil)
	}

	httpReq, err := http.NewRequestWithContext(ctx, "POST", url, bytes.NewBuffer(jsonBytes))
	if err != nil {
		return LLMResponse{}, core.AsErr(ErrBackendUnavailable, fmt.Sprintf("ollama request error: %v", err), nil)
	}
	httpReq.Header.Set("Content-Type", "application/json")

	logLLMInteractionIn(ctx, p.Name(), modelName, url, history, len(tools))

	reqStart := time.Now()
	client := &http.Client{Timeout: 120 * time.Second}
	resp, err := client.Do(httpReq)
	if err != nil {
		logLLMInteractionOut(ctx, p.Name(), modelName, 0, time.Since(reqStart), LLMResponse{}, err)
		return LLMResponse{}, core.AsErr(ErrBackendUnavailable, fmt.Sprintf("ollama network error: %v", err), nil)
	}
	defer resp.Body.Close()

	bodyBytes, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		apiErr := core.AsErr(ErrBackendUnavailable, fmt.Sprintf("ollama api error (status %d): %s", resp.StatusCode, string(bodyBytes)), nil)
		logLLMInteractionOut(ctx, p.Name(), modelName, resp.StatusCode, time.Since(reqStart), LLMResponse{}, apiErr)
		return LLMResponse{}, apiErr
	}

	var ollamaResp struct {
		Message struct {
			Role     string `json:"role"`
			Content  string `json:"content"`
			Thinking string `json:"thinking,omitempty"`
		} `json:"message"`
		PromptEvalCount int `json:"prompt_eval_count"`
		EvalCount       int `json:"eval_count"`
	}

	if err := json.Unmarshal(bodyBytes, &ollamaResp); err != nil {
		logLLMInteractionOut(ctx, p.Name(), modelName, resp.StatusCode, time.Since(reqStart), LLMResponse{}, err)
		return LLMResponse{}, core.AsErr(ErrBackendUnavailable, fmt.Sprintf("ollama unmarshal error: %v", err), nil)
	}

	content := ollamaResp.Message.Content
	planSteps := ExtractPlanSteps(content)
	if len(planSteps) == 0 && ollamaResp.Message.Thinking != "" {
		if logger.IsDetailEnabledCtx(ctx, MODULE_NAME) {
			logger.Detail(MODULE_NAME, "agent.llm.thinking", ctx, p.Name(), len(ollamaResp.Message.Thinking))
		}
		planSteps = ExtractPlanSteps(ollamaResp.Message.Thinking)
	}
	if logger.IsDetailEnabledCtx(ctx, MODULE_NAME) {
		logger.Detail(MODULE_NAME, "agent.plan.parsed", ctx, len(planSteps), content)
	}

	totalTokens := ollamaResp.PromptEvalCount + ollamaResp.EvalCount

	llmResp := LLMResponse{
		Content:   content,
		Thinking:  ollamaResp.Message.Thinking,
		PlanSteps: planSteps,
		TokenUsage: TokenUsage{
			InputTokens:  ollamaResp.PromptEvalCount,
			OutputTokens: ollamaResp.EvalCount,
			TotalTokens:  totalTokens,
		},
	}
	logLLMInteractionOut(ctx, p.Name(), modelName, resp.StatusCode, time.Since(reqStart), llmResp, nil)
	return llmResp, nil
}

// --- Plan Steps & Response Sanitization Engine ---

var (
	reThoughtBlock = regexp.MustCompile(`(?is)<(thought|thinking|channel\|thought)>.*?</(thought|thinking|channel\|thought|channel)>`)
	reThoughtPipe  = regexp.MustCompile(`(?is)<\|thought\|>.*?</\|thought\|>`)
	reChannelTag   = regexp.MustCompile(`(?i)<channel\|[^>]*>|<channel\|`)
	reSpecialToken = regexp.MustCompile(`<0x[0-9A-Fa-f]{2}>`)
)

// ExtractPlanSteps reliably extracts valid backend PlanStep structures from LLM responses,
// even when mixed with code fences, inner monologue, channel markers, or multiple rethink steps.
func ExtractPlanSteps(content string) []PlanStep {
	trimmed := strings.TrimSpace(content)
	if trimmed == "" {
		return nil
	}

	// 1. Check markdown code fences (```json ... ``` or ``` ... ```)
	fences := extractCodeFences(trimmed)
	for i := len(fences) - 1; i >= 0; i-- {
		if steps := tryUnmarshalPlanSteps(fences[i]); len(steps) > 0 {
			return steps
		}
	}

	// 2. Find balanced JSON array candidates ([ ... ])
	arrayCandidates := findBalancedJsonArrays(trimmed)
	// Check from last to first (when models rethink or output channel calls, final intent is at the end)
	for i := len(arrayCandidates) - 1; i >= 0; i-- {
		if steps := tryUnmarshalPlanSteps(arrayCandidates[i]); len(steps) > 0 {
			return steps
		}
	}

	// 3. Fallback: single object candidate ({ ... })
	objCandidates := findBalancedJsonObjects(trimmed)
	for i := len(objCandidates) - 1; i >= 0; i-- {
		var singleStep PlanStep
		if err := json.Unmarshal([]byte(objCandidates[i]), &singleStep); err == nil {
			if strings.TrimSpace(singleStep.ToolName) != "" {
				return []PlanStep{singleStep}
			}
		}
	}

	return nil
}

func extractCodeFences(content string) []string {
	var fences []string
	lines := strings.Split(content, "\n")
	inFence := false
	var current []string

	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") {
			if inFence {
				fences = append(fences, strings.Join(current, "\n"))
				current = nil
				inFence = false
			} else {
				inFence = true
				current = nil
			}
		} else if inFence {
			current = append(current, line)
		}
	}
	return fences
}

func findBalancedJsonArrays(content string) []string {
	var candidates []string
	inString := false
	escape := false
	bracketDepth := 0
	startIdx := -1

	for i := 0; i < len(content); i++ {
		ch := content[i]
		if escape {
			escape = false
			continue
		}
		if ch == '\\' && inString {
			escape = true
			continue
		}
		if ch == '"' {
			inString = !inString
			continue
		}
		if inString {
			continue
		}

		switch ch {
		case '[':
			if bracketDepth == 0 {
				startIdx = i
			}
			bracketDepth++
		case ']':
			if bracketDepth > 0 {
				bracketDepth--
				if bracketDepth == 0 && startIdx != -1 {
					candidates = append(candidates, content[startIdx:i+1])
					startIdx = -1
				}
			}
		}
	}
	return candidates
}

func findBalancedJsonObjects(content string) []string {
	var candidates []string
	inString := false
	escape := false
	braceDepth := 0
	startIdx := -1

	for i := 0; i < len(content); i++ {
		ch := content[i]
		if escape {
			escape = false
			continue
		}
		if ch == '\\' && inString {
			escape = true
			continue
		}
		if ch == '"' {
			inString = !inString
			continue
		}
		if inString {
			continue
		}

		switch ch {
		case '{':
			if braceDepth == 0 {
				startIdx = i
			}
			braceDepth++
		case '}':
			if braceDepth > 0 {
				braceDepth--
				if braceDepth == 0 && startIdx != -1 {
					candidates = append(candidates, content[startIdx:i+1])
					startIdx = -1
				}
			}
		}
	}
	return candidates
}

func tryUnmarshalPlanSteps(raw string) []PlanStep {
	trimmed := strings.TrimSpace(raw)
	if !strings.HasPrefix(trimmed, "[") || !strings.HasSuffix(trimmed, "]") {
		return nil
	}
	var steps []PlanStep
	if err := json.Unmarshal([]byte(trimmed), &steps); err == nil && len(steps) > 0 {
		if strings.TrimSpace(steps[0].ToolName) != "" {
			return steps
		}
	}
	return nil
}

// CleanAgentReply strips thinking tags, channel markers, raw tool plan blocks,
// and internal model reasoning from natural language answers so the user only sees clean output.
func CleanAgentReply(content string) string {
	if strings.TrimSpace(content) == "" {
		return ""
	}

	cleaned := reThoughtBlock.ReplaceAllString(content, "")
	cleaned = reThoughtPipe.ReplaceAllString(cleaned, "")
	cleaned = reChannelTag.ReplaceAllString(cleaned, "")
	cleaned = reSpecialToken.ReplaceAllString(cleaned, "")

	// Remove markdown code fences containing JSON tool calls
	lines := strings.Split(cleaned, "\n")
	var nonToolLines []string
	inCodeFence := false
	var fenceBuffer []string

	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") {
			if inCodeFence {
				inCodeFence = false
				fenceContent := strings.Join(fenceBuffer, "\n")
				if len(ExtractPlanSteps(fenceContent)) == 0 {
					nonToolLines = append(nonToolLines, "```")
					nonToolLines = append(nonToolLines, fenceBuffer...)
					nonToolLines = append(nonToolLines, line)
				}
				fenceBuffer = nil
			} else {
				inCodeFence = true
				fenceBuffer = nil
			}
			continue
		}
		if inCodeFence {
			fenceBuffer = append(fenceBuffer, line)
		} else {
			nonToolLines = append(nonToolLines, line)
		}
	}
	cleaned = strings.Join(nonToolLines, "\n")

	// Strip any standalone balanced JSON arrays that match plan steps
	for _, cand := range findBalancedJsonArrays(cleaned) {
		if len(tryUnmarshalPlanSteps(cand)) > 0 {
			cleaned = strings.Replace(cleaned, cand, "", 1)
		}
	}

	cleaned = strings.TrimSpace(cleaned)

	// If the entire text consists of internal monologue or debugging thoughts, return empty
	if isInternalMonologue(cleaned) {
		return ""
	}

	return cleaned
}

// isInternalMonologue detects when an LLM is deliberating with itself rather than conversing with the user.
func isInternalMonologue(text string) bool {
	lower := strings.ToLower(strings.TrimSpace(text))
	if lower == "" {
		return false
	}

	internalPhrases := []string{
		"wait, the",
		"wait, looking at",
		"wait, i can",
		"actually, i will",
		"actually, i can",
		"actually, let's",
		"actually, looking at",
		"let's look at",
		"let's try `execute_",
		"let's try execute_",
		"the spec says",
		"looking at the `search_library`",
		"looking at search_library",
		"looking at `fetch_by_criteria`",
		"if i can't do an and in where",
		"plan:\n1.",
		"plan:\n-",
	}

	for _, phrase := range internalPhrases {
		if strings.HasPrefix(lower, phrase) || strings.Contains(lower, "\n"+phrase) {
			return true
		}
	}

	// If text discusses internal tool implementation mechanics without conversational addressing
	if strings.Contains(lower, "execute_") && (strings.Contains(lower, "search_spec") || strings.Contains(lower, "fetch_by_criteria")) {
		if !strings.Contains(lower, "you") && !strings.Contains(lower, "please") {
			return true
		}
	}

	return false
}

// ExtractThinkingTrace extracts thinking blocks (<thought>, <thinking>, <|thought|>, or monologue)
// from an LLM response string for database audit logging and forensic telemetry.
func ExtractThinkingTrace(raw string) string {
	if strings.TrimSpace(raw) == "" {
		return ""
	}

	var sb strings.Builder

	// 1. Extract from XML-like thought blocks
	matches := reThoughtBlock.FindAllString(raw, -1)
	for _, m := range matches {
		clean := m
		for _, tag := range []string{"<thought>", "<thinking>", "<channel|thought>", "</thought>", "</thinking>", "</channel>"} {
			clean = strings.ReplaceAll(clean, tag, "")
			clean = strings.ReplaceAll(clean, strings.ToUpper(tag), "")
		}
		if s := strings.TrimSpace(clean); s != "" {
			if sb.Len() > 0 {
				sb.WriteString("\n")
			}
			sb.WriteString(s)
		}
	}

	// 2. Extract from pipe thought tokens <|thought|>...</|thought|>
	pipeMatches := reThoughtPipe.FindAllString(raw, -1)
	for _, pm := range pipeMatches {
		clean := strings.TrimPrefix(pm, "<|thought|>")
		clean = strings.TrimSuffix(clean, "</|thought|>")
		if s := strings.TrimSpace(clean); s != "" {
			if sb.Len() > 0 {
				sb.WriteString("\n")
			}
			sb.WriteString(s)
		}
	}

	// 3. If no tags were found, but the model generated internal monologue/deliberation
	if sb.Len() == 0 && isInternalMonologue(raw) {
		sb.WriteString(strings.TrimSpace(raw))
	}

	return sb.String()
}
