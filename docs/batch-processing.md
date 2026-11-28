# Offline Batch Processing Engine (`modules/batch` & `runbatch`)

## Overview
The batch subsystem (`dmodels/batchmodel`, `modules/batch`, `runner/cmdrunbatch.go`) provides tenant-isolated, streaming mass ingestion for hierarchical CSV, JSON, and NDJSON files.

Batch execution runs **strictly offline** via the `runbatch` CLI runner (`vapps runbatch`), keeping online `thesvcs` nodes stateless with read-only tenant deployment mounts. Online REST inspection of batch run ledgers remains available via `GET /api/:mnemonic/s/batch/br`.

---

## 1. Directory Lifecycle & Tenant Isolation

All batch files are anchored strictly under `<VAPP_TENANT_DIR>/<mnemonic>/batch/`:

```text
<VAPP_TENANT_DIR>/<mnemonic>/batch/
├── incoming/     # Drop zone for new files to be claimed
├── processing/   # Active in-flight files and .ckpt checkpoint files
├── finished/     # Completed or partial runs
└── failed/       # Malformed, unlicensed, fully failed files, and .err.csv / .err.ndjson replay files
```

* **Atomic Claiming**: Files in `incoming/` are moved atomically via `os.Rename` into `processing/` before parsing.
* **Crash / Interrupt Recovery**: On startup, `ProcessTenantBatchDir` scans `processing/` first (excluding files already tracked in `activeProcessingFiles`) and resumes from any existing `.ckpt` checkpoint file.
* **Tenant Audit Context**: All batch mutations run under the tenant's default admin identity (`core.WithUserId(ctx, cfg.Mnemonic)`), ensuring row-level `tenant_id` isolation and audit trails (`CreatedBy` / `LastUpdatedBy`).

---

## 2. Filename Routing & Module License Gating

Batch files follow the naming convention:

```text
<module>-<timestamp>.(csv|json|ndjson|jsonl)
```

* Optional `<entity>` token (e.g., `<module>-<entity>-<timestamp>.json`) or `-entity` CLI flag identifies the root entity for bare JSON array files without an envelope.
* **Fail-Fast License Check**: Before parsing, the processor verifies that `<module>` is enabled in the tenant's configuration (`TenantConfig.Modules`). Unlicensed or unrecognized module files fail immediately to `failed/` and are recorded in `batch.batch_run`.
* **Deduplication (`FileHash`)**: Each file is SHA-256 hashed; previously `COMPLETED` hashes are skipped unless `-force` is passed.

---

## 3. Supported Streaming Input Formats

Both CSV and JSON parsers operate in **$O(1)$ per-record memory** by streaming root aggregates into fixed-size chunks.

### A. Hierarchical CSV (`.csv`)
* Supports heterogeneous-width rows (`FieldsPerRecord = -1`).
* Schema headers are declared inline using `#HDR,<mnemonic>,<field1>,<field2>,...`.
* A pre-order stack assembler groups each root aggregate together with its child/nested rows before emitting it as a single `parsedAggregate`.
* Dot-path columns hydrate `BelongsTo` references; `coremodel.JSON` map columns are parsed natively.

### B. Streaming JSON & NDJSON (`.json`, `.ndjson`, `.jsonl`)
* Streams via `encoding/json.Decoder` (`json.RawMessage` per element).
* Supports envelope objects (`{"module": "...", "entity": "...", "records": [...]}`), bare JSON arrays `[...]`, and newline-delimited JSON objects.

### C. Self-Contained Domain Files (`core.<mnem>` & `"_e"`)
* Domain batch files can embed prerequisite `core` records (such as users, categories, or reference data) using `core.<mnem>` in CSV `#HDR`/rows or `"_e": "core.<mnem>"` in JSON (internal routing keys `"_e"`, `"_entity"`, `"_mnemonic"`, `"_module"` are stripped before persistence).
* Arbitrary cross-domain prefixes outside `core` and the file's target module are rejected.

---

## 4. Persistence Semantics, Natural Keys & Soft-Deletes

Every aggregate executes through the standard `modules/base` pipeline, inheriting all tenant hooks, validations, OCC checks, and multi-tenant boundaries:

* **Natural-Key Resolution**: When `Id == 0` on `BelongsTo` or `ManyToMany` references, the pipeline resolves existing records via `HasUnique` natural keys and binds unset ancestor `BelongsTo` fields automatically.
* **Explicit Delete Routing (`Active=0` / `Active=false`)**: Root rows with `Id > 0` and `Active=0`/`false` route to HTTP `DELETE` (soft-delete with `IncludeDeleted=true` idempotency). Any delete row carrying extra non-`Id`/`Active` payload fields is rejected as a per-row error to prevent silent data loss.

---

## 5. Parallel Chunk Fan-Out, Barriers & Checkpointing

* **Bounded Worker Pool**: Root aggregates are grouped into chunks (`-chunkSize`, default `50`) and executed across a bounded worker pool (`-workers`, default `4`).
* **Chunk-Boundary Barriers**: `streamAndExecuteChunks` drains in-flight workers whenever `(TargetModule, RootMnemonic)` transitions, guaranteeing prerequisite entities commit before dependent aggregates execute while keeping homogeneous chunks parallel.
* **Single Fan-In Ledger Updates**: A single aggregator updates `batchmodel.BatchRun` (`TotalLines`, `TotalRecords`, `SuccessCount`, `FailCount`, `Status`, `ErrorFilePath`, `Summary`) per completed chunk, avoiding optimistic-lock `Version` collisions.
* **Error Replay Files**: Failed rows are written cleanly to self-contained `.err.csv` or `.err.ndjson` files in `failed/` so operators can fix and re-drop only failed records.
* **Graceful Shutdown (`SIGINT` / `SIGTERM`)**: `runbatch` traps termination signals, allows in-flight chunks to finish under a bounded `context.WithoutCancel(ctx)` window before updating `.ckpt`, marks the run `INTERRUPTED`, leaves the file + `.ckpt` in `processing/` for safe resume, and flushes async usage telemetry and tenant hooks.
* **Panic Recovery**: Both stream producers and chunk workers recover panics into structured errors without deadlocking channel waits.

---

## 6. CLI Usage & Scheduler Exit Codes

```bash
cd <path>/valluvapp
./vapp.sh <sysid> run runbatch -mnemonic <mnemonic> [-module <mod>] [-entity <ent>] [-dir <path>] [-workers 4] [-chunkSize 50] [-force] [-json]
```

| Exit Code | Status | Meaning |
| :--- | :--- | :--- |
| `0` | `COMPLETED` / `NOOP` | All queued files succeeded, or no pending files were found. |
| `1` | `FAILED` | Initialization/argument error, system failure, or all files failed. |
| `2` | `PARTIAL` | One or more files had partial row failures or mixed completed/failed files. |
| `3` | `INTERRUPTED` | `SIGINT`/`SIGTERM` received; file and `.ckpt` remain in `processing/` for resume. |
