package batch

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"time"
	"valluvapp/common"
	"valluvapp/core"
	"valluvapp/dmodelcore"
	"valluvapp/dmodels/batchmodel"
	"valluvapp/modules"
	modbase "valluvapp/modules/base"
)

const (
	defaultWorkers   = 4
	defaultChunkSize = 50
)

// Tracks files currently being processed in this process so concurrent triggers
// do not mistake an active file for a crashed/orphaned run in processing/.
var activeProcessingFiles sync.Map

type parsedAggregate struct {
	TargetModule  string // Target module name ("core" or file's module; empty defaults to file's module)
	RootMnemonic  string
	RootType      reflect.Type
	RootPtr       reflect.Value
	SparsePayload map[string]any  // Clean payload excluding system-controlled metadata fields
	TargetID      uint64          // Positive ID for updates/deletes; 0 for inserts
	OpDelete      bool            // True when input explicitly sets Active=0 / false -> route to HTTP DELETE
	RowError      string          // Semantic validation failure reported per-row in .err output
	RawRows       [][]string      // Original CSV rows for streaming .err.csv output
	RawJSON       json.RawMessage // Original JSON object for streaming .err.ndjson output
}

type stackNode struct {
	targetModule string
	mnemonic     string
	typ          reflect.Type
	ptr          reflect.Value
	sparse       map[string]any
	targetID     uint64
	opDelete     bool
	rowErr       string
}

type batchChunk struct {
	Index      int
	Aggregates []*parsedAggregate
	Headers    map[string][]string
	EntityMnem string
}

type chunkResult struct {
	Index   int
	Success int
	Failed  []*failedAggregate
}

type failedAggregate struct {
	Agg   *parsedAggregate
	Error string
}

type streamStats struct {
	TotalLines   int
	TotalRecords int
	Headers      map[string][]string
	EntityMnem   string
}

type checkpointState struct {
	Completed map[int]bool
	Success   uint64
	Fail      uint64
}

// ProcessTenantBatchDir recovers any orphaned files in <tenantDir>/batch/processing and
// claims new <module>-<timestamp>.(csv|json|ndjson|jsonl) files from incoming/, running
// all persistence under the tenant admin user ID (cfg.Mnemonic).
func ProcessTenantBatchDir(ctx context.Context, req BatchRequest) ([]*batchmodel.BatchRun, core.Err) {
	cfg, hasCfg := core.GetTenantConfig(ctx)
	if !hasCfg || cfg.Mnemonic == "" {
		return nil, core.AsErr(common.ErrInvalidData, "tenant configuration missing from context")
	}

	// Ensure all audit fields (CreatedBy / LastUpdatedBy) use the default tenant admin user ID.
	ctx = core.WithUserId(ctx, cfg.Mnemonic)

	if req.Workers <= 0 {
		req.Workers = defaultWorkers
	}
	if req.ChunkSize <= 0 {
		req.ChunkSize = defaultChunkSize
	}

	tenantRoot := strings.TrimSpace(req.BatchDir)
	if tenantRoot == "" {
		tenantRoot = strings.TrimSpace(core.GetEnv(core.ENV_TENANT_DIR, "tenants"))
	}

	tenantBatchDir := filepath.Join(tenantRoot, cfg.Mnemonic, "batch")
	incomingDir := filepath.Join(tenantBatchDir, "incoming")
	processingDir := filepath.Join(tenantBatchDir, "processing")
	finishedDir := filepath.Join(tenantBatchDir, "finished")
	failedDir := filepath.Join(tenantBatchDir, "failed")

	for _, d := range []string{incomingDir, processingDir, finishedDir, failedDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return nil, core.AsErr(core.ErrSystem, fmt.Sprintf("mkdir %s: %v", d, err))
		}
	}

	batchMod, cerr := modules.GetModule(MODULE_NAME)
	if cerr != nil {
		return nil, cerr
	}

	var runs []*batchmodel.BatchRun

	// 1. Recover interrupted files left in processing/ (excluding files currently active in-process).
	procEntries, err := os.ReadDir(processingDir)
	if err == nil {
		for _, entry := range procEntries {
			if ctx.Err() != nil {
				break
			}
			if entry.IsDir() || !isSupportedBatchExt(entry.Name()) {
				continue
			}
			fileMod, _, _ := parseBatchFilename(entry.Name())
			if req.TargetModule != "" && fileMod != "" && !strings.EqualFold(req.TargetModule, fileMod) {
				continue
			}
			procPath := filepath.Join(processingDir, entry.Name())
			absProc, _ := filepath.Abs(procPath)
			if absProc == "" {
				absProc = procPath
			}
			if _, loaded := activeProcessingFiles.LoadOrStore(absProc, true); loaded {
				continue
			}
			run, fileErr := processClaimedFileWithCleanup(ctx, cfg, batchMod, absProc, finishedDir, failedDir, req, true)
			if run != nil {
				runs = append(runs, run)
			}
			if fileErr != nil && run == nil {
				return runs, fileErr
			}
		}
	}

	// 2. Claim and process new files from incoming/.
	entries, err := os.ReadDir(incomingDir)
	if err != nil {
		return runs, core.AsErr(core.ErrSystem, fmt.Sprintf("readdir %s: %v", incomingDir, err))
	}

	for _, entry := range entries {
		if ctx.Err() != nil {
			break
		}
		if entry.IsDir() || !isSupportedBatchExt(entry.Name()) {
			continue
		}

		fileMod, _, _ := parseBatchFilename(entry.Name())
		if req.TargetModule != "" && fileMod != "" && !strings.EqualFold(req.TargetModule, fileMod) {
			continue
		}

		srcPath := filepath.Join(incomingDir, entry.Name())
		procPath := filepath.Join(processingDir, entry.Name())

		if err := os.Rename(srcPath, procPath); err != nil {
			continue
		}

		absProc, _ := filepath.Abs(procPath)
		if absProc == "" {
			absProc = procPath
		}
		if _, loaded := activeProcessingFiles.LoadOrStore(absProc, true); loaded {
			continue
		}

		logger.Info(MODULE_NAME, "BATCH_FILE_CLAIMED", ctx, srcPath, absProc)
		run, fileErr := processClaimedFileWithCleanup(ctx, cfg, batchMod, absProc, finishedDir, failedDir, req, false)
		if run != nil {
			runs = append(runs, run)
		}
		if fileErr != nil && run == nil {
			return runs, fileErr
		}
	}

	if ctx.Err() != nil {
		return runs, core.AsErr(core.ErrSystem, ctx.Err().Error())
	}
	return runs, nil
}

func processClaimedFileWithCleanup(
	ctx context.Context,
	cfg core.TenantConfig,
	batchMod modules.DomainModule,
	procPath, finishedDir, failedDir string,
	req BatchRequest,
	isRecovery bool,
) (*batchmodel.BatchRun, core.Err) {
	defer activeProcessingFiles.Delete(procPath)
	return processClaimedFile(ctx, cfg, batchMod, procPath, finishedDir, failedDir, req, isRecovery)
}

func isSupportedBatchExt(name string) bool {
	ext := strings.ToLower(filepath.Ext(name))
	return ext == ".csv" || ext == ".json" || ext == ".ndjson" || ext == ".jsonl"
}

func parseBatchFilename(fileName string) (moduleName, entityHint string, ok bool) {
	base := strings.TrimSuffix(fileName, filepath.Ext(fileName))
	parts := strings.Split(base, "-")
	if len(parts) < 2 || strings.TrimSpace(parts[0]) == "" {
		return "", "", false
	}
	mod := strings.ToLower(strings.TrimSpace(parts[0]))
	var ent string
	if len(parts) >= 3 {
		ent = strings.ToLower(strings.TrimSpace(parts[1]))
	}
	return mod, ent, true
}

func isTenantModuleLicensed(cfg core.TenantConfig, modName string) bool {
	if core.IsDefaultAllowedModule(modName) {
		return true
	}
	for _, m := range cfg.Modules {
		if strings.EqualFold(strings.TrimSpace(m.Name), modName) {
			return true
		}
	}
	return false
}

