package runner

import (
	"context"
	"slices"
	"strings"
	"time"
	"valluvapp/core"
	"valluvapp/dmodelcore"
	"valluvapp/persistence"
)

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

func (c *LoadOLAPCommand) resolveTargetSchemas(config core.TenantConfig) ([]*dmodelcore.Schema, core.Err) {
	allowedFilter := make(map[string]bool)
	if strings.TrimSpace(c.modulesFilter) != "" {
		for _, m := range strings.Split(c.modulesFilter, ",") {
			if clean := strings.ToLower(strings.TrimSpace(m)); clean != "" {
				allowedFilter[clean] = true
			}
		}
	}

	candidates := core.GetDefaultAllowedModules()
	for _, m := range config.Modules {
		if name := strings.ToLower(strings.TrimSpace(m.Name)); name != "" {
			candidates = append(candidates, name)
		}
	}

	seen := make(map[string]bool)
	schemas := make([]*dmodelcore.Schema, 0, len(candidates))
	for _, name := range candidates {
		name = strings.ToLower(strings.TrimSpace(name))
		if name == "" || !persistence.IsOLAPCandidateSchema(name) || seen[name] {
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
		if !found || s == nil || !persistence.SchemaHasOLAPTables(s) {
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

var loadOLAPCommand Command

func init() {
	loadOLAPCommand = &LoadOLAPCommand{
		name:        "loadolap",
		description: "Run isolated OLAP spool loader reading olap.* from OLTP DB into <schema>_o_ on OLAP DB",
	}
	loadOLAPCommand.InitFlags()
	RegisterCommand(loadOLAPCommand.Name(), loadOLAPCommand)
}
