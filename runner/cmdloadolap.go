package runner

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"
	"time"

	"valluvapp/core"
	"valluvapp/dmodelcore"
	"valluvapp/persistence"
)

// LoadOLAPCommand runs the standalone "L" (Load) worker completely decoupled from startsvcs.
// It drains E+T rows from olap.<schema>_<table> on VAPP_OLTP_* and applies SCD2/MDM state updates
// to <schema>_o_.<table> on VAPP_OLAP_* (or the shared DB when VAPP_OLAP_* is unset).
type LoadOLAPCommand struct {
	once          bool
	interval      time.Duration
	batchSize     int
	batchDelay    time.Duration
	modulesFilter string

	fs            *flag.FlagSet
	requiredFlags []string
	name          string
	description   string
}

func (c *LoadOLAPCommand) InitFlags() *flag.FlagSet {
	c.fs = flag.NewFlagSet(c.Name(), flag.ExitOnError)

	defaultInterval := 5 * time.Second
	if raw := strings.TrimSpace(core.GetEnv("VAPP_OLAP_SYNC_INTERVAL", "")); raw != "" {
		if d, err := time.ParseDuration(raw); err == nil && d > 0 {
			defaultInterval = d
		}
	}

	c.fs.BoolVar(&c.once, "once", false, "Drain all pending OLAP spool rows once and exit")
	c.fs.DurationVar(&c.interval, "interval", defaultInterval, "Polling interval when idle in continuous loader mode")
	c.fs.IntVar(&c.batchSize, "batch", persistence.OLAP_DEFAULT_BATCH_SIZE, "Maximum spool rows per table per transaction batch")
	c.fs.DurationVar(&c.batchDelay, "batchDelay", 0, "Optional pause between consecutive backfill batches")
	c.fs.StringVar(&c.modulesFilter, "modules", "", "Optional comma-separated domain module filter")
	c.requiredFlags = []string{}
	c.fs.Usage = createUsageFunc(c.fs)
	return c.fs
}

func (c *LoadOLAPCommand) VerifyArgs(ctx core.SystemContext, args []string) core.Err {
	if err := VerifyArguments(ctx, c, args); err != nil {
		return err
	}
	if c.batchSize <= 0 {
		c.batchSize = persistence.OLAP_DEFAULT_BATCH_SIZE
	}
	if c.interval <= 0 {
		c.interval = 5 * time.Second
	}
	return nil
}

func (c *LoadOLAPCommand) Name() string        { return c.name }
func (c *LoadOLAPCommand) Description() string { return c.description }
func (c *LoadOLAPCommand) GetFlags() *flag.FlagSet {
	return c.fs
}
func (c *LoadOLAPCommand) GetRequiredFlags() []string { return c.requiredFlags }

func (c *LoadOLAPCommand) resolveTargetSchemas(config core.TenantConfig) ([]*dmodelcore.Schema, core.Err) {
	allowedFilter := make(map[string]bool)
	if strings.TrimSpace(c.modulesFilter) != "" {
		for _, m := range strings.Split(c.modulesFilter, ",") {
			if clean := strings.ToLower(strings.TrimSpace(m)); clean != "" {
				allowedFilter[clean] = true
			}
		}
	}

	seen := make(map[string]bool)
	schemas := make([]*dmodelcore.Schema, 0, len(config.Modules))
	for _, m := range config.Modules {
		name := strings.ToLower(strings.TrimSpace(m.Name))
		if name == "" || !persistence.IsOLAPEligibleSchema(name) || seen[name] {
			continue
		}
		if len(allowedFilter) > 0 && !allowedFilter[name] {
			continue
		}
		modelName, _ := dmodelcore.GetModelAndSchemaNames(name)
		s, found, cerr := dmodelcore.GetDataModel(modelName)
		if cerr != nil {
			return nil, cerr
		}
		if !found || s == nil {
			continue
		}
		seen[name] = true
		schemas = append(schemas, s)
	}
	slices.SortFunc(schemas, func(a, b *dmodelcore.Schema) int {
		return strings.Compare(a.Name, b.Name)
	})
	return schemas, nil
}

