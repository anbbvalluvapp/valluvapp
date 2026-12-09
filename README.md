# AnBB valluvapp

AnBB valluvapp is a **Model-Driven Enterprise Accelerator Framework** designed for high-performance operational environments. It is built for **hands-on engineers** who are willing to roll up their sleeves and work directly in code—people conversant with business domains, data modeling, and full-stack development—not a drag-and-drop no-code builder for non-technical users. By leveraging metadata-driven development, it eliminates boilerplate and accelerates delivery of complex business domains through a unified Go backend orchestration layer and an adaptive React SPA.

*valluvapp pays homage to the Tamil poet Thiruvalluvar; AnBB represents my lineage, that of Āṅgirasa, Bārhaspatya, Bhāradvāja.*

## 🌟 Core Philosophy: Model-Driven Development

The platform is built on the principle that **the data model should be the single source of truth** for the entire stack. Instead of manually writing repetitive API handlers and database queries, valluvapp uses a metadata engine to automate the transactional and analytical functions.

### Key Architectural Force Multipliers
- **Automated API Pipeline**: Domain models automatically drive RESTful endpoints via a clean 3-verb protocol (`GET`, `POST`, `DELETE`) with universal graph mutations and selector binding.
- **Dual-Tier Service Routing & SLA Governance (`/s/` vs `/lr/s/`)**: Strict operational segregation between transactional data CRUD (`/api/:mnemonic/s/:module/*path`, strictly bounded by 60s timeout with zero exceptions) and long-running computational/orchestration operations (`/api/:mnemonic/lr/s/:module/*path`, dynamically bounded between 60s and 300s via tenant configuration). Modules declaratively configure their path contracts (`modules.PathConfig`), enabling the client API resolver (`apiService`) to automatically dispatch requests to the appropriate timeout tier.
- **Metadata-Aware Persistence & Non-Destructive Delta DDL Engine**: Universal row-level multi-tenancy, soft deletes, dirty-check diffing, dialect abstraction (PostgreSQL/MySQL/MariaDB), optimistic concurrency control, UTC date normalization, relational batch hydration, and default expand-only incremental schema migrations (`translatetodb`) across OLTP live, audit, OLAP spool/target, and triggers.
- **Domain Entity Framework**: Uniform `uint64` PK identity, standardized entity capabilities (Creatable, Updatable, Deletable, Versioned, `Polymorphic` via `rel:"linked_to"`), composite business schema uniqueness via `HasUnique` (automatically tenant-scoped in the physical datamodel in the RDBMS), deterministic record presentation via `HasDisplaySpec`, bridge grid projections via `HasReadOnlyVirtual`, declarative form search metadata via `HasSearchParams`, and declarative channel/field-level access control via `HasAccessControl`.
- **Pluggable Tenant Hook Architecture (`shared`)**: Zero-coupling tenant customization via out-of-process tenant hook executables (`<VAPP_TENANT_DIR>/<mnemonic>/<mnemonic>.<os>.<arch>`) communicating over high-throughput Unix domain sockets (with loopback TCP and stdio fallbacks), delegated logging, pipeline interceptors (`BeforeParse`, `AfterParse`, `BeforeExecute`, `AfterExecute`), and entity lifecycle hooks (`BeforeCreate`, `AfterCreate`, `BeforeUpdate`, `AfterUpdate`, `BeforeDelete`, `AfterDelete`).
- **Adaptive Model-Driven React UI**: Zero-clutter React 18 SPA (`theui`) dynamically generating workspaces, forms, projection grids, and collapsible Quick Search (`HasSearchParams`) directly from runtime schema metadata (`_system`, `_linked_to`, `HasDisplaySpec`, field constraints `min`/`max`, schema RBAC `actions`), with canonical Grid & OLAP i18n (`GridColumn`/`ColumnMeta`, 5-locale `grid.json` synced via `geni18n`, `GoType`-aware `Intl` formatting) and universal in-place `ServiceRequest` ticketing and binary `Attachment` workflows.
- **Dual-Mode ReAct Transactional & Analytical Agents**: Autonomous Jeeboombaa AI engine supporting both transactional OLTP ReAct orchestration (`DataAgent` at `/agent/da/*`) and dialect-native OLAP analytical SQL + visualization (`AnalyticAgent` at `/agent/aa/*`), with hierarchical conceptual geography (`core.ScopeGroup`) and spatiotemporal role tenure (`core.UserRoleAssignment`) enforcement, centralized remote NDJSON task-bullet streaming or local Ollama inference, JIT tool discovery, and persistent conversation memory (`Conversation` $\rightarrow$ `PromptAndResponse` $\rightarrow$ `ToolExecutionDetail`).
- **Sliding-Window Security, Pattern-Based RBAC & E2E TLS 1.3 (PQC/mTLS)**: Multi-tenant `HttpOnly` JWT cookies with sliding renewals (`X-Session-TTL`), per-tenant entity/verb RBAC (`core.role_permission`), binary `local` | `oidc` SSO, and opt-in two-leg TLS 1.3 with hybrid ML-KEM (`SecP384r1MLKEM1024` / `X25519MLKEM768`), AES-256-GCM, and mutual TLS (keeping plain HTTP default for local dev).

