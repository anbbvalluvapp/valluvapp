package vapp_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"valluvapp/core"
	"valluvapp/dmodels/finrbankmodel"
	"valluvapp/modules"
	modbatch "valluvapp/modules/batch"
	_ "valluvapp/modules/finrbank"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBatch_ParseFilenameAndLicense(t *testing.T) {
	mod, ent, ok := modbatch.ParseBatchFilename("finrbank-20261114151500.csv")
	assert.True(t, ok)
	assert.Equal(t, "finrbank", mod)
	assert.Empty(t, ent)

	mod, ent, ok = modbatch.ParseBatchFilename("finrbank-p-20261114151500.json")
	assert.True(t, ok)
	assert.Equal(t, "finrbank", mod)
	assert.Equal(t, "p", ent)

	_, _, ok = modbatch.ParseBatchFilename("badfilename.csv")
	assert.False(t, ok)

	cfg := core.TenantConfig{
		Mnemonic: "selvam",
		Modules:  []core.ModuleConfig{{Name: "finrbank"}},
	}
	assert.True(t, modbatch.IsTenantModuleLicensed(cfg, "finrbank"))
	assert.True(t, modbatch.IsTenantModuleLicensed(cfg, "core"))
	assert.False(t, modbatch.IsTenantModuleLicensed(cfg, "hcpayer"))
}

func TestBatch_StreamCSVAggregatesMultilineAndResumeSkip(t *testing.T) {
	csvContent := `#MODULE,finrbank
#HDR,p,Id,Mnemonic,PlanName,MinOpeningBalance,MinimumBalance,PreClosable,Cumulative,CreatedBy,CreatedAt,LastUpdatedBy,LastUpdatedAt,Version,TypeName,TypeVersion,TenantId,Active,DeactivatedOn
#HDR,r,Id,InterestRate,MarginRate,CreatedBy,Version,Active
#HDR,c,CIF,FirstName,LastName,Email
p,,"SAV01","Standard
Savings",1000.00,500.00,true,MONTHLY,spoof_user,2020-01-01T00:00:00Z,spoof_upd,2020-01-02T00:00:00Z,99,fake.Type,8,other_tenant,1,2020-01-03T00:00:00Z
r,0,4.50,0.25,spoof_child,7,true
r,12,4.75,0.50,spoof_child,7,1
p,42,SAV02,Premium Savings,5000.00,2500.00,false,QUARTERLY,spoof_user,2020-01-01T00:00:00Z,spoof_upd,2020-01-02T00:00:00Z,55,fake.Type,9,other_tenant,true,2020-01-03T00:00:00Z
r,,5.25,0.75,spoof_child,3,1
c,CIF1001,Alice,Smith,alice@example.com
`
	tmpDir := t.TempDir()
	csvPath := filepath.Join(tmpDir, "finrbank-20261114.csv")
	require.NoError(t, os.WriteFile(csvPath, []byte(csvContent), 0o644))

	targetMod, cerr := modules.GetModule("finrbank")
	require.Nil(t, cerr)

	var aggs []*modbatch.ParsedAggregate
	chunkCount := 0
	stats, cerr := modbatch.StreamCSVAggregates(context.Background(), csvPath, targetMod, "finrbank", "selvam", 2, map[int]bool{}, func(ch modbatch.BatchChunk) {
		chunkCount++
		aggs = append(aggs, ch.Aggregates...)
	})
	require.Nil(t, cerr)
	assert.Equal(t, 3, stats.TotalRecords)
	assert.Equal(t, 2, chunkCount) // 2 + 1 across chunks of size 2
	require.Len(t, aggs, 3)

	plan1, ok := aggs[0].RootPtr.Interface().(*finrbankmodel.AccountPlan)
	require.True(t, ok)
	assert.Equal(t, "SAV01", plan1.Mnemonic)
	assert.Equal(t, "Standard\nSavings", plan1.PlanName)
	assert.Equal(t, "selvam", plan1.CreatedBy)
	assert.Equal(t, finrbankmodel.PeriodMonthly, plan1.Cumulative)
	require.Len(t, plan1.Rates, 2)
	assert.Equal(t, 4.75, plan1.Rates[1].InterestRate)
	assert.False(t, aggs[0].OpDelete)
	assert.Empty(t, aggs[0].RowError)

	// New CSV record: Id is empty -> omitted; all system metadata stripped; business Mnemonic preserved.
	sp1 := aggs[0].SparsePayload
	require.NotNil(t, sp1)
	assert.Equal(t, "SAV01", sp1["Mnemonic"])
	_, hasID1 := sp1["Id"]
	assert.False(t, hasID1, "empty CSV Id must be omitted for inserts")
	for _, meta := range []string{"CreatedBy", "CreatedAt", "LastUpdatedBy", "LastUpdatedAt", "Version", "TypeName", "TypeVersion", "TenantId", "Active", "DeactivatedOn"} {
		_, exists := sp1[meta]
		assert.False(t, exists, "CSV SparsePayload must not include system field %s", meta)
	}
	rates1, ok := sp1["Rates"].([]map[string]any)
	require.True(t, ok)
	require.Len(t, rates1, 2)
	_, rate0HasID := rates1[0]["Id"]
	assert.False(t, rate0HasID, "zero child Id=0 must be omitted")
	assert.Equal(t, uint64(12), rates1[1]["Id"], "positive child Id must be preserved for update")
	_, rate1HasCreatedBy := rates1[1]["CreatedBy"]
	assert.False(t, rate1HasCreatedBy)

	// Existing CSV record: Id=42 is preserved for update while Version/TenantId/CreatedBy/Active are stripped.
	sp2 := aggs[1].SparsePayload
	require.NotNil(t, sp2)
	assert.Equal(t, uint64(42), sp2["Id"])
	assert.Equal(t, uint64(42), aggs[1].TargetID)
	assert.False(t, aggs[1].OpDelete)
	assert.Equal(t, "SAV02", sp2["Mnemonic"])
	_, hasVer2 := sp2["Version"]
	assert.False(t, hasVer2)

	// Simulate restart skipping chunk 0: only chunk 1 (CIF1001) should be emitted.
	var resumed []*modbatch.ParsedAggregate
	_, cerr = modbatch.StreamCSVAggregates(context.Background(), csvPath, targetMod, "finrbank", "selvam", 2, map[int]bool{0: true}, func(ch modbatch.BatchChunk) {
		resumed = append(resumed, ch.Aggregates...)
	})
	require.Nil(t, cerr)
	require.Len(t, resumed, 1)
	cust, ok := resumed[0].RootPtr.Interface().(*finrbankmodel.Customer)
	require.True(t, ok)
	assert.Equal(t, "CIF1001", cust.CIF)
}