func failFileEarly(
	ctx context.Context,
	batchMod modules.DomainModule,
	run *batchmodel.BatchRun,
	procPath, failedDir string,
	cerr core.Err,
) (*batchmodel.BatchRun, core.Err) {
	ended := time.Now().UTC()
	if run.SuccessCount > 0 {
		run.Status = "PARTIAL"
	} else {
		run.Status = "FAILED"
	}
	run.EndedAt = &ended
	if run.SuccessCount > 0 || run.FailCount > 0 {
		run.Summary = fmt.Sprintf("Stopped on irrecoverable error (%v): %d succeeded, %d failed", cerr, run.SuccessCount, run.FailCount)
	} else {
		run.Summary = cerr.Error()
	}
	_ = os.Remove(checkpointPath(procPath))
	failPath := moveFileUnique(procPath, filepath.Join(failedDir, run.FileName), run.ExecutionId)
	if absFail, err := filepath.Abs(failPath); err == nil {
		run.FilePath = absFail
	}
	run = saveBatchRun(ctx, batchMod, run)
	if run != nil && run.ExecutionId != "" {
		ctx = modbase.WithUsageCorrelationID(ctx, run.ExecutionId)
	}
	logger.Error(MODULE_NAME, "BATCH_FILE_FAILED", ctx, run.FileName, cerr)
	return run, cerr
}

func processClaimedFile(
	ctx context.Context,
	cfg core.TenantConfig,
	batchMod modules.DomainModule,
	procPath, finishedDir, failedDir string,
	req BatchRequest,
	isRecovery bool,
) (*batchmodel.BatchRun, core.Err) {
	started := time.Now().UTC()
	fileName := filepath.Base(procPath)
	actor := cfg.Mnemonic

	fileHash, err := computeFileSHA256(procPath)
	if err != nil {
		_ = os.Remove(checkpointPath(procPath))
		moveFileUnique(procPath, filepath.Join(failedDir, fileName), fmt.Sprintf("%d", started.UnixNano()))
		return nil, core.AsErr(core.ErrSystem, err.Error())
	}

	// Query by FileHash (2 segments per parsePath contract); filter Status in Go.
	var existingRuns []*batchmodel.BatchRun
	dupResp := modbase.Process(ctx, batchMod, &modules.Request{
		Method: http.MethodGet,
		Path:   fmt.Sprintf("/br/FileHash=%s", fileHash),
	})
	if dupResp.Error != nil {
		logger.Error(MODULE_NAME, "BATCH_FILE_FAILED", ctx, fileName, dupResp.Error)
	} else {
		existingRuns, _, _ = modules.Extract[batchmodel.BatchRun](dupResp.Payload)
	}

	if !req.Force {
		for _, er := range existingRuns {
			if strings.EqualFold(er.Status, "COMPLETED") {
				logger.Info(MODULE_NAME, "BATCH_FILE_DUPLICATE", ctx, fileName, fileHash, er.ExecutionId)
				_ = os.Remove(checkpointPath(procPath))
				moveFileUnique(procPath, filepath.Join(finishedDir, fileName), er.ExecutionId)
				return er, nil
			}
		}
	}

	ckptFile := checkpointPath(procPath)
	ckpt := loadCheckpoint(ckptFile)

	// Reuse existing RUNNING or INTERRUPTED BatchRun when recovering an interrupted file if available.
	var run *batchmodel.BatchRun
	if isRecovery {
		for _, er := range existingRuns {
			if strings.EqualFold(er.Status, "RUNNING") || strings.EqualFold(er.Status, "INTERRUPTED") {
				run = er
				break
			}
		}
	}

	targetModName, entityHint, validName := parseBatchFilename(fileName)
	if run == nil {
		execID := fmt.Sprintf("BATCH-%d-%s", started.UnixNano(), fileHash[:8])
		run = &batchmodel.BatchRun{
			ExecutionId:  execID,
			TargetModule: targetModName,
			FilePath:     procPath,
			FileName:     fileName,
			FileHash:     fileHash,
			Status:       "RUNNING",
			SuccessCount: ckpt.Success,
			FailCount:    ckpt.Fail,
			StartedAt:    started,
		}
		if i, ok := any(run).(dmodelcore.Initializer); ok {
			_ = i.Init(actor, started)
		}
	} else {
		run.Status = "RUNNING"
		run.EndedAt = nil
		run.SuccessCount = ckpt.Success
		run.FailCount = ckpt.Fail
		if targetModName != "" {
			run.TargetModule = targetModName
		}
	}
	run = saveBatchRun(ctx, batchMod, run)
	if run != nil && run.ExecutionId != "" {
		ctx = modbase.WithUsageCorrelationID(ctx, run.ExecutionId)
	}

	if !validName {
		return failFileEarly(ctx, batchMod, run, procPath, failedDir,
			core.AsErr(common.ErrInvalidData, fmt.Sprintf("invalid batch filename %q: expected <module>-<timestamp>.ext", fileName)))
	}

	if !isTenantModuleLicensed(cfg, targetModName) {
		return failFileEarly(ctx, batchMod, run, procPath, failedDir,
			core.AsErr(core.ErrNotFound, fmt.Sprintf("module %q is not licensed for tenant %q", targetModName, cfg.Mnemonic)))
	}

	targetMod, modErr := modules.GetModule(targetModName)
	if modErr != nil {
		return failFileEarly(ctx, batchMod, run, procPath, failedDir, modErr)
	}

	ext := strings.ToLower(filepath.Ext(fileName))
	isJSON := ext == ".json" || ext == ".ndjson" || ext == ".jsonl"
	if entityHint != "" {
		if _, ok := targetMod.GetEntitiesMap()[entityHint]; !ok {
			entityHint = ""
		}
	}
	if entityHint == "" {
		entityHint = strings.ToLower(strings.TrimSpace(req.TargetEntity))
	}

	base := strings.TrimSuffix(fileName, filepath.Ext(fileName))
	errSuffix := ".err.csv"
	if isJSON {
		errSuffix = ".err.ndjson"
	}
	errTargetPath := filepath.Join(failedDir, base+errSuffix)
	if isRecovery && run.ErrorFilePath != "" {
		errTargetPath = run.ErrorFilePath
	}
	errWriter := newStreamingErrWriter(errTargetPath, isJSON, targetModName, run.ExecutionId, isRecovery)

	var stats streamStats
	var parseErr core.Err

	run, stats, parseErr = streamAndExecuteChunks(
		ctx, batchMod, targetMod, targetModName, run, ckpt, ckptFile, errWriter, req.Workers, req.ChunkSize,
		func(emit func(batchChunk)) (streamStats, core.Err) {
			if isJSON {
				return streamJSONAggregates(ctx, procPath, targetMod, targetModName, entityHint, actor, ext != ".json", req.ChunkSize, ckpt.Completed, emit)
			}
			return streamCSVAggregates(ctx, procPath, targetMod, targetModName, actor, req.ChunkSize, ckpt.Completed, emit)
		},
	)
	_ = errWriter.Close()
	if errWriter.Path != "" {
		run.ErrorFilePath = errWriter.Path
	}

	run.TotalLines = uint64(stats.TotalLines)
	run.TotalRecords = uint64(stats.TotalRecords)

	if parseErr != nil {
		return failFileEarly(ctx, batchMod, run, procPath, failedDir, parseErr)
	}

	// Cancelled runs remain in processing/ with .ckpt intact so the next restart resumes cleanly.
	if ctx.Err() != nil {
		run.Status = "INTERRUPTED"
		run.Summary = fmt.Sprintf("Interrupted (%v): %d succeeded, %d failed; will resume on restart",
			ctx.Err(), run.SuccessCount, run.FailCount)
		run = saveBatchRun(ctx, batchMod, run)
		if run != nil && run.ExecutionId != "" {
			ctx = modbase.WithUsageCorrelationID(ctx, run.ExecutionId)
		}
		return run, core.AsErr(core.ErrSystem, ctx.Err().Error())
	}

	ended := time.Now().UTC()
	run.EndedAt = &ended
	if run.FailCount == 0 {
		run.Status = "COMPLETED"
	} else if run.SuccessCount > 0 {
		run.Status = "PARTIAL"
	} else {
		run.Status = "FAILED"
	}
	run.Summary = fmt.Sprintf("Processed %d lines, %d root records (%d succeeded, %d failed)",
		run.TotalLines, run.TotalRecords, run.SuccessCount, run.FailCount)

	_ = os.Remove(ckptFile)
	finPath := moveFileUnique(procPath, filepath.Join(finishedDir, fileName), run.ExecutionId)
	if absFin, err := filepath.Abs(finPath); err == nil {
		run.FilePath = absFin
	}
	run = saveBatchRun(ctx, batchMod, run)
	if run != nil && run.ExecutionId != "" {
		ctx = modbase.WithUsageCorrelationID(ctx, run.ExecutionId)
	}
	logger.Info(MODULE_NAME, "BATCH_FILE_COMPLETED", ctx, fileName, run.TotalLines, run.TotalRecords, run.SuccessCount, run.FailCount)
	return run, nil
}

