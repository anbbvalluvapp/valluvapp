package modbase

import (
	"context"
	"reflect"
	"strings"
	"time"
	"valluvapp/core"
	"valluvapp/dmodels/coremodel"
)

const (
	UsageCategoryAPI = "API_EXEC"
	UsageCategoryLLM = "LLM_CALL"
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
	if !usageWorkerStarted.Load() {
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