func TestBatch_StreamJSONAggregates(t *testing.T) {
	jsonEnvelope := `{
  "module": "finrbank",
  "entity": "p",
  "records": [
    {
      "Id": 0,
      "Mnemonic": "JSAV01",
      "PlanName": "JSON Savings",
      "MinOpeningBalance": 1500,
      "MinimumBalance": 500,
      "PreClosable": true,
      "Cumulative": "MONTHLY",
      "CreatedBy": "attacker",
      "CreatedAt": "2020-01-01T00:00:00Z",
      "LastUpdatedBy": "attacker",
      "LastUpdatedAt": "2020-01-02T00:00:00Z",
      "Version": 42,
      "TypeName": "spoof.Model",
      "TypeVersion": 9,
      "TenantId": "evil_tenant",
      "Active": true,
      "DeactivatedOn": "2020-01-03T00:00:00Z",
      "Rates": [{"Id": 0, "InterestRate": 4.5, "MarginRate": 0.25, "CreatedBy": "attacker", "Active": 1}]
    },
    {
      "Id": 99,
      "Mnemonic": "JSAV02",
      "PlanName": "JSON Premium",
      "MinOpeningBalance": 3000,
      "MinimumBalance": 1000,
      "PreClosable": false,
      "Cumulative": "QUARTERLY",
      "Version": 7,
      "TenantId": "evil_tenant"
    }
  ]
}`
	tmpDir := t.TempDir()
	jsonPath := filepath.Join(tmpDir, "finrbank-20261114.json")
	require.NoError(t, os.WriteFile(jsonPath, []byte(jsonEnvelope), 0o644))

	targetMod, cerr := modules.GetModule("finrbank")
	require.Nil(t, cerr)

	var aggs []*modbatch.ParsedAggregate
	chunkCount := 0
	stats, cerr := modbatch.StreamJSONAggregates(context.Background(), jsonPath, targetMod, "finrbank", "", "selvam", false, 1, map[int]bool{}, func(ch modbatch.BatchChunk) {
		chunkCount++
		aggs = append(aggs, ch.Aggregates...)
	})
	require.Nil(t, cerr)
	assert.Equal(t, 2, stats.TotalRecords)
	assert.Equal(t, "p", stats.EntityMnem)
	assert.Equal(t, 2, chunkCount)
	require.Len(t, aggs, 2)

	p1, ok := aggs[0].RootPtr.Interface().(*finrbankmodel.AccountPlan)
	require.True(t, ok)
	assert.Equal(t, "JSAV01", p1.Mnemonic)
	assert.Equal(t, "selvam", p1.CreatedBy)
	require.Len(t, p1.Rates, 1)
	assert.Equal(t, 4.5, p1.Rates[0].InterestRate)
	assert.NotEmpty(t, aggs[0].RawJSON)
	assert.False(t, aggs[0].OpDelete)
	assert.Empty(t, aggs[0].RowError)

	// Record 0 has Id=0 -> omitted; system metadata stripped recursively; business Mnemonic kept.
	sp1 := aggs[0].SparsePayload
	require.NotNil(t, sp1)
	assert.Equal(t, "JSAV01", sp1["Mnemonic"])
	_, hasID1 := sp1["Id"]
	assert.False(t, hasID1, "JSON Id=0 must be omitted for inserts")
	for _, meta := range []string{"CreatedBy", "CreatedAt", "LastUpdatedBy", "LastUpdatedAt", "Version", "TypeName", "TypeVersion", "TenantId", "Active", "DeactivatedOn"} {
		_, exists := sp1[meta]
		assert.False(t, exists, "JSON SparsePayload must not include system field %s", meta)
	}
	rawRates, ok := sp1["Rates"].([]any)
	require.True(t, ok)
	require.Len(t, rawRates, 1)
	rate0, ok := rawRates[0].(map[string]any)
	require.True(t, ok)
	_, hasChildID := rate0["Id"]
	assert.False(t, hasChildID)
	_, hasChildActive := rate0["Active"]
	assert.False(t, hasChildActive)

	// Record 1 has Id=99 -> preserved for update; Version and TenantId stripped.
	sp2 := aggs[1].SparsePayload
	require.NotNil(t, sp2)
	_, hasID2 := sp2["Id"]
	assert.True(t, hasID2)
	assert.Equal(t, "99", fmt.Sprint(sp2["Id"]))
	assert.Equal(t, uint64(99), aggs[1].TargetID)
	_, hasVer2 := sp2["Version"]
	assert.False(t, hasVer2)
	_, hasTenant2 := sp2["TenantId"]
	assert.False(t, hasTenant2)
}