func chunkSignature(ch batchChunk) string {
	sig := ""
	for _, agg := range ch.Aggregates {
		if agg == nil {
			continue
		}
		cur := strings.ToLower(strings.TrimSpace(agg.TargetModule)) + ":" + strings.ToLower(strings.TrimSpace(agg.RootMnemonic))
		if sig == "" {
			sig = cur
		} else if sig != cur {
			return "__mixed__"
		}
	}
	return sig
}

func streamAndExecuteChunks(
	ctx context.Context,
	batchMod modules.DomainModule,
	targetMod modules.DomainModule,
	targetModName string,
	run *batchmodel.BatchRun,
	ckpt checkpointState,
	ckptFile string,
	errWriter *streamingErrWriter,
	workers, chunkSize int,
	producer func(emit func(batchChunk)) (streamStats, core.Err),
) (*batchmodel.BatchRun, streamStats, core.Err) {
	chunkCh := make(chan batchChunk, workers)
	resCh := make(chan chunkResult, workers)

	fileName := ""
	if run != nil {
		fileName = run.FileName
	}

	var wg sync.WaitGroup
	var inFlight sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for ch := range chunkCh {
				func(c batchChunk) {
					defer inFlight.Done()
					if ctx.Err() != nil {
						return
					}
					defer func() {
						if r := recover(); r != nil {
							logger.Error(MODULE_NAME, "BATCH_FILE_FAILED", ctx, fileName, fmt.Errorf("panic in batch chunk %d: %v", c.Index, r))
							failed := make([]*failedAggregate, 0, len(c.Aggregates))
							errStr := fmt.Sprintf("panic: %v", r)
							for _, agg := range c.Aggregates {
								failed = append(failed, &failedAggregate{Agg: agg, Error: errStr})
							}
							resCh <- chunkResult{Index: c.Index, Failed: failed}
						}
					}()
					// Let an already-popped chunk finish atomically so checkpoints never skip uncommitted rows on shutdown.
					chunkCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
					defer cancel()
					resCh <- processChunk(chunkCtx, targetMod, targetModName, c)
				}(ch)
			}
		}()
	}

	var stats streamStats
	var prodErr core.Err
	go func() {
		defer close(chunkCh)
		defer func() {
			if r := recover(); r != nil {
				logger.Error(MODULE_NAME, "BATCH_FILE_FAILED", ctx, fileName, fmt.Errorf("panic in batch producer: %v", r))
				prodErr = core.AsErr(core.ErrSystem, fmt.Sprintf("panic in batch stream producer: %v", r))
			}
		}()
		lastSig := ""
		stats, prodErr = producer(func(ch batchChunk) {
			if ctx.Err() != nil {
				return
			}
			if errWriter != nil {
				errWriter.SetHeaders(ch.Headers, ch.EntityMnem)
			}
			curSig := chunkSignature(ch)
			// Drain prior chunks when crossing entity-type or module boundaries so dependent records
			// (e.g., core.r -> core.u, or Subscriber -> Claim) commit before dependents execute.
			if lastSig != "" && (lastSig == "__mixed__" || curSig == "__mixed__" || lastSig != curSig) {
				inFlight.Wait()
			}
			inFlight.Add(1)
			select {
			case chunkCh <- ch:
				lastSig = curSig
			case <-ctx.Done():
				inFlight.Done()
			}
		})
	}()

	go func() {
		wg.Wait()
		close(resCh)
	}()

	// Single fan-in aggregator updates BatchRun + .ckpt + .err file sequentially per chunk.
	for r := range resCh {
		run.SuccessCount += uint64(r.Success)
		run.FailCount += uint64(len(r.Failed))
		if len(r.Failed) > 0 && errWriter != nil {
			_ = errWriter.WriteFailed(r.Failed)
		}
		appendCheckpoint(ckptFile, r.Index, r.Success, len(r.Failed))
		run.Summary = fmt.Sprintf("Running: %d succeeded, %d failed", run.SuccessCount, run.FailCount)
		run = saveBatchRun(ctx, batchMod, run)
		if run != nil && run.ExecutionId != "" {
			ctx = modbase.WithUsageCorrelationID(ctx, run.ExecutionId)
		}
	}

	if errWriter != nil {
		errWriter.SetHeaders(stats.Headers, stats.EntityMnem)
	}
	return run, stats, prodErr
}

func processChunk(ctx context.Context, targetMod modules.DomainModule, targetModName string, ch batchChunk) chunkResult {
	res := chunkResult{Index: ch.Index}
	if len(ch.Aggregates) == 0 || ctx.Err() != nil {
		return res
	}

	modFor := func(modName string) (modules.DomainModule, core.Err) {
		if modName == "" || strings.EqualFold(modName, targetModName) {
			return targetMod, nil
		}
		return modules.GetModule(modName)
	}

	var upsertRun []*parsedAggregate
	flushUpserts := func() {
		if len(upsertRun) == 0 || ctx.Err() != nil {
			upsertRun = nil
			return
		}
		execMod, modErr := modFor(upsertRun[0].TargetModule)
		if modErr != nil || execMod == nil {
			errMsg := fmt.Sprintf("module %q unavailable", upsertRun[0].TargetModule)
			if modErr != nil {
				errMsg = modErr.Error()
			}
			for _, agg := range upsertRun {
				res.Failed = append(res.Failed, &failedAggregate{Agg: agg, Error: errMsg})
			}
			upsertRun = nil
			return
		}
		if len(upsertRun) > 1 {
			payloads := make([]map[string]any, len(upsertRun))
			for i, a := range upsertRun {
				payloads[i] = a.SparsePayload
			}
			if body, err := json.Marshal(payloads); err == nil {
				resp := execMod.Execute(ctx, &modules.Request{
					Method: http.MethodPost,
					Path:   "/" + upsertRun[0].RootMnemonic,
					Body:   body,
				})
				if resp.Error == nil {
					res.Success += len(upsertRun)
					upsertRun = nil
					return
				}
			}
		}
		for _, agg := range upsertRun {
			if ctx.Err() != nil {
				break
			}
			body, err := json.Marshal(agg.SparsePayload)
			if err != nil {
				res.Failed = append(res.Failed, &failedAggregate{Agg: agg, Error: err.Error()})
				continue
			}
			resp := execMod.Execute(ctx, &modules.Request{
				Method: http.MethodPost,
				Path:   "/" + agg.RootMnemonic,
				Body:   body,
			})
			if resp.Error == nil {
				res.Success++
			} else {
				res.Failed = append(res.Failed, &failedAggregate{Agg: agg, Error: fmt.Sprintf("%v", resp.Error)})
			}
		}
		upsertRun = nil
	}

	for _, agg := range ch.Aggregates {
		if ctx.Err() != nil {
			break
		}
		if agg == nil {
			continue
		}
		if agg.RowError != "" {
			flushUpserts()
			res.Failed = append(res.Failed, &failedAggregate{Agg: agg, Error: agg.RowError})
			continue
		}
		if agg.OpDelete {
			flushUpserts()
			if agg.TargetID == 0 {
				res.Failed = append(res.Failed, &failedAggregate{Agg: agg, Error: "Active=0 (delete) requires a positive Id"})
				continue
			}
			execMod, modErr := modFor(agg.TargetModule)
			if modErr != nil || execMod == nil {
				errMsg := fmt.Sprintf("module %q unavailable", agg.TargetModule)
				if modErr != nil {
					errMsg = modErr.Error()
				}
				res.Failed = append(res.Failed, &failedAggregate{Agg: agg, Error: errMsg})
				continue
			}
			// Pass IncludeDeleted=true so deleting an already inactive (Active=0) record
			// reaches modbase's idempotency short-circuit and succeeds with 200 OK.
			resp := execMod.Execute(ctx, &modules.Request{
				Method:         http.MethodDelete,
				Path:           fmt.Sprintf("/%s/%d", agg.RootMnemonic, agg.TargetID),
				IncludeDeleted: true,
			})
			if resp.Error == nil {
				res.Success++
			} else {
				res.Failed = append(res.Failed, &failedAggregate{Agg: agg, Error: fmt.Sprintf("%v", resp.Error)})
			}
			continue
		}
		if len(upsertRun) > 0 && (upsertRun[0].RootMnemonic != agg.RootMnemonic || !strings.EqualFold(upsertRun[0].TargetModule, agg.TargetModule)) {
			flushUpserts()
		}
		upsertRun = append(upsertRun, agg)
	}
	flushUpserts()
	return res
}

