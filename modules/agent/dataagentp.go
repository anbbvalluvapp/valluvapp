package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"time"
	"valluvapp/common"
	"valluvapp/core"
	"valluvapp/dmodels/agentmodel"
	"valluvapp/dmodels/coremodel"
	"valluvapp/modules"
	modbase "valluvapp/modules/base"
)

const srTriageTimeout = 15 * time.Second

func (m *AgentModule) handleDataChat(ctx context.Context, req *modules.Request) *modules.Response {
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

	resp, toolDetails, err := m.dataAgent.Chat(ctx, chatReq)
	if err != nil {
		return modules.CreateResponse(http.StatusInternalServerError, err)
	}

	stepsPayload := coremodel.JSON{
		"bullets":       resp.Metrics.Bullets,
		"input_tokens":  resp.Metrics.InputTokens,
		"output_tokens": resp.Metrics.OutputTokens,
		"total_tokens":  resp.Metrics.TotalTokens,
		"duration_ms":   resp.Metrics.DurationMs,
		"provider":      resp.Metrics.Provider,
	}
	if saveErr := m.saveConversationTurn(ctx, resp.ConversationID, resp.Title, chatReq.Prompt, resp.Reply, stepsPayload, resp.Metrics.RawReply, agentmodel.AgentKindOLTP, toolDetails); saveErr != nil {
		logger.Error(MODULE_NAME, "agent.chat.persistence_failed", ctx, resp.ConversationID, saveErr)
		return modules.CreateResponse(http.StatusInternalServerError, fmt.Errorf("Conversation persistence failed: %w", saveErr))
	}

	respBody, err := json.Marshal(resp)
	if err != nil {
		return modules.CreateResponse(http.StatusInternalServerError, err)
	}
	return modules.CreateResponse(http.StatusOK, respBody)
}

func (m *AgentModule) handleDataTools(ctx context.Context, req *modules.Request) *modules.Response {
	var moduleFilter string
	if req.Params != nil {
		if mods, ok := req.Params["module"]; ok && len(mods) > 0 {
			moduleFilter = mods[0]
		}
	}
	tools, err := m.dataAgent.ListTools(ctx, moduleFilter)
	if err != nil {
		return modules.CreateResponse(http.StatusInternalServerError, err)
	}
	payload := map[string]any{
		"agent_name": m.dataAgent.Name,
		"tools":      tools,
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return modules.CreateResponse(http.StatusInternalServerError, err)
	}
	hash := common.HashWithSHA256(computeUserETagSalt(ctx) + string(raw))
	resp := modules.CreateResponse(http.StatusOK, payload)
	resp.Headers = map[string]string{
		"ETag":          `"` + hash + `"`,
		"Cache-Control": "private, no-cache",
	}
	return resp
}

func (m *AgentModule) handleDataExecute(ctx context.Context, req *modules.Request) *modules.Response {
	if req.Method != http.MethodPost {
		return modules.CreateResponse(http.StatusMethodNotAllowed, nil)
	}
	var execReq struct {
		Module   string         `json:"module"`
		ToolName string         `json:"tool_name"`
		Args     map[string]any `json:"args"`
	}
	if err := json.Unmarshal(req.Body, &execReq); err != nil {
		return modules.CreateResponse(http.StatusBadRequest, core.AsErr(ErrPathInvalid, err.Error()))
	}
	moduleName := strings.TrimSpace(execReq.Module)
	toolName := strings.TrimSpace(execReq.ToolName)
	if moduleName == "" && strings.HasPrefix(strings.ToLower(toolName), "execute_") {
		rest := strings.TrimPrefix(strings.ToLower(toolName), "execute_")
		if idx := strings.Index(rest, "_"); idx > 0 {
			moduleName = rest[:idx]
		}
	}
	if moduleName == "" || toolName == "" {
		return modules.CreateResponse(http.StatusBadRequest, core.AsErr(ErrPathInvalid, "module and tool_name are required"))
	}

	sr, ted, _, err := m.dataAgent.ExecuteTool(ctx, moduleName, toolName, execReq.Args)
	if err != nil {
		return modules.CreateResponse(http.StatusInternalServerError, err)
	}
	return modules.CreateResponse(http.StatusOK, map[string]any{
		"result":                sr,
		"tool_execution_detail": ted,
	})
}

