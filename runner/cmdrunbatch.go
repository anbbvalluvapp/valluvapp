package runner

import (
	"flag"
	"os"
	"os/signal"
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
