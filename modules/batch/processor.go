package batch

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"valluvapp/common"
	"valluvapp/core"
	"valluvapp/dmodels/batchmodel"
	"valluvapp/modules"
)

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

// ParsedAggregate, BatchChunk, ChunkResult, FailedAggregate, StreamStats, and StreamingErrWriter
// expose batch streaming types cleanly for centralized vapp_test unit tests.
type (
	ParsedAggregate    = parsedAggregate
	BatchChunk         = batchChunk
	ChunkResult        = chunkResult
	FailedAggregate    = failedAggregate
	StreamStats        = streamStats
	StreamingErrWriter = streamingErrWriter
)

// ParseBatchFilename parses <module>[-<entity>]-<timestamp>.<ext> filenames (exposed for vapp_test).
func ParseBatchFilename(fileName string) (moduleName, entityHint string, ok bool) {
	return parseBatchFilename(fileName)
}

// IsTenantModuleLicensed reports whether modName is licensed for cfg (exposed for vapp_test).
func IsTenantModuleLicensed(cfg core.TenantConfig, modName string) bool {
	return isTenantModuleLicensed(cfg, modName)
}

// StreamCSVAggregates streams hierarchical CSV aggregates into fixed-size chunks (exposed for vapp_test).
func StreamCSVAggregates(
	ctx context.Context,
	filePath string,
	targetMod modules.DomainModule,
	targetModName, actor string,
	chunkSize int,
	skipChunks map[int]bool,
	emit func(BatchChunk),
) (StreamStats, core.Err) {
	return streamCSVAggregates(ctx, filePath, targetMod, targetModName, actor, chunkSize, skipChunks, emit)
}

// StreamJSONAggregates streams JSON/NDJSON aggregates into fixed-size chunks (exposed for vapp_test).
func StreamJSONAggregates(
	ctx context.Context,
	filePath string,
	targetMod modules.DomainModule,
	targetModName, entityHint, actor string,
	ndjson bool,
	chunkSize int,
	skipChunks map[int]bool,
	emit func(BatchChunk),
) (StreamStats, core.Err) {
	return streamJSONAggregates(ctx, filePath, targetMod, targetModName, entityHint, actor, ndjson, chunkSize, skipChunks, emit)
}

// ProcessChunk executes upserts and soft-deletes for a parsed batch chunk (exposed for vapp_test).
func ProcessChunk(ctx context.Context, targetMod modules.DomainModule, targetModName string, ch BatchChunk) ChunkResult {
	return processChunk(ctx, targetMod, targetModName, ch)
}

// NewStreamingErrWriter creates a streaming .err.csv / .err.ndjson writer (exposed for vapp_test).
func NewStreamingErrWriter(targetPath string, isJSON bool, modName, execID string, isRecovery bool) *StreamingErrWriter {
	return newStreamingErrWriter(targetPath, isJSON, modName, execID, isRecovery)
}