func (m *AgentModule) handleDataDescribe(ctx context.Context, req *modules.Request) *modules.Response {
	var moduleName, entityName string
	var entities []string
	if req.Params != nil {
		if mods, ok := req.Params["module"]; ok && len(mods) > 0 {
			moduleName = mods[0]
		}
		if ents, ok := req.Params["entity"]; ok && len(ents) > 0 {
			entityName = ents[0]
		}
	}
	if len(req.Body) > 0 {
		var p struct {
			Module   string   `json:"module"`
			Entity   string   `json:"entity"`
			Entities []string `json:"entities"`
		}
		_ = json.Unmarshal(req.Body, &p)
		if p.Module != "" {
			moduleName = p.Module
		}
		if p.Entity != "" {
			entityName = p.Entity
		}
		if len(p.Entities) > 0 {
			entities = p.Entities
		}
	}
	if moduleName == "" || (entityName == "" && len(entities) == 0) {
		return modules.CreateResponse(http.StatusBadRequest, core.AsErr(ErrPathInvalid, "module and entity parameters are required"))
	}

	args := map[string]any{}
	if entityName != "" {
		args["entity"] = entityName
	}
	if len(entities) > 0 {
		args["entities"] = entities
	}
	desc, err := m.dataAgent.DescribeEntity(ctx, moduleName, args)
	if err != nil {
		return modules.CreateResponse(http.StatusInternalServerError, err)
	}
	return modules.CreateResponse(http.StatusOK, desc)
}

func (m *AgentModule) handleDataSchema(ctx context.Context, _ *modules.Request) *modules.Response {
	result := m.dataAgent.BuildSchema(ctx)
	raw, err := json.Marshal(result)
	if err != nil {
		return modules.CreateResponse(http.StatusInternalServerError, err)
	}
	hash := common.HashWithSHA256(computeUserETagSalt(ctx) + string(raw))
	resp := modules.CreateResponse(http.StatusOK, result)
	resp.Headers = map[string]string{
		"ETag":          `"` + hash + `"`,
		"Cache-Control": "private, no-cache",
	}
	return resp
}

func computeUserETagSalt(ctx context.Context) string {
	userID, _ := core.GetUserId(ctx)
	permHash := ""
	if ep, active := modules.EffectivePermissionsForSchema(ctx); active && ep != nil {
		permHash = ep.PermHash
	}
	return fmt.Sprintf("u=%s|p=%s|", userID, permHash)
}