const (
	olapLogNamespace        = "runner.olap"
	olapLogProgressEvery    = 50
	olapProvisionMaxBackoff = 60 * time.Second
)

type olapPassStats struct {
	applied     int
	hasMore     bool
	provisioned int
	missing     int
}

type olapProgressTracker struct {
	sysCtx       core.SystemContext
	totalLoaded  int
	sinceLastLog int
}

func (p *olapProgressTracker) record(n int) {
	if n <= 0 {
		return
	}
	p.totalLoaded += n
	p.sinceLastLog += n
	if p.sinceLastLog >= olapLogProgressEvery {
		logger.Info(olapLogNamespace, "olap.loader.progress", p.sysCtx, p.sinceLastLog, p.totalLoaded)
		p.sinceLastLog = 0
	}
}

func (p *olapProgressTracker) flush() {
	if p.sinceLastLog > 0 {
		logger.Info(olapLogNamespace, "olap.loader.progress", p.sysCtx, p.sinceLastLog, p.totalLoaded)
		p.sinceLastLog = 0
	}
}

func (c *LoadOLAPCommand) runPass(ctx context.Context, engine *persistence.RepositoryEngine, oltpCtx, olapCtx *persistence.DBContext, schemas []*dmodelcore.Schema) (olapPassStats, core.Err) {
	var stats olapPassStats
	for _, s := range schemas {
		if ctx.Err() != nil {
			return stats, core.AsErr(core.ErrSystem, ctx.Err())
		}
		n, more, prov, miss, cerr := engine.SyncOLAPSpoolPassDetailed(ctx, oltpCtx, olapCtx, s, c.batchSize)
		stats.applied += n
		if more {
			stats.hasMore = true
		}
		stats.provisioned += prov
		stats.missing += miss
		if cerr != nil {
			return stats, cerr
		}
	}
	return stats, nil
}

func (c *LoadOLAPCommand) nextProvisionBackoff(current time.Duration) time.Duration {
	maxWait := max(olapProvisionMaxBackoff, c.interval)
	if current <= 0 {
		return c.interval
	}
	next := min(current*2, maxWait)
	return max(next, c.interval)
}

