# Unified Logging System

## Overview
The logging module is an enterprise-grade structured logging infrastructure built on Go's `slog` library. It provides:
- Two-tier hierarchical log level management with per-tenant granularity.
- Live periodic hot-reloading without process restarts.
- Dynamic localization via resource bundles (`messages.properties`).
- Out-of-process tenant hook delegated logging.
- Asynchronous, tenant-isolated persistence to dedicated log files and centralized database stores.

---

## 1. Architecture & Design

### The Logger Engine
The system centers around the `Logger` struct, backed by a singleton `sharedState` and a custom `slog.Handler`. This architecture ensures that all logger instances across the application share consistent level configurations, rotation settings, and resolution caches.

#### Log Levels
The module defines custom numeric levels mapped safely around standard `slog` boundaries:
- **LevelVerbose** (-8): Extremely detailed trace diagnostics.
- **LevelDebug** (-6): Internal state inspection and debugging.
- **LevelDetail** (-4): High-level operational diagnostics.
- **LevelInfo** (0): Standard operational milestones and events.
- **LevelWarning** (4): Non-critical warnings requiring attention.
- **LevelError** (8): Failures impacting specific operations.
- **LevelPerf** (10): Latency metrics and performance markers.
- **LevelFatal** (12): Critical system abort conditions.

#### Two-Tier Hierarchical Level Resolution
Level resolution supports tenant-specific overrides while maintaining a system-wide baseline. When evaluating whether a level is enabled for a given namespace (e.g., `base.crud`) under context `ctx`:

1. **Tenant Extraction:** The engine extracts the tenant mnemonic (e.g., `"tenant_a"`) from `ctx` via `core.GetTenantMnemonic(ctx)`.
2. **Resolution Cache:** Checks `resolvedLevels["tenant:namespace"]` (e.g., `"tenant_a:base.crud"`). If cached, returns immediately in $O(1)$ time.
3. **Tenant-Specific Hierarchy:**
   - If the tenant has a configured level for the exact namespace (`base.crud`), use it.
   - If not found, bubbles up segments: checks `base`.
   - If still unhit, checks if the tenant declared a `"root"` fallback.
4. **Global Baseline Hierarchy:**
   - If unhit in the tenant configuration, evaluates the global `configuredLevels` from system `logging.json` (`base.crud` $\rightarrow$ `base`).
   - If unhit, falls back to the global `"root"` level.
5. **Cache & Return:** Caches the resolved `Level` under `"tenant:namespace"` to eliminate tree traversal overhead on future log statements.

---

## 2. Tenant-Specific Log Levels

Different tenants operating on the same shared cluster can have distinct logging verbosity. For instance, `tenant_a` can run `base` at `DEBUG` while `tenant_b` runs `base` at `INFO`.

### Per-Tenant `logging.json`
Tenant overrides reside strictly under `$VAPP_TENANT_DIR`:
- **Location:** `$VAPP_TENANT_DIR/<mnemonic>/logging.json`

### Strict Guardrail: Levels Only
Per-tenant `logging.json` files are permitted to configure **only** `"levels"`:
```json
{
  "levels": {
    "root": "INFO",
    "base": "DEBUG",
    "agent": "DETAIL"
  }
}
```
> [!IMPORTANT]
> Infrastructure settings (`fileconfig`, `dbconfig`, `include_std`, etc.) are strictly disallowed in tenant files. The loader unmarshals tenant configs into an isolated schema containing solely `levels`. Any infrastructure parameters are discarded, preventing tenants from altering global rotation, file paths, or database credentials.

---

## 3. Live Periodic Hot-Reloading

Log level adjustments in production do not require application downtime or restarts.

### Configuration
In the global `logging.json`:
```json
{
  "reload_interval_minutes": 5,
  "levels": { ... }
}
```
- Set `reload_interval_minutes` to the desired polling interval (defaults to `5` minutes).
- Set to `<= 0` to disable background reloading.

### Live Reload Mechanics
1. A background `time.Ticker` wakes up every $X$ minutes and triggers `ReloadLevels()`.
2. It re-reads the global `logging.json` file.
3. It discovers all tenant directories strictly under `$VAPP_TENANT_DIR`, re-parsing any `<mnemonic>/logging.json` files found.
4. Under a write lock (`sharedState.mu.Lock()`), the engine atomically swaps the global and tenant level tables and flushes `resolvedLevels`.
5. In-flight requests are not interrupted; new logging thresholds take effect on the very next log statement.

---

## 4. Resource Bundles & Localization

The system decouples log messages from source code using `.properties` files, similar to Java's `ResourceBundle`.

### Message Resolution Flow
When a log method is called with a `messageKey`:
1. **Locale Detection:** Retrieves the locale (e.g., `en_US`) from `ctx` via `core.GetLocale(ctx)`.
2. **Search Order:**
   - `{namespace}/resources/messages_{locale}.properties` (e.g., `messages_en_US.properties`)
   - `{namespace}/resources/messages_{base_locale}.properties` (e.g., `messages_en.properties`)
   - `{namespace}/resources/messages.properties` (Default fallback)