func (a *DataAgent) processQueryFlow(ctx context.Context, conversationID, query string, moduleFilter ...string) (
	_ string,
	metrics AgentMetrics,
	allResults []StepResult,
	allToolDetails []agentmodel.ToolExecutionDetail,
	resolvedConvID string,
	retErr error,
) {
	startTime := time.Now().UTC()
	metrics = AgentMetrics{StopReason: "error"}

	state := a.getOrCreateState(ctx, conversationID, query)
	resolvedConvID = state.ConversationID
	ctx = modbase.WithUsageCorrelationID(ctx, resolvedConvID)

	promptSequence := state.nextPromptSequence()
	isFirstTurn := len(state.historySnapshot()) == 0
	if isFirstTurn {
		if scope, ok := core.GetSelfCareScope(ctx); ok {
			locale := core.GetLocale(ctx)
			if strings.TrimSpace(locale) == "" {
				locale = "en_US"
			}
			brand := ""
			if cfg, cok := core.GetTenantConfig(ctx); cok {
				brand = strings.TrimSpace(cfg.BrandName)
				if brand == "" {
					brand = strings.TrimSpace(cfg.Name)
				}
			}
			srHint := "Support ticket creation from chat is disabled."
			if scope.Config.IsChatSRCreateAllowed() {
				srHint = "To open a support request for the customer, call execute_core_create with entity='servicerequest' (Title, Description, Priority) or execute_core_create with entity='servicerequestnote' to reply."
			}
			state.addMessage(Message{
				Role: "system",
				Content: fmt.Sprintf(
					"You are a warm, concise Customer Self-Care Assistant for %s assisting %s (%s #%d). Respond in locale %s. "+
						"You only have access to this customer's own records and support requests (the tools automatically enforce scope). "+
						"NEVER claim records are 'staged in the workspace'; directly summarize the actual returned records in clear, friendly plain language (no SQL/internal table jargon). "+
						"Use execute_%s_fetch_by_criteria or execute_%s_search_library to inspect their records, and execute_core_fetch_by_criteria on entity='servicerequest' for support tickets. %s",
					brand, scope.RootLabel, scope.RootEntity, scope.RootID, locale,
					strings.ToLower(scope.RootModule), strings.ToLower(scope.RootModule), srHint,
				),
			})
		}
	}
	state.addMessage(Message{Role: "user", Content: query})

	llmCfg := a.resolveLLMConfig(ctx)
	tools, err := a.ListTools(ctx, moduleFilter...)
	if err != nil {
		return "", metrics, nil, nil, resolvedConvID, core.AsErr(ErrDataToolDiscoveryFail, fmt.Sprintf("discovery failed: %v", err), nil)
	}

	maxLoops := a.resolveMaxLoops(ctx, 6)
	provider, err := LLMFactory(llmCfg)
	if err != nil {
		return "", metrics, nil, nil, resolvedConvID, core.AsErr(ErrBackendUnavailable, fmt.Sprintf("failed to initialize LLM provider: %v", err), nil)
	}
	metrics.Provider = provider.Name()

	tenant, _ := core.GetTenantMnemonic(ctx)
	user, _ := core.GetUserId(ctx)
	if logger.IsDetailEnabledCtx(ctx, MODULE_NAME) {
		logger.Detail(MODULE_NAME, "agent.flow.start", ctx, resolvedConvID, user, tenant, provider.Name(), len(tools), maxLoops)
		logger.Detail(MODULE_NAME, "agent.flow.prompt", ctx, query)
	}

	executedSignatures := make(map[string]bool)

	for metrics.LoopsExecuted < maxLoops {
		metrics.LoopsExecuted++
		if logger.IsDetailEnabledCtx(ctx, MODULE_NAME) {
			logger.Detail(MODULE_NAME, "agent.flow.loop", ctx, metrics.LoopsExecuted, maxLoops)
		}

		planStart := time.Now().UTC()
		planResp, err := provider.Generate(ctx, state.historySnapshot(), tools)
		if err == nil && planResp.Thinking == "" {
			planResp.Thinking = ExtractThinkingTrace(planResp.Content)
		}
		occurredTill := time.Now().UTC()
		planDurationMs := occurredTill.Sub(planStart).Milliseconds()

		phase := "plan"
		if err != nil {
			phase = "error"
		} else if len(planResp.PlanSteps) == 0 {
			phase = "synthesis"
		}
		correlationKey := fmt.Sprintf("%s:%d:%d", resolvedConvID, promptSequence, metrics.LoopsExecuted)
		recordLLMCallUsage(ctx, "CHAT", "DataAgent.Chat", correlationKey, llmCfg, provider.Name(), llmCfg.Model, planStart, occurredTill, planResp.TokenUsage, metrics.LoopsExecuted, phase, err)
		if err != nil {
			if logger.IsDetailEnabledCtx(ctx, MODULE_NAME) {
				logger.Detail(MODULE_NAME, "agent.flow.error", ctx, metrics.LoopsExecuted, err)
			}
			return "", metrics, nil, nil, resolvedConvID, core.AsErr(ErrDataPlanningFail, fmt.Sprintf("flow planning failed on loop %d: %v", metrics.LoopsExecuted, err), nil)
		}

		steps := planResp.PlanSteps
		rawReply := planResp.Content
		usage := planResp.TokenUsage

		metrics.InputTokens += usage.InputTokens
		metrics.OutputTokens += usage.OutputTokens
		metrics.TotalTokens += usage.TotalTokens
		if rawReply != "" {
			if metrics.RawReply != "" {
				metrics.RawReply += "\n"
			}
			metrics.RawReply += fmt.Sprintf("=== [Loop %d] ===\n%s", metrics.LoopsExecuted, rawReply)
		}
		if planResp.Thinking != "" {
			if metrics.Thinking != "" {
				metrics.Thinking += "\n---\n"
			}
			metrics.Thinking += fmt.Sprintf("[Step %d]: %s", metrics.LoopsExecuted, planResp.Thinking)
		}

		cleanReply := CleanAgentReply(rawReply)
		if isFirstTurn && metrics.Title == "" {
			metrics.Title = DefaultConversationTitle(query)
		}

		// Step 1 tool gatekeeper
		if isFirstTurn && metrics.LoopsExecuted == 1 && len(steps) == 0 {
			metrics.StepMetrics = append(metrics.StepMetrics, StepMetric{
				LoopIndex:    1,
				Phase:        "gatekeeper",
				DurationMs:   planDurationMs,
				InputTokens:  usage.InputTokens,
				OutputTokens: usage.OutputTokens,
				TotalTokens:  usage.TotalTokens,
				Thinking:     planResp.Thinking,
			})
			metrics.Duration = time.Since(startTime)
			metrics.DurationMs = metrics.Duration.Milliseconds()

			replyText := strings.TrimSpace(cleanReply)
			if replyText == "" {
				replyText = "The language model returned an empty response. Please try again or rephrase your query."
				metrics.StopReason = "empty_response"
			} else if strings.Contains(replyText, "execute_") || strings.Contains(replyText, "search_spec") {
				replyText = "Your request lacks specific criteria to query the database. Please specify the target entity (e.g. subscriber, claim, policy, account) and search filter (e.g. MemberNumber=SN123 or LastName=Smith)."
				metrics.StopReason = "lack_of_clarity"
			} else {
				metrics.StopReason = "clarification"
			}

			state.addMessage(Message{Role: "assistant", Content: replyText})
			metrics.Bullets = append(metrics.Bullets, StepBullet{Text: "Responding", DurationMs: planDurationMs, TotalTokens: usage.TotalTokens})
			a.emitStep(ctx, "Responding", planDurationMs, usage.TotalTokens)
			return replyText, metrics, allResults, allToolDetails, resolvedConvID, nil
		}

		// Convergence check (Loops 2+)
		if len(steps) == 0 {
			metrics.StepMetrics = append(metrics.StepMetrics, StepMetric{
				LoopIndex:    metrics.LoopsExecuted,
				Phase:        "synthesis",
				DurationMs:   planDurationMs,
				InputTokens:  usage.InputTokens,
				OutputTokens: usage.OutputTokens,
				TotalTokens:  usage.TotalTokens,
				Thinking:     planResp.Thinking,
			})
			metrics.StopReason = "final_answer"
			metrics.Duration = time.Since(startTime)
			metrics.DurationMs = metrics.Duration.Milliseconds()

			finalText := strings.TrimSpace(cleanReply)
			if finalText == "" {
				finalText = "The language model returned an empty response."
				metrics.StopReason = "empty_response"
			}
			state.addMessage(Message{Role: "assistant", Content: finalText})
			metrics.Bullets = append(metrics.Bullets, StepBullet{Text: "Responding", DurationMs: planDurationMs, TotalTokens: usage.TotalTokens})
			a.emitStep(ctx, "Responding", planDurationMs, usage.TotalTokens)
			return finalText, metrics, allResults, allToolDetails, resolvedConvID, nil
		}

		if metrics.TotalTokens >= a.Config.MaxTokens {
			metrics.StopReason = "max_tokens_reached"
			metrics.Duration = time.Since(startTime)
			metrics.DurationMs = metrics.Duration.Milliseconds()
			return "Execution stopped because the maximum token limit was reached.", metrics, allResults, allToolDetails, resolvedConvID, nil
		}

		metrics.Bullets = append(metrics.Bullets, StepBullet{Text: "Thinking", DurationMs: planDurationMs, TotalTokens: usage.TotalTokens})
		a.emitStep(ctx, "Thinking", planDurationMs, usage.TotalTokens)

		var toolCallRecords []string
		var freshSteps []PlanStep
		for _, st := range steps {
			argsJSON, _ := json.Marshal(st.Args)
			record := fmt.Sprintf("%s.%s(%s)", st.ServiceName, st.ToolName, string(argsJSON))
			metrics.ToolCalls = append(metrics.ToolCalls, record)
			toolCallRecords = append(toolCallRecords, record)
			if !executedSignatures[record] {
				executedSignatures[record] = true
				freshSteps = append(freshSteps, st)
			}
			if logger.IsDetailEnabledCtx(ctx, MODULE_NAME) {
				logger.Detail(MODULE_NAME, "agent.flow.step", ctx, metrics.LoopsExecuted, record)
			}
		}

		// Record the assistant's planned tool calls so subsequent loops have alternating user/assistant turns.
		if stepsJSON, mErr := json.Marshal(steps); mErr == nil {
			state.addMessage(Message{Role: "assistant", Content: string(stepsJSON)})
		}

		if len(freshSteps) == 0 {
			if finalText, ok := a.synthesizeWithoutTools(ctx, provider, state, &metrics, startTime, resolvedConvID, promptSequence, llmCfg, "All requested tool calls were already executed above. Do not call any more tools; formulate your final natural-language answer based on the observations already provided."); ok {
				return finalText, metrics, allResults, allToolDetails, resolvedConvID, nil
			}
			break
		}

		metrics.StepMetrics = append(metrics.StepMetrics, StepMetric{
			LoopIndex:    metrics.LoopsExecuted,
			Phase:        "plan",
			DurationMs:   planDurationMs,
			InputTokens:  usage.InputTokens,
			OutputTokens: usage.OutputTokens,
			TotalTokens:  usage.TotalTokens,
			ToolCalls:    toolCallRecords,
			Thinking:     planResp.Thinking,
		})

		execStart := time.Now()
		observation, stepResults, stepDetails, err := a.executePlanSteps(ctx, freshSteps)
		execDurationMs := time.Since(execStart).Milliseconds()
		if err != nil {
			if logger.IsDetailEnabledCtx(ctx, MODULE_NAME) {
				logger.Detail(MODULE_NAME, "agent.flow.error", ctx, metrics.LoopsExecuted, err)
			}
			return "", metrics, nil, nil, resolvedConvID, core.AsErr(ErrDataExecutionFail, fmt.Sprintf("tool execution failed on loop %d: %v", metrics.LoopsExecuted, err), nil)
		}
		allResults = append(allResults, stepResults...)
		allToolDetails = append(allToolDetails, stepDetails...)
		hasQuery := false
		hasMatch := false
		hasSchema := false
		hasMutation := false
		for _, sr := range stepResults {
			if sr.Bullet != "" {
				metrics.Bullets = append(metrics.Bullets, StepBullet{Text: sr.Bullet, DurationMs: sr.DurationMs})
			}
			switch sr.Kind {
			case "query":
				hasQuery = true
				if sr.IsResult {
					hasMatch = true
				}
			case "schema":
				hasSchema = true
			default:
				hasMutation = true
			}
		}

		metrics.StepMetrics = append(metrics.StepMetrics, StepMetric{
			LoopIndex:  metrics.LoopsExecuted,
			Phase:      "execute",
			DurationMs: execDurationMs,
			ToolCalls:  toolCallRecords,
		})

		if logger.IsDetailEnabledCtx(ctx, MODULE_NAME) {
			logger.Detail(MODULE_NAME, "agent.flow.observation", ctx, metrics.LoopsExecuted, observation)
		}
		trailingHint := "This is the result of the operation. Evaluate this result to determine next steps or formulate a final answer."
		if hasQuery && !hasMatch && !hasSchema && !hasMutation && !strings.Contains(observation, "Error:") {
			trailingHint = "The query executed cleanly and returned 0 matching records. This is a complete, valid result. Do NOT retry or switch to another entity. Formulate your final natural-language answer now informing the user that no matching records were found."
		} else if hasSchema && !hasQuery && !hasMutation {
			trailingHint = "Schema inspection is complete. Do NOT call describe_entity again unless a specific required entity was missing. Immediately execute the data query ('search_library' or 'fetch_by_criteria') on the next step using the returned PascalCase attributes and relations."
		}
		state.addMessage(Message{
			Role:    "tool",
			Content: fmt.Sprintf("%s%s", observation, trailingHint),
		})
	}

	if len(allResults) > 0 {
		if finalText, ok := a.synthesizeWithoutTools(ctx, provider, state, &metrics, startTime, resolvedConvID, promptSequence, llmCfg, "Maximum reasoning steps reached. Do not call any more tools; formulate your final natural-language answer based on the observations already provided."); ok {
			return finalText, metrics, allResults, allToolDetails, resolvedConvID, nil
		}
	}

	metrics.StopReason = "max_loops_reached"
	metrics.Duration = time.Since(startTime)
	metrics.DurationMs = metrics.Duration.Milliseconds()
	return "Reached maximum allowed reasoning loops without a final resolution.", metrics, allResults, allToolDetails, resolvedConvID, nil
}

