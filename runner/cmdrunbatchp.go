package runner

import (
	"encoding/json"
	"fmt"
	"strings"
	"valluvapp/core"
	"valluvapp/dmodels/batchmodel"
)

func init() {
	cmd := &RunBatchCommand{
		name:        "runbatch",
		description: "Process incoming hierarchical CSV/JSON batch files for a tenant",
	}
	cmd.InitFlags()
	RegisterCommand(cmd.Name(), cmd)
}

func (c *RunBatchCommand) finishWithError(runs []*batchmodel.BatchRun, cerr core.Err, interrupted bool) core.Err {
	summary := classifyBatchOutcome(c.mnemonic, runs, cerr, interrupted)
	c.emitSummary(summary)
	if summary.ExitCode == BatchExitCompleted {
		return nil
	}
	return WithExitCode(summary.ExitCode, cerr)
}

func (c *RunBatchCommand) emitSummary(summary BatchSummaryOutput) {
	if c.jsonOutput {
		enc, err := json.MarshalIndent(summary, "", "  ")
		if err == nil {
			fmt.Println(string(enc))
			return
		}
	}
	for _, r := range summary.Runs {
		fmt.Printf("BatchRun %s [%s] module=%s file=%s lines=%d records=%d ok=%d fail=%d\n",
			r.ExecutionId, r.Status, r.TargetModule, r.FileName, r.TotalLines, r.TotalRecords, r.SuccessCount, r.FailCount)
	}
	if summary.Error != "" {
		fmt.Printf("BatchSummary status=%s exit_code=%d tenant=%s files=%d completed=%d partial=%d failed=%d interrupted=%d lines=%d records=%d ok=%d fail=%d error=%q\n",
			summary.Status, summary.ExitCode, summary.Tenant, summary.Files, summary.Completed, summary.Partial, summary.Failed, summary.Interrupted,
			summary.TotalLines, summary.TotalRecords, summary.SuccessCount, summary.FailCount, summary.Error)
		return
	}
	fmt.Printf("BatchSummary status=%s exit_code=%d tenant=%s files=%d completed=%d partial=%d failed=%d interrupted=%d lines=%d records=%d ok=%d fail=%d\n",
		summary.Status, summary.ExitCode, summary.Tenant, summary.Files, summary.Completed, summary.Partial, summary.Failed, summary.Interrupted,
		summary.TotalLines, summary.TotalRecords, summary.SuccessCount, summary.FailCount)
}

func classifyBatchOutcome(tenant string, runs []*batchmodel.BatchRun, cerr core.Err, canceled bool) BatchSummaryOutput {
	out := BatchSummaryOutput{
		Tenant: tenant,
		Files:  len(runs),
		Runs:   runs,
	}
	if cerr != nil {
		out.Error = cerr.Error()
	}

	for _, r := range runs {
		if r == nil {
			continue
		}
		out.TotalLines += r.TotalLines
		out.TotalRecords += r.TotalRecords
		out.SuccessCount += r.SuccessCount
		out.FailCount += r.FailCount

		switch strings.ToUpper(strings.TrimSpace(r.Status)) {
		case BatchStatusCompleted:
			out.Completed++
		case BatchStatusPartial:
			out.Partial++
		case BatchStatusFailed:
			out.Failed++
		case BatchStatusInterrupted, "RUNNING":
			out.Interrupted++
		}
	}

	switch {
	case canceled || out.Interrupted > 0:
		out.Status = BatchStatusInterrupted
		out.ExitCode = BatchExitInterrupted
	case cerr != nil && (out.Completed > 0 || out.Partial > 0):
		out.Status = BatchStatusPartial
		out.ExitCode = BatchExitPartial
	case cerr != nil:
		out.Status = BatchStatusFailed
		out.ExitCode = BatchExitFailed
	case out.Files == 0:
		out.Status = BatchStatusNoop
		out.ExitCode = BatchExitCompleted
	case out.Partial > 0 || (out.Completed > 0 && out.Failed > 0):
		out.Status = BatchStatusPartial
		out.ExitCode = BatchExitPartial
	case out.Failed > 0:
		out.Status = BatchStatusFailed
		out.ExitCode = BatchExitFailed
	default:
		out.Status = BatchStatusCompleted
		out.ExitCode = BatchExitCompleted
	}
	return out
}
