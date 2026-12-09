package vapp_test

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"valluvapp/dmodelcore"
	"valluvapp/dmodels/agentmodel"
	"valluvapp/dmodels/batchmodel"
	"valluvapp/dmodels/coremodel"
	"valluvapp/dmodels/hcpayermodel"
	"valluvapp/modules/agent"
	"valluvapp/persistence"
)

func TestPlatformOLAP_TableOptInEligibility(t *testing.T) {
	ctx := context.Background()
	dmodelcore.EnsureModelSchemasRegistered()
	engine := persistence.NewRepositoryEngine(persistence.NewPostgresDialect())

	coreSchema, found, cerr := dmodelcore.GetDataModel(coremodel.MODULE_NAME)
	require.NoError(t, cerr)
	require.True(t, found)
	require.True(t, persistence.SchemaHasOLAPTables(coreSchema))

	coreSnap, cerr := engine.BuildOLAPSchemaSnapshot(ctx, coreSchema, persistence.NewPostgresDialect())
	require.NoError(t, cerr)
	require.Contains(t, coreSnap, "service_request")
	require.Contains(t, coreSnap, "usage_ledger")
	assert.Len(t, coreSnap, 2, "only service_request and usage_ledger should opt into core_o_")
	for _, unexpected := range []string{"product", "rate", "user", "user_role", "user_group_user", "tenant"} {
		assert.NotContains(t, coreSnap, unexpected)
	}

	agentSchema, found, cerr := dmodelcore.GetDataModel(agentmodel.MODULE_NAME)
	require.NoError(t, cerr)
	require.True(t, found)
	require.True(t, persistence.SchemaHasOLAPTables(agentSchema))

	agentSnap, cerr := engine.BuildOLAPSchemaSnapshot(ctx, agentSchema, persistence.NewPostgresDialect())
	require.NoError(t, cerr)
	require.Contains(t, agentSnap, "conversation")
	require.Contains(t, agentSnap, "tool_execution_detail")
	assert.NotContains(t, agentSnap, "prompt_and_response", "prompt_and_response must remain strictly excluded from OLAP")
	assert.Len(t, agentSnap, 2)

	batchSchema, found, cerr := dmodelcore.GetDataModel(batchmodel.MODULE_NAME)
	require.NoError(t, cerr)
	require.True(t, found)
	assert.False(t, persistence.SchemaHasOLAPTables(batchSchema))

	batchDDL, cerr := engine.GenerateOLAPDDL(ctx, batchSchema, false)
	require.NoError(t, cerr)
	assert.Nil(t, batchDDL)

	batchSnap, cerr := engine.BuildOLAPSchemaSnapshot(ctx, batchSchema, persistence.NewPostgresDialect())
	require.NoError(t, cerr)
	assert.Nil(t, batchSnap)

	payerSchema, found, cerr := dmodelcore.GetDataModel(hcpayermodel.MODULE_NAME)
	require.NoError(t, cerr)
	require.True(t, found)
	assert.True(t, persistence.SchemaHasOLAPTables(payerSchema))
	payerSnap, cerr := engine.BuildOLAPSchemaSnapshot(ctx, payerSchema, persistence.NewPostgresDialect())
	require.NoError(t, cerr)
	assert.Contains(t, payerSnap, "claim")
}