func (a *DataAgent) synthesizeWithoutTools(
	ctx context.Context,
	provider LLMProvider,
	state *ConversationState,
	metrics *AgentMetrics,
	startTime time.Time,
	resolvedConvID string,
	promptSequence uint64,
	llmCfg LLMConfig,
	instruction string,
) (string, bool) {
	synthStart := time.Now().UTC()
	synthResp, synthErr := provider.Generate(ctx, append(state.historySnapshot(), Message{
		Role:    "tool",
		Content: instruction,
	}), nil)
	occurredTill := time.Now().UTC()
	synthDurationMs := occurredTill.Sub(synthStart).Milliseconds()

	correlationKey := fmt.Sprintf("%s:%d:%d", resolvedConvID, promptSequence, metrics.LoopsExecuted+1)
	phase := "synthesis"
	if synthErr != nil {
		phase = "error"
	}
	recordLLMCallUsage(ctx, "CHAT", "DataAgent.Chat", correlationKey, llmCfg, provider.Name(), llmCfg.Model, synthStart, occurredTill, synthResp.TokenUsage, metrics.LoopsExecuted+1, phase, synthErr)
	if synthErr != nil {
		return "", false
	}

	metrics.InputTokens += synthResp.TokenUsage.InputTokens
	metrics.OutputTokens += synthResp.TokenUsage.OutputTokens
	metrics.TotalTokens += synthResp.TokenUsage.TotalTokens

	finalText := strings.TrimSpace(CleanAgentReply(synthResp.Content))
	if finalText == "" {
		return "", false
	}

	metrics.StepMetrics = append(metrics.StepMetrics, StepMetric{
		LoopIndex:    metrics.LoopsExecuted + 1,
		Phase:        "synthesis",
		DurationMs:   synthDurationMs,
		InputTokens:  synthResp.TokenUsage.InputTokens,
		OutputTokens: synthResp.TokenUsage.OutputTokens,
		TotalTokens:  synthResp.TokenUsage.TotalTokens,
		Thinking:     synthResp.Thinking,
	})
	metrics.StopReason = "final_answer"
	metrics.Duration = time.Since(startTime)
	metrics.DurationMs = metrics.Duration.Milliseconds()
	state.addMessage(Message{Role: "assistant", Content: finalText})
	metrics.Bullets = append(metrics.Bullets, StepBullet{Text: "Responding", DurationMs: synthDurationMs, TotalTokens: synthResp.TokenUsage.TotalTokens})
	a.emitStep(ctx, "Responding", synthDurationMs, synthResp.TokenUsage.TotalTokens)
	return finalText, true
}

