package modbase

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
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
	UsageCategoryAPI = "API_EXEC"
	UsageCategoryLLM = "LLM_CALL"

	usageQueueSize     = 4096
	usageFlushBatchMax = 100
	usageFlushInterval = 1 * time.Second
)

var (
	usageCorrelationKey = core.TypedContextKey[string]{Name: "usageCorrelationId"}

	usageQueueOnce sync.Once
	usageQueue     chan *coremodel.UsageLedger
	usageFlushCh   chan chan struct{}
	usageDropped   atomic.Uint64
)

// WithUsageCorrelationID attaches a correlation identifier (such as an agent session ID
// or batch execution ID) to ctx so downstream Pipeline.Execute events share it.
func WithUsageCorrelationID(ctx context.Context, correlationID string) context.Context {
	if strings.TrimSpace(correlationID) == "" {
		return ctx
	}
	return core.WithValue(ctx, usageCorrelationKey, strings.TrimSpace(correlationID))
}

// GetUsageCorrelationID retrieves any usage correlation identifier from ctx.
func GetUsageCorrelationID(ctx context.Context) string {
	v, _ := core.GetValue(ctx, usageCorrelationKey)
	return v
}

func startUsageWorker() {
	usageQueueOnce.Do(func() {
		usageQueue = make(chan *coremodel.UsageLedger, usageQueueSize)
		usageFlushCh = make(chan chan struct{})
		go runUsageWorker()
	})
}

func runUsageWorker() {
	ticker := time.NewTicker(usageFlushInterval)
	defer ticker.Stop()

	batch := make([]*coremodel.UsageLedger, 0, usageFlushBatchMax)
	flush := func() {
		if len(batch) == 0 {
			return
		}
		flushUsageBatch(batch)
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

// RecordUsage enqueues an immutable UsageLedger fact row asynchronously without blocking
// the caller's request path. Records missing a resolved tenant ID are skipped safely.
func RecordUsage(ctx context.Context, entry *coremodel.UsageLedger) {
	if entry == nil {
		return
	}
	tenant, tok := resolveUsageTenant(ctx)
	if !tok || tenant.GetId() == 0 {
		return
	}
	entry.Tenant = &tenant

	if strings.TrimSpace(entry.Actor) == "" {
		if actor, ok := core.GetUserId(ctx); ok && strings.TrimSpace(actor) != "" {
			entry.Actor = strings.TrimSpace(actor)
		} else {
			entry.Actor = "system"
		}
	}
	if entry.OccurredAt.IsZero() {
		entry.OccurredAt = time.Now().UTC()
	} else {
		entry.OccurredAt = entry.OccurredAt.UTC()
	}
	if entry.OccurredTill.IsZero() {
		entry.OccurredTill = entry.OccurredAt
	} else {
		entry.OccurredTill = entry.OccurredTill.UTC()
	}
	if entry.OccurredTill.Before(entry.OccurredAt) {
		entry.OccurredTill = entry.OccurredAt
	}
	entry.DurationUs = entry.OccurredTill.Sub(entry.OccurredAt).Microseconds()
	entry.EventDate = entry.OccurredAt.Truncate(24 * time.Hour)

	if entry.CorrelationId == nil {
		if corr := GetUsageCorrelationID(ctx); corr != "" {
			entry.CorrelationId = &corr
		}
	}

	_ = entry.Init(entry.Actor, time.Now().UTC())
	_, _, qualifiedName := core.GetQualifiedName(reflect.TypeFor[coremodel.UsageLedger]())
	entry.InitTypeDetails(qualifiedName, 1)

	startUsageWorker()
	select {
	case usageQueue <- entry:
	default:
		n := usageDropped.Add(1)
		if n == 1 || n%100 == 0 {
			logger.Warning(MODULE_NAME, "usage.queue_full", ctx, n)
		}
	}
}

// FlushUsage drains all queued UsageLedger rows to the database (for tests or shutdown).
func FlushUsage(timeout time.Duration) {
	if usageQueue == nil {
		return
	}
	if timeout <= 0 {
		timeout = 3 * time.Second
	}
	done := make(chan struct{})
	select {
	case usageFlushCh <- done:
	case <-time.After(timeout):
		return
	}
	select {
	case <-done:
	case <-time.After(timeout):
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
