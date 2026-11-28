package agent

import "valluvapp/core"

const (
	// Common agent errors
	ErrConvNotFound       = "ErrConvNotFound"
	ErrPromptNotFound     = "ErrPromptNotFound"
	ErrPathInvalid        = "ErrPathInvalid"
	ErrMethodNotSupported = "ErrMethodNotSupported"
	ErrTokenLimitExceeded = "ErrTokenLimitExceeded"
	ErrInvalidPrompt      = "ErrInvalidPrompt"
	ErrBackendUnavailable = "ErrBackendUnavailable"
	ErrAccessRestricted   = "ErrAccessRestricted"

	// Data agent specific errors
	ErrDataToolDiscoveryFail = "ErrDataToolDiscoveryFail"
	ErrDataPlanningFail      = "ErrDataPlanningFail"
	ErrDataExecutionFail     = "ErrDataExecutionFail"

	// Analytics (OLAP) agent specific errors
	ErrAnalyticsAccessDenied   = "olap.access_denied"
	ErrAnalyticsToolNotFound   = "olap.tool_not_found"
	ErrAnalyticsToolInvalid    = "olap.tool_invalid"
	ErrAnalyticsUnsafeSQL      = "olap.unsafe_sql"
	ErrAnalyticsQueryFailed    = "olap.query_failed"
	ErrAnalyticsLLMUnavailable = "olap.llm_unavailable"
)

var errorDefinitions = map[string]core.ErrorDef{
	ErrConvNotFound:            {HttpStatus: 404, DefaultMessage: "Conversation not found"},
	ErrPromptNotFound:          {HttpStatus: 404, DefaultMessage: "Prompt and response record not found"},
	ErrPathInvalid:             {HttpStatus: 400, DefaultMessage: "Path invalid: malformed agent path"},
	ErrMethodNotSupported:      {HttpStatus: 405, DefaultMessage: "Method not supported for this entity"},
	ErrTokenLimitExceeded:      {HttpStatus: 429, DefaultMessage: "AI token limit exceeded"},
	ErrInvalidPrompt:           {HttpStatus: 400, DefaultMessage: "Invalid prompt format"},
	ErrBackendUnavailable:      {HttpStatus: 503, DefaultMessage: "AI backend service unavailable"},
	ErrAccessRestricted:        {HttpStatus: 403, DefaultMessage: "Conversation access restricted"},
	ErrDataToolDiscoveryFail:   {HttpStatus: 500, DefaultMessage: "Failed to discover available tools"},
	ErrDataPlanningFail:        {HttpStatus: 500, DefaultMessage: "Reasoning planner failed to produce a plan"},
	ErrDataExecutionFail:       {HttpStatus: 500, DefaultMessage: "Agent tool execution failed"},
	ErrAnalyticsAccessDenied:   {HttpStatus: 403, DefaultMessage: "Access denied"},
	ErrAnalyticsToolNotFound:   {HttpStatus: 404, DefaultMessage: "Analytical tool not found"},
	ErrAnalyticsToolInvalid:    {HttpStatus: 400, DefaultMessage: "Invalid analytical tool configuration"},
	ErrAnalyticsUnsafeSQL:      {HttpStatus: 400, DefaultMessage: "Unsafe analytical SQL rejected"},
	ErrAnalyticsQueryFailed:    {HttpStatus: 500, DefaultMessage: "Analytical query execution failed"},
	ErrAnalyticsLLMUnavailable: {HttpStatus: 503, DefaultMessage: "Analytical LLM service unavailable"},
}