func (a *DataAgent) executePlanSteps(ctx context.Context, steps []PlanStep) (string, []StepResult, []agentmodel.ToolExecutionDetail, error) {
	var observations strings.Builder
	var results []StepResult
	var details []agentmodel.ToolExecutionDetail

	tools, err := a.ListTools(ctx)
	if err != nil {
		return "", nil, nil, core.AsErr(ErrDataExecutionFail, fmt.Sprintf("rediscovery failed: %v", err), nil)
	}

	for i, step := range steps {
		var targetTool DataTool
		found := false
		for _, s := range tools {
			if s.Name == step.ServiceName {
				for _, t := range s.Tools {
					if t.Name == step.ToolName {
						targetTool = t
						found = true
						break
					}
				}
			}
		}
		if !found {
			return "", nil, nil, core.AsErr(ErrDataExecutionFail, fmt.Sprintf("tool %s.%s not found", step.ServiceName, step.ToolName), nil)
		}

		if logger.IsDetailEnabledCtx(ctx, MODULE_NAME) {
			argsBytes, _ := json.Marshal(step.Args)
			logger.Detail(MODULE_NAME, "agent.tool.executing", ctx, step.ServiceName, step.ToolName, string(argsBytes))
		}

		sr, ted, res, execErr := a.Executor.Execute(ctx, step.ServiceName, targetTool, step.Args)
		if execErr != nil {
			if logger.IsDetailEnabledCtx(ctx, MODULE_NAME) {
				logger.Detail(MODULE_NAME, "agent.query.error", ctx, i+1, execErr)
			}
			observations.WriteString(fmt.Sprintf("Step %d (%s.%s) Error: %v\nHint: If this is ErrTooManyMatches, use execute_%s_search_library with search_spec to join across 2+ tables.\n", i+1, step.ServiceName, step.ToolName, execErr, step.ServiceName))
			results = append(results, sr)
			details = append(details, ted)
			a.emitStep(ctx, sr.Bullet, sr.DurationMs, 0)
			continue
		}

		totalCount := countStepRecords(sr.Data)
		isZeroMatch := totalCount == 0

		observations.WriteString(formatToolObservation(ctx, i+1, step, sr.Kind, isZeroMatch, totalCount, res))

		if logger.IsDetailEnabledCtx(ctx, MODULE_NAME) {
			logger.Detail(MODULE_NAME, "agent.tool.result", ctx, step.ServiceName, step.ToolName, totalCount, len(res))
		}

		results = append(results, sr)
		details = append(details, ted)
		a.emitStep(ctx, sr.Bullet, sr.DurationMs, 0)
	}

	return observations.String(), results, details, nil
}