func streamCSVAggregates(
	ctx context.Context,
	filePath string,
	targetMod modules.DomainModule,
	targetModName, actor string,
	chunkSize int,
	skipChunks map[int]bool,
	emit func(batchChunk),
) (streamStats, core.Err) {
	stats := streamStats{Headers: make(map[string][]string)}
	f, err := os.Open(filePath)
	if err != nil {
		return stats, core.AsErr(core.ErrSystem, err.Error())
	}
	defer f.Close()

	// Single streaming csv.Reader supports quoted multiline fields transparently.
	csvReader := csv.NewReader(bufio.NewReaderSize(f, 64*1024))
	csvReader.FieldsPerRecord = -1
	csvReader.LazyQuotes = true

	var stack []stackNode
	var curRawRows [][]string
	var curChunk []*parsedAggregate
	chunkIdx := 0

	flushChunk := func(force bool) {
		if len(curChunk) == 0 {
			return
		}
		if force || len(curChunk) >= chunkSize {
			if !skipChunks[chunkIdx] {
				hdrCopy := make(map[string][]string, len(stats.Headers))
				for k, v := range stats.Headers {
					hdrCopy[k] = append([]string(nil), v...)
				}
				emit(batchChunk{Index: chunkIdx, Aggregates: curChunk, Headers: hdrCopy})
			}
			chunkIdx++
			curChunk = nil
		}
	}

	flushAggregate := func() {
		if len(stack) == 0 {
			return
		}
		root := stack[0]
		rowErr := root.rowErr
		if root.opDelete && root.targetID == 0 && rowErr == "" {
			rowErr = "Active=0 (delete) requires a positive Id"
		} else if root.opDelete && hasNonIDPayloadFields(root.sparse) && rowErr == "" {
			rowErr = "Active=0 (delete) cannot include other fields or nested records; provide only Id and Active"
		}
		rowsCopy := make([][]string, len(curRawRows))
		copy(rowsCopy, curRawRows)
		stats.TotalRecords++
		if !skipChunks[chunkIdx] {
			curChunk = append(curChunk, &parsedAggregate{
				TargetModule:  root.targetModule,
				RootMnemonic:  root.mnemonic,
				RootType:      root.typ,
				RootPtr:       root.ptr,
				SparsePayload: root.sparse,
				TargetID:      root.targetID,
				OpDelete:      root.opDelete,
				RowError:      rowErr,
				RawRows:       rowsCopy,
			})
		} else {
			// Still count aggregates to keep chunk boundaries deterministic on resume.
			curChunk = append(curChunk, nil)
		}
		stack = nil
		curRawRows = nil
		flushChunk(false)
	}

	emitFailedCSVRow := func(fields []string, errMsg string) {
		flushAggregate()
		stats.TotalRecords++
		if !skipChunks[chunkIdx] {
			rowCopy := make([]string, len(fields))
			copy(rowCopy, fields)
			curChunk = append(curChunk, &parsedAggregate{
				RowError: errMsg,
				RawRows:  [][]string{rowCopy},
			})
		} else {
			curChunk = append(curChunk, nil)
		}
		flushChunk(false)
	}

	for {
		if ctx.Err() != nil {
			return stats, nil
		}
		fields, csvErr := csvReader.Read()
		if csvErr == io.EOF {
			break
		}
		lineNum, _ := csvReader.FieldPos(0)
		stats.TotalLines = lineNum
		if csvErr != nil {
			return stats, core.AsErr(common.ErrInvalidData, fmt.Sprintf("CSV line %d: %v", lineNum, csvErr))
		}
		if len(fields) == 0 {
			continue
		}

		col0 := strings.TrimSpace(fields[0])
		if col0 == "" && len(fields) == 1 {
			continue
		}
		if strings.EqualFold(col0, "#MODULE") {
			if len(fields) >= 2 && strings.TrimSpace(fields[1]) != "" {
				declMod := strings.TrimSpace(fields[1])
				if !strings.EqualFold(declMod, targetModName) {
					return stats, core.AsErr(common.ErrInvalidData, fmt.Sprintf("#MODULE %q mismatches filename module %q", declMod, targetModName))
				}
			}
			continue
		}
		if strings.EqualFold(col0, "#HDR") {
			if len(fields) < 3 {
				return stats, core.AsErr(common.ErrInvalidData, fmt.Sprintf("CSV line %d: #HDR requires mnemonic and at least one field", lineNum))
			}
			mnem := strings.ToLower(strings.TrimSpace(fields[1]))
			cols := make([]string, 0, len(fields)-2)
			for _, h := range fields[2:] {
				cols = append(cols, strings.TrimSpace(h))
			}
			stats.Headers[mnem] = cols
			continue
		}
		if strings.HasPrefix(col0, "#") {
			continue
		}

		if len(stats.Headers) == 0 {
			return stats, core.AsErr(common.ErrInvalidData, fmt.Sprintf("CSV line %d: missing #HDR declarations before data rows", lineNum))
		}

		mnem := strings.ToLower(col0)
		_, resolvedModName, resolvedMnem, table, ok := resolveBatchEntity(targetMod, targetModName, mnem)
		if !ok || table == nil {
			emitFailedCSVRow(fields, fmt.Sprintf("CSV line %d: unknown entity mnemonic %q in module %s", lineNum, mnem, targetModName))
			continue
		}
		hdr, hasHdr := stats.Headers[mnem]
		if !hasHdr && resolvedModName != "" {
			hdr, hasHdr = stats.Headers[resolvedModName+"."+resolvedMnem]
		}
		if !hasHdr && strings.EqualFold(resolvedModName, targetModName) && resolvedMnem != mnem {
			hdr, hasHdr = stats.Headers[resolvedMnem]
		}
		if !hasHdr {
			emitFailedCSVRow(fields, fmt.Sprintf("CSV line %d: missing #HDR declaration for mnemonic %q", lineNum, mnem))
			continue
		}

		elemPtr, elemSparse, elemTargetID, elemOpDelete, elemRowErr := hydrateEntityFromRow(table, hdr, fields[1:], actor, lineNum)

		attached := false
		for i := len(stack) - 1; i >= 0; i-- {
			if childSliceField, ok := attachChildToParent(stack[i].ptr, elemPtr, table.Type); ok {
				appendSparseChild(stack[i].sparse, childSliceField, elemSparse)
				if elemRowErr != "" && stack[0].rowErr == "" {
					stack[0].rowErr = elemRowErr
				} else if !stack[0].opDelete && elemOpDelete && stack[0].rowErr == "" {
					stack[0].rowErr = "Active=0 on nested child row inside parent upsert is not allowed"
				}
				stack = append(stack[:i+1], stackNode{
					targetModule: resolvedModName,
					mnemonic:     resolvedMnem,
					typ:          table.Type,
					ptr:          elemPtr,
					sparse:       elemSparse,
					targetID:     elemTargetID,
					opDelete:     elemOpDelete,
					rowErr:       elemRowErr,
				})
				curRawRows = append(curRawRows, fields)
				attached = true
				break
			}
		}
		if !attached {
			flushAggregate()
			stack = []stackNode{{
				targetModule: resolvedModName,
				mnemonic:     resolvedMnem,
				typ:          table.Type,
				ptr:          elemPtr,
				sparse:       elemSparse,
				targetID:     elemTargetID,
				opDelete:     elemOpDelete,
				rowErr:       elemRowErr,
			}}
			curRawRows = [][]string{fields}
		}
	}

	flushAggregate()
	flushChunk(true)
	return stats, nil
}

