# AnBB valluvapp

AnBB valluvapp is a **Model-Driven Enterprise Accelerator Framework** designed for high-performance operational environments. It is built for **hands-on engineers** who are willing to roll up their sleeves and work directly in code—people conversant with business domains, data modeling, and full-stack development—not a drag-and-drop no-code builder for non-technical users. By leveraging metadata-driven development, it eliminates boilerplate and accelerates delivery of complex business domains through a unified Go backend orchestration layer and an adaptive React SPA.

*valluvapp pays homage to the Tamil poet Thiruvalluvar; AnBB represents my lineage, that of Āṅgirasa, Bārhaspatya, Bhāradvāja.*

## 🌟 Core Philosophy: Model-Driven Development

The platform is built on the principle that **the data model should be the single source of truth** for the entire stack. Instead of manually writing repetitive API handlers and database queries, valluvapp uses a metadata engine to automate the transactional and analytical functions.

### Key Architectural Force Multipliers
- **Automated API Pipeline**: Domain models automatically drive RESTful endpoints via a clean 3-verb protocol (`GET`, `POST`, `DELETE`) with universal graph mutations and selector binding.
- **Dual-Tier Service Routing & SLA Governance (`/s/` vs `/lr/s/`)**: Strict operational segregation between transactional data CRUD (`/api/:mnemonic/s/:module/*path`, strictly bounded by 60s timeout with zero exceptions) and long-running computational/orchestration operations (`/api/:mnemonic/lr/s/:module/*path`, dynamically bounded between 60s and 300s via tenant configuration). Modules declaratively configure their path contracts (`modules.PathConfig`), enabling the client API resolver (`apiService`) to automatically dispatch requests to the appropriate timeout tier.
- **Metadata-Aware Persistence & Non-Destructive Delta DDL Engine**: Universal row-level multi-tenancy, soft deletes, dirty-check diffing, dialect abstraction (PostgreSQL/MySQL/MariaDB), optimistic concurrency control, UTC date normalization, relational batch hydration, and default expand-only incremental schema migrations (`translatetodb`) across OLTP live, audit, OLAP spool/target, and triggers.
- **Domain Entity Framework**: Uniform `uint64` PK identity, standardized entity capabilities (Creatable, Updatable, Deletable, Versioned, `Polymorphic` via `rel:"linked_to"`), composite business schema uniqueness via `HasUnique` (automatically tenant-scoped in the physical datamodel in the RDBMS), deterministic record presentation via `HasDisplaySpec`, bridge grid projections via `HasReadOnlyVirtual`, and declarative form search metadata via `HasSearchParams`.
- **Pluggable Tenant Hook Architecture (`shared`)**: Zero-coupling tenant customization via out-of-process tenant hook executables (`<VAPP_TENANT_DIR>/<mnemonic>/<mnemonic>.<os>.<arch>`) communicating over high-throughput Unix domain sockets (with loopback TCP and stdio fallbacks), delegated logging, pipeline interceptors (`BeforeParse`, `AfterParse`, `BeforeExecute`, `AfterExecute`), and entity lifecycle hooks (`BeforeCreate`, `AfterCreate`, `BeforeUpdate`, `AfterUpdate`, `BeforeDelete`, `AfterDelete`).
- **Adaptive Model-Driven React UI**: Zero-clutter React 18 SPA (`theui`) dynamically generating workspaces, forms, projection grids, and collapsible Quick Search (`HasSearchParams`) directly from runtime schema metadata (`_system`, `_linked_to`, `HasDisplaySpec`, field constraints `min`/`max`) with universal in-place `ServiceRequest` ticketing and binary `Attachment` workflows.
- **Dual-Mode ReAct Transactional & Analytical Agents**: Autonomous Jeeboombaa AI engine supporting both transactional OLTP ReAct orchestration (`DataAgent` at `/agent/da/*`) and dialect-native OLAP analytical SQL + visualization (`AnalyticAgent` at `/agent/aa/*`), with hierarchical conceptual geography (`core.ScopeGroup`) and spatiotemporal role tenure (`core.UserRoleAssignment`) enforcement, centralized remote NDJSON task-bullet streaming or local Ollama inference, JIT tool discovery, and persistent conversation memory (`Conversation` $\rightarrow$ `PromptAndResponse` $\rightarrow$ `ToolExecutionDetail`).
- **Sliding-Window Security**: Multi-tenant authentication via secure `HttpOnly` JWT cookies with server-authoritative sliding renewals (`X-Session-TTL`) and active-session-gated client lifecycle.

---

## 📂 3-Repository Workspace Layout