func buildDataStepResult(step PlanStep, data any, bullet string, durationMs int64) StepResult {
	entity := ""
	if ent, ok := step.Args["entity"].(string); ok && strings.TrimSpace(ent) != "" {
		entity = strings.TrimSpace(ent)
	} else if et, ok := data.(core.EntityType); ok {
		entity = et.GetTypeName()
	} else if data != nil {
		val := reflect.ValueOf(data)
		if val.Kind() == reflect.Slice && val.Len() > 0 {
			if et, ok := val.Index(0).Interface().(core.EntityType); ok {
				entity = et.GetTypeName()
			}
		}
	}

	totalCount := countStepRecords(data)
	isZeroMatch := totalCount == 0

	kind := "query"
	tName := strings.ToLower(step.ToolName)
	if strings.Contains(tName, "describe") {
		kind = "schema"
	} else if strings.Contains(tName, "create") || strings.Contains(tName, "update") || strings.Contains(tName, "delete") {
		kind = "mutation"
	}

	return StepResult{
		ServiceName: step.ServiceName,
		ToolName:    step.ToolName,
		Args:        step.Args,
		Entity:      entity,
		Data:        data,
		Kind:        kind,
		IsResult:    kind == "query" && !isZeroMatch && data != nil,
		Bullet:      bullet,
		DurationMs:  durationMs,
	}
}