func streamJSONAggregates(
	ctx context.Context,
	filePath string,
	targetMod modules.DomainModule,
	targetModName, entityHint, actor string,
	ndjson bool,
	chunkSize int,
	skipChunks map[int]bool,
	emit func(batchChunk),
) (streamStats, core.Err) {
	stats := streamStats{EntityMnem: entityHint}
	f, err := os.Open(filePath)
	if err != nil {
		return stats, core.AsErr(core.ErrSystem, err.Error())
	}
	defer f.Close()

	dec := json.NewDecoder(bufio.NewReaderSize(f, 64*1024))
	var curChunk []*parsedAggregate
	chunkIdx := 0

	flushChunk := func(force bool) {
		if len(curChunk) == 0 {
			return
		}
		if force || len(curChunk) >= chunkSize {
			if !skipChunks[chunkIdx] {
				emit(batchChunk{Index: chunkIdx, Aggregates: curChunk, EntityMnem: stats.EntityMnem})
			}
			chunkIdx++
			curChunk = nil
		}
	}

	resolveModuleEntityFn := func(mnem string) (*dmodelcore.Table, string, string, core.Err) {
		_, resolvedModName, resolvedMnem, table, found := resolveBatchEntity(targetMod, targetModName, mnem)
		if !found || table == nil {
			if strings.TrimSpace(mnem) == "" {
				return nil, "", "", core.AsErr(common.ErrInvalidData, "missing root entity mnemonic for JSON batch")
			}
			return nil, "", "", core.AsErr(common.ErrInvalidData, fmt.Sprintf("unknown entity mnemonic %q in module %s", mnem, targetModName))
		}
		return table, resolvedModName, resolvedMnem, nil
	}

	decodeOne := func(defaultTable *dmodelcore.Table, defaultModName, defaultMnem string) core.Err {
		if ctx.Err() != nil {
			return nil
		}
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			return core.AsErr(common.ErrInvalidData, fmt.Sprintf("JSON record %d: %v", stats.TotalRecords+1, err))
		}
		stats.TotalRecords++
		if skipChunks[chunkIdx] {
			curChunk = append(curChunk, nil)
			flushChunk(false)
			return nil
		}
		sparseMap, targetID, opDelete, recordMnem, rowErr, sErr := sanitizeRawJSONObjectWithEntity(raw)
		if sErr != nil && rowErr == "" {
			rowErr = fmt.Sprintf("JSON record %d: %v", stats.TotalRecords, sErr)
		}
		table, recModName, mnem := defaultTable, defaultModName, defaultMnem
		if recordMnem != "" {
			resolvedTable, resolvedModName, resolvedMnem, rErr := resolveModuleEntityFn(recordMnem)
			if rErr != nil {
				if rowErr == "" {
					rowErr = rErr.Error()
				}
				if table == nil {
					return rErr
				}
			} else {
				table, recModName, mnem = resolvedTable, resolvedModName, resolvedMnem
			}
		} else if table == nil {
			_, _, _, rErr := resolveModuleEntityFn("")
			return rErr
		}
		if stats.EntityMnem == "" && mnem != "" {
			stats.EntityMnem = mnem
		}
		ptr := reflect.New(table.Type)
		if rowErr == "" {
			cleanBytes, mErr := json.Marshal(sparseMap)
			if mErr != nil {
				rowErr = fmt.Sprintf("JSON record %d: %v", stats.TotalRecords, mErr)
			} else {
				if i, ok := ptr.Interface().(dmodelcore.Initializer); ok {
					if cerr := i.Init(actor, time.Now()); cerr != nil {
						return core.AsErr(common.ErrInvalidData, cerr.Error())
					}
				}
				if i, ok := ptr.Interface().(dmodelcore.VersionedTypeInitializer); ok {
					_, _, qualifiedName := core.GetQualifiedName(table.Type)
					i.InitTypeDetails(qualifiedName, 1)
				}
				if err := json.Unmarshal(cleanBytes, ptr.Interface()); err != nil {
					rowErr = fmt.Sprintf("JSON record %d: %v", stats.TotalRecords, err)
				}
			}
		}
		curChunk = append(curChunk, &parsedAggregate{
			TargetModule:  recModName,
			RootMnemonic:  mnem,
			RootType:      table.Type,
			RootPtr:       ptr,
			SparsePayload: sparseMap,
			TargetID:      targetID,
			OpDelete:      opDelete,
			RowError:      rowErr,
			RawJSON:       raw,
		})
		flushChunk(false)
		return nil
	}

	if ndjson {
		var defaultTable *dmodelcore.Table
		var defaultModName, defaultMnem string
		if strings.TrimSpace(entityHint) != "" {
			t, rmod, rm, cerr := resolveModuleEntityFn(entityHint)
			if cerr != nil {
				return stats, cerr
			}
			defaultTable, defaultModName, defaultMnem = t, rmod, rm
			stats.EntityMnem = rm
		}
		for dec.More() {
			if ctx.Err() != nil {
				return stats, nil
			}
			if cerr := decodeOne(defaultTable, defaultModName, defaultMnem); cerr != nil {
				return stats, cerr
			}
		}
		flushChunk(true)
		return stats, nil
	}

	tok, err := dec.Token()
	if err != nil {
		return stats, core.AsErr(common.ErrInvalidData, err.Error())
	}

	switch delim, ok := tok.(json.Delim); {
	case ok && delim == '[':
		var defaultTable *dmodelcore.Table
		var defaultModName, defaultMnem string
		if strings.TrimSpace(entityHint) != "" {
			t, rmod, rm, cerr := resolveModuleEntityFn(entityHint)
			if cerr != nil {
				return stats, cerr
			}
			defaultTable, defaultModName, defaultMnem = t, rmod, rm
			stats.EntityMnem = rm
		}
		for dec.More() {
			if ctx.Err() != nil {
				return stats, nil
			}
			if cerr := decodeOne(defaultTable, defaultModName, defaultMnem); cerr != nil {
				return stats, cerr
			}
		}
		_, _ = dec.Token()
	case ok && delim == '{':
		mnem := entityHint
		foundRecords := false
		for dec.More() {
			keyTok, kErr := dec.Token()
			if kErr != nil {
				return stats, core.AsErr(common.ErrInvalidData, kErr.Error())
			}
			key, _ := keyTok.(string)
			switch strings.ToLower(key) {
			case "module":
				var modVal string
				if err := dec.Decode(&modVal); err != nil {
					return stats, core.AsErr(common.ErrInvalidData, err.Error())
				}
				if modVal != "" && !strings.EqualFold(modVal, targetModName) {
					return stats, core.AsErr(common.ErrInvalidData, fmt.Sprintf("envelope module %q mismatches filename module %q", modVal, targetModName))
				}
			case "entity":
				var entVal string
				if err := dec.Decode(&entVal); err != nil {
					return stats, core.AsErr(common.ErrInvalidData, err.Error())
				}
				if entVal != "" {
					mnem = strings.ToLower(strings.TrimSpace(entVal))
				}
			case "records":
				foundRecords = true
				arrTok, aErr := dec.Token()
				if aErr != nil {
					return stats, core.AsErr(common.ErrInvalidData, aErr.Error())
				}
				if ad, isDelim := arrTok.(json.Delim); !isDelim || ad != '[' {
					return stats, core.AsErr(common.ErrInvalidData, "envelope 'records' must be a JSON array")
				}
				var defaultTable *dmodelcore.Table
				var resolvedModName, resolvedMnem string
				if strings.TrimSpace(mnem) != "" {
					t, rmod, rm, cerr := resolveModuleEntityFn(mnem)
					if cerr != nil {
						return stats, cerr
					}
					defaultTable, resolvedModName, resolvedMnem = t, rmod, rm
					stats.EntityMnem = resolvedMnem
				}
				for dec.More() {
					if ctx.Err() != nil {
						return stats, nil
					}
					if cerr := decodeOne(defaultTable, resolvedModName, resolvedMnem); cerr != nil {
						return stats, cerr
					}
				}
				_, _ = dec.Token()
			default:
				var skip json.RawMessage
				if err := dec.Decode(&skip); err != nil {
					return stats, core.AsErr(common.ErrInvalidData, err.Error())
				}
			}
		}
		if !foundRecords {
			return stats, core.AsErr(common.ErrInvalidData, "JSON object envelope missing 'records' array")
		}
		_, _ = dec.Token()
	default:
		return stats, core.AsErr(common.ErrInvalidData, "JSON batch file must start with '[' or '{'")
	}

	flushChunk(true)
	return stats, nil
}

func isSystemControlledField(name string) bool {
	norm := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(name), "_", ""))
	switch norm {
	case "createdat", "createdby", "lastupdatedat", "lastupdatedby",
		"version", "typename", "typeversion", "tenant", "tenantid",
		"active", "deactivatedon":
		return true
	default:
		return false
	}
}

func hasSystemControlledSegment(path string) bool {
	for _, seg := range strings.Split(path, ".") {
		if isSystemControlledField(seg) {
			return true
		}
	}
	return false
}

func parseIDValue(v any) (uint64, bool, error) {
	switch tv := v.(type) {
	case nil:
		return 0, true, nil
	case uint64:
		return tv, tv == 0, nil
	case int64:
		if tv == 0 {
			return 0, true, nil
		}
		if tv > 0 {
			return uint64(tv), false, nil
		}
		return 0, false, fmt.Errorf("invalid negative Id %d", tv)
	case int:
		if tv == 0 {
			return 0, true, nil
		}
		if tv > 0 {
			return uint64(tv), false, nil
		}
		return 0, false, fmt.Errorf("invalid negative Id %d", tv)
	case float64:
		if tv == 0 {
			return 0, true, nil
		}
		if tv > 0 && float64(uint64(tv)) == tv {
			return uint64(tv), false, nil
		}
		return 0, false, fmt.Errorf("invalid Id value %v", tv)
	case json.Number:
		s := strings.TrimSpace(tv.String())
		if s == "" || s == "0" {
			return 0, true, nil
		}
		n, err := strconv.ParseUint(s, 10, 64)
		if err != nil {
			return 0, false, fmt.Errorf("invalid Id value %q", tv.String())
		}
		return n, n == 0, nil
	case string:
		s := strings.TrimSpace(tv)
		if s == "" || s == "0" {
			return 0, true, nil
		}
		n, err := strconv.ParseUint(s, 10, 64)
		if err != nil {
			return 0, false, fmt.Errorf("invalid Id value %q", tv)
		}
		return n, n == 0, nil
	default:
		return 0, false, fmt.Errorf("invalid Id value %v", v)
	}
}