type stubBatchDomainModule struct {
	modules.BaseModule
	reqs []*modules.Request
}

func (s *stubBatchDomainModule) Execute(_ context.Context, req *modules.Request) *modules.Response {
	s.reqs = append(s.reqs, req)
	return modules.CreateResponse(http.StatusOK, nil)
}

func (s *stubBatchDomainModule) GetEntity(_ context.Context, _ string) *modules.Response {
	return modules.CreateResponse(http.StatusOK, nil)
}

func TestBatch_ActiveDeleteRoutingAndChunkDispatch(t *testing.T) {
	csvContent := `#MODULE,finrbank
#HDR,p,Id,Mnemonic,PlanName,Active
#HDR,r,Id,InterestRate,Active
p,42,,,0
p,,SAV03,ShouldNotInsert,0
p,43,SAV04,ActiveParent,1
r,12,4.50,0
p,44,SAV05,,0
p,45,,,0
r,13,4.50,1
`
	tmpDir := t.TempDir()
	csvPath := filepath.Join(tmpDir, "finrbank-20261114.csv")
	require.NoError(t, os.WriteFile(csvPath, []byte(csvContent), 0o644))

	targetMod, cerr := modules.GetModule("finrbank")
	require.Nil(t, cerr)

	var csvAggs []*modbatch.ParsedAggregate
	_, cerr = modbatch.StreamCSVAggregates(context.Background(), csvPath, targetMod, "finrbank", "selvam", 10, map[int]bool{}, func(ch modbatch.BatchChunk) {
		csvAggs = append(csvAggs, ch.Aggregates...)
	})
	require.Nil(t, cerr)
	require.Len(t, csvAggs, 5)

	// Row 0: Id=42, Active=0 only -> valid DELETE intent
	assert.True(t, csvAggs[0].OpDelete)
	assert.Equal(t, uint64(42), csvAggs[0].TargetID)
	assert.Empty(t, csvAggs[0].RowError)

	// Row 1: Id="", Active=0 -> invalid delete (cannot create inactive record)
	assert.True(t, csvAggs[1].OpDelete)
	assert.Equal(t, uint64(0), csvAggs[1].TargetID)
	assert.Contains(t, csvAggs[1].RowError, "positive Id")

	// Row 2: Active parent + nested child Active=0 -> rejected per-row
	assert.False(t, csvAggs[2].OpDelete)
	assert.Contains(t, csvAggs[2].RowError, "nested child row")

	// Row 3: Root Active=0 with extra field Mnemonic -> rejected per-row
	assert.True(t, csvAggs[3].OpDelete)
	assert.Contains(t, csvAggs[3].RowError, "only Id and Active")

	// Row 4: Root Active=0 with nested child -> rejected per-row
	assert.True(t, csvAggs[4].OpDelete)
	assert.Contains(t, csvAggs[4].RowError, "only Id and Active")

	// JSON variant with Active=false only, Active=0 without Id, and Active=0 with extra field
	jsonContent := `[
  {"Id": 77, "Active": false},
  {"Mnemonic": "BAD_DEL", "Active": 0},
  {"Id": 78, "PlanName": "MixedEdit", "Active": 0},
  {"Id": 88, "PlanName": "ValidUpsert"}
]`
	jsonPath := filepath.Join(tmpDir, "finrbank-p-20261114.json")
	require.NoError(t, os.WriteFile(jsonPath, []byte(jsonContent), 0o644))

	var jsonAggs []*modbatch.ParsedAggregate
	_, cerr = modbatch.StreamJSONAggregates(context.Background(), jsonPath, targetMod, "finrbank", "p", "selvam", false, 10, map[int]bool{}, func(ch modbatch.BatchChunk) {
		jsonAggs = append(jsonAggs, ch.Aggregates...)
	})
	require.Nil(t, cerr)
	require.Len(t, jsonAggs, 4)

	assert.True(t, jsonAggs[0].OpDelete)
	assert.Equal(t, uint64(77), jsonAggs[0].TargetID)
	assert.Empty(t, jsonAggs[0].RowError)

	assert.True(t, jsonAggs[1].OpDelete)
	assert.Equal(t, uint64(0), jsonAggs[1].TargetID)
	assert.Contains(t, jsonAggs[1].RowError, "positive Id")

	assert.True(t, jsonAggs[2].OpDelete)
	assert.Equal(t, uint64(78), jsonAggs[2].TargetID)
	assert.Contains(t, jsonAggs[2].RowError, "only Id and Active")

	assert.False(t, jsonAggs[3].OpDelete)
	assert.Equal(t, uint64(88), jsonAggs[3].TargetID)
	assert.Empty(t, jsonAggs[3].RowError)

	// Verify chunk dispatch issues DELETE with IncludeDeleted=true and skips RowError records.
	stub := &stubBatchDomainModule{}
	res := modbatch.ProcessChunk(context.Background(), stub, "finrbank", modbatch.BatchChunk{Index: 0, Aggregates: jsonAggs})
	assert.Equal(t, 2, res.Success)
	require.Len(t, res.Failed, 2)
	assert.Contains(t, res.Failed[0].Error, "positive Id")
	assert.Contains(t, res.Failed[1].Error, "only Id and Active")

	require.Len(t, stub.reqs, 2)
	assert.Equal(t, http.MethodDelete, stub.reqs[0].Method)
	assert.Equal(t, "/p/77", stub.reqs[0].Path)
	assert.True(t, stub.reqs[0].IncludeDeleted)

	assert.Equal(t, http.MethodPost, stub.reqs[1].Method)
	assert.Equal(t, "/p", stub.reqs[1].Path)
}

