package runner

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"valluvapp/core"
	"valluvapp/dmodels/batchmodel"
	"valluvapp/modules"
	modbase "valluvapp/modules/base"
	modbatch "valluvapp/modules/batch"
	"valluvapp/shared"
)

const (
	BatchStatusCompleted   = "COMPLETED"
	BatchStatusNoop        = "NOOP"
	BatchStatusFailed      = "FAILED"
	BatchStatusPartial     = "PARTIAL"
	BatchStatusInterrupted = "INTERRUPTED"

	BatchExitCompleted   = 0
	BatchExitFailed      = 1
	BatchExitPartial     = 2
	BatchExitInterrupted = 3
)

// BatchSummaryOutput captures the deterministic scheduler-facing summary for runbatch.
type BatchSummaryOutput struct {
	Status       string                 `json:"status"`
	ExitCode     int                    `json:"exit_code"`
	Tenant       string                 `json:"tenant"`
	Files        int                    `json:"files"`
	Completed    int                    `json:"completed"`
	Partial      int                    `json:"partial"`
	Failed       int                    `json:"failed"`
	Interrupted  int                    `json:"interrupted"`
	TotalLines   uint64                 `json:"total_lines"`
	TotalRecords uint64                 `json:"total_records"`
	SuccessCount uint64                 `json:"success_count"`
	FailCount    uint64                 `json:"fail_count"`
	Error        string                 `json:"error,omitempty"`
	Runs         []*batchmodel.BatchRun `json:"runs,omitempty"`
}

type RunBatchCommand struct {
	mnemonic      string
	module        string
	entity        string
	dir           string
	workers       int
	chunkSize     int
	force         bool
	jsonOutput    bool
	fs            *flag.FlagSet
	requiredFlags []string
	name          string
	description   string
}

func init() {
	cmd := &RunBatchCommand{
		name:        "runbatch",
		description: "Process incoming hierarchical CSV/JSON batch files for a tenant",
	}
	cmd.InitFlags()
	RegisterCommand(cmd.Name(), cmd)
}

func (c *RunBatchCommand) Name() string {
	return c.name
}

func (c *RunBatchCommand) Description() string {
	return c.description
}

func (c *RunBatchCommand) GetRequiredFlags() []string {
	return c.requiredFlags
}

func (c *RunBatchCommand) GetFlags() *flag.FlagSet {
	return c.fs
}

func (c *RunBatchCommand) AreRequiredFlagsPresent() (bool, []string) {
	return anyMissingArguments(c)
}

func (c *RunBatchCommand) VerifyArgs(ctx core.SystemContext, args []string) core.Err {
	return VerifyArguments(ctx, c, args)
}

func (c *RunBatchCommand) InitFlags() *flag.FlagSet {
	c.fs = flag.NewFlagSet(c.Name(), flag.ExitOnError)
	c.fs.StringVar(&c.mnemonic, "mnemonic", "", "Target tenant mnemonic (required)")
	c.fs.StringVar(&c.module, "module", "", "Optional module filter (files are routed by <module>-<timestamp>.ext)")
	c.fs.StringVar(&c.entity, "entity", "", "Optional root entity mnemonic for bare JSON array files")
	c.fs.StringVar(&c.dir, "dir", "", "Override tenant root directory (defaults to VAPP_TENANT_DIR)")
	c.fs.IntVar(&c.workers, "workers", 4, "Number of parallel worker goroutines")
	c.fs.IntVar(&c.chunkSize, "chunkSize", 50, "Number of root aggregates per worker chunk")
	c.fs.BoolVar(&c.force, "force", false, "Reprocess files even if FileHash was already completed")
	c.fs.BoolVar(&c.jsonOutput, "json", false, "Emit structured JSON status summary to stdout for scheduler integration")
	c.requiredFlags = []string{"mnemonic"}
	c.fs.Usage = createUsageFunc(c.fs)
	return c.fs
}

func (c *RunBatchCommand) Run(ctx core.SystemContext, systemConfig core.TenantConfig, args []string) core.Err {
	if cerr := c.VerifyArgs(ctx, args); cerr != nil {
		return c.finishWithError(nil, cerr, false)
	}

	defer func() {
		modbase.FlushUsage(3 * time.Second)
		shared.ShutdownTenantHooks()
	}()

	tenantCtx, cerr := modules.InitializeContextForTenant(ctx, c.mnemonic, time.Now())
	if cerr != nil {
		return c.finishWithError(nil, cerr, false)
	}

	runCtx, stop := signal.NotifyContext(tenantCtx, os.Interrupt, syscall.SIGTERM)
	defer stop()

	runs, cerr := modbatch.ProcessTenantBatchDir(runCtx, modbatch.BatchRequest{
		TargetModule: c.module,
		TargetEntity: c.entity,
		BatchDir:     c.dir,
		Workers:      c.workers,
		ChunkSize:    c.chunkSize,
		Force:        c.force,
	})
	return c.finishWithError(runs, cerr, runCtx.Err() != nil)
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