func parseActiveFlag(v any) (bool, error) {
	switch tv := v.(type) {
	case nil:
		return false, nil
	case bool:
		return !tv, nil
	case json.Number:
		n, err := tv.Int64()
		if err != nil {
			return false, fmt.Errorf("invalid Active value %q", tv.String())
		}
		switch n {
		case 0:
			return true, nil
		case 1:
			return false, nil
		default:
			return false, fmt.Errorf("invalid Active value %d (expected 0/1 or false/true)", n)
		}
	case float64:
		switch tv {
		case 0:
			return true, nil
		case 1:
			return false, nil
		default:
			return false, fmt.Errorf("invalid Active value %v (expected 0/1 or false/true)", tv)
		}
	case int64:
		if tv == 0 {
			return true, nil
		}
		if tv == 1 {
			return false, nil
		}
		return false, fmt.Errorf("invalid Active value %d", tv)
	case int:
		if tv == 0 {
			return true, nil
		}
		if tv == 1 {
			return false, nil
		}
		return false, fmt.Errorf("invalid Active value %d", tv)
	case string:
		s := strings.ToLower(strings.TrimSpace(tv))
		switch s {
		case "", "1", "true", "t", "yes", "y":
			return false, nil
		case "0", "false", "f", "no", "n":
			return true, nil
		default:
			return false, fmt.Errorf("invalid Active value %q (expected 0/1 or false/true)", tv)
		}
	default:
		return false, fmt.Errorf("invalid Active value %v", v)
	}
}

func extractUint64ID(m map[string]any) uint64 {
	if m == nil {
		return 0
	}
	for _, key := range []string{"Id", "id", "ID"} {
		if raw, ok := m[key]; ok && raw != nil {
			switch tv := raw.(type) {
			case uint64:
				return tv
			case int64:
				if tv > 0 {
					return uint64(tv)
				}
			case int:
				if tv > 0 {
					return uint64(tv)
				}
			case float64:
				if tv > 0 {
					return uint64(tv)
				}
			case json.Number:
				if n, err := strconv.ParseUint(strings.TrimSpace(tv.String()), 10, 64); err == nil {
					return n
				}
			case string:
				if n, err := strconv.ParseUint(strings.TrimSpace(tv), 10, 64); err == nil {
					return n
				}
			}
		}
	}
	return 0
}

// resolveBatchEntity resolves an entity mnemonic or <module>.<entity> reference against
// the batch file's target module, or against "core" when explicitly prefixed with "core.".
func resolveBatchEntity(targetMod modules.DomainModule, targetModName, mnem string) (modules.DomainModule, string, string, *dmodelcore.Table, bool) {
	mnem = strings.ToLower(strings.TrimSpace(mnem))
	if mnem == "" {
		return nil, "", "", nil, false
	}
	if modPrefix, entPart, hasDot := strings.Cut(mnem, "."); hasDot {
		modPrefix = strings.TrimSpace(modPrefix)
		entPart = strings.TrimSpace(entPart)
		if strings.EqualFold(modPrefix, targetModName) {
			rm, tbl, ok := resolveModuleEntity(targetMod, entPart)
			return targetMod, targetModName, rm, tbl, ok
		}
		if strings.EqualFold(modPrefix, "core") {
			coreMod, cerr := modules.GetModule("core")
			if cerr != nil || coreMod == nil {
				return nil, "", "", nil, false
			}
			rm, tbl, ok := resolveModuleEntity(coreMod, entPart)
			return coreMod, "core", rm, tbl, ok
		}
		return nil, "", "", nil, false
	}
	rm, tbl, ok := resolveModuleEntity(targetMod, mnem)
	return targetMod, targetModName, rm, tbl, ok
}

func resolveModuleEntity(targetMod modules.DomainModule, mnem string) (string, *dmodelcore.Table, bool) {
	mnem = strings.ToLower(strings.TrimSpace(mnem))
	if targetMod == nil || mnem == "" {
		return "", nil, false
	}
	entitiesMap := targetMod.GetEntitiesMap()
	if entityName, ok := entitiesMap[mnem]; ok {
		if table := targetMod.GetEntityDefinition(entityName); table != nil {
			return mnem, table, true
		}
	}
	for k, entityName := range entitiesMap {
		if strings.EqualFold(k, mnem) || strings.EqualFold(entityName, mnem) {
			if table := targetMod.GetEntityDefinition(entityName); table != nil {
				return k, table, true
			}
		}
	}
	if table := targetMod.GetEntityDefinition(mnem); table != nil {
		return mnem, table, true
	}
	return "", nil, false
}

func sanitizeRawJSONObject(raw json.RawMessage) (map[string]any, uint64, bool, string, error) {
	sparseMap, targetID, opDelete, _, rowErr, err := sanitizeRawJSONObjectWithEntity(raw)
	return sparseMap, targetID, opDelete, rowErr, err
}

// hasNonIDPayloadFields reports whether any user payload key other than Id remains in m.
// Active, batch envelope keys (_e, _module, _entity, _mnemonic, _error), and system-controlled
// metadata fields are already stripped before this check runs.
func hasNonIDPayloadFields(m map[string]any) bool {
	for k := range m {
		if !strings.EqualFold(strings.TrimSpace(k), "id") {
			return true
		}
	}
	return false
}

func sanitizeRawJSONObjectWithEntity(raw json.RawMessage) (map[string]any, uint64, bool, string, string, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var obj map[string]any
	if err := dec.Decode(&obj); err != nil {
		return nil, 0, false, "", "", err
	}
	if obj == nil {
		obj = make(map[string]any)
	}
	var recordMod string
	if s, ok := obj["_module"].(string); ok && strings.TrimSpace(s) != "" {
		recordMod = strings.ToLower(strings.TrimSpace(s))
	}
	var recordMnem string
	for _, key := range []string{"_e", "_entity", "_mnemonic"} {
		if s, ok := obj[key].(string); ok && strings.TrimSpace(s) != "" {
			recordMnem = strings.ToLower(strings.TrimSpace(s))
			break
		}
	}
	if recordMod != "" && recordMnem != "" && !strings.Contains(recordMnem, ".") {
		recordMnem = recordMod + "." + recordMnem
	}
	opDelete, nestedDelete, rowErr := sanitizeJSONMapInPlace(obj, 0)
	targetID := extractUint64ID(obj)
	if opDelete && targetID == 0 && rowErr == "" {
		rowErr = "Active=0 (delete) requires a positive Id"
	} else if opDelete && (hasNonIDPayloadFields(obj) || nestedDelete) && rowErr == "" {
		rowErr = "Active=0 (delete) cannot include other fields or nested records; provide only Id and Active"
	} else if !opDelete && nestedDelete && rowErr == "" {
		rowErr = "Active=0 on nested child object inside parent upsert is not allowed"
	}
	return obj, targetID, opDelete, recordMnem, rowErr, nil
}

func sanitizeJSONMapInPlace(m map[string]any, depth int) (opDelete bool, nestedDelete bool, rowErr string) {
	for k, v := range m {
		cleanKey := strings.TrimSpace(k)
		if strings.EqualFold(cleanKey, "_e") || strings.EqualFold(cleanKey, "_error") || strings.EqualFold(cleanKey, "_module") || strings.EqualFold(cleanKey, "_entity") || strings.EqualFold(cleanKey, "_mnemonic") {
			delete(m, k)
			continue
		}
		norm := strings.ToLower(strings.ReplaceAll(cleanKey, "_", ""))
		if norm == "active" {
			delete(m, k)
			isDel, err := parseActiveFlag(v)
			if err != nil {
				if rowErr == "" {
					rowErr = err.Error()
				}
			} else if isDel {
				if depth == 0 {
					opDelete = true
				} else {
					nestedDelete = true
				}
			}
			continue
		}
		if isSystemControlledField(k) {
			delete(m, k)
			continue
		}
		if strings.EqualFold(cleanKey, "id") {
			idVal, isZero, idErr := parseIDValue(v)
			if idErr != nil {
				delete(m, k)
				if rowErr == "" {
					rowErr = idErr.Error()
				}
				continue
			}
			if isZero {
				delete(m, k)
				continue
			}
			m[k] = idVal
			continue
		}
		switch child := v.(type) {
		case map[string]any:
			cd, cnd, cerr := sanitizeJSONMapInPlace(child, depth+1)
			if cd || cnd {
				nestedDelete = true
			}
			if cerr != "" && rowErr == "" {
				rowErr = cerr
			}
		case []any:
			for _, elem := range child {
				if cm, ok := elem.(map[string]any); ok {
					cd, cnd, cerr := sanitizeJSONMapInPlace(cm, depth+1)
					if cd || cnd {
						nestedDelete = true
					}
					if cerr != "" && rowErr == "" {
						rowErr = cerr
					}
				}
			}
		}
	}
	return opDelete, nestedDelete, rowErr
}