3. **Caching:** Parsed bundles are stored in `fileCache` to avoid repeated filesystem I/O.

### Tenant-Specific Embedded Resource Bundles
Tenant hook worker executables embed localized `.properties` files (e.g., `resources/messages_{locale}.properties`) and register them via `shared.RegisterTenantResourceFS(mnemonic, namespace, embeddedFS)`:
1. **Local Bundle Retention:** Registered bundles remain local inside the tenant worker process—they are not transmitted over IPC during `MilestoneHandshake`.
2. **Locale-Aware Formatting in Tenant Logic:** Tenant hooks format localized strings and user-facing errors locally via `shared.FormatMessage(ctx, namespace, key, params...)` and `shared.Log*` using the request locale propagated in the IPC request.
3. **Pre-Formatted Delegated Replay:** Pre-formatted `DelegatedLogEntry` records travel back in the IPC response frame (`Logs`) and are emitted through the host's `hostLogSink` with zero tenant-specific bundle logic on the server.

---

## 5. Output & Persistence

### Custom Handler (`customSlogHandler`)
A custom `slog.Handler` formats and dispatches each record:
- **Routing:** Records with level $\ge$ `LevelError` write to `stderr`; others write to `stdout`.
- **Standard Envelope:**
  ```text
  [2026-11-04T17:35:00+05:30] [<mnemonic>] [INFO] [modbase/base.go:53] [base] [message.2] ! result => ...
  ```
- **Context Stamping:** Automatically stamps `[<tenant>]` from `core.GetTenantMnemonic(ctx)`.

### Tenant-Isolated Asynchronous Appender (`asyncAppender`)
Logs are enqueued non-blockingly into an 8,192-event channel worker to prevent logging I/O from degrading HTTP throughput:
1. **Per-Tenant File Isolation:**
   - Each tenant record is routed into its own rotating file under `fileconfig.directory` (populated from `VAPP_LOG_DIR`): `<log_dir>/<tenant>-vapp.log`. When no tenant is present in context, the filename falls back to `<VAPP_SYSID>-vapp.log`.
   - Powered by Lumberjack with configurable size rotation (`max_size_mb`), retention (`max_backups`, `max_age_days`), and compression (`compress`).
2. **Database Persistence:**
   - Supports MySQL, MariaDB, and PostgreSQL.
   - Writes records to `application_logs` table: `(timestamp, tenant, level, caller, namespace, message_key, message)`.

### Out-of-Process Tenant Hook Logging
Isolated tenant executables running via IPC emit logs using `shared.LogInfoMsg(ctx, namespace, ...)`. For tenant namespaces, level filtering runs inside the tenant process via `shared.IsLogLevelEnabled` (using its local `logging.json` / `VAPP_LOG_LEVEL`); pre-formatted `DelegatedLogEntry` records then ride back in the IPC response frame and are replayed through the host's `RegisterHostLogSink` (which additionally checks `logger.IsEnabledCtx` when the namespace is `"base"`), preserving per-tenant log file isolation.

---

## 6. Global Configuration Reference

The embedded baseline configuration resides in `logging/resources/logging.json`, with an optional external `logging.json` overlay discovered recursively via `core.FindAndLoadContents` descending from the deployment/working directory (`.`).

### Configuration Schema
| Field | Type | Default | Description |
| :--- | :--- | :--- | :--- |
| `reload_interval_minutes` | `int` | `5` | Periodic live reload interval for all global and tenant `logging.json` files. |
| `levels` | `map[string]string` | - | Global baseline log levels (e.g., `{"root": "WARNING", "base": "INFO"}`). |
| `fileconfig` | `object` | - | Log file directory and rotation settings (`max_size_mb`, `max_backups`, etc.). |
| `dbconfig` | `object` | - | Database connection string for remote logging into `application_logs`. |
| `code_forensics` | `bool` | `true` | Captures call-site file and line numbers via `runtime.Callers`. |
| `include_std` | `bool` | `true` | Mirrors log output to `stdout` and `stderr`. |
| `shorten_prefix_length` | `int` | `1` | Shortens dot-delimited message key segments for compact envelopes. |

---

## 7. Developer's Guide

### Standard Implementation
Always pass `ctx` to ensure tenant context, user identity, and locale metadata are captured:

```go
// Direct logging with context
logger.Info("base", "user.login_success", ctx, userId)
logger.Error("hcpayer", "claim.adjudication_failed", ctx, claimId, err)
```

### Context-Aware Level Guards
When constructing expensive log payloads, use context-aware guards so tenant overrides are respected:

```go
// Evaluates tenant override if present in ctx, falling back to global level
if logger.IsDebugEnabledCtx(ctx, "base") {
    logger.Debug("base", "message.2", ctx, "largePayload", computeExpensiveDebugGraph())
}

// Untenanted/system check (evaluates global levels)
if logger.IsInfoEnabled("runner") {
    logger.Info("runner", "command.started", ctx, cmdName)
}
```