func TestPlatformOLAP_AppendOnlyAndExcludeCols(t *testing.T) {
	ctx := context.Background()
	dmodelcore.EnsureModelSchemasRegistered()

	coreSchema, found, cerr := dmodelcore.GetDataModel(coremodel.MODULE_NAME)
	require.NoError(t, cerr)
	require.True(t, found)

	agentSchema, found, cerr := dmodelcore.GetDataModel(agentmodel.MODULE_NAME)
	require.NoError(t, cerr)
	require.True(t, found)

	dialects := []persistence.Dialect{
		persistence.NewPostgresDialect(),
		persistence.NewMySQLDialect(),
		persistence.NewMariaDBDialect(),
	}

	for _, d := range dialects {
		t.Run(d.Name(), func(t *testing.T) {
			engine := persistence.NewRepositoryEngine(d)

			// 1. Append-only triggers (only INSERT, no UPDATE/DELETE triggers)
			coreDDL, cerr := engine.GenerateOLAPDDL(ctx, coreSchema, false)
			require.NoError(t, cerr)
			require.NotNil(t, coreDDL)

			coreSrc := strings.Join(coreDDL.SourceCreateStatements, "\n")
			if d.Name() == "postgres" {
				assert.Contains(t, coreSrc, `AFTER INSERT ON "core"."usage_ledger"`)
				assert.NotContains(t, coreSrc, `AFTER INSERT OR UPDATE ON "core"."usage_ledger"`)
				assert.NotContains(t, coreSrc, `BEFORE DELETE ON "core"."usage_ledger"`)
				assert.Contains(t, coreSrc, `AFTER INSERT OR UPDATE ON "core"."service_request"`)
				assert.Contains(t, coreSrc, `BEFORE DELETE ON "core"."service_request"`)
			} else {
				assert.Contains(t, coreSrc, "AFTER INSERT ON `core`.`usage_ledger`")
				assert.NotContains(t, coreSrc, "AFTER UPDATE ON `core`.`usage_ledger`")
				assert.NotContains(t, coreSrc, "BEFORE DELETE ON `core`.`usage_ledger`")
				assert.Contains(t, coreSrc, "AFTER UPDATE ON `core`.`service_request`")
				assert.Contains(t, coreSrc, "BEFORE DELETE ON `core`.`service_request`")
			}

			agentDDL, cerr := engine.GenerateOLAPDDL(ctx, agentSchema, false)
			require.NoError(t, cerr)
			require.NotNil(t, agentDDL)

			agentSrc := strings.Join(agentDDL.SourceCreateStatements, "\n")
			if d.Name() == "postgres" {
				assert.Contains(t, agentSrc, `AFTER INSERT ON "agent"."tool_execution_detail"`)
				assert.NotContains(t, agentSrc, `AFTER INSERT OR UPDATE ON "agent"."tool_execution_detail"`)
				assert.NotContains(t, agentSrc, `BEFORE DELETE ON "agent"."tool_execution_detail"`)
				assert.Contains(t, agentSrc, `AFTER INSERT OR UPDATE ON "agent"."conversation"`)
			} else {
				assert.Contains(t, agentSrc, "AFTER INSERT ON `agent`.`tool_execution_detail`")
				assert.NotContains(t, agentSrc, "AFTER UPDATE ON `agent`.`tool_execution_detail`")
				assert.NotContains(t, agentSrc, "BEFORE DELETE ON `agent`.`tool_execution_detail`")
				assert.Contains(t, agentSrc, "AFTER UPDATE ON `agent`.`conversation`")
			}

			// 2. Column verification via GetOLAPTableColumnNames
			srCols, ok := persistence.GetOLAPTableColumnNames(d, coreSchema, "ServiceRequest")
			require.True(t, ok)
			for _, expected := range []string{
				"assigned_group_code", "assigned_group_name", "assigned_user_user_id",
				"category_code", "category_name", "sub_category_code",
				"olap_prev_status", "olap_status_changed", "olap_dwell_seconds",
				"olap_event_hour", "olap_day_of_week",
			} {
				assert.True(t, srCols[expected], "service_request missing expected column %s", expected)
			}
			for _, unwanted := range []string{"assigned_user_preferences", "parent_description"} {
				assert.False(t, srCols[unwanted], "service_request should not inline %s", unwanted)
			}

			ulCols, ok := persistence.GetOLAPTableColumnNames(d, coreSchema, "UsageLedger")
			require.True(t, ok)
			assert.True(t, ulCols["olap_event_hour"])
			assert.True(t, ulCols["olap_day_of_week"])

			tedCols, ok := persistence.GetOLAPTableColumnNames(d, agentSchema, "ToolExecutionDetail")
			require.True(t, ok)
			assert.False(t, tedCols["input"], "input must be excluded from tool_execution_detail OLAP")
			assert.False(t, tedCols["output"], "output must be excluded from tool_execution_detail OLAP")
			for _, expected := range []string{
				"module_name", "tool_name", "success", "duration_ms",
				"conversation_id", "conversation_title", "conversation_agent_kind",
				"olap_event_hour", "olap_day_of_week",
			} {
				assert.True(t, tedCols[expected], "tool_execution_detail missing expected column %s", expected)
			}
		})
	}
}

func TestPlatformOLAP_CatalogValidationAndParity(t *testing.T) {
	dmodelcore.EnsureModelSchemasRegistered()
	reg := agent.NewToolRegistry()

	pgTools, _, pgErr := reg.GetTools("", "postgres", []string{"core", "agent"})
	require.NoError(t, pgErr)
	myTools, _, myErr := reg.GetTools("", "mysql", []string{"core", "agent"})
	require.NoError(t, myErr)

	expectedTools := []string{
		"agent_conversations_cube",
		"agent_tool_usage_intent",
		"agent_user_velocity_trends",
		"api_and_llm_performance_summary",
		"service_requests_analysis",
		"sr_aging_backlog",
		"sr_resolution_metrics",
		"sr_status_dwell_time",
		"usage_peak_vs_offpeak",
		"usage_tokens_and_cost_cube",
	}

	require.Len(t, pgTools, len(expectedTools))
	require.Len(t, myTools, len(expectedTools))

	for i, name := range expectedTools {
		assert.Equal(t, name, pgTools[i].Name)
		assert.Equal(t, name, myTools[i].Name)
		assert.Equal(t, pgTools[i].Kind, myTools[i].Kind)
		assert.Equal(t, pgTools[i].UIRepresentation, myTools[i].UIRepresentation)
		assert.ElementsMatch(t, pgTools[i].UserParams, myTools[i].UserParams)
	}
}