func hydrateEntityFromRow(table *dmodelcore.Table, hdr []string, values []string, actor string, lineNum int) (reflect.Value, map[string]any, uint64, bool, string) {
	ptr := reflect.New(table.Type)
	if i, ok := ptr.Interface().(dmodelcore.Initializer); ok {
		if cerr := i.Init(actor, time.Now()); cerr != nil {
			return ptr, nil, 0, false, fmt.Sprintf("CSV line %d: init %s: %v", lineNum, table.TypeName, cerr)
		}
	}
	if i, ok := ptr.Interface().(dmodelcore.VersionedTypeInitializer); ok {
		_, _, qualifiedName := core.GetQualifiedName(table.Type)
		i.InitTypeDetails(qualifiedName, 1)
	}

	structVal := ptr.Elem()
	sparse := make(map[string]any)
	var opDelete bool
	var rowErr string
	recordRowErr := func(msg string) {
		if rowErr == "" {
			rowErr = msg
		}
	}

	for idx, colPath := range hdr {
		if idx >= len(values) {
			break
		}
		rawVal := strings.TrimSpace(values[idx])
		if rawVal == "" || colPath == "" {
			continue
		}
		segs := strings.Split(colPath, ".")
		lastNorm := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(segs[len(segs)-1]), "_", ""))
		if lastNorm == "active" {
			isDel, err := parseActiveFlag(rawVal)
			if err != nil {
				recordRowErr(fmt.Sprintf("CSV line %d: %v", lineNum, err))
			} else if isDel {
				if len(segs) == 1 {
					opDelete = true
				} else {
					recordRowErr(fmt.Sprintf("CSV line %d: Active=0 on nested field %q is not allowed", lineNum, colPath))
				}
			}
			continue
		}
		// Ignore system-controlled metadata fields cleanly so tenants can never overwrite them.
		if hasSystemControlledSegment(colPath) {
			continue
		}
		// Empty or 0 Id designates a new record; reject negative/non-numeric Ids per-row.
		if strings.EqualFold(colPath, "id") {
			_, isZero, idErr := parseIDValue(rawVal)
			if idErr != nil {
				recordRowErr(fmt.Sprintf("CSV line %d: %v", lineNum, idErr))
				continue
			}
			if isZero {
				continue
			}
		}
		canonicalParts, typedVal, err := setFieldByPath(structVal, colPath, rawVal)
		if err != nil {
			recordRowErr(fmt.Sprintf("CSV line %d: %s.%s=%q: %v", lineNum, table.TypeName, colPath, rawVal, err))
			continue
		}
		if len(canonicalParts) > 0 && strings.EqualFold(canonicalParts[len(canonicalParts)-1], "id") {
			_, isZero, idErr := parseIDValue(typedVal)
			if idErr != nil {
				recordRowErr(fmt.Sprintf("CSV line %d: %v", lineNum, idErr))
				continue
			}
			if isZero {
				continue
			}
		}
		setSparsePath(sparse, canonicalParts, typedVal)
	}
	return ptr, sparse, extractUint64ID(sparse), opDelete, rowErr
}

func setSparsePath(root map[string]any, parts []string, val any) {
	if len(parts) == 0 {
		return
	}
	cur := root
	for i := 0; i < len(parts)-1; i++ {
		next, ok := cur[parts[i]].(map[string]any)
		if !ok {
			next = make(map[string]any)
			cur[parts[i]] = next
		}
		cur = next
	}
	cur[parts[len(parts)-1]] = val
}

func appendSparseChild(parentSparse map[string]any, sliceField string, childSparse map[string]any) {
	if parentSparse == nil || sliceField == "" || childSparse == nil {
		return
	}
	existing, _ := parentSparse[sliceField].([]map[string]any)
	parentSparse[sliceField] = append(existing, childSparse)
}

func setFieldByPath(root reflect.Value, path, rawVal string) ([]string, any, error) {
	parts := strings.Split(path, ".")
	canonicalParts := make([]string, 0, len(parts))
	cur := root
	for i, part := range parts {
		for cur.Kind() == reflect.Pointer {
			if cur.IsNil() {
				cur.Set(reflect.New(cur.Type().Elem()))
			}
			cur = cur.Elem()
		}
		if cur.Kind() != reflect.Struct {
			return nil, nil, fmt.Errorf("cannot traverse non-struct at %q", part)
		}
		f, canonicalName := findFieldCaseInsensitive(cur, part)
		if !f.IsValid() || !f.CanSet() {
			return nil, nil, fmt.Errorf("unknown or unsettable field %q", part)
		}
		canonicalParts = append(canonicalParts, canonicalName)
		if i == len(parts)-1 {
			val, err := assignStringValue(f, rawVal)
			return canonicalParts, val, err
		}
		cur = f
	}
	return canonicalParts, nil, nil
}

func findFieldCaseInsensitive(v reflect.Value, name string) (reflect.Value, string) {
	if f := v.FieldByName(name); f.IsValid() {
		return f, name
	}
	t := v.Type()
	for i := 0; i < t.NumField(); i++ {
		if strings.EqualFold(t.Field(i).Name, name) {
			return v.Field(i), t.Field(i).Name
		}
	}
	return reflect.Value{}, ""
}

func assignStringValue(f reflect.Value, raw string) (any, error) {
	if f.Kind() == reflect.Pointer {
		elemPtr := reflect.New(f.Type().Elem())
		val, err := assignStringValue(elemPtr.Elem(), raw)
		if err != nil {
			return nil, err
		}
		f.Set(elemPtr)
		return val, nil
	}

	if f.Type() == reflect.TypeFor[time.Time]() {
		t, err := parseFlexibleTime(raw)
		if err != nil {
			return nil, err
		}
		f.Set(reflect.ValueOf(t))
		return t, nil
	}

	if f.Type() == reflect.TypeFor[json.RawMessage]() || f.Type().Name() == "JSON" {
		if !json.Valid([]byte(raw)) {
			return nil, fmt.Errorf("invalid JSON value")
		}
		if f.Kind() == reflect.Map {
			var m map[string]any
			if err := json.Unmarshal([]byte(raw), &m); err != nil {
				return nil, fmt.Errorf("invalid JSON map value: %w", err)
			}
			nv := reflect.ValueOf(m)
			if nv.Type() != f.Type() {
				nv = nv.Convert(f.Type())
			}
			f.Set(nv)
			return m, nil
		}
		b := []byte(raw)
		f.SetBytes(b)
		return json.RawMessage(b), nil
	}

	switch f.Kind() {
	case reflect.String:
		f.SetString(raw)
		return raw, nil
	case reflect.Bool:
		b, err := strconv.ParseBool(raw)
		if err != nil {
			return nil, err
		}
		f.SetBool(b)
		return b, nil
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		n, err := strconv.ParseInt(raw, 10, 64)
		if err != nil {
			return nil, err
		}
		f.SetInt(n)
		return n, nil
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		n, err := strconv.ParseUint(raw, 10, 64)
		if err != nil {
			return nil, err
		}
		f.SetUint(n)
		return n, nil
	case reflect.Float32, reflect.Float64:
		fl, err := strconv.ParseFloat(raw, 64)
		if err != nil {
			return nil, err
		}
		f.SetFloat(fl)
		return fl, nil
	default:
		if f.Kind() == reflect.Slice && f.Type().Elem().Kind() == reflect.Uint8 {
			b := []byte(raw)
			f.SetBytes(b)
			return b, nil
		}
		return nil, fmt.Errorf("unsupported field kind %s", f.Kind())
	}
}

