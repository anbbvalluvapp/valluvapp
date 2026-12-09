package modbase

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"runtime/debug"
	"sync"
	"sync/atomic"
	"time"
	"valluvapp/core"
	"valluvapp/dmodelcore"
	"valluvapp/dmodels/coremodel"
	"valluvapp/modules"
	"valluvapp/persistence"
)

const (
	usageQueueSize     = 4096
	usageFlushBatchMax = 100
	usageFlushInterval = 1 * time.Second
)

var (
	usageCorrelationKey = core.TypedContextKey[string]{Name: "usageCorrelationId"}

	usageQueueOnce     sync.Once
	usageWorkerStarted atomic.Bool
	usageQueue         chan *coremodel.UsageLedger
	usageFlushCh       chan chan struct{}
	usageDropped       atomic.Uint64
)

func startUsageWorker() {
	usageQueueOnce.Do(func() {
		usageQueue = make(chan *coremodel.UsageLedger, usageQueueSize)
		usageFlushCh = make(chan chan struct{})
		usageWorkerStarted.Store(true)
		go runUsageWorker()
	})
}

func runUsageWorker() {
	defer func() {
		if r := recover(); r != nil {
			_, _ = fmt.Fprintf(os.Stderr, "[usage] worker panic recovered: %v\n%s\n", r, debug.Stack())
		}
	}()
	ticker := time.NewTicker(usageFlushInterval)
	defer ticker.Stop()

	batch := make([]*coremodel.UsageLedger, 0, usageFlushBatchMax)
	flush := func() {
		if len(batch) == 0 {
			return
		}
		func() {
			defer func() {
				if r := recover(); r != nil {
					_, _ = fmt.Fprintf(os.Stderr, "[usage] flush panic recovered: %v\n%s\n", r, debug.Stack())
					if logger != nil {
						logger.Error(MODULE_NAME, "usage.flush_failed", context.Background(), r)
					}
				}
			}()
			flushUsageBatch(batch)
		}()
		batch = batch[:0]
	}

	for {
		select {
		case entry := <-usageQueue:
			batch = append(batch, entry)
			if len(batch) >= usageFlushBatchMax {
				flush()
			}
		case <-ticker.C:
			flush()
		case doneCh := <-usageFlushCh:
			for {
				select {
				case entry := <-usageQueue:
					batch = append(batch, entry)
					if len(batch) >= usageFlushBatchMax {
						flush()
					}
				default:
					flush()
					close(doneCh)
					goto nextLoop
				}
			}
		}
	nextLoop:
	}
}

func flushUsageBatch(batch []*coremodel.UsageLedger) {
	if len(batch) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	dbCtx, cerr := persistence.GetDatabase(ctx)
	if cerr != nil || dbCtx == nil || dbCtx.DB == nil {
		return
	}
	coreSchema := dmodelcore.GetSchema(coremodel.MODULE_NAME)
	if coreSchema == nil {
		return
	}
	table := coreSchema.GetTableForType(ctx, reflect.TypeFor[coremodel.UsageLedger]())
	if table == nil {
		return
	}

	tx, txErr := dbCtx.DB.BeginTx(ctx, nil)
	if txErr != nil {
		return
	}
	for _, stmt := range dbCtx.Dialect.GetInitCommands(ctx) {
		_, _ = tx.ExecContext(ctx, stmt)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	for _, entry := range batch {
		if entry == nil {
			continue
		}
		query, args, qerr := dbCtx.Engine.BuildInsertQuery(ctx, coreSchema, entry)
		if qerr != nil {
			continue
		}
		op := persistence.SQLOperation{
			TableName: table.FullTableName(),
			Query:     query,
			Args:      args,
			Model:     entry,
		}
		if err := dbCtx.Dialect.ExecuteOperation(ctx, tx, op, coreSchema); err != nil {
			logger.Error(MODULE_NAME, "usage.flush_failed", ctx, err)
			return
		}
	}
	if err := tx.Commit(); err == nil {
		committed = true
	}
}

func resolveUsageTenant(ctx context.Context) (coremodel.Tenant, bool) {
	if ctx == nil {
		return coremodel.Tenant{}, false
	}
	if t, ok := core.GetValue(ctx, coremodel.TenantKey); ok && t.GetId() > 0 {
		return t, true
	}
	if cfg, ok := core.GetTenantConfig(ctx); ok && cfg.Mnemonic != "" {
		if t, found, _ := core.GetItemForName[coremodel.Tenant](core.PrefixString("vatenant", cfg.Mnemonic)); found && t != nil && t.GetId() > 0 {
			return *t, true
		}
	}
	return coremodel.Tenant{}, false
}

type countingWriter struct {
	n int64
}

func (w *countingWriter) Write(p []byte) (int, error) {
	w.n += int64(len(p))
	return len(p), nil
}

func measureResponseBytes(resp *modules.Response) int64 {
	if resp == nil {
		return 0
	}
	if resp.Payload != nil {
		cw := &countingWriter{}
		if err := json.NewEncoder(cw).Encode(resp.Payload); err == nil {
			if cw.n > 0 {
				return cw.n - 1 // exclude json.Encoder's trailing newline
			}
			return 0
		}
	}
	if resp.Error != nil {
		return int64(len(resp.Error.Error()))
	}
	return 0
}