AnBB valluvapp is organized into **three repositories** under [https://github.com/anbbvalluvapp](https://github.com/anbbvalluvapp) that are cloned side-by-side into a single parent `<folder>/`:

```text
<folder>/
├── shared/       # https://github.com/anbbvalluvapp/shared
│   ├── shared/   # Tenant-facing SDK: base entity types, Interceptor & EntityHook interfaces, delegated logging, IPC worker runtime
│   └── dmodels/  # Domain-specific data models (core, agent, batch, healthcare payer/provider, banking)
├── valluvapp/    # https://github.com/anbbvalluvapp/valluvapp (this repository)
├── example/      # https://github.com/anbbvalluvapp/example (reference tenant hook binaries, configs, themes, buildt.sh)
└── runtime/      # Shared workspace runtime & deployment root (outside all 3 Git repos; created by setup.sh / vapp.sh build)
    ├── vapps.<os>.<arch>    # Central server binary
    ├── vappu.<os>.<arch>    # Local desktop client binary
    ├── <sysid>.env          # Environment profile(s) (e.g. system.env for Docker, systempg.env for host)
    ├── logging.json         # Global logging overlay (seeded from valluvapp/zexec/logging.json)
    ├── logs/                # Per-tenant rotating logs
    └── tenants/             # VAPP_TENANT_DIR: compiled <mnemonic>/<mnemonic>.<os>.<arch>, logging.json, theme.css, batch/
```

### Core Repository (`valluvapp/`)
- `dmodelcore/`: Core entity framework, metadata struct tags, base capabilities, and schema registry.
- `persistence/`: Dialect-agnostic Repository Engine with row-level tenant isolation, automatic tenant-scoped unique constraints, soft-deletes, and batch hydration.
- `modules/base/`: Generic API pipeline automating CRUD, graph traversal, and multi-stage interceptor chains (`Common -> Tenant -> Validation`) without boilerplate.
- `modules/`: Pluggable business modules and autonomous `agent` orchestration.
- `thesvcs/`: Central API Gateway, tenant-scoped JWT sliding authentication, and service orchestration (`vapps.<os>.<arch>`).
- `theuserapp/`: Lightweight client desktop runner embedding the compiled web UI (`vappu.<os>.<arch>`).
- `themain/`: Entry point for the central server executable.
- `core/`: Low-level infrastructural types, entity interfaces, and tenant context.
- `common/`: Shared cryptographic, utility, and authorization functions.
- `logging/`: Structured asynchronous logging with fine-grained per-module levels.
- `runner/`: Administrative CLI runner for commands (`startsvcs`, `startadmin`, `managetenant`, `translatetodb`, `runbatch`, `loadolap`).
- `zexec/`: Local development environment templates, container compose manifests (`sysdc.yml`, `oidcdc.yml`, `dbdc.yml`), and SQL init scripts.
- `setup.sh`: Clones sibling `shared` and `example` repositories into `<folder>/`.

### Frontend (`valluvapp/theui/`)
- `theui/theapp/`: Adaptive React 18 business SPA built with Vite into `theui/dist-app/` (multi-tab workspace, metadata-driven forms, Quick Search, projection grids, Jeeboombaa transactional and analytic chat, 5-locale i18n).
- `theui/theadmin/`: Isolated React 18 tenant admin console built with Vite into `theui/dist-admin/` with zero shared React code and full 5-locale i18n (users, roles, scope groups, role assignments, user groups, reference data, categories, and read-only batch runs).

---

## 🔐 Security, SSO & Sliding Sessions
- **Control-Plane vs. Business-Plane Isolation**: Tenant administrators (`userId == mnemonic`) authenticate exclusively via local password on the dedicated admin console (`/:mnemonic/theadmin/`, served by `theadmin` on `:9380` → `startadmin` / `theadminsvcs` on `:9480`) and are rejected (`403`) on `theapp` and OIDC flows. The admin server issues an isolated `admin_token` cookie (`Path=/api/:mnemonic/admin`, JWT `realm: "admin"`) and serves `core` entities plus read-only `batch` runs, while the business server (`startsvcs`, `auth_token`, JWT `realm: "app"`) blocks direct mutations on admin-only core entities (`u`, `r`, `ura`, `sg`, `ug`, `up`) and restricts `User` `/library` `where`/`sort` fields to safe attributes.
- **Tenant-Scoped HttpOnly JWT Authentication**: Client sessions use an `HttpOnly` cookie (`auth_token` or `admin_token`) pinned to `HS256` and scoped to `Path=/api/<mnemonic>` (or `/api/<mnemonic>/admin`), protecting tokens from XSS theft while allowing concurrent multi-tenant browser sessions. `POST /api/:mnemonic/auth/logout` and `POST /api/:mnemonic/admin/logout` clear cookies server-side without in-memory session state.
- **Per-Tenant OIDC + PKCE SSO (`local` | `oidc`)**: Business users default to `local` password auth or opt into pure OIDC + PKCE (`auth_mode: "oidc"` with `oidc` settings in `TenantConfig`; no hybrid mode). Verified IdP tokens resolve active `coremodel.User` records via `modules.ResolveSSOUser` (retaining full RBAC, `UserRoleAssignment`, and OLAP entitlements) and mint the tenant-scoped `auth_token` cookie. A lightweight mock OIDC IdP (`zexec/oidcdc.yml`, launched by `zexec/sysdc.sh`) and sample tenant (`../example/kural/kural.json`) are included for local SSO testing.
- **Password Expiry & Rotation**: Local passwords enforce a tenant-configurable `password_validity_days` window (default and hard cap: `90` days), hash-based non-reuse, and automatic end-dating of prior active passwords so at most one active password exists per user. Expired credentials trigger an in-place change-password flow on login (`403 PASSWORD_EXPIRED`), and voluntary password changes via the header icon revoke the session cookie and lock all open UI windows (`BroadcastChannel`) until re-authenticated with the new password.
- **Sliding Window via `X-Session-TTL`**: Default session TTL is 15 minutes (`900s`). When authenticated requests occur with `< 5 minutes` remaining, `thesvcs` reissues a fresh cookie and sends `X-Session-TTL: 900`. Otherwise, it emits the exact remaining seconds.
- **Dynamic UI Sync**: A global `fetch` interceptor inspects `X-Session-TTL` on every API response, dynamically updating the session countdown across both the main workspace and analytics windows.
- **In-Place Re-Authentication**: When a session expires or returns 401, an in-place modal prompts for credential renewal (or SSO continuation for OIDC tenants) without losing active form edits or tab context.

---

## 🤖 Agentic AI Engine (`modules/agent`)

valluvapp incorporates an enterprise-grade **Reason-Act (ReAct)** agent engine that operates across two primary paradigms:

### 1. Dual Execution Modes
- **Remote Mode (`-remote`)**: Both model inference and agent orchestration are handled centrally by `thesvcs` at `/api/:tenant/lr/s/agent/da` (`DataAgent`, OLTP ReAct) and `/api/:tenant/lr/s/agent/aa` (`AnalyticAgent`, OLAP analytical SQL) under the long-running timeout tier. When the client sends `Accept: application/x-ndjson`, the server runs the bounded reasoning loop, emits live `< 50`-character NDJSON task bullets as each planning, tool, and synthesis step finishes (`modules.EmitStreamEvent`), dispatches tools in-memory, and flushes the final synthesized response + metrics to `theui`'s expandable task header. Both modes persist turns (`Conversation` $\rightarrow$ `PromptAndResponse` $\rightarrow$ `ToolExecutionDetail`) tagged with `AgentKind` (`oltp` / `olap`) and a `ConversationId` prefixed with `data_` or `olap_`.
- **Local Mode (`-local` / `-ollama`)**: Local mode applies **strictly to model inference** (executing on-device via local Ollama). **The central server (`-serverUrl`) remains mandatory** for actual data access, domain module resolution, and database CRUD. The client coordinator (`localAgent.js`) executes the inference loop locally, discovers tools via `/api/:tenant/s/agent/da/tools`, executes tools via `/api/:tenant/s/agent/da/execute`, and records audit turns + `ToolExecutionDetail`s via `/api/:tenant/s/agent/audit`, preserving row-level tenant isolation, validation pipelines, and audit trails.

> [!IMPORTANT]
> **Key Architectural Boundary: `-local` is Inference-Only**
> - The `-local` flag **only** switches the LLM token inference engine to run locally via Ollama.
> - **The remote central server (`-serverUrl`) is ALWAYS mandatory for data persistence and CRUD operations.** The client binary (`vappu`) does not hold or connect directly to any database engine. All entity fetching, relation traversals, mutations, and business validations are relayed over REST to `thesvcs`.
> - **Illustrative Example Values**: All hostnames (e.g., `localhost`, `127.0.0.1`, `192.168.1.10`), URLs, and port numbers (`8080`, `9280`, `11434`, `11180`) used across this documentation and CLI snippets are **purely illustrative examples**, not immutable constants or hardcoded defaults. You should substitute them with your deployment's actual host addresses, ports, and domain names.

### 2. High-Density Just-In-Time (JIT) Introspection
To eliminate context vertigo and 16,000+ token prompt bloat on enterprise models with 30–50+ entities:
- Standard tool definitions are ultra-compact (<600 tokens total).
- The agent calls `execute_<module>_describe_entity` on demand to fetch exact PascalCase attributes and relation paths in `<1ms` directly from runtime metadata.

### 3. Multi-Tenant Cloud LLMs & Local Inference
- **Key-Driven Auto-Detection (`gemini` > `claude` > `chatgpt` > `ollama`)**: Provider selection is determined automatically by API key presence with no explicit provider variable needed. If no cloud API key is configured, the engine defaults to local Ollama inference (`VAPP_LOCAL_INFERENCE_URL`, default `http://localhost:11434`, model `VAPP_LLM_MODEL` / `gemma4:26b`).
- **Precedence**: Tenant config (`gemini_api_key`, `claude_api_key`, `openai_api_key`, `local_inference_url`, `llm_model` in `core.TenantConfig`) > Agent-specific `VAPP_DATA_*` / `VAPP_OLAP_*` env vars > Global `VAPP_*` env vars (`VAPP_GEMINI_API_KEY`, `VAPP_CLAUDE_API_KEY`, `VAPP_OPENAI_API_KEY`, `VAPP_LOCAL_INFERENCE_URL`, `VAPP_LLM_MODEL`).
- **Greedy Decoding**: Enforces greedy sampling (`temperature: 0.1`) across all inference providers for minimum token consumption and deterministic tool execution.

---

## ⚙️ Configuration
The system uses `VAPP_`-prefixed environment variables for server-level defaults:
- `VAPP_OLTP_DBU`, `VAPP_OLTP_DBP`, `VAPP_OLTP_DBS`, `VAPP_OLTP_DBCS`: Mandatory OLTP database credentials, host/port, and connection string (`postgres://`, `mysql://`, or `mariadb://`).
- `VAPP_OLAP_DBU`, `VAPP_OLAP_DBP`, `VAPP_OLAP_DBS`, `VAPP_OLAP_DBCS`: Optional OLAP database connection settings for `<schema>_o_` tables and `loadolap`. If `VAPP_OLAP_DBCS` is unset, OLAP shares the OLTP database.
- `VAPP_OLAP_SYNC_INTERVAL`: Optional idle polling interval for `loadolap` (default: `5s`).
- `VAPP_HOOK_RELOAD_INTERVAL_MINUTES`: Optional polling interval in minutes (`1`–`10`) to hot-reload updated tenant hook executables without restarting `thesvcs` (`0`/unset defaults to `10`; `< 0` disables hot-reload).
- `VAPP_LOG_DBCS`: Optional database connection string for structured async logging (`application_logs`). `runner.olap` defaults to `INFO` level in `logging.json`.
- `VAPP_JWT_KEY`: Secret used to sign/validate authentication tokens.
- `VAPP_SYSPASSWORD`: System password required to execute administrative operations via the runner.
- `VAPP_GEMINI_API_KEY`, `VAPP_CLAUDE_API_KEY`, `VAPP_OPENAI_API_KEY`: Optional global cloud LLM API keys (auto-detected in `gemini > claude > chatgpt` order; per-agent overrides via `VAPP_DATA_*` / `VAPP_OLAP_*`).
- `VAPP_LOCAL_INFERENCE_URL`: Base URL for local Ollama inference when no cloud key is active (default: `http://localhost:11434`; per-agent overrides via `VAPP_DATA_LOCAL_INFERENCE_URL` / `VAPP_OLAP_LOCAL_INFERENCE_URL`).
- `VAPP_LLM_MODEL`: Target model identifier (default for Ollama: `gemma4:26b`; per-agent overrides via `VAPP_DATA_LLM_MODEL` / `VAPP_OLAP_LLM_MODEL`).

### Logging Configuration & Overrides (`logging.json`)
The `logging` subsystem uses a layered configuration model so you never have to duplicate infrastructure settings:
1. **Embedded Baseline (`logging/resources/logging.json`)**: Compiled into the binary with sensible defaults (`max_size_mb: 64`, `max_backups: 8`, `max_age_days: 28`, `shorten_prefix_length: 1`, `code_forensics: true`, `include_std: true`, `reload_interval_minutes: 5` clamped to max `10`, and default `levels`). `VAPP_LOG_DIR` and `VAPP_LOG_DBCS` are injected directly from environment variables during configuration.
2. **External Global Overlay (`logging.json`)**: Discovered recursively via `core.FindAndLoadContents` descending from the deployment/working directory (`.`) and **merged on top of the embedded baseline** (not used as a full replacement). Only specify the keys or `levels` you want to override—for example:
   ```json
   {
     "levels": {
       "agent": "DETAIL",
       "base": "INFO",
       "runner.olap": "INFO"
     }
   }
   ```
   `fileconfig.directory` and `dbconfig.connection_string` continue to be driven by `VAPP_LOG_DIR` and `VAPP_LOG_DBCS` unless explicitly overridden.
3. **Per-Tenant Additive Levels (`<VAPP_TENANT_DIR>/<mnemonic>/logging.json`)**: Discovered strictly via `VAPP_TENANT_DIR`, each tenant deployment may include a minimal `logging.json` containing `"levels": { ... }`. Tenant levels are layered **additively on top** of the merged global config and hot-reloaded periodically using a 4-tier precedence:
   `Tenant Namespace > Global Namespace > Tenant Root > Global Root`.

---

## 🛠 Getting Started

### Prerequisites
- **Shell Environment**: Native Linux/macOS/Unix, or **WSL (`Ubuntu-26.04`)** on Windows (all build and runner scripts are standardized on Unix `.sh` scripts).
- **Go**: `1.26.4`+ (installed inside WSL `Ubuntu-26.04` on Windows, CGO enabled). **Strict Server/Hook Parity:** The central server (`vapps`) and all tenant hook executables must be compiled with the **exact same Go version down to the minor and patch release** (e.g., if the server is built with Go `1.26.8`, every tenant hook binary must also be built with Go `1.26.8`).
- **Node.js & npm**: `Node.js 24+` with `npm` (installed inside WSL `Ubuntu-26.04` on Windows)
- **Database**: PostgreSQL, MySQL, or MariaDB

### Workspace Checkout (All 3 Repositories)
Clone `valluvapp` into your workspace `<folder>/` and run `./setup.sh` to clone the sibling `shared` and `example` repositories alongside it:
```bash
mkdir <folder> && cd <folder>
git clone https://github.com/anbbvalluvapp/valluvapp.git
cd valluvapp
./setup.sh            # Clones ../shared and ../example via HTTPS (pass --ssh for SSH)
```
Alternatively, clone all three manually into `<folder>/`:
```bash
mkdir <folder> && cd <folder>
git clone https://github.com/anbbvalluvapp/shared.git
git clone https://github.com/anbbvalluvapp/valluvapp.git
git clone https://github.com/anbbvalluvapp/example.git
```

### Quick Start: Docker Compose (Development Workspace)
1. **Replace Default DB Credentials**: Update the default usernames, passwords, and database names in `zexec/init-*.sql` (and `zexec/dbdc.yml` if desired) before initializing the database containers.
2. **Sync Environment Profile**: Copy `<folder>/runtime/system.env_template` to `<folder>/runtime/system.env` and set your DB credentials, connection strings, and security keys (`VAPP_JWT_KEY`, `VAPP_SYSPASSWORD`) to match the updated `zexec/init-*.sql` scripts (keep `VAPP_TENANT_DIR=/app/tenants` and `VAPP_LOG_DIR=/app/logs` for containers).
3. From `<folder>/valluvapp`, launch the local database and application stacks (which mount `../runtime/{tenants,logs,logging.json,system.env}` directly into the containers):
```bash
./zexec/dbdc.sh
./zexec/sysdc.sh
```
> [!NOTE]
> The `.sql` initialization scripts in `zexec/` ship with illustrative placeholder credentials—always replace those defaults with your own values and keep your `<folder>/runtime/<sysid>.env` file in sync with them.
The application stack auto-starts `thesvcs`, `olaploader` (`loadolap` in an isolated container), `theui-1`, and `theui-2`.
- **Frontend UI (Example)**: [http://localhost:9180](http://localhost:9180) *(Port 9180 is an illustrative example default)*
- **Orchestrator API (Example)**: [http://localhost:8080](http://localhost:8080) *(Port 8080 is an illustrative example default)*

### Build & Deployment Layout (Dev Workspace vs. Production)
In development, run `./vapp.sh` from `<folder>/valluvapp` (Linux/macOS/Unix, or via WSL `Ubuntu-26.04` on Windows). All compiled binaries, configs, logs, and tenant hooks live in the sibling `<folder>/runtime/` directory—keeping all three Git repositories completely clean and matching the exact flat production `<deploy_root>/` layout:
- `<deploy_root>/vapps.<os>.<arch>`: The Central Server orchestrator (`themain`).
- `<deploy_root>/tenants/<mnemonic>/<mnemonic>.<os>.<arch>` (addressed via `VAPP_TENANT_DIR=./tenants` on host or `/app/tenants` in Docker): Standalone out-of-process tenant hook worker executables compiled via `../example/buildt.sh` alongside `logging.json`, `theme.css`, and `batch/{incoming,processing,finished,failed}`.
- `<deploy_root>/vappu.<os>.<arch>`: The Local Desktop client with embedded UI (`theuserapp`).
- `<deploy_root>/<sysid>.env`, optional `logging.json`, and `logs/` (`VAPP_LOG_DIR=./logs` on host or `/app/logs` in Docker): Environment profile, logging overlay, and per-tenant rotating logs.

> [!NOTE]
> **Windows Hosts (WSL `Ubuntu-26.04`):** Launch `./vapp.sh` and `../example/buildt.sh` from the workspace root via WSL interactive bash so Go 1.26.4 and Node.js 24/npm are loaded onto `PATH`:
> ```bash
> wsl -d Ubuntu-26.04 bash -ic "cd <path>/valluvapp && ./vapp.sh build all"
> ```

#### 1. Build Binaries
```bash
# Build server (+ tenant hook binaries) and local desktop binaries (default):
./vapp.sh build all

# Or build individually:
./vapp.sh build server
./vapp.sh build local
```
Compiled binaries (`vapps.<os>.<arch>`, `<mnemonic>/<mnemonic>.<os>.<arch>`, and `vappu.<os>.<arch>`, where `<os>` is `linux` or `darwin` and `<arch>` is `amd64` or `arm64`) are staged into the deployment root ready for local execution or production packaging.

#### 2. Run Central Server (`vapps`)
Specify the target environment profile (example `systemmy` for MySQL, `systempg` for PostgreSQL) and listen port (all port numbers are illustrative examples):
```bash
# Example with MySQL profile on sample port 8080:
./vapp.sh systemmy run startsvcs -port 8080

# Example with PostgreSQL profile on sample port 9280:
./vapp.sh systempg run startsvcs -port 9280

# Generic syntax with any <sysid> profile:
./vapp.sh <sysid> run startsvcs -port 9280
```

sysid is used to locate a <sysid>.env file to setup the environment when the server starts automatically.

#### 3. Run Desktop Client (`vappu`)
The client embeds the compiled UI and communicates with the central server for all business CRUD.

> [!WARNING]
> **`-serverUrl` is Required in ALL Modes**
> Even when running with `-local`, the client binary only handles AI inference locally. It **always** requires `-serverUrl` pointing to your running `thesvcs` server instance to perform actual business logic, entity introspection, and database CRUD.

```bash
# Option A: Remote Mode
# (Delegates both AI reasoning/inference and CRUD execution to central server)
# Note: 'http://localhost:8080' is an illustrative example server URL.
./vapp.sh local run -remote -serverUrl http://localhost:8080

# Option B: Local Mode
# (Executes AI inference locally via Ollama; all CRUD operations relay to central server)
# Note: 'http://localhost:8080' is an illustrative example server URL.
./vapp.sh local run -local -serverUrl http://localhost:8080
```

Supported `vappu` flags:
- `-remote`: Direct integration with backend `agent` module at `-serverUrl` (default).
- `-local` / `-ollama`: Run local Gemma4 MoE inference on device via Ollama while relaying CRUD to `-serverUrl`.
- `-serverUrl`: Central server base URL (env: `VAPP_SERVER_URL`, default: `http://127.0.0.1:8000`).
- `-uiPort`: Port for serving the embedded web UI (env: `VAPP_UI_PORT`, default: `11080`).
- `-aiPort`: Port for the managed local Ollama daemon (env: `VAPP_AI_PORT`, default: `11180`).
- `-modelId`: Ollama model identifier (env: `VAPP_MODEL_ID`).
- `-tenantsDir`: Custom fallback directory for external per-tenant CSS themes (`tenantthemes/<mnemonic>.css`).

---

## ⚙️ Advanced Operations

### CLI Command Structure

The application provides a command-runner architecture orchestrated via the `vapp` binary. Commands are executed through the environment runner script:

```bash
# Linux / macOS:
./vapp.sh <sysid> run <command> [flags...]
```

Where `<sysid>` selects the target environment profile (e.g., `systemmy` for MySQL or `systempg` for PostgreSQL configured in `<sysid>.env`, discovered recursively via `core.FindAndLoadContents` from the deployment/working directory `.`). **System IDs must be lowercase and begin with the `sys` prefix** (e.g., `systemmy`, `systempg`), strictly separating the administrative system realm from tenant namespaces.

> **Note**: Operational commands require system administrator authentication (`VAPP_SYSPASSWORD`), while diagnostic commands (`help`, `version`) execute immediately.

---

### Built-in Diagnostics & Help

#### `help`
Displays command usage, list of registered commands, and flag options.
- **Syntax**: `help [all | * | <command-name> ...]`
- **Options**:
  - `all` or `*`: Displays detailed usage and all available flags for every registered command.
  - `<command-name>`: Displays detailed usage and flags for the specified command(s).
- **Examples**:
  ```bash
  # List all available commands:
  ./vapp.sh systemmy run help

  # Display all flags and options for all commands:
  ./vapp.sh systemmy run help all

  # Display flags for specific commands:
  ./vapp.sh systemmy run help startsvcs managetenant
  ```

#### `version`
Displays build and runtime metadata.
- **Details Output**: `Name`, `Version` (Git describe tag/commit), `BuiltAt` (build timestamp), and `GoVersion`.
- **Options**: None.
- **Example**:
  ```bash
  ./vapp.sh systemmy run version
  ```

---

### Registered Runner Commands

#### 1. `startsvcs`
Starts the HTTP REST services and orchestration engine for all modules enabled in the tenant configuration.

- **Description**: `Start the services for the modules in the configuration`
- **Mandatory Options**:
  - `<-port>`: The port for the Gin engine to listen on (e.g., `8080`).
- **Optional Options**:
  - `[-mode]`: Gin execution mode: `release`, `debug`, or `test`. (Default: `"release"`, fallback: `GIN_MODE` env var)
  - `[-defaultLocale]`: Default locale for request localization. (Default: `""`, fallback: `THEAPP_LOCALE` env var)
  - `[-recover]`: Controls Gin crash-recovery middleware behavior. (Default: `true`, fallback: `GIN_RECOVER` env var)
- **Example**:
  ```bash
  ./vapp.sh systemmy run startsvcs -port 8080 -mode release
  ```

---

#### 2. `translatetodb`
Inspects registered domain models, generates dialect-tailored SQL DDL scripts (`Postgres`, `MySQL`, or `MariaDB`), and optionally executes them against the target OLTP/OLAP database(s).

- **Description**: `Translate domain models into SQL DDL scripts and optionally execute on OLTP/OLAP databases`
- **Mandatory Options**: None.
- **Optional Options**:
  - `[-outpath]`: Output root folder for generated timestamped SQL scripts and `translatedtodb_snapshot.json` snapshots. (Default: `"./ddls"`)
  - `[-outsuffix]`: Suffix pattern for the output `.sql` directory and files; must be an OS-valid Go `time.Format` string. (Default: `"20060102-150405"`)
  - `[-delta]`: Explicitly assert non-destructive incremental delta DDL mode (`delta-*.sql`). Incremental delta mode is already the **default** when `-full` and `-drop` are omitted, assembling cumulative state from `<outpath>/<mnemonic>/*/translatedtodb_snapshot.json` (prompts to switch to `-full` on a TTY when no prior snapshot exists; cannot be combined with `-full` or `-drop`). (Default: `false`)
  - `[-full]`: Generate full DDL from scratch instead of incremental delta. (Default: `false`)
  - `[-drop]`: Include schema drop statements (`DROP TABLE ...`, `DROP SCHEMA ...`) in generation and execution (implies `-full`). (Default: `false`)
  - `[-olap]`: Also generate OLAP spool tables (`olap.<schema>_<table>`), OLTP E+T triggers, and `<schema>_o_` analytical tables (`olap_<module>_<dialect>.sql` on shared DB, or split `oltp_spool_<module>_<oltp_dialect>.sql` + `olap_<module>_<olap_dialect>.sql` when `VAPP_OLAP_DBCS` is distinct from `VAPP_OLTP_DBCS`). (Default: `false`)
  - `[-execute]`: Automatically connect to the configured database(s) and execute the generated DDL statements. (Default: `false`)
- **Examples**:
  ```bash
  # Generate full DDL from scratch and execute (OLTP + OLAP):
  ./vapp.sh systemmy run translatetodb -full -olap -execute

  # Preview non-destructive incremental delta DDL (default mode):
  ./vapp.sh systemmy run translatetodb -olap

  # Generate and immediately apply DDL with schema drops:
  ./vapp.sh systemmy run translatetodb -drop -execute
  ```

---

#### 3. `managetenant`
Administrative utility for managing tenant lifecycles, configuration onboarding, user provisioning, and credential rotations.

- **Supported Actions**:
  - `add-tenant`: Provisions a new tenant with configuration and generates the initial administrative user credentials.
  - `update-tenant`: Selectively updates metadata, configuration, or effective dates on an existing tenant.
  - `remove-tenant`: Soft-deletes (deactivates) a tenant while preserving referential integrity.
  - `add-user`: Provisions an additional user under an existing tenant.
  - `change-password`: Securely rotates a user's password with an interactive terminal prompt.
- **Mandatory Options**:
  - `<-action>`: Action to perform (`add-tenant`, `update-tenant`, `remove-tenant`, `add-user`, `change-password`).
  - `<-mnemonic>`: Mnemonic for the tenant (required for every action; immutable once created). **Must be lowercase and cannot start with `sys`** (reserved for system IDs).
- **Action-Specific Options**:
  - `[-name]`: Legal name of the tenant (required for `add-tenant`; optional for `update-tenant`).
  - `[-config]`: Path to the tenant's JSON configuration file (required for `add-tenant`).
  - `[-meta]`: Tenant metadata as a JSON object string (required for `add-tenant`).
  - `[-firstName]`, `[-lastName]`, `[-email]`, `[-primaryPhone]`: Initial admin or user profile details (required for `add-tenant` and `add-user`).
  - `[-secondaryPhone]`: Optional secondary phone number.
  - `[-username]`: Target `UserId` (required for `add-user`; defaults to the tenant mnemonic for `change-password`).
  - `[-since]`, `[-till]`: Effective date window in `YYYY-MM-DD`.
- **Example**:
  ```bash
  # Provision a new tenant:
  ./vapp.sh systemmy run managetenant -action add-tenant -mnemonic <mnemonic> -name "Example Corp." -config ./<mnemonic>.json -meta "{\"Domicile\":\"US\"}" -firstName Admin -lastName User -email admin@example.com -primaryPhone 9999999999

  # Display all flag options:
  ./vapp.sh systemmy run help managetenant
  ```

---

#### 4. `runbatch`
Offline batch runner that processes incoming tenant-isolated hierarchical CSV, JSON, and NDJSON batch files from `<VAPP_TENANT_DIR>/<mnemonic>/batch/incoming` with parallel chunk execution, `.ckpt` checkpoint recovery on `SIGINT`/`SIGTERM`, `BatchRun` tracking, and scheduler-ready status/exit codes. (Batch execution is strictly offline via CLI; the API server exposes `GET /api/:mnemonic/s/batch/br` for run inspection.)

- **Description**: `Process incoming hierarchical CSV/JSON batch files for a tenant`
- **Mandatory Options**:
  - `<-mnemonic>`: Target tenant mnemonic.
- **Optional Options**:
  - `[-module]`: Optional module filter (files are routed by `<module>-<timestamp>.(csv|json|ndjson)`).
  - `[-entity]`: Optional root entity mnemonic for bare JSON array files without an envelope or `-<entity>-` filename token.
  - `[-dir]`: Override tenant root directory (defaults to `VAPP_TENANT_DIR`).
  - `[-workers]`: Number of parallel worker goroutines (default: `4`).
  - `[-chunkSize]`: Number of root aggregates per worker chunk (default: `50`).
  - `[-force]`: Reprocess files even if `FileHash` was already completed (default: `false`).
  - `[-json]`: Emit structured JSON status summary to stdout for scheduler integration (default: `false`).
- **Scheduler Exit Codes & Statuses**:
  - `0` (`COMPLETED` / `NOOP`): All queued files succeeded, or no batch files were pending.
  - `1` (`FAILED`): Argument/initialization error, system failure before any file succeeded, or all processed files failed.
  - `2` (`PARTIAL`): One or more files had `PARTIAL` row failures or mixed `COMPLETED` and `FAILED` files.
  - `3` (`INTERRUPTED`): Received `SIGINT`/`SIGTERM` or a file remains `INTERRUPTED` in `processing/` with its `.ckpt` intact for safe resume on restart.
- **Example**:
  ```bash
  ./vapp.sh <sysid> run runbatch -mnemonic <mnemonic> -workers 4 -chunkSize 50 -json
  ```

---

#### 5. `loadolap`
Standalone **L (Load)** worker completely decoupled from `startsvcs` so OLAP ingestion never loads the OLTP API server. Reads E+T rows queued in `olap.<schema>_<table>` on `VAPP_OLTP_*` and loads idempotent bitemporal SCD Type-2 + MDM slices into `<schema>_o_.<table>` on `VAPP_OLAP_*` (sharing the OLTP DB if `VAPP_OLAP_DBCS` is unset). Logs progress under `runner.olap` at `INFO` level (~every 50 rows, system tenant context) and backs off quietly (up to `60s`) if spool/target tables are not yet provisioned.

- **Optional Options**:
  - `[-once]`: Drain all pending spool rows across configured domain modules once and exit. (Default: `false`)
  - `[-interval]`: Polling interval when idle in continuous mode (fallback: `VAPP_OLAP_SYNC_INTERVAL`). (Default: `5s`)
  - `[-batch]`: Maximum spool rows per table per transaction batch. (Default: `500`)
  - `[-batchDelay]`: Optional pause between consecutive backfill batches. (Default: `0s`)
  - `[-modules]`: Comma-separated domain module filter. (Default: all eligible configured modules)
- **Examples**:
  ```bash
  # Continuous daemon (native Linux/macOS/Unix or standalone Docker container):
  ./vapp.sh <sysid> run loadolap

  # Single-shot drain:
  ./vapp.sh <sysid> run loadolap -once
  ```

---

## 🔌 Pluggable Tenant Customization (`shared` & Tenant Hooks)

Tenants can plug in custom domain interceptors (`BeforeParse`, `AfterParse`, `BeforeExecute`, `AfterExecute`), entity lifecycle hooks (`BeforeCreate`, `AfterCreate`, `BeforeUpdate`, etc.), and embedded multi-locale resource bundles with their own independent SDLC velocity without receiving or compiling the core server codebase:
1. **Compile Against `shared` + `dmodels` Only**: A tenant binary (e.g. `../example/<mnemonic>/<mnemonic>.go`) imports `valluvapp/shared` and the relevant domain models (`valluvapp/dmodels/*`) from the sibling `../shared/` repository, registers its `shared.Interceptor` via `shared.RegisterTenantInterceptor("<mnemonic>", ...)`, registers embedded localized `.properties` via `shared.RegisterTenantResourceFS("<mnemonic>", "<mnemonic>hooks", embeddedFS)`, and calls `shared.ServeTenantHooks()` in `main()`.
2. **Out-of-Process Discovery, IPC Handshake & Zero-Downtime Hot-Reload**: At runtime, `vapps` discovers `<VAPP_TENANT_DIR>/<mnemonic>/<mnemonic>.<os>.<arch>` (with `<mnemonic>` fallback), verifies exact `GOOS`, `GOARCH`, and **identical Go version parity down to the minor and patch version** (e.g., if the server is built on Go `1.26.8`, tenant hook binaries must also be built on Go `1.26.8`; any minor or patch mismatch is rejected), and negotiates the initial handshake, receiving registered `EntityHooks`. A background reloader checks executable timestamps on `VAPP_HOOK_RELOAD_INTERVAL_MINUTES` (default `10` min, clamped `1–10`, `< 0` disables), performing a blue/green swap (`startCandidateTransport` $\rightarrow$ handshake $\rightarrow$ atomic proxy swap $\rightarrow$ graceful drain) whenever a tenant publishes a new binary via `../example/buildt.sh`. Source files (`.go`, `go.mod`, `go.sum`) remain isolated in the tenant repository (`../example/<mnemonic>/`) and are never placed in the deployment root.
3. **Unified Server Logging & Zero Tenant Logic on Server**: Tenant binaries do not initialize their own logger or `.env`; embedded `.properties` bundles stay local inside the tenant worker process, formatting localized messages via `shared.FormatMessage` / `shared.LogInfoMsg(ctx, "<mnemonic>hooks", key, ...)`, and returning pre-formatted `DelegatedLogEntry` records over IPC to be emitted through the parent server's structured `slog` pipeline without any tenant-specific logic on the server.
4. **Locale-Aware Formatting**: Tenant logic formats localized user-facing validation errors and messages matching the request context locale via `shared.FormatMessage(ctx, "<mnemonic>hooks", key, params...)`.
5. **Per-Tenant Themes**: Tenants can supply custom CSS stylesheets (`../example/<mnemonic>/theme.css`) dynamically served by the UI host to brand the workspace.

---

## 📜 Documentation
For deep dives into the system, refer to the `docs/` folder:
- **Architecture Guide**: `docs/ARCHITECTURE.md`
- **SR Routing & RBAC**: `docs/sr-routing-rbac.md`
- **Persistence (OLTP & OLAP)**: `docs/persistence-orm.md`
- **Logging System**: `docs/logging-system.md`
- **Identity Awareness**: `docs/identity-awareness.md`
- **Batch Processing**: `docs/batch-processing.md`
- **Engineering Roadmap & TODO**: `docs/TODO.md`

---

## 🙏 Acknowledgments

AnBB valluvapp stands on the shoulders of an extraordinary open-source and engineering ecosystem. Deep gratitude<sup>1</sup> to:
- **Go & Open-Source Library Maintainers**: The Go language team and every developer and maintainer behind the libraries and tooling that power this stack (including Gin, React, Vite, database drivers, testing utilities, and all direct and transitive dependencies).
- **Database Communities**: The builders and maintainers of **PostgreSQL**, **MySQL**, and **MariaDB**, whose rock-solid engines make dialect-agnostic OLTP and OLAP persistence possible.
- **WSL, Ubuntu & Docker**: **Microsoft WSL**, **Canonical (Ubuntu)**, and **Docker** for making seamless Unix developer workflows on Windows and reproducible multi-database container stacks effortless.
- **AI Platforms & Local Inference**: **Google Gemini** and **Antigravity** for accelerating design, architecture, and engineering iteration, and **Ollama** along with the open-weight / free model communities (including **Gemma** and others) for making capable local inference accessible to everyone.
- **All Enablers**: Every contributor, researcher, and community member whose tools, documentation, and shared knowledge made building this framework possible. And my mentors!

> <sup>1</sup> **Thirukkural (110):**<br/>
> எந்நன்றி கொன்றார்க்கு முய்வுண்டா முய்வில்லை<br/>
> செய்நன்றி கொன்றம கற்கு<br/>
> *"There is a way out for every sin, except ingratitude."* — English translation by P.S. Sundaram (*Penguin Classics*, 1990)

---

## 📄 License
Licensed under the **Apache License, Version 2.0** (`Apache-2.0`). See [LICENSE](LICENSE) and [NOTICE](NOTICE) for full terms and attribution notices.

---
© 2026 AnBB (Āṅgirasa, Bārhaspatya, Bhāradvāja)