func TestBatch_RecordLevelErrorResilienceAndErrNDJSON(t *testing.T) {
	tmpDir := t.TempDir()
	targetMod, cerr := modules.GetModule("finrbank")
	require.Nil(t, cerr)

	// 1. CSV: bad numeric cell, unknown mnemonic after headers, negative Id, dot-path Active=0, and valid row.
	csvContent := `#MODULE,finrbank
#HDR,p,Id,Mnemonic,PlanName,MinOpeningBalance,Tenant.Active
p,,BADNUM,Bad Num Plan,not_a_number,
x,1,UnknownMnemonic
p,-5,NEGID,Negative ID Plan,1000,
p,10,DOTACT,Nested Active Plan,1000,0
p,,GOOD01,Valid Plan,1000,1
`
	csvPath := filepath.Join(tmpDir, "finrbank-20261114.csv")
	require.NoError(t, os.WriteFile(csvPath, []byte(csvContent), 0o644))

	var csvAggs []*modbatch.ParsedAggregate
	stats, cerr := modbatch.StreamCSVAggregates(context.Background(), csvPath, targetMod, "finrbank", "selvam", 10, map[int]bool{}, func(ch modbatch.BatchChunk) {
		csvAggs = append(csvAggs, ch.Aggregates...)
	})
	require.Nil(t, cerr, "record-level CSV errors must not abort the batch stream")
	assert.Equal(t, 5, stats.TotalRecords)
	require.Len(t, csvAggs, 5)
	assert.NotEmpty(t, csvAggs[0].RowError)
	assert.Contains(t, csvAggs[1].RowError, "unknown entity mnemonic")
	assert.Contains(t, csvAggs[2].RowError, "invalid Id")
	assert.Contains(t, csvAggs[3].RowError, "nested field")
	assert.Empty(t, csvAggs[4].RowError)
	assert.Equal(t, "GOOD01", csvAggs[4].SparsePayload["Mnemonic"])

	// 2. JSON: negative Id, type mismatch, and valid row in the same array.
	jsonContent := `[
  {"Id": -5, "Mnemonic": "JNEG", "MinOpeningBalance": 500},
  {"Mnemonic": "JBAD", "MinOpeningBalance": "bad_num"},
  {"Mnemonic": "JGOOD", "PlanName": "Valid JSON", "MinOpeningBalance": 750}
]`
	jsonPath := filepath.Join(tmpDir, "finrbank-p-20261114.json")
	require.NoError(t, os.WriteFile(jsonPath, []byte(jsonContent), 0o644))

	var jsonAggs []*modbatch.ParsedAggregate
	_, cerr = modbatch.StreamJSONAggregates(context.Background(), jsonPath, targetMod, "finrbank", "p", "selvam", false, 10, map[int]bool{}, func(ch modbatch.BatchChunk) {
		jsonAggs = append(jsonAggs, ch.Aggregates...)
	})
	require.Nil(t, cerr, "record-level JSON errors must not abort the batch stream")
	require.Len(t, jsonAggs, 3)
	assert.Contains(t, jsonAggs[0].RowError, "invalid Id")
	assert.NotEmpty(t, jsonAggs[1].RowError)
	assert.Empty(t, jsonAggs[2].RowError)

	// Verify chunk execution succeeds on valid row and isolates failures.
	stub := &stubBatchDomainModule{}
	res := modbatch.ProcessChunk(context.Background(), stub, "finrbank", modbatch.BatchChunk{Index: 0, Aggregates: jsonAggs})
	assert.Equal(t, 1, res.Success)
	require.Len(t, res.Failed, 2)
	require.Len(t, stub.reqs, 1)

	// 3. StreamingErrWriter writes "_error" to .err.ndjson, and re-ingesting strips "_error".
	errOutPath := filepath.Join(tmpDir, "finrbank-p-20261114.err.ndjson")
	ew := modbatch.NewStreamingErrWriter(errOutPath, true, "finrbank", "EXEC1", false)
	require.NoError(t, ew.WriteFailed(res.Failed))
	require.NoError(t, ew.Close())

	// Append recovery write on the same file does not split or truncate.
	ewRec := modbatch.NewStreamingErrWriter(errOutPath, true, "finrbank", "EXEC1", true)
	require.NoError(t, ewRec.WriteFailed([]*modbatch.FailedAggregate{{Agg: jsonAggs[2], Error: "simulated recovery err"}}))
	require.NoError(t, ewRec.Close())
	assert.Equal(t, errOutPath, ewRec.Path)

	rawErrBytes, err := os.ReadFile(errOutPath)
	require.NoError(t, err)
	errLines := strings.Split(strings.TrimSpace(string(rawErrBytes)), "\n")
	require.Len(t, errLines, 3)

	var firstErrObj map[string]any
	require.NoError(t, json.Unmarshal([]byte(errLines[0]), &firstErrObj))
	assert.Equal(t, jsonAggs[0].RowError, firstErrObj["_error"])

	// Re-ingest .err.ndjson: "_error" must be stripped cleanly by sanitizeJSONMapInPlace.
	var reingested []*modbatch.ParsedAggregate
	_, cerr = modbatch.StreamJSONAggregates(context.Background(), errOutPath, targetMod, "finrbank", "p", "selvam", true, 10, map[int]bool{}, func(ch modbatch.BatchChunk) {
		reingested = append(reingested, ch.Aggregates...)
	})
	require.Nil(t, cerr)
	require.Len(t, reingested, 3)
	for _, a := range reingested {
		_, hasErrKey := a.SparsePayload["_error"]
		assert.False(t, hasErrKey, "_error must be stripped on re-ingestion")
	}
	assert.Empty(t, reingested[2].RowError)
}