func countStepRecords(data any) int {
	if data == nil {
		return 0
	}
	if pr, ok := data.(*modules.PagedResult); ok {
		totalCount := int(pr.TotalRecords)
		if totalCount == 0 && pr.Records != nil {
			rv := reflect.ValueOf(pr.Records)
			if rv.Kind() == reflect.Slice {
				totalCount = rv.Len()
			}
		}
		return totalCount
	}
	rv := reflect.ValueOf(data)
	if rv.Kind() == reflect.Slice {
		return rv.Len()
	}
	return 1
}

func formatStepBullet(st PlanStep) string {
	tool := strings.ToLower(st.ToolName)
	entity, _ := st.Args["entity"].(string)
	if entity == "" {
		if spec, ok := st.Args["search_spec"].(map[string]any); ok {
			if root, ok := spec["root"].(map[string]any); ok {
				entity, _ = root["type"].(string)
			}
		}
	}
	entity = core.ToPascalCase(strings.TrimSpace(entity))
	if entity == "" && strings.Contains(tool, "describe") {
		var ents []string
		appendEnt := func(raw string) {
			if pc := core.ToPascalCase(strings.TrimSpace(raw)); pc != "" {
				ents = append(ents, pc)
			}
		}
		if rawList, ok := st.Args["entities"].([]any); ok {
			for _, item := range rawList {
				if s, ok := item.(string); ok {
					appendEnt(s)
				}
			}
		} else if strList, ok := st.Args["entities"].([]string); ok {
			for _, s := range strList {
				appendEnt(s)
			}
		}
		if len(ents) > 3 {
			entity = strings.Join(ents[:3], ", ") + ".."
		} else if len(ents) > 0 {
			entity = strings.Join(ents, ", ")
		}
	}
	if entity == "" {
		entity = "Record"
	}
	id, _ := st.Args["id"].(string)
	criteria, _ := st.Args["criteria"].(string)

	var b string
	switch {
	case strings.Contains(tool, "describe"):
		b = fmt.Sprintf("Inspecting %s schema", entity)
	case strings.Contains(tool, "fetch_by_id") && id != "":
		b = fmt.Sprintf("Fetching %s #%s", entity, id)
	case strings.Contains(tool, "fetch_by_criteria"):
		if criteria != "" {
			b = fmt.Sprintf("Querying %s (%s)", entity, criteria)
		} else {
			b = fmt.Sprintf("Querying %s", entity)
		}
	case strings.Contains(tool, "search"):
		b = fmt.Sprintf("Searching %s library", entity)
	case strings.Contains(tool, "create"):
		b = fmt.Sprintf("Creating %s", entity)
	case strings.Contains(tool, "update"):
		b = fmt.Sprintf("Updating %s #%s", entity, id)
	case strings.Contains(tool, "delete"):
		b = fmt.Sprintf("Deleting %s #%s", entity, id)
	default:
		b = fmt.Sprintf("Executing %s", st.ToolName)
	}
	b = strings.TrimSpace(b)
	if r := []rune(b); len(r) >= 50 {
		b = string(r[:47]) + ".."
	}
	return b
}