func parseFlexibleTime(raw string) (time.Time, error) {
	layouts := []string{
		time.RFC3339Nano,
		time.RFC3339,
		"2006-01-02 15:04:05",
		"2006-01-02",
	}
	for _, layout := range layouts {
		if t, err := time.Parse(layout, raw); err == nil {
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("invalid time %q", raw)
}

func attachChildToParent(parentPtr, childPtr reflect.Value, childType reflect.Type) (string, bool) {
	return attachChildToStructValue(parentPtr.Elem(), childPtr, childType)
}

func attachChildToStructValue(structVal, childPtr reflect.Value, childType reflect.Type) (string, bool) {
	pt := structVal.Type()
	for i := 0; i < pt.NumField(); i++ {
		sf := pt.Field(i)
		if !sf.IsExported() || sf.Type.Kind() != reflect.Slice {
			continue
		}
		elemType := sf.Type.Elem()
		isPtrSlice := elemType.Kind() == reflect.Pointer
		if isPtrSlice {
			elemType = elemType.Elem()
		}
		if elemType == childType {
			fieldVal := structVal.Field(i)
			if isPtrSlice {
				fieldVal.Set(reflect.Append(fieldVal, childPtr))
			} else {
				fieldVal.Set(reflect.Append(fieldVal, childPtr.Elem()))
			}
			return sf.Name, true
		}
	}
	for i := 0; i < pt.NumField(); i++ {
		sf := pt.Field(i)
		if !sf.IsExported() || !sf.Anonymous {
			continue
		}
		fv := structVal.Field(i)
		if fv.Kind() == reflect.Pointer {
			if fv.IsNil() {
				continue
			}
			fv = fv.Elem()
		}
		if fv.Kind() == reflect.Struct {
			if name, ok := attachChildToStructValue(fv, childPtr, childType); ok {
				return name, true
			}
		}
	}
	return "", false
}

func saveBatchRun(ctx context.Context, batchMod modules.DomainModule, run *batchmodel.BatchRun) *batchmodel.BatchRun {
	body, err := json.Marshal(run)
	if err != nil {
		logger.Error(MODULE_NAME, "BATCH_FILE_FAILED", ctx, run.FileName, err)
		return run
	}
	saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	resp := modbase.Process(saveCtx, batchMod, &modules.Request{
		Method: http.MethodPost,
		Path:   "/br",
		Body:   body,
	})
	if resp == nil || resp.Error != nil {
		if resp != nil && resp.Error != nil {
			logger.Error(MODULE_NAME, "BATCH_FILE_FAILED", saveCtx, run.FileName, resp.Error)
		}
		return run
	}
	if saved, count, _ := modules.Extract[batchmodel.BatchRun](resp.Payload); count > 0 {
		return saved[0]
	}
	return run
}

type streamingErrWriter struct {
	mu             sync.Mutex
	targetPath     string
	Path           string
	isJSON         bool
	isRecovery     bool
	modName        string
	execID         string
	headers        map[string][]string
	writtenHeaders map[string]string
	entityMnem     string
	file           *os.File
	buf            *bufio.Writer
	csvWriter      *csv.Writer
	wroteHeader    bool
}

func newStreamingErrWriter(targetPath string, isJSON bool, modName, execID string, isRecovery bool) *streamingErrWriter {
	return &streamingErrWriter{
		targetPath:     targetPath,
		isJSON:         isJSON,
		isRecovery:     isRecovery,
		modName:        modName,
		execID:         execID,
		headers:        make(map[string][]string),
		writtenHeaders: make(map[string]string),
	}
}

func (w *streamingErrWriter) SetHeaders(headers map[string][]string, entityMnem string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(headers) > 0 {
		for k, v := range headers {
			w.headers[k] = v
		}
	}
	if w.entityMnem == "" && entityMnem != "" {
		w.entityMnem = entityMnem
	}
}

func (w *streamingErrWriter) WriteFailed(failed []*failedAggregate) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(failed) == 0 {
		return nil
	}
	if w.file == nil {
		openPath := w.targetPath
		flags := os.O_CREATE | os.O_WRONLY | os.O_TRUNC
		if w.isRecovery {
			flags = os.O_CREATE | os.O_WRONLY | os.O_APPEND
			if st, err := os.Stat(openPath); err == nil && st.Size() > 0 {
				w.wroteHeader = true
			}
		} else if _, err := os.Stat(openPath); err == nil {
			ext := filepath.Ext(openPath)
			openPath = strings.TrimSuffix(openPath, ext) + "_" + w.execID + ext
		}
		f, err := os.OpenFile(openPath, flags, 0o644)
		if err != nil {
			return err
		}
		w.file = f
		w.buf = bufio.NewWriter(f)
		if abs, err := filepath.Abs(openPath); err == nil {
			w.Path = abs
		} else {
			w.Path = openPath
		}
		if !w.isJSON {
			w.csvWriter = csv.NewWriter(w.buf)
		}
	}

	if w.isJSON {
		for _, fa := range failed {
			if fa == nil || fa.Agg == nil || len(fa.Agg.RawJSON) == 0 {
				continue
			}
			var obj map[string]any
			dec := json.NewDecoder(bytes.NewReader(fa.Agg.RawJSON))
			dec.UseNumber()
			if err := dec.Decode(&obj); err == nil && obj != nil {
				obj["_error"] = fa.Error
				if b, mErr := json.Marshal(obj); mErr == nil {
					_, _ = w.buf.Write(b)
				} else {
					_, _ = w.buf.Write(fa.Agg.RawJSON)
				}
			} else {
				wrapped, _ := json.Marshal(map[string]any{
					"_error": fa.Error,
					"_raw":   string(fa.Agg.RawJSON),
				})
				_, _ = w.buf.Write(wrapped)
			}
			_ = w.buf.WriteByte('\n')
		}
		return w.buf.Flush()
	}

	if !w.wroteHeader {
		if w.modName != "" {
			_ = w.csvWriter.Write([]string{"#MODULE", w.modName})
		}
		for mnem, cols := range w.headers {
			row := append([]string{"#HDR", mnem}, cols...)
			_ = w.csvWriter.Write(row)
			w.writtenHeaders[mnem] = strings.Join(cols, ",")
		}
		w.wroteHeader = true
	} else if len(w.writtenHeaders) > 0 {
		for mnem, cols := range w.headers {
			sig := strings.Join(cols, ",")
			if prevSig, ok := w.writtenHeaders[mnem]; !ok || prevSig != sig {
				row := append([]string{"#HDR", mnem}, cols...)
				_ = w.csvWriter.Write(row)
				w.writtenHeaders[mnem] = sig
			}
		}
	}
	for _, fa := range failed {
		if fa == nil || fa.Agg == nil {
			continue
		}
		_ = w.csvWriter.Write([]string{"#ERR", strings.ReplaceAll(fa.Error, "\n", " ")})
		for _, row := range fa.Agg.RawRows {
			_ = w.csvWriter.Write(row)
		}
	}
	w.csvWriter.Flush()
	return w.buf.Flush()
}

func (w *streamingErrWriter) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.file == nil {
		return nil
	}
	if w.csvWriter != nil {
		w.csvWriter.Flush()
	}
	if w.buf != nil {
		_ = w.buf.Flush()
	}
	return w.file.Close()
}

func checkpointPath(procPath string) string {
	return procPath + ".ckpt"
}

func loadCheckpoint(path string) checkpointState {
	state := checkpointState{Completed: make(map[int]bool)}
	f, err := os.Open(path)
	if err != nil {
		return state
	}
	defer f.Close()

	sc := bufio.NewScanner(f)
	for sc.Scan() {
		parts := strings.Split(strings.TrimSpace(sc.Text()), ",")
		if len(parts) != 3 {
			continue
		}
		idx, e1 := strconv.Atoi(parts[0])
		ok, e2 := strconv.Atoi(parts[1])
		fail, e3 := strconv.Atoi(parts[2])
		if e1 != nil || e2 != nil || e3 != nil || state.Completed[idx] {
			continue
		}
		state.Completed[idx] = true
		state.Success += uint64(ok)
		state.Fail += uint64(fail)
	}
	return state
}

func appendCheckpoint(path string, chunkIdx, success, fail int) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = fmt.Fprintf(f, "%d,%d,%d\n", chunkIdx, success, fail)
}

func computeFileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()

	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func moveFileUnique(src, dst, uniqueSuffix string) string {
	target := dst
	if _, err := os.Stat(target); err == nil {
		ext := filepath.Ext(dst)
		base := strings.TrimSuffix(dst, ext)
		if uniqueSuffix == "" {
			uniqueSuffix = fmt.Sprintf("%d", time.Now().UnixNano())
		}
		target = fmt.Sprintf("%s_%s%s", base, uniqueSuffix, ext)
	}
	if err := os.Rename(src, target); err != nil {
		// Cross-device fallback if needed, never deleting an existing destination.
		if in, oErr := os.Open(src); oErr == nil {
			if out, cErr := os.Create(target); cErr == nil {
				_, cpErr := io.Copy(out, in)
				_ = out.Close()
				_ = in.Close()
				if cpErr == nil {
					_ = os.Remove(src)
					return target
				}
			} else {
				_ = in.Close()
			}
		}
		return src
	}
	return target
}