---

## 📂 3-Repository Workspace Layout

AnBB valluvapp is organized into **three repositories** under [https://github.com/anbbvalluvapp](https://github.com/anbbvalluvapp) that are cloned side-by-side into a single parent `<folder>/`:

```text
<folder>/
├── shared/       # https://github.com/anbbvalluvapp/shared
│   ├── shared/   # Tenant-facing SDK: base entity types, HasAccessControl, query_consts, Interceptor & EntityHook interfaces, delegated logging, IPC worker runtime
│   └── dmodels/  # Domain-specific data models (core, agent, batch, healthcare payer/provider, banking)
├── valluvapp/    # https://github.com/anbbvalluvapp/valluvapp (this repository)
├── example/      # https://github.com/anbbvalluvapp/example (reference tenant hook binaries, configs, themes, buildt.sh)
└── runtime/      # Shared workspace runtime & deployment root (outside all 3 Git repos; created by setup.sh / vapp.sh build)
    ├── vapps.<os>.<arch>    # Central server binary
    ├── vappu.<os>.<arch>    # Local desktop client binary
    ├── <sysid>.env          # Environment profile(s) (e.g. system.env for Docker, syspgmamy.env for host)
    ├── logging.json         # Global logging overlay (seeded from valluvapp/zexec/logging.json)
    ├── certs/               # Optional local self-signed TLS/mTLS certs (generated by zexec/gencerts.sh)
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
- `runner/`: Administrative & daemon CLI runner (`startsvcs`, `startadmin`, `startself`, `translatetodb`, `managetenant`, `runbatch`, `loadolap`, `geni18n`).
- `vapp_test/`: Centralized Go unit, integration, and volume test suite.
- `zexec/`: Local development environment templates, container compose manifests (HTTP default + `tlsdc.yml` / `gencerts.sh` + `oidcdc.yml`), and SQL init scripts.
- `setup.sh`: Clones sibling `shared` and `example` repositories into `<folder>/`.

### Frontend (`valluvapp/theui/`)
- `theui/theapp/`: Adaptive React 18 business SPA built with Vite into `theui/dist-app/` (multi-tab workspace, metadata-driven forms, projection grids with 5-locale `grid.json` i18n, schema-gated actions, Jeeboombaa transactional and analytic chat).
- `theui/theadmin/`: Isolated React 18 tenant admin console built with Vite into `theui/dist-admin/` with zero shared React code and full 5-locale i18n (users, self-care users, roles, `RolePermissionsMatrix` pattern-based permissions, scope groups, role assignments, user groups, reference data, categories, and read-only batch runs).
- `theui/theself/`: Isolated two-column Customer Self-Care SPA built with Vite into `theui/dist-self/` (`/:mnemonic/theself/`, 5-stop theme palette, 5-locale RWA UX, customer hierarchy navigation, call-center/customer Service Requests, and scoped DataAgent chat via `/api/:mnemonic/sc/*`, zero shared React code).

---

## 🔐 Security, SSO & Sliding Sessions
- **Control-Plane, Business-Plane & Self-Care Plane Isolation**:
  - Tenant administrators (`userId == mnemonic`) authenticate exclusively via local password on `theadmin` (`/:mnemonic/theadmin/`, `:9380` → `startadmin` `:9480`, `admin_token`, `realm: "admin"`).
  - Staff business users authenticate on `theapp` (`/:mnemonic/theapp/`, `startsvcs` `:9280`, `auth_token`, `realm: "app"`, enforcing `shared.HasAccessControl` metadata via `DomainModule.ResolveEntityTable` to block/restrict admin & self-care core entities `u`/`r`/`rp`/`ura`/`sg`/`ug`/`up`/`scu`/`scp`).
  - External customers authenticate on `theself` (`/:mnemonic/theself/`, `:9580` → `startself` `:9680`, `/api/:mnemonic/sc/*`, `sc_token` `Path=/api/:mnemonic/sc`, `realm: "sc"`) backed by isolated `core.SelfCareUser` (`scu`) and `core.SelfCarePassword` (`scp`) bound to a single domain root record (`RootModule`, `RootEntity`, `RootEntityId`) with 3-tier schema-driven access, entity-anchored SR visibility (including call-center tickets), and scoped DataAgent conversations (`Conversation.UserType = "SELFCARE"`, default `"STAFF"`).
- **Pattern-Based Entity/Verb RBAC (`core.role_permission`)**: Controlled per tenant via `TenantConfig.rbac_mode` (`enforce` default, coercing empty/legacy `off` values | `audit`). Rules bind a `coremodel.Role` to comma-separated `path.Match` glob patterns on `Module` and `Entity` (e.g., `*`, `Claim*`, `ServiceRequest*,Attachment`) with `CanRead`, `CanCreate`, `CanUpdate`, and `CanDelete` flags evaluated with logical-OR union semantics across active in-window roles (`core.user_role` and `core.user_role_assignment`), backed by a 60-second per-user cache invalidated on core RBAC lifecycle changes (cross-process changes made in `startadmin` converge within the 60s TTL in `startsvcs`). Pipeline path/query enforcement (`authorizeLibraryRequest`, `authorizeSegments`), guarded depth hydration (`HydrateEntitiesWithGuard`), deep-graph `POST` writes (including `ManyToMany` target `ActionRead` and linked `core.Address`), `POST /library`, attachment streaming, `DataTools`, and `/s/agent/da/schema` (`Cache-Control: private, no-cache`, user+`PermHash`-salted ETags) all honor `rbac_mode`, managed in `theadmin` via `RolePermissionsMatrix`.
- **Tenant-Scoped HttpOnly JWT Authentication**: Client sessions use an `HttpOnly` cookie (`auth_token`, `admin_token`, or `sc_token`) pinned to `HS256` and scoped to `Path=/api/<mnemonic>` (or `/api/<mnemonic>/admin` or `/api/<mnemonic>/sc`), protecting tokens from XSS theft while allowing concurrent multi-tenant browser sessions. `POST /api/:mnemonic/auth/logout`, `/admin/logout`, and `/sc/logout` clear cookies server-side without in-memory session state.
- **Per-Tenant OIDC + PKCE SSO (`local` | `oidc`)**: Business users default to `local` password auth or opt into pure OIDC + PKCE (`auth_mode: "oidc"` with `oidc` settings in `TenantConfig`; no hybrid mode). Verified IdP tokens resolve active `coremodel.User` records via `modules.ResolveSSOUser` (retaining full RBAC, `UserRoleAssignment`, and OLAP entitlements) and mint the tenant-scoped `auth_token` cookie. A lightweight mock OIDC IdP (`zexec/oidcdc.yml`, launched by `zexec/sysdc.sh`) and sample tenant (`../example/kural/kural.json`) are included for local SSO testing.
- **Salted bcrypt Password Expiry, Rotation & Admin Reset**: Local passwords use salted bcrypt hashing via a unified password engine (`modules/password*.go`), enforce a tenant-configurable `password_validity_days` window (default and hard cap: `90` days), hash-based non-reuse, and automatic end-dating of prior active passwords so at most one active password exists per user. Expired credentials trigger an in-place change-password flow on login (`403 PASSWORD_EXPIRED`), voluntary password changes revoke the session cookie and lock open UI windows (`BroadcastChannel`) until re-authenticated, and admins reset credentials via `POST /api/:mnemonic/admin/set-password`.
- **Sliding Window via `X-Session-TTL`**: Default session TTL is 15 minutes (`900s`). When authenticated requests occur with `< 5 minutes` remaining, `thesvcs` reissues a fresh cookie and sends `X-Session-TTL: 900`. Otherwise, it emits the exact remaining seconds.
- **Dynamic UI Sync**: A global `fetch` interceptor inspects `X-Session-TTL` on every API response, dynamically updating the session countdown in the user profile popover and user badge progress bar.
- **Opt-In End-to-End TLS 1.3 + Hybrid PQC (CNSA 2.0) + mTLS**: Plain HTTP remains the default when `VAPP_TLS_CERT_FILE`/`VAPP_TLS_KEY_FILE` are unset. When enabled (`./zexec/sysdc.sh up --tls` or `VAPP_TLS_*`), Leg 1 (Browser/CLI ↔ Nginx) negotiates TLS 1.3 + `SecP384r1MLKEM1024` / `X25519MLKEM768` (`TLS_AES_256_GCM_SHA384`), Leg 2 (Nginx ↔ `thesvcs`/`theadminsvcs`/`theselfsvcs`) strictly enforces hybrid ML-KEM (`VAPP_TLS_PQC_STRICT=true`) + mTLS using ECDSA P-384 / SHA-384 certs (`zexec/gencerts.sh`), `vapps healthcheck` probes TLS/mTLS natively, and `vappu` supports `-tlsCaFile` / `-tlsCertFile` / `-tlsKeyFile`.
- **In-Place Re-Authentication**: When a session expires or returns 401, an in-place modal prompts for credential renewal (or SSO continuation for OIDC tenants) without losing active form edits or tab context.

---

## 🤖 Agentic AI Engine (`modules/agent`)

valluvapp incorporates an enterprise-grade **Reason-Act (ReAct)** agent engine that operates across two primary paradigms:

### 1. Dual Execution Modes
- **Remote Mode (`-remote`)**: Both model inference and agent orchestration are handled centrally by `thesvcs` at `/api/:tenant/lr/s/agent/da` (`DataAgent`, OLTP ReAct) and `/api/:tenant/lr/s/agent/aa` (`AnalyticAgent`, OLAP analytical SQL) under the long-running timeout tier. When the client sends `Accept: application/x-ndjson`, the server runs the bounded reasoning loop, emits live `< 50`-character NDJSON task bullets as each planning, tool, and synthesis step finishes (`modules.EmitStreamEvent`), dispatches tools in-memory, and flushes the final synthesized response + metrics to `theui`'s expandable task header. Both modes persist turns (`Conversation` $\rightarrow$ `PromptAndResponse` $\rightarrow$ `ToolExecutionDetail`) tagged with `AgentKind` (`oltp` / `olap`) and a `ConversationId` prefixed with `data_`, `olap_`, or `sc_`.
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

## 🚀 Quick Start & CLI Reference

### Workspace Checkout (All 3 Repositories)
```bash
mkdir <folder> && cd <folder>
git clone https://github.com/anbbvalluvapp/valluvapp.git
cd valluvapp
./setup.sh            # Clones ../shared and ../example via HTTPS (pass --ssh for SSH) and initializes ../runtime/
```

> [!TIP]
> **Windows Hosts (WSL `Ubuntu-26.04`):** Launch all `.sh` scripts from `<folder>/valluvapp` via `wsl -d Ubuntu-26.04 bash -ic "cd <wsl_path_to_folder>/valluvapp && ..."` so Go `1.26.4+` and Node.js `24+` are on `PATH`.

- **Prerequisites:** Go `1.26.4+` (CGO enabled, identical minor+patch version across server & tenant hooks), Node.js `24+` / npm, OpenSSL `3.5+` (for `--tls` certs), PostgreSQL / MySQL / MariaDB, Docker.

```bash
# 1. Start databases & application stack in plain HTTP (default for local dev):
./zexec/dbdc.sh && ./zexec/sysdc.sh up
#    Business UI: http://localhost:9180/<mnemonic>/theapp/
#    Admin UI   : http://localhost:9380/<mnemonic>/theadmin/
#    Self-Care  : http://localhost:9580/<mnemonic>/theself/

# 2. Or enable Opt-In E2E TLS 1.3 + Hybrid PQC + mTLS (self-signed P-384 certs):
./zexec/sysdc.sh up --tls   # auto-generates certs via ./zexec/gencerts.sh into ../runtime/certs if missing
#    Business UI: https://localhost:9443/<mnemonic>/theapp/
#    Admin UI   : https://localhost:9343/<mnemonic>/theadmin/
#    Self-Care  : https://localhost:9543/<mnemonic>/theself/

# 3. Build native server, tenant hooks, UI & desktop client binaries into ../runtime/:
./vapp.sh build all
```

👉 **All `./vapp.sh`, `../example/buildt.sh`, `zexec/*.sh`, `vapps` CLI commands (`startsvcs`, `startadmin`, `startself`, `translatetodb`, `managetenant`, `runbatch`, `loadolap`, `geni18n`, `healthcheck`), `vappu` flags, `VAPP_*` environment variables, and `logging.json` overrides** live in **[CLI, Utilities & Configuration Guide](docs/utils.md)**.

---

## 🔌 Pluggable Tenant Customization (`shared` & Tenant Hooks)

Tenants can plug in custom domain interceptors (`BeforeParse`, `AfterParse`, `BeforeExecute`, `AfterExecute`), entity lifecycle hooks (`BeforeCreate`, `AfterCreate`, `BeforeUpdate`, etc.), and embedded multi-locale resource bundles with their own independent SDLC velocity without receiving or compiling the core server codebase:
1. **Compile Against `shared` + `dmodels` Only**: A tenant binary (`../example/<mnemonic>/<mnemonic>.go`) imports `valluvapp/shared` and the relevant domain models (`valluvapp/dmodels/*`) from the sibling `../shared/` repository, registers its `shared.Interceptor` via `shared.RegisterTenantInterceptor("<mnemonic>", ...)`, registers embedded localized `.properties` via `shared.RegisterTenantResourceFS("<mnemonic>", "<mnemonic>hooks", embeddedFS)`, and calls `shared.ServeTenantHooks()` in `main()`.
2. **Out-of-Process Discovery, IPC Handshake & Zero-Downtime Hot-Reload**: At runtime, `vapps` discovers `<VAPP_TENANT_DIR>/<mnemonic>/<mnemonic>.<os>.<arch>` (with `<mnemonic>` fallback), verifies exact `GOOS`, `GOARCH`, and **identical Go version parity down to the minor and patch version** (e.g., if the server is built on Go `1.26.8`, tenant hook binaries must also be built on Go `1.26.8`; any minor or patch mismatch is rejected), and negotiates the initial handshake, receiving registered `EntityHooks`. A background reloader checks executable timestamps on `VAPP_HOOK_RELOAD_INTERVAL_MINUTES` (default `10` min, clamped `1–10`, `< 0` disables), performing a blue/green swap (`startCandidateTransport` $\rightarrow$ handshake $\rightarrow$ atomic proxy swap $\rightarrow$ graceful drain) whenever a tenant publishes a new binary via `../example/buildt.sh`. Source files (`.go`, `go.mod`, `go.sum`) remain isolated in `../example/<mnemonic>/` and are never placed in the deployment root.
3. **Unified Server Logging & Zero Tenant Logic on Server**: Tenant binaries do not initialize their own logger or `.env`; embedded `.properties` bundles stay local inside the tenant worker process, formatting localized messages via `shared.FormatMessage` / `shared.LogInfoMsg(ctx, "<mnemonic>hooks", key, ...)`, and returning pre-formatted `DelegatedLogEntry` records over IPC to be emitted through the parent server's structured `slog` pipeline without any tenant-specific logic on the server.
4. **Locale-Aware Formatting**: Tenant logic formats localized user-facing validation errors and messages matching the request context locale via `shared.FormatMessage(ctx, "<mnemonic>hooks", key, params...)`.
5. **Per-Tenant Themes**: Tenants can supply custom CSS stylesheets (`../example/<mnemonic>/theme.css`) dynamically served by the UI host to brand the workspace.

---

## 📜 Documentation
For deep dives into every subsystem, refer to the `docs/` folder:
- **Recent Changes (2026-12-08)**: [docs/CHANGES_20261208.md](docs/CHANGES_20261208.md)
- **CLI, Utilities & Configuration**: [docs/utils.md](docs/utils.md)
- **Architecture Guide**: [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md)
- **SR Routing & RBAC**: [docs/sr-routing-rbac.md](docs/sr-routing-rbac.md)
- **Persistence (OLTP & OLAP)**: [docs/persistence-orm.md](docs/persistence-orm.md)
- **Incremental Delta DDL**: [docs/incremental-delta-ddl.md](docs/incremental-delta-ddl.md)
- **Form-Based Search**: [docs/formbased-search.md](docs/formbased-search.md)
- **Logging System**: [docs/logging-system.md](docs/logging-system.md)
- **Identity Awareness**: [docs/identity-awareness.md](docs/identity-awareness.md)
- **Batch Processing**: [docs/batch-processing.md](docs/batch-processing.md)
- **Features & Things to Do**: [docs/TODO.md](docs/TODO.md)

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
