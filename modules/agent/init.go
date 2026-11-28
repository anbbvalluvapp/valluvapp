package agent

import (
	"context"
	"embed"
	"reflect"
	"valluvapp/core"
	"valluvapp/dmodelcore"
	"valluvapp/dmodels/agentmodel"
	"valluvapp/logging"
	"valluvapp/modules"
)

const MODULE_NAME = "agent"

var (
	//go:embed resources/*
	embeddedResources embed.FS
	logger            *logging.Logger
	entitiesMap       map[string]string
)

var moduleInfo = modules.ModuleInfo{
	Name:    MODULE_NAME,
	Version: "1.0.0",
	Status:  "ACTIVE",
}

const description = `The AI Agent (agent) module manages conversations between users and AI agents (Jeeboombaa Query and Jeeboombaa Analytics), including prompt/response tracking and tool execution details.
It is backed by the agentmodel including the following entities:
- Conversation: A session of interaction between a user and an agent (Jeeboombaa Query / dataagent or Jeeboombaa Analytics / analyticagent).
- PromptAndResponse: Individual prompt/step/response exchanges within a conversation.
- ToolExecutionDetail: Structured input and output captured for each tool execution step.

Agent Service Paths:
- /agent/da, /agent/da/tools, /agent/da/execute, /agent/da/describe, /agent/da/schema
- /agent/aa, /agent/aa/tools, /agent/aa/execute, /agent/aa/reload
- /agent/session, /agent/title, /agent/conversations, /agent/audit`

func init() {
	core.RegisterErrors(errorDefinitions)
	logger = logging.NewLogger()
	logger.RegisterLoggerFS(MODULE_NAME, embeddedResources)
	entitiesMap = map[string]string{
		"c":   core.GetUnderlyingType(reflect.TypeFor[agentmodel.Conversation]()).Name(),
		"pr":  core.GetUnderlyingType(reflect.TypeFor[agentmodel.PromptAndResponse]()).Name(),
		"ted": core.GetUnderlyingType(reflect.TypeFor[agentmodel.ToolExecutionDetail]()).Name(),
	}
	module := &AgentModule{
		BaseModule: modules.BaseModule{
			Description: description,
			ModuleInfo:  moduleInfo,
			Schema:      dmodelcore.GetSchema(agentmodel.MODULE_NAME),
			EntitiesMap: entitiesMap,
			PathConfigs: []modules.PathConfig{
				{Path: "da", LongRunning: true, Description: "Jeeboombaa Query: Conversational OLTP ReAct data agent reasoning and orchestration loop"},
				{Path: "da/tools", LongRunning: false, Description: "Discover DataTools per module for Jeeboombaa Query"},
				{Path: "da/execute", LongRunning: false, Description: "Execute a DataTool by module and tool name"},
				{Path: "da/describe", LongRunning: false, Description: "Describe entity schema and PascalCase attributes"},
				{Path: "da/schema", LongRunning: false, Description: "Complete domain metadata and virtual projections"},
				{Path: "aa", LongRunning: true, Description: "Jeeboombaa Analytics: Conversational OLAP analytical SQL agent and visualization loop"},
				{Path: "aa/tools", LongRunning: false, Description: "List available OLAP AnalyticTools for Jeeboombaa Analytics"},
				{Path: "aa/execute", LongRunning: false, Description: "Execute an OLAP AnalyticTool with server entitlement enforcement"},
				{Path: "aa/reload", LongRunning: false, Description: "Reload dialect-specific OLAP .properties tool catalogs"},
				{Path: "session", LongRunning: false, Description: "Clear in-memory conversational state"},
				{Path: "title", LongRunning: false, Description: "Create or update conversation title"},
				{Path: "conversations", LongRunning: false, Description: "List, inspect, rename, or delete user conversations"},
				{Path: "audit", LongRunning: false, Description: "Record client-side conversation turns and tool execution details"},
			},
		},
		dataAgent:     NewDataAgent(),
		analyticAgent: NewAnalyticAgent(),
	}
	modules.RegisterModule(module)
	modules.RegisterSRTriageFunc(module.dataAgent.TriageServiceRequest)
	VerifyEmbeddedDialectParity(context.Background())
	logger.Info("modules", "module.registered", context.Background(), module.GetModuleInfo())
}