func formatToolObservation(ctx context.Context, stepIndex int, step PlanStep, kind string, isZeroMatch bool, totalCount int, resBytes []byte) string {
	switch kind {
	case "schema":
		return fmt.Sprintf("Step %d (%s.%s) Result: %s\n", stepIndex, step.ServiceName, step.ToolName, string(resBytes))

	case "mutation":
		action := "Executed"
		tName := strings.ToLower(step.ToolName)
		if strings.Contains(tName, "create") {
			action = "Created"
		} else if strings.Contains(tName, "update") {
			action = "Updated"
		} else if strings.Contains(tName, "delete") {
			action = "Deleted"
		}
		target := ""
		if ent, ok := step.Args["entity"].(string); ok && ent != "" {
			target = fmt.Sprintf(" '%s'", ent)
		}
		return fmt.Sprintf("Step %d (%s.%s) Result: Success (200 OK). %s record%s successfully in %s.\n", stepIndex, step.ServiceName, step.ToolName, action, target, step.ServiceName)

	default:
		if isZeroMatch {
			targetDesc := ""
			if ent, ok := step.Args["entity"].(string); ok && ent != "" {
				targetDesc = fmt.Sprintf(" on '%s'", ent)
			} else if spec, ok := step.Args["search_spec"].(map[string]any); ok {
				if root, ok := spec["root"].(map[string]any); ok {
					if rt, ok := root["type"].(string); ok && rt != "" {
						targetDesc = fmt.Sprintf(" on '%s'", rt)
					}
				}
			}
			if crit, ok := step.Args["criteria"].(string); ok && crit != "" {
				targetDesc += fmt.Sprintf(" for criteria '%s'", crit)
			}
			return fmt.Sprintf("Step %d (%s.%s) Result: 0 matching records found%s. This is a valid, complete empty result.\n", stepIndex, step.ServiceName, step.ToolName, targetDesc)
		}

		entityName := ""
		if ent, ok := step.Args["entity"].(string); ok && ent != "" {
			entityName = fmt.Sprintf(" for '%s'", ent)
		}
		criteriaStr := ""
		if crit, ok := step.Args["criteria"].(string); ok && crit != "" {
			criteriaStr = fmt.Sprintf(" (criteria: %s)", crit)
		}
		if totalCount == 1 {
			return fmt.Sprintf("Step %d (%s.%s) Result: Success (200 OK). 1 record matched%s%s:\n%s\n", stepIndex, step.ServiceName, step.ToolName, entityName, criteriaStr, string(resBytes))
		}
		if core.IsSelfCareContext(ctx) {
			snippet := truncateUTF8Bytes(string(resBytes), 12000)
			return fmt.Sprintf("Step %d (%s.%s) Result: Success (200 OK). Matched %d record(s)%s%s:\n%s\n", stepIndex, step.ServiceName, step.ToolName, totalCount, entityName, criteriaStr, snippet)
		}
		return fmt.Sprintf("Step %d (%s.%s) Result: Success (200 OK). Matched %d record(s)%s%s. All matching records are staged in the workspace.\n", stepIndex, step.ServiceName, step.ToolName, totalCount, entityName, criteriaStr)
	}
}