func (c *LoadOLAPCommand) Run(sysCtx core.SystemContext, config core.TenantConfig, _ []string) core.Err {
	schemas, cerr := c.resolveTargetSchemas(config)
	if cerr != nil {
		return cerr
	}
	if len(schemas) == 0 {
		fmt.Println("No OLAP-eligible domain modules configured for loadolap.")
		return nil
	}

	oltpCtx, cerr := persistence.CreateDatabaseContext()
	if cerr != nil {
		return cerr
	}
	olapCtx, cerr := persistence.CreateOLAPDatabaseContext()
	if cerr != nil {
		return cerr
	}

	// Keep OLTP pool footprint small inside the standalone L loader so startsvcs connection budget is protected
	if config.HasSeparateOLAPDatabase() {
		oltpCtx.DB.SetMaxOpenConns(4)
	}
	engine := oltpCtx.Engine

	schemaNames := make([]string, len(schemas))
	for i, s := range schemas {
		schemaNames[i] = s.Name
	}

	progress := &olapProgressTracker{sysCtx: sysCtx}

	if c.once {
		for {
			stats, passErr := c.runPass(sysCtx, engine, oltpCtx, olapCtx, schemas)
			if stats.applied > 0 {
				progress.record(stats.applied)
			}
			if passErr != nil {
				progress.flush()
				logger.Error(olapLogNamespace, "olap.sync.error", sysCtx, passErr)
				return passErr
			}
			if stats.provisioned == 0 && stats.missing > 0 {
				fmt.Printf("⏳ OLAP spool sync (-once): skipped — OLAP spool/target tables not yet provisioned (%d table(s) missing)\n", stats.missing)
				logger.Info(olapLogNamespace, "olap.loader.waiting", sysCtx, stats.missing, c.interval)
				return nil
			}
			if !stats.hasMore || stats.applied == 0 {
				break
			}
			if c.batchDelay > 0 {
				time.Sleep(c.batchDelay)
			}
		}
		progress.flush()
		logger.Info(olapLogNamespace, "olap.loader.once.done", sysCtx, strings.Join(schemaNames, ","), progress.totalLoaded)
		fmt.Printf("✅ OLAP spool sync (-once) completed across [%s]: %d row(s) loaded\n",
			strings.Join(schemaNames, ","), progress.totalLoaded)
		return nil
	}

	runCtx, stop := signal.NotifyContext(sysCtx, os.Interrupt, syscall.SIGTERM)
	defer stop()

	maskedOLTP := core.MaskDBSpec(config.GetOLTPConnectString())
	maskedOLAP := core.MaskDBSpec(config.GetOLAPConnectString())
	fmt.Printf("🔄 OLAP standalone loader started for modules [%s] (OLTP=[%s:%s], OLAP=[%s:%s], separate=%v, batch=%d, interval=%s)\n",
		strings.Join(schemaNames, ","),
		oltpCtx.Dialect.Name(), maskedOLTP,
		olapCtx.Dialect.Name(), maskedOLAP,
		config.HasSeparateOLAPDatabase(), c.batchSize, c.interval)
	logger.Info(olapLogNamespace, "olap.loader.started", sysCtx,
		strings.Join(schemaNames, ","),
		oltpCtx.Dialect.Name()+":"+maskedOLTP,
		olapCtx.Dialect.Name()+":"+maskedOLAP,
		config.HasSeparateOLAPDatabase(), c.batchSize, c.interval)

	timer := time.NewTimer(0)
	defer timer.Stop()

	waitingForProvision := false
	var provisionBackoff time.Duration

	shutdownLoader := func() {
		progress.flush()
		logger.Info(olapLogNamespace, "olap.loader.shutdown", sysCtx, progress.totalLoaded)
		fmt.Println("Shutting down OLAP standalone loader cleanly.")
	}

	for {
		select {
		case <-runCtx.Done():
			shutdownLoader()
			return nil
		case <-timer.C:
			stats, passErr := c.runPass(runCtx, engine, oltpCtx, olapCtx, schemas)
			nextWait := c.interval

			switch {
			case passErr != nil && runCtx.Err() == nil:
				logger.Error(olapLogNamespace, "olap.sync.error", sysCtx, passErr)
				fmt.Fprintf(os.Stderr, "[OLAP Loader] sync pass error: %v\n", passErr)
			case stats.provisioned == 0 && stats.missing > 0:
				provisionBackoff = c.nextProvisionBackoff(provisionBackoff)
				nextWait = provisionBackoff
				if !waitingForProvision {
					waitingForProvision = true
					maxWait := max(olapProvisionMaxBackoff, c.interval)
					fmt.Printf("⏳ [OLAP Loader] OLAP spool/target tables not yet provisioned (%d table(s)); backing off up to %s until DDL is applied.\n",
						stats.missing, maxWait)
					logger.Info(olapLogNamespace, "olap.loader.waiting", sysCtx, stats.missing, maxWait)
				}
			default:
				if waitingForProvision && stats.provisioned > 0 {
					waitingForProvision = false
					provisionBackoff = 0
					fmt.Printf("✅ [OLAP Loader] OLAP spool/target tables detected (%d table(s) active); resuming %s polling.\n",
						stats.provisioned, c.interval)
					logger.Info(olapLogNamespace, "olap.loader.resumed", sysCtx, stats.provisioned, c.interval)
				}
				if stats.applied > 0 {
					progress.record(stats.applied)
				}
				if stats.hasMore {
					nextWait = c.batchDelay
				}
			}

			if runCtx.Err() != nil {
				shutdownLoader()
				return nil
			}
			timer.Reset(nextWait)
		}
	}
}

var loadOLAPCommand Command

func init() {
	loadOLAPCommand = &LoadOLAPCommand{
		name:        "loadolap",
		description: "Run isolated OLAP spool loader reading olap.* from OLTP DB into <schema>_o_ on OLAP DB",
	}
	loadOLAPCommand.InitFlags()
	RegisterCommand(loadOLAPCommand.Name(), loadOLAPCommand)
}
