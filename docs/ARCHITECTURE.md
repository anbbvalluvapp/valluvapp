### System Architecture: Model-Driven Framework
#### High-Level Design
The valluvapp architecture is a **Model-Driven Backend Framework**. Unlike traditional architectures where API endpoints are manually mapped to service methods and database queries, this system treats the **Data Model** as the primary driver of behavior.
The core objective is to eliminate "boilerplate fatigue" by automating the mapping between Domain Entities $\rightarrow$ Database Tables $\rightarrow$ REST Endpoints with built-in multi-tenancy, soft deletion, and graph hydration.

#### Architectural Philosophy: Self-Contained Core & Minimal Dependencies
In Valluvapp, **KISS, DRY, and YAGNI** are explicitly about remaining **self-contained** and avoiding third-party library lock-in and external lifecycle dependency chains. Rather than pulling in heavyweight ORMs, plugin frameworks, workflow engines, or vendor AI SDKs, the platform builds directly on Go's standard library (`net/http`, `database/sql`, `reflect`, `encoding/json`, `log/slog`, `embed`, `net`, `os/exec`) and restricts external dependencies strictly to the minimal, inescapable infrastructure layer:
* **HTTP Routing:** `gin` (`github.com/gin-gonic/gin`)
* **Database Drivers:** Native SQL drivers (`pgx`, `go-sql-driver/mysql`)
* **Log Rotation:** `lumberjack` (`gopkg.in/natefinch/lumberjack.v2`)
* **Synthetic Test/Volume Data:** `gofakeit` (test suites only)

All higher-order capabilities—repository SQL compilation, graph hydration, out-of-process tenant IPC, OLAP E+T/L orchestration, and multi-provider LLM HTTP clients—are intentionally implemented with lean, owned Go code so upgrades, security audits, and runtime behavior remain 100% under project control.

--------------------------------------------------------------------------------

#### ⚙️ The Architecture Pillars
##### 1. The Model Engine (dmodelcore)
At the heart of the system is dmodelcore, which defines how domain entities are structured and how they behave.
* **Identity Model**: Single uint64 is the universal primary key across all database entities:
  * 0: Unpersisted / new entity.
  * >0: Persisted entity in the datastore.
  * No UUID or composite primary keys. Composite uniqueness constraints are declared at the schema level using HasUnique.
* **Capability Interfaces**: Uses composition and interfaces to define entity capabilities:
  * Creatable: Handles immutable identity, creation timestamps, and optimistic locking (Version).
  * Updatable: Tracks last update metadata and enables snapshot dirty-checking.
  * Deletable: Implements soft-delete logic via an Active boolean flag and DeactivatedOn timestamp.
  * Versioned: Manages concurrency version numbers (version = version + 1).
  * Polymorphic / PolymorphicSetter: Enables cross-domain entities (such as Attachment and ServiceRequest) to link dynamically to any target entity via (EntityTypeName, EntityTypeVersion, EntityId).
  * HasDisplaySpec: Marker struct declaring formatted presentation fields (fields:"..." format:"...") for deterministic UI titles and summary labels.
  * HasReadOnlyVirtual: Marker struct declaring projection attributes (fields:"BelongsToEntity.Attribute", max 8) for bridge/junction tables to project related fields on UI grids without data duplication.
  * HasSearchParams: Marker struct declaring up to 5 searchable Go attributes (`fields:"Attr1,Rel.Attr2,..."`, direct or 1-level relation path) on key domain entities to drive metadata-only form-based search without hardcoded UI schemas (see `docs/formbased-search.md`).
  * HasAccessControl: Marker struct declaring entity-level channel and principal controls (`app`, `library`, `safe_fields`, `max_depth`, `grantable`, `selfcare`); omitted on standard domain entities (defaulting to unrestricted `app:"all"`, `library:"all"`, `grantable:true`).
* **Metadata Tagging**: Uses Go struct tags to define database schema attributes directly in code:
  * `@attr`: Defines column names, sizes, nullability, min/max constraints (min:, max:), and primary keys.
  * `@rel`: Defines relationships (BelongsTo, HasMany, ManyToMany, LinkedTo) for recursive graph hydration and polymorphic associations.
  * `@comment`: Stores documentation used for auto-generating DB comments and UI hints.
* **Relationship Conventions**:
  * b belongs_to a: Child b carries the foreign key column a_id to a(id). Operates uniformly intra-schema and cross-schema (e.g. WithTenant placing tenant_id on domain tables pointing to core.tenant(id)).
  * a has_many b (Intra-schema): Navigation mirror of belongs_to; child b holds the FK, no bridge table exists.
  * Bridge Links (schemaa.a_b): For Many-to-Many or decoupled cross-schema links, the declaring entity's schema (schemaa) hosts the bridge table schemaa.a_b, linking schemaa.a(id) to schemab.b(id) while keeping schemab completely decoupled.
  * Polymorphic Links (a linked_to b): Associates cross-domain operational entities (e.g. WithAttachments linking to core.attachment) directly via (entity_type_name, entity_type_version, entity_id) without requiring per-entity bridge tables, including cascading soft-deletes.
* **Core Operational & Attachment Entities (coremodel)**:
  * *Decoupled Binary Storage*: File attachments split metadata (`Attachment`) from raw binary payloads (`AttachmentContent` using `dmodelcore.Blob`), keeping entity graph reads lightweight while supporting streaming upload/download endpoints.
  * *Service Requests, User Groups & Dynamic RBAC*: First-class `coremodel.Role` (`Category`, `Code`, `Name`, `Description`; `User.Roles` via `core.user_role`), `coremodel.RolePermission` (`rp`, `Role *Role`, `Module` and `Entity` comma-separated glob patterns, `CanRead`/`CanCreate`/`CanUpdate`/`CanDelete`, `HasUnique` on `RoleId,Module,Entity`), `coremodel.UserGroup` (`Code`, `Name`, `Description`, `AssignmentStrategy`: `SELF_ASSIGN` | `RANDOM`, `Manager *User`, `Users []*User` via `core.user_group_user`), `ServiceRequest` (self-parenting `Parent`/`Children`, polymorphic linkage, immutable `ServiceRequestNote` audit thread), `Category`, `SubCategory`, and `ReferenceData`.
  * *Two-Stage Service Request Routing & Anti-Poaching Governance (`modules/core/lifecyclep.go`)*:
    1. **Stage 1 (Group Routing)**: On `POST /api/:mnemonic/s/core/sr`, if both `AssignedGroup` and `AssignedUser` are omitted, `BeforeCreate` invokes JIT AI triage (`TriageServiceRequest`) against active tenant `UserGroup` definitions and records an immutable `[AI Triage]` `ServiceRequestNote` (when `AssignedUser` is explicitly provided without a group, AI triage is bypassed for direct assignment). Once grouped, `RANDOM` groups auto-assign an active member via `crypto/rand`; `SELF_ASSIGN` groups queue the ticket unassigned.
    2. **Stage 2 (Assignment & Anti-Poaching)**: Active group members may self-assign unassigned tickets (`POST /api/:mnemonic/s/core/sr/:id`, advancing `OPEN` $\rightarrow$ `IN_PROGRESS`). Tickets assigned to an active member are protected against peer poaching (`403 Forbidden`); reassignment or cross-group rerouting is restricted to the current assignee, the group `Manager`, or `ADMIN`/`MANAGER` roles (or unlocked automatically if the assignee becomes inactive/leaves the group).
    3. **Employee Departure & Bulk Transfer**: Soft-deleting a `User` (`userLifecycleHook.AfterDelete`) deactivates their `core.user_group_user` memberships and re-queues unresolved tickets back to their groups. Administrative bulk transfer is supported transactionally via `POST /api/:mnemonic/s/core/sr/transfer` (`from_user_id`, `to_user_id`, `user_group_id`, `reason`).
* **Schema Registry**: A centralized registry that maps Go types to physical tables and resolves relationships across schemas dynamically at runtime.

##### 2. The Repository Engine (persistence)
The persistence layer is a policy-enforcing **Repository Engine** that separates operational intent from dialect-specific execution.
* **Dialect Abstraction & Encapsulation**: Supports multiple SQL dialects (PostgreSQL, MySQL, MariaDB) through a unified Dialect interface. The dialect encapsulates database-specific SQL syntax differences (e.g., parameter placeholder formatting, native PostgreSQL ILIKE vs. ANSI case-insensitive comparisons), keeping query compilation completely dialect-agnostic.
* **Query Compilation Safety**: Defensive compilation rules prevent malformed queries, such as failing fast on empty IN value sets with a user error, and automatically converting wildcard operators (LIKE/ILIKE) on non-string types into type-safe equality checks (=).
* **Optimistic Concurrency Control (OCC)**: On versioned updates, the persistence layer verifies that rows were actually affected (RowsAffected() > 0). If zero rows are affected (indicating a concurrent modification or stale version), it surfaces a concurrency conflict error to prevent silent write loss.
* **UTC Date Normalization**: Standardizes timestamp and date persistence to UTC, preventing timezone offsets from corrupting pure calendar dates (yyyy-mm-dd).
* **Payload & Graph Minimization**: Suppresses unnecessary tenant object hydration on non-core domain records, and eliminates circular or redundant JSON serialization.
* **Connection Singletons**: Database connections and connection pools are managed globally as singletons under core.GetSysContext(), while row-level tenant isolation is enforced at query generation time.
* **Airtight Multi-Tenant Enforcement**: Enforces row-level and schema-level isolation on all tenanted tables (table.IsTenanted()):
  * **DDL UNIQUE Constraints**: Domain models declare HasUnique purely on business attributes (e.g. unique:"MemberNumber"), while ANSIDialect.BuildUniqueConstraints automatically prepends tenant_id (UNIQUE (tenant_id, member_num)) on all tenanted tables so two tenants never collide on business keys.
  * **SELECT**: Queries automatically inject tenant_id = ? (failing closed if no valid tenant is in context).
  * **INSERT**: resolveValue unconditionally forces tenant_id from the context's coremodel.TenantKey, overwriting any caller-supplied payload value and preventing tenant spoofing.
  * **BelongsTo FK Ownership**: When an incoming write references an existing BelongsTo parent by ID (Id > 0) on a tenanted table, processBelongsTo verifies within the active transaction that the referenced row belongs to the caller's tenant.
  * **UPDATE**: BuildUpdateQuery appends AND tenant_id = ? to WHERE id = ?.
  * **DELETE**: BuildDeleteQuery appends AND tenant_id = ? to soft-delete statements.
  * **ManyToMany Bridge Tables**: Junction lookups, upserts (ON CONFLICT), /library search joins, in_subquery path traversals, and orphan deactivations are strictly scoped by tenant_id and active = true.
* **Relational Batch Hydration (HydrateEntities)**: Eliminates the N+1 query problem by batch-fetching related entities across the entire result set using batched SQL IN (?, ?, ...) queries up to a configurable depth limit (default 3).
* **Soft Delete Filtering**: Select queries automatically inject active = true, unless explicitly instructed otherwise.
* **Case-Insensitive Field & Column Matching**: Predicate compilation and projections in the repository engine match struct fields against table columns case-insensitively across both Go FieldName and database ColumnName, preventing casing discrepancies between REST payloads and database schemas.
* **Non-Destructive Incremental Delta DDL Evolution (`persistence/ddlsnapshot.go`, `persistence/ddldiff.go`, `runner/cmdtranslatetodb.go`)**: Incremental delta mode is the default behavior of `translatetodb` when `-full`/`-drop` are omitted, assembling cumulative physical state chronologically from `<outpath>/<mnemonic>/*/translatedtodb_snapshot.json` (folding `Executed=true` snapshots only when `-execute=true` to ignore trailing or interleaved dry-run previews, honoring `drop_reset`, and prompting to switch to `-full` when 0 snapshots exist) and emitting strictly additive DDL across OLTP live, audit (with ordinal-independent explicit-column PostgreSQL `AUDIT_FN_DDL`), OLAP spool (`olap.*`), OLAP target (`<schema>_o_.*`), analytical indexes, and `trigger_sha256`-tracked E+T triggers. Removed objects are retained with warnings (relaxing `NOT NULL` without `DEFAULT` on live and OLAP tables); new `NOT NULL` columns, `NULL → NOT NULL` tightening, narrowing, incompatible type changes, and dialect switches (across all modes once snapshots exist) fail fast (see `docs/incremental-delta-ddl.md`).

##### 3. The Automated API Pipeline (modules/base)
The primary force multiplier is the generic Pipeline implemented in modules/base.
* **Strict 3-Verb Protocol**: The API standardizes on three clean HTTP verbs, deliberately eliminating PUT and PATCH (405 Method Not Allowed) to maintain an unambiguous mutation contract (all module metadata descriptions must mirror this 3-verb contract):
  * **GET /entity**: List or search entities with criteria filtering and batch hydration.
  * **GET /entity/{id-or-selector}**: Fetch a single entity or sub-graph by primary key or criteria filter.
  * **POST /entity**: Universal mutation endpoint for single entities or array payloads ([{...}, {...}]). Performs deep graph upserts using dirty-checking diffs within a transaction. Rejects `Active=false` payloads on `POST` to enforce explicit soft-delete semantics via `DELETE`.
  * **DELETE /entity/{id}**: Universal soft-delete endpoint within tenant boundaries.
* **Tenant Node Gating (gateTenantNodeAccess)**: Direct mutations (POST, DELETE) on core.tenant remain blocked with 405 Method Not Allowed. However, GET /api/:mnemonic/s/core/tenant is permitted for tenant self-inspection: an authenticated user of tenant T can inspect their own tenant record, while cross-tenant reads are rejected with 401 Unauthorized, and administrative sysContext retains uninhibited global inspection capability.
* **Hierarchical Path Resolution**: Evaluates recursive REST paths of arbitrary depth (e.g., /e1/{selector}/c1/{selector}/c2), enforcing foreign key constraints from parent segments down to the leaf.
* **Case-Insensitive Alias Resolution**: Path traversal resolves module EntitiesMap shorthand aliases (/c/, /pr/) and full PascalCase entity names case-insensitively.
* **Dual-Tier Service Routing & SLA Governance (/s/ vs /lr/s/)**:
  * **Pure Transactional CRUD (/api/:mnemonic/s/:module/*path)**: Strictly bounded by the server's standard 60-second WriteTimeout with zero special-case dispensation. Database CRUD queries, graph navigations, and /library searches execute here rapidly (<100ms).
  * **Long-Running Services (/api/:mnemonic/lr/s/:module/*path)**: Dedicated execution tier enforcing longRunningTimeoutMiddleware(). Loads TenantConfig.LongRunningTimeoutSeconds (default: 300s, clamped strictly between 60s and 300s) to dynamically extend the HTTP socket write deadline.
  * **Declarative Path SLA Governance**: Modules declare endpoint actions and route contracts via modules.PathConfig (Path, LongRunning, Description). The server publishes these via /i, /i/:module, and /creds. The client-side API resolver (apiService) inspects this metadata to dispatch to /lr/s/ or /s/ automatically.
  * **Proxy Parity**: Nginx reverse proxy routes location ~ ^/api/[^/]+/lr/s/ with proxy_read_timeout 300s; proxy_send_timeout 300s;, keeping timeouts completely decoupled from endpoint names.
* **Pluggable Interceptors, Authorization, Unix Domain Socket IPC & Entity Lifecycle Hooks (shared / modules)**:
  * **Pattern-Based Entity/Verb RBAC Enforcement (`modules/authz*.go`, `modules/base/basep.go`, `persistence/persistence.go`)**: Controlled per tenant via `TenantConfig.rbac_mode` (`enforce` default, coercing empty/legacy `off` values | `audit` logs would-deny events via `rbac.audit.would_deny`). `coremodel.RolePermission` binds a `Role` to comma-separated `path.Match` glob patterns on `(Module, Entity)` (`*`, `hc*`, `Claim*`, `ServiceRequest*,Attachment`) evaluated with logical-OR union semantics across active, in-window roles from both `core.user_role` and `core.user_role_assignment`, backed by a 60-second per-user cache (`InvalidateAuthzCache` triggered by `core` role/user/assignment lifecycle hooks within the writing process; cross-process changes in `startadmin` converge on `startsvcs` within the 60s TTL, and transient DB errors never poison the cache). Enforced directly in `modules/base/basep.go` (`authorizeLibraryRequest` and `authorizeSegments` for path/payload segments), guarded relation hydration (`HydrateEntitiesWithGuard` / `TableReadGuard` skipping unauthorized `depth > 0` targets), deep-graph `POST` writes in `persistSingleEntity`/`processOtherRelations` (`ActionCreate` on `Id == 0`, `ActionUpdate` on dirty `Id > 0`, parent `ActionUpdate` + linked target `ActionRead` on `ManyToMany` fields, plus linked `core.Address`), `POST /library` (`READ` on every referenced entity in `enforceNodeBoundaries`), attachment streaming (`handleAttachmentContent`), `sr/transfer`, `DataTools`, and `/s/agent/da/schema`. Zero-role users are denied implicit `core` reads (`core.User`/`core.Tenant` require at least one active rule; `core.UserGroup` requires `core.ServiceRequest` read). Trusted internal system/framework lookups execute with `core.WithAuthChannel(ctx, core.ChannelInternal)`.
  * **Request Interceptor Chain + Per-Entity Validation**: Every request runs through `BuildInterceptorChain`: Common Interceptors (`ContextBindingInterceptor`) $\rightarrow$ Tenant Interceptors (`BeforeParse`, `AfterParse`, `BeforeExecute`, `AfterExecute`). Schema validation executes per persisted entity inside `persistSingleEntity` *after* `BeforeCreate`/`BeforeUpdate` lifecycle hooks, allowing tenant hooks to normalize fields or populate defaults before schema constraints are enforced.
  * **High-Performance Unix Domain Socket IPC (`shared.ServeTenantHooks`)**: `thesvcs` spawns out-of-process tenant hook executables (`<VAPP_TENANT_DIR>/<mnemonic>/<mnemonic>.<os>.<arch>`, with `<mnemonic>` fallback) with scrubbed OS environments (preventing server DB credentials or JWT keys from leaking) and communicates over Unix Domain Sockets, with loopback TCP (`127.0.0.1:0`) and stdio fallbacks.
  * **Entity Lifecycle Hooks (`shared/entity_hooks.go`)**: Granular entity lifecycle milestones (`BeforeCreate`, `AfterCreate`, `BeforeUpdate`, `AfterUpdate`, `BeforeDelete`, `AfterDelete`) dispatch domain mutations across the IPC boundary via `TypedEntityHook[T]`.
  * **Typed Domain Payloads & Sparse-Update Preservation**: Tenant hooks compile only against `shared` and `dmodels/*` (without server internals), receive concrete typed `*dmodels.<Entity>` pointers in lifecycle events, and return mutated structs whose modified fields are automatically merged into the pipeline's sparse-update `presenceRegistryKey` (`entityPresence`).
  * **ABI Handshake, Hook Discovery & Blue/Green Hot-Reload (`MilestoneHandshake`)**: On worker startup, `MilestoneHandshake` verifies exact `GOOS`, `GOARCH`, and **identical Go version parity down to the minor and patch version** between host and tenant binaries (e.g., if the server is built with Go `1.26.8`, every tenant hook binary must also be built with Go `1.26.8`; any minor or patch version mismatch fails the handshake), drains startup logs, and returns `EntityHooks` (the registered entity hook keys) so the host only dispatches IPC calls for entities the tenant actually hooks. A background reloader (`VAPP_HOOK_RELOAD_INTERVAL_MINUTES`: `1–10` min, `0`/unset = `10` min, `< 0` disabled) stats tenant binaries (`<mnemonic>.<os>.<arch>` or `<mnemonic>`), starts and handshakes a new candidate worker before swapping `p.transport`/`registeredEntityHooks`, and gracefully drains in-flight requests on the old worker (`drainAndShutdown`)—keeping the existing worker live if a newly published binary fails verification.
  * **Delegated Logging & Dynamic Hot-Reloading**: Tenant hook processes emit structured log entries via `shared.Log` / `shared.LogInfoMsg` through the unified logging subsystem, replayed across IPC into the host's `logging.Logger`. Tenant hook executables operate under the `<mnemonic>hooks` module namespace to eliminate collision with core modules, while retaining the ability to log to core namespaces (`base`, `common`, `core`) using `print.message`. Global configuration loads the embedded `logging/resources/logging.json` baseline (`max_size_mb: 64`, `max_backups: 8`, `max_age_days: 28`, `shorten_prefix_length: 1`, `code_forensics: true`, `include_std: true`, reload interval clamped to max `10` min) and overlays any external `logging.json` discovered recursively via `core.FindAndLoadContents` from the deployment/working directory (`.`), injecting `VAPP_LOG_DIR` and `VAPP_LOG_DBCS` directly from env; per-tenant `<VAPP_TENANT_DIR>/<mnemonic>/logging.json` levels layer additively using a strict 4-tier precedence (Tenant Namespace > Global Namespace > Tenant Root > Global Root) with periodic hot-reloading.
  * **Embedded Multi-Locale Resource Bundles**: Tenant hook executables embed localized `.properties` files (e.g., `resources/messages_{locale}.properties`) via `//go:embed resources/*` and `shared.RegisterTenantResourceFS`, formatting localized validation errors and messages directly inside the tenant process via `shared.FormatMessage(ctx, namespace, key, params...)` using the request locale propagated in `ipcRequest.Locale` (`core.GetLocale(ctx)`).

##### 4. Domain Modules (modules/*)
Modules are partitioned by business domain:
* **Standard Modules**: Primarily declare their Schema and EntitiesMap, relying completely on base.Pipeline for all API endpoints.
* **Advanced Modules**:
  * `modules/agent`: Unified AI module organized into 10 clean files (init.go, commons.go, errorcodes.go, dataagent.go, dataagentp.go, analyticagent.go, analyticagentp.go, tools.go, olapsql.go, llmp.go) built on a shared Agent base (DataAgent / AnalyticAgent) and Tool base (DataTool / AnalyticTool). Routes operate under /agent/da/* (OLTP ReAct), /agent/aa/* (OLAP SQL + visualization), and /agent/* (shared session, title, conversations, audit), persisting Conversation (ConversationId prefixed with data_ / olap_, AgentKind oltp / olap, 64-char default titles) $\rightarrow$ PromptAndResponse $\rightarrow$ ToolExecutionDetail for full historical replay.
  * `modules/batch`: Tenant-isolated mass batch engine (batchmodel.BatchRun) supporting self-contained streaming hierarchical CSV (#HDR, core.<mnem>, pre-order stack assembly) and streaming JSON/NDJSON ("_e" per-record shorthand), filename-based <module>-<timestamp>.(csv|json|ndjson) routing with immediate tenant module license gating, natural-key (Id == 0) FK/M2M resolution, idempotent Active=0 $\rightarrow$ DELETE routing, parallel chunk fan-out with (TargetModule, RootMnemonic) boundary barriers, and .err.csv/.err.ndjson replay files under <VAPP_TENANT_DIR>/<mnemonic>/batch/{incoming,processing,finished,failed}.
  * **Unified Usage Metering (`coremodel.UsageLedger` & `modules/base/usage.go`)**: Append-only sparse OLAP fact table capturing both Pipeline.Execute API telemetry (API_EXEC: OccurredAt, OccurredTill, DurationUs, BytesIn, BytesOut, StatusCode) and per-call agentic inference metrics (LLM_CALL: Provider, Model, IsTenantAPIKey, InputTokens, OutputTokens, TotalTokens), buffered asynchronously and batch-inserted without blocking request paths.

##### 5. Symmetric UI Architecture (`theui/theapp`, `theui/theadmin` & `theui/theself`)
`theui/` shares a single `package.json` while isolating three independent Vite + React 18 builds with zero shared React code:
* **Business SPA (`theui/theapp/` → `theui/dist-app/`)**: Adaptive model-driven workspace hosted at `/:mnemonic/theapp/` (embedded in `theuserapp` / `vappu.<os>.<arch>` via Go `embed.FS` or served via Nginx on `:9180`/`:9181` HTTP, or `:9443`/`:9444` HTTPS under `--tls`). Dynamically renders forms, projection grids, relation tabs, Service Requests, attachments, and Jeeboombaa transactional/analytical chat from runtime schema metadata without hardcoded domain models.
* **Tenant Admin Console (`theui/theadmin/` → `theui/dist-admin/`)**: Standalone laptop+ control-plane console served at `/:mnemonic/theadmin/` (Nginx container `:9380` HTTP / `:9343` HTTPS under `--tls` → `theadminsvcs` `:9480`) for managing `Users`, `SelfCareUser`s (`scu`), `Roles`, `RolePermissions` (`RolePermissionsMatrix.jsx`, backed by `GET /api/:mnemonic/admin/i/entities` and `/admin/s/core/rp` with glob pattern rules + per-entity action matrix), `ScopeGroups`, `UserRoleAssignments`, `UserGroups`, `ReferenceData`, and `Categories`. Uses 50-row server pagination with in-page quick-filtering, 3+ char debounced active-only `/library` search pickers (`EntitySearchPicker`) for all `BelongsTo` and M2M links, and bidirectional `Users ↔ Roles` and `UserGroups ↔ Users` modals.
* **Customer Self-Care Portal (`theui/theself/` → `theui/dist-self/`)**: Isolated two-column React 18 RWA customer portal served at `/:mnemonic/theself/` (Nginx container `:9580` HTTP / `:9543` HTTPS under `--tls` → `theselfsvcs` `:9680`), supporting a 5-stop theme palette, 5-locale UI, customer-scoped domain hierarchy browsing (`SelfCareScope`), entity-anchored Service Requests and attachments, and scoped `DataAgent` chat (`Conversation.UserType = "SELFCARE"`).
* **Metadata-Driven View Generation, RBAC Action Gating & Validation**:
  * The frontend caches registered domain schemas (including canonical `_system` field sets, `_linked_to` specifications, and per-entity `actions` [`READ`/`CREATE`/`UPDATE`/`DELETE`] filtered by caller permissions under `rbac_mode == "enforce"` with `Cache-Control: private, no-cache` and `u=<user>|p=<permHash>|` salted ETags) from the server on initial load.
  * Interface forms, field types, presentation titles (`HasDisplaySpec`), permitted Create/Save/Delete/Raise-SR/Attachment affordances (`canEntityAction`), and constraints (required, length, numeric scales, min/max bounds) are inferred dynamically from Go reflection and authorization metadata, keeping the frontend completely free of hardcoded domain models.
  * Delete actions are conditionally rendered only for entities implementing `dmodelcore.IsDeletable` and permitted `DELETE` under the active RBAC policy.
* **Partitioned Form & Workspace Interaction**:
  * *Tabbed Shell*: A permanent Master Dashboard paired with dynamic entity tabs, coordinated via decoupled workspace events.
  * *Visual Strip Partitioning*: Immutable system metadata (ID, version, audit timestamps, tenant identity, and polymorphic Linked To lineage) is cleanly segregated into a top monospace strip, while business fields render in a responsive grid.
  * *Universal Ticketing & Attachments*: Any persisted entity can raise linked ServiceRequest tickets in-place and, when WithAttachments is declared, upload, preview, download, or soft-delete binary files directly from its workspace form.
* **Relational Navigation, Projection Grids & Canonical Grid/OLAP i18n**:
  * *Scalar Projection Search & Canonical Grid Columns*: `BuildSearchQueryWithColumns` / `BuildSearchWindowQueryWithColumns` (`persistence/search*.go`) emit `shared.GridColumn` descriptors (`field`, `i18n_key`, `go_type`) on `/library` `PagedResult.Columns`, paired with `inferOLAPColumnMeta` (`ColumnMeta`) on `OLAPVisualizationArtifact`. Renders multi-entity `/library` query results as clean tabular grids with schema-prioritized column ordering (`Id` $\rightarrow$ `HasDisplaySpec` $\rightarrow$ `HasReadOnlyVirtual` $\rightarrow$ business scalars), dynamic column visibility, `GoType`-aware `Intl` cell formatting (`formatGridValue`), and slide-out detail drawers.
  * *Offline 5-Locale Grid/OLAP Translation Sync (`runner/cmdgeni18n.go`)*: `runner geni18n` extracts canonical `<schema>.<Type>._label`, `<schema>.<Type>.<Field>`, `<schema>.<Parent>.<Rel>.<Field>`, `common.<Field>`, and `olap.<tool>.<col>` keys offline into `theui/theapp/src/locales/<lang>/grid.json` (`en`, `de`, `es`, `fr`, `ta`), supporting `-olap-dir` for custom tenant OLAP catalogs and `-no-prune` to retain custom keys, with automatic execution before Vite builds in `./vapp.sh build local` (unless `SKIP_GENI18N=1`) and `-strict` validation for CI. The UI (`resolveGridLabel`) resolves labels in order: `Parent.Rel.Field` → `Target.Field` (`resolveTargetGridI18nKey`) → `common.Field` → humanized leaf.
  * *Virtual Bridge Projections*: Ingests VirtualFields (HasReadOnlyVirtual) from schema to project related entity attributes directly into tabular rows without entity bloat.
  * *Grid Hygiene*: Suppresses descending into nested child object trees and eliminates redundant tenant JSON serialization in tabular views.
  * *Child Association Views*: Displays navigable relation tabs (BelongsTo, HasMany, ManyToMany, LinkedTo) with live counts, deactivated row badges, and deep-link navigation to child entity tabs.
  * *Model-Driven Quick Search (`DashboardSearch.jsx`)*: Collapsible dashboard search panel driven strictly by `TableDTO.searchParams` (`HasSearchParams`) from `/s/agent/da/schema` with zero hardcoded field names or exclusion lists. Supports up to 5 `ALL (AND)` / `ANY (OR)` conditions over direct and 1-level `Rel.Attr` fields, dispatching standard `/library` queries with on-demand joins into `ProjectionGridView` (see `docs/formbased-search.md`).
* **Jeeboombaa Integration & Resizable Chat Panel**:
  * An unobtrusive floating Jeeboombaa drawer coordinates with the agent engine in either central remote mode (reading application/x-ndjson streams) or client-side local Ollama inference mode. Each assistant bubble starts with a collapsed single-line expandable task header displaying the latest < 50-character finished task bullet (with live updates mid-stream) that expands on click to show all completed task bullets, execution telemetry, and phase breakdown without cluttering chat height.
  * The right-side chat column features a draggable resize handle with persistent width memory (localStorage), allowing operators to smoothly expand the panel between 340px and wide-screen layouts for comfortable reading of tabular data, JSON payloads, and reasoning traces without entering full screen.
* **5-Stop Aesthetic Theme Prescriptions & Per-Tenant Overrides**:
  * Replaces binary dark mode with five continuous ambient stops: light (Daylight White), warm (Solarized Paper Ivory), dim (Twilight Navy Charcoal), dark (Deep Midnight Space), and midnight (Pitch OLED Black), switchable via ThemeBar.
  * Injects per-tenant stylesheets dynamically based on route (/tenants/:mnemonic/theme.css), allowing tenant brand colors to override base surfaces.

##### 6. Resilient Server Lifecycle & Security (thesvcs)
* **Graceful Lifecycle & HTTP Timeouts**: Enforces strict network timeouts (ReadHeaderTimeout, ReadTimeout, WriteTimeout, IdleTimeout) and handles SIGINT/SIGTERM signals for clean drain and shutdown.
* **Cryptographic JWT Validation**: Validation explicitly enforces pinned algorithm methods (HS256), preventing algorithm-downgrade attacks.
* **Strict Cookie Scoping, Plane Isolation & Stateless Logout**: Business sessions (`POST /api/:mnemonic/creds` or OIDC callback) emit `HttpOnly`, `SameSite=Lax` `auth_token` (`Path=/api/:mnemonic`, JWT `realm: "app"`); tenant admin sessions (`startadmin` / `CreateAdminEngine` on `:9480`, `POST /api/:mnemonic/admin/creds`) emit `HttpOnly`, `SameSite=Lax` `admin_token` (`Path=/api/:mnemonic/admin`, JWT `realm: "admin"`); customer self-care sessions (`startself` / `theselfsvcs` on `:9680`, `POST /api/:mnemonic/sc/login`) emit `HttpOnly`, `SameSite=Lax` `sc_token` (`Path=/api/:mnemonic/sc`, JWT `realm: "sc"`). Cookie `Secure` is derived dynamically from request transport (`TLS` or `X-Forwarded-Proto: https`) across `auth_token`, `admin_token`, `sc_token`, and `oidc_txn`. `POST /api/:mnemonic/auth/logout`, `/admin/logout`, and `/sc/logout` clear cookies server-side without in-memory state. Legacy root-scoped cookie clearance is delegated to UI bootstrap entry points (`serveIndex` and `theui/theapp/index.html`).
* **Admin vs. Business Plane Boundaries (`thesvcs/adminp.go`, `thesvcs/constsp.go`)**: Tenant admins (`userId == mnemonic`) are local-password-only on `/:mnemonic/theadmin/` and rejected (`403`) on `theapp` and OIDC; non-admins are rejected (`403`) on `theadmin`. `theadminsvcs` serves only `core` routes plus read-only `batch` routes and `GET /api/:mnemonic/admin/i/entities` (filtering non-grantable entities via `tbl.IsGrantable()` and publishing `rbac_mode` + grantable `module.entity` targets for `RolePermissionsMatrix.jsx`). On the business plane, `checkBusinessCorePath`, `validateBusinessCoreLibrarySpec`, and `getBusinessCoreMaxDepth` resolve core entity tokens via `DomainModule.ResolveEntityTable` and enforce `shared.HasAccessControl` metadata (`app:"none"`, `app:"read"` + `max_depth:"1"`, `library:"none"`/`"safe_fields"`, `grantable:"false"`) using shared query/session constants (`shared/query_consts.go`, `thesvcs/constsp.go`) with zero hardcoded entity alias maps. `handleAttachmentContent` checks `modules.Authorize` (`ActionRead` on `GET`, `ActionUpdate` on `POST`) for `core.Attachment`.
* **Sanitized Tenant Status Endpoint**: `GET /api/:mnemonic/info` (and `/admin/info`) publishes safe leaf tenant metadata (`Id`, `Mnemonic`, `Name`, `BrandName`, `Active`, `Since`, `Till`, `AuthMode`, `RBACMode`, `LimitPerFetch`, `PageSize`), strictly stripping internal `Config` and `Meta` objects from client exposure.
* **Model-Driven Authentication & Transactional Password Lifecycle**: Local credential validation executes exclusively through the unified domain password engine (`modules/password*.go`: `ValidateCredentials`, `ValidateSelfCareCredentials`, `ChangePassword`, `ChangeSelfCarePassword`, `AdminSetAccountPassword`). Self-service password changes use `{ currentPassword, newPassword }` uniformly across app/admin/self-care planes; admin resets use dedicated `POST /api/:mnemonic/admin/set-password` (`{ targetType, id, newPassword }`), enforcing salted bcrypt history non-reuse (`PasswordHistoryDepth = 5`) before atomic single-transaction rotation in `CoreModule.handleSetAccountPassword` (end-dating prior active rows with same-day clamping `CASE WHEN since > ? THEN since ELSE ? END` and capping expiry at `password_validity_days`, default/max `90` days). `userPasswordLifecycleHook.BeforeCreate` / `selfCarePasswordLifecycleHook.BeforeCreate` perform pure window normalization for initial inline passwords on new users. Expired credentials return `403 PASSWORD_EXPIRED`; `POST /creds/change-password` returns `403` on `oidc` tenants, preserves `400` validation errors, revokes the session cookie, and locks open UI windows via `BroadcastChannel('valluvapp_session')`.
* **Per-Tenant OIDC + PKCE SSO (`thesvcs/oidcp.go`)**: Each tenant selects binary `auth_mode` (`local` default or `oidc`, no hybrid mode) and `oidc` settings (`issuer_url`, optional `internal_issuer_url` for Docker back-channel discovery/token/JWKS calls, `client_id`, `client_secret`/`client_secret_env`, `user_id_claim`, `label`). Implemented with Go stdlib + `golang-jwt/jwt/v5` (zero external OIDC SDKs) via `GET /api/:mnemonic/auth/{config,oidc/login,oidc/callback,session}` with HMAC-SHA256-signed `oidc_txn` cookies and validated `X-Forwarded-Host` fallback. Verified IdP `id_token` claims resolve an active, in-window `coremodel.User` via `modules.ResolveSSOUser` (preserving full RBAC, `UserRoleAssignment`, and OLAP entitlements without requiring `UserPassword`) and mint `auth_token` (`AuthProvider: "oidc"`, `Realm: "app"`). Nginx preserves host ports via `Host $http_host` / `X-Forwarded-Host $http_host`.
* **Opt-In End-to-End TLS 1.3, Hybrid PQC (CNSA 2.0) & mTLS (`thesvcs/tls.go`, `themain/main.go`, `theuserapp/main.go`, `zexec/tlsdc.yml`, `zexec/gencerts.sh`)**: Plain HTTP remains the default when `VAPP_TLS_CERT_FILE`/`VAPP_TLS_KEY_FILE` are unset; partial cert/key configs, CA-without-server-cert configs, and invalid CA PEMs fail closed at startup (`BuildServerTLSConfig`). When enabled (`./zexec/sysdc.sh up --tls` or `VAPP_TLS_*`), Leg 1 (Browser/CLI ↔ Nginx in `theui/theapp/nginx/default-tls.conf`, `theui/theadmin/nginx/default-tls.conf`, and `theui/theself/nginx/default-tls.conf`) negotiates TLS 1.3 (`SecP384r1MLKEM1024:X25519MLKEM768:SecP256r1MLKEM768` with classical fallback, `TLS_AES_256_GCM_SHA384:TLS_CHACHA20_POLY1305_SHA256`, `pqc_trace` edge logging) and Leg 2 (Nginx ↔ `thesvcs`/`theadminsvcs`/`theselfsvcs`) enforces TLS 1.3 + strict hybrid ML-KEM (`VAPP_TLS_PQC_STRICT=true`, rejecting classical-only curves), `TLS_AES_256_GCM_SHA384`, and mTLS (`RequireAndVerifyClientCert`) using ECDSA P-384 / SHA-384 certificates generated by `zexec/gencerts.sh`—preserving business/admin/self-care plane isolation and dynamic Docker DNS (`resolver 127.0.0.11`). A fast-path zero-DB `vapps healthcheck` subcommand (`thesvcs.RunHealthCheck`) supports HTTP and TLS 1.3 + mTLS container probes on `alpine:3.21`, and `vappu` (`buildUpstreamTransport`) supports `-tlsCaFile` / `-tlsCertFile` / `-tlsKeyFile` preferring `SecP384r1MLKEM1024` / `X25519MLKEM768`.
* **Identity-Aware Rate Limiting (`thesvcs/ratelimit*.go`) & Tenant Hook Circuit Breaker (`shared.HookCircuitBreaker`)**: 3-tier token-bucket rate limiter across all three planes (`api`, `lr`, `auth`, keyed by tenant + actor or `(tenant, clientIP)`, configured via `VAPP_RATE_LIMIT_*`) and an IPC circuit breaker (`VAPP_HOOK_CB_THRESHOLD`, `VAPP_HOOK_CB_COOLDOWN_SECONDS`) that fast-fails repeatedly failing or hanging tenant hook workers and auto-resets on cooldown probe or hot-reload.
* **Tripartite Persistent Conversation Memory**: Agent reasoning interactions (Conversation and PromptAndResponse entities) are committed directly to the database via standard model CRUD, cleanly partitioning Thinking (reasoning chain), Response (clean markdown), and RawResponse (raw forensic completion).
* **Panic-Safe Asynchronous Logging**: Worker goroutines wrap log writes in panic recovery handlers, ensuring disk I/O or rotation errors never crash the host application.

--------------------------------------------------------------------------------

#### 🤖 The Agentic AI Architecture (modules/agent)
The platform integrates an autonomous, model-aware **Reason-Act (ReAct) Engine** capable of decomposing natural-language intent, discovering domain tools, traversing entity graphs, and executing safe mutations across modules.
```
+---------------------------------------------------------------------------------------------------+
|                                      DUAL EXECUTION MODES                                         |
+---------------------------------------------------------------------------------------------------+
|  [REMOTE MODE] (Central Inference & Execution)                                                    |
|                                                                                                   |
|  Client (Web/Desktop) ===[ HTTP POST /api/:tenant/lr/s/agent/da ]===> thesvcs (Gateway)           |
|                                                                              |                    |
|                                                     +------------------------v-----------------+  |
|                                                     | AgentEngine (Reason-Act ReAct Loop)      |  |
|                                                     +------------------------+-----------------+  |
|                                                                              |                    |
|                               +----------------------------------------------+                    |
|                               | Inference                                    | Tool Dispatch      |
|                               v                                              v                    |
|               [Ollama / Gemini / Claude / ChatGPT]          [In-Memory Domain Modules & Pipeline] |
|               (Tenant Config / Server Env)                  (hcpayer, finrbank, core, etc.)       |
+---------------------------------------------------------------------------------------------------+
|  [LOCAL MODE] (Distributed Client Inference & Tool Relaying)                                      |
|                                                                                                   |
|  theui (React Client) ===[ Local ReAct Loop ]===> Local Ollama Daemon (on :11434 / :11180)        |
|         |                                                        |                                |
|         | Dispatches Tool Operations over REST                   | Generates Plan Steps           |
|         v                                                        v                                |
|  thesvcs Central Gateway (/api/:tenant/s/:module/...) <==========+                                |
|         |                                                                                         |
|         v                                                                                         |
|  [Central Pipeline & Database Engine] (Row-level tenant isolation & audit logging)                |
+---------------------------------------------------------------------------------------------------+
```

##### 1. Architectural Operating Modes
> [!IMPORTANT]
> **Key Architectural Invariant: `-local` is Strictly Inference-Only**
> The `-local` flag **only** affects where LLM inference / token generation executes (client-side Ollama). The desktop client (`vappu.<os>.<arch>`) does not hold database connections or execute CRUD independently. **The central server (`thesvcs` via `-serverUrl`) is ALWAYS mandatory** across all operating modes for data persistence, schema metadata, row-level tenant security, and CRUD execution.

**Illustrative Example Values**: All hostnames, URLs (e.g., `http://localhost:8080`, `http://127.0.0.1:9280`), and ports in this document are **illustrative examples**, not immutable constants. Real deployments configure their own network topology via CLI flags and environment profiles.

###### A. Remote Mode (Server-Hosted Inference & Orchestration)
* **Deployment**: `thesvcs` runs centrally; client apps connect remotely (`vappu.<os>.<arch> -remote -serverUrl <URL>` or browser SPA).
* **Control Flow**: The client sends a conversational prompt to /api/:tenant/lr/s/agent/da (or /api/:tenant/lr/s/agent/aa for OLAP analytics, both operating under the extended long-running timeout tier) with Accept: application/x-ndjson. processCRUD in thesvcs binds a thread-safe flushing callback via modules.WithStreamFunc (renewing HttpOnly sliding-session headers via renewSessionIfEligible before flushing the first chunk), and the desktop proxy (theuserapp) configures FlushInterval: -1 so events reach the browser unbuffered. As DataAgent / AnalyticAgent finishes each planning, tool, or synthesis step, modules.EmitStreamEvent streams a deterministic < 50-character {"type":"step","bullet":"..."} event, followed by {"type":"final", ...} (falling back to standard buffered JSON when Accept: application/x-ndjson is omitted).
* **Benefits**: Zero client-side hardware requirements; live progress visibility inside a compact single-line UI task header; full conversation state persistence (Conversation $\rightarrow$ PromptAndResponse $\rightarrow$ ToolExecutionDetail); central execution auditing.

###### B. Local Mode (Edge / Client-Side Inference via Ollama)
* **Deployment**: `theuserapp` (`vappu.<os>.<arch> -local -serverUrl <URL>`) runs on client hardware with a local Ollama instance (sample port 11434 / 11180). Notice `-serverUrl` is mandatory.
* **Control Flow**: The client-side service (theui/src/services/localAgent.js) coordinates the ReAct loop directly against local Ollama, emitting matching < 50-character task bullets into the UI's expandable task header as each step completes. The client discovers tools from /api/:tenant/s/agent/da/tools, dispatches tool executions via /api/:tenant/s/agent/da/execute, and persists turns + ToolExecutionDetails via /api/:tenant/s/agent/audit.
* **Benefits**: Edge inference privacy; local GPU/CPU hardware acceleration; offloads LLM token compute from central servers while strictly enforcing central tenant security.

--------------------------------------------------------------------------------

##### 2. High-Density / High-Entity Scale: Just-In-Time (JIT) Discovery
Enterprise object models frequently scale to 30–50+ entities. Injecting static schemas, field catalogs, and relationship graphs for dozens of entities directly into tool descriptions creates prompt bloat (>16,000 tokens), causing:
1. **Model Context Vertigo**: Self-attention fragmentation, field mixing, and hallucinated schema attributes.
2. **Inference Latency Spikes**: 10–15+ seconds spent on prefilling static prompt tokens on local inference engines (Ollama/Gemma).
3. **Premature Token Expiry**: Cumulative prompt evaluations exhausting token limits within 2 reasoning loops.

###### The JIT Solution (Option #2 Architecture)
The agent replaces monolithic schema dumps with **Just-In-Time Introspection**:
1. **Lightweight Tool Signatures**: Base tools expose only entity enumerations (entity: enum["subscriber", "claim", ...]) with crisp, token-efficient contracts (<600 tokens total prompt).
2. **Dedicated Discovery Tool (execute_<module>_describe_entity)**:
   * The model calls describe_entity(entity: "subscriber") on demand.
   * The backend resolves the request **in microseconds directly from in-memory runtime metadata** (mod.GetSchema()), returning only the target entity's PascalCase attributes and navigable relations.
   * The introspection observation enters in-flight conversation memory (SessionState), caching the entity definition for all subsequent loops and turns in that session.

--------------------------------------------------------------------------------

##### 3. Granular Tool Decomposition
Instead of overloading models with a monolithic CRUD tool requiring complex polymorphic arguments, each module exposes 7 discrete, relation-aware tools:

| Tool Name | HTTP Method | Target Endpoint | Purpose |
| :--- | :--- | :--- | :--- |
| `execute_<mod>_describe_entity` | GET | `/agent/da/describe` | Introspects entity attributes and relation graphs on demand. |
| `execute_<mod>_fetch_by_id` | GET | `/:entity/:id[/:child_path]` | Fetches single record by PK with optional child traversal. |
| `execute_<mod>_fetch_by_criteria` | GET | `/:entity/:criteria[/:child_path]` | Queries records by PascalCase criteria filter (e.g., `LastName=Smith`). |
| `execute_<mod>_search_library` | POST / GET | `/library/` | Multi-entity joins, complex searches, and projection queries. |
| `execute_<mod>_create` | POST | `/:entity` | Creates a new record using PascalCase payload attributes. |
| `execute_<mod>_update` | POST | `/:entity/:id` | Updates an existing record by PK using PascalCase payload. |
| `execute_<mod>_delete` | DELETE | `/:entity/:id` | Soft-deletes a record by PK within tenant boundaries. |

--------------------------------------------------------------------------------

##### 4. "Min Token, Max Bang" Greedy Decoding
All inference backends are standardized with greedy deterministic sampling:
* **Sampling Temperature**: Set to 0.1 uniformly across **Ollama**, **Gemini**, **Claude**, and **ChatGPT** to prevent verbosity and guarantee deterministic tool argument formatting.
* **System Directives**: Instructions strictly require concise responses:
  `- TOKEN EFFICIENCY: Be optimal with tokens. State answers directly and concisely with minimum tokens.`
* **Result**: Drastic reduction in token consumption, near-instant time-to-first-token (TTFT), and cooler GPU/HBM operation.

--------------------------------------------------------------------------------

##### 5. Tiered ReAct Observation & Workspace Staging
To eliminate prompt bloat and catastrophic prompt evaluation latency on large database queries without blinding the LLM on multi-step workflows, tool observations follow a strict three-tier strategy:
1. **Zero Matches (`totalCount == 0`)**: Returns a clean factual receipt (`0 matching records found for criteria '...'`). The agent evaluates whether to attempt an alternate search or explain that no records match.
2. **Single-Record Lookups (`totalCount == 1`)**: Returns the full JSON payload of the matched record. This gives the agent immediate visibility into primary key `Id`, concurrency `Version`, and entity fields—enabling direct question-answering and multi-step plan chaining (e.g., updating the record or querying child entities).
3. **Multi-Record Collections (`totalCount > 1`)**: Suppresses raw record JSON from the LLM prompt, returning a compact operational receipt (`Matched N record(s) for 'entity' (criteria: ...). All matching records are staged in the workspace.`). Complete records are preserved in `StepResult.Data` for deterministic rendering by the UI workspace grid, reducing Loop 2 prompt evaluation from 20 seconds (31K tokens) to 150 milliseconds (~100 tokens).
4. **Neutral ReAct Convergence**: Step observations report objective facts and numbers without imperative stop-commands, allowing the ReAct loop to evaluate whether further steps are required or if it is ready to formulate a final response.

##### 6. Per-Request LLM Provider Resolution (`ResolveLLMConfig`)
* `ResolveLLMConfig` inspects `core.GetTenantConfig(ctx)` and strictly `VAPP_`-prefixed server environment variables using key-driven auto-detection (`gemini > claude > chatgpt > ollama`, with no explicit provider variable needed).
* **Precedence**: Tenant config (`gemini_api_key`, `claude_api_key`, `openai_api_key`, `local_inference_url`, `llm_model`) > Agent-specific env (`VAPP_DATA_*` / `VAPP_OLAP_*`) > Global env (`VAPP_GEMINI_API_KEY`, `VAPP_CLAUDE_API_KEY`, `VAPP_OPENAI_API_KEY`, `VAPP_LOCAL_INFERENCE_URL`, `VAPP_LLM_MODEL`).
* When no cloud API key is configured at any tier, inference defaults automatically to local Ollama (`VAPP_LOCAL_INFERENCE_URL`, default `http://localhost:11434`, default model `gemma4:26b`).

--------------------------------------------------------------------------------

#### 🔐 Multi-Tenant Lifecycle & Bootstrapping
The system cleanly separates the host system context from tenant-specific contexts:
```
[System Context - CLI / Admin]
       │
       ▼
 1. addTenant (Tx 1)
       │  • Operates under SysContext (no tenant in coremodel.TenantKey)
       │  • coremodel.Tenant table is untenanted (table.IsTenanted() == false)
       │  • Inserts Tenant record -> generates new uint64 PK (e.g., 1001)
       ▼
 2. InitializeContextForTenant
       │  • Calls modules.InitializeContextForTenant(ctx, tenant.Mnemonic, time.Now())
       │  • Loads new Tenant entity from DB into context (coremodel.TenantKey)
       ▼
 3. addUser (Tx 2)
       │  • Operates under initialized tenant context
       │  • coremodel.User table is tenanted (table.IsTenanted() == true)
       │  • resolveValue extracts tenant ID (1001) from coremodel.TenantKey
       │  • User record is stamped with tenant_id = 1001
       ▼
[Active Tenant Ready]
```
This guarantees that the system tenant (which exists only in memory without a database record) never leaks an invalid tenant ID into domain tables.

##### System ID & Tenant Namespace Segregation
* **System ID Invariant**: Every execution environment is identified by a `<sysid>` (e.g., `syspgmamy`) whose configuration profile `<sysid>.env` (with fallback `system.env`) is discovered recursively via `core.FindAndLoadContents` descending from the deployment/working directory (`.`). System IDs must be strictly lowercase and begin with the `"sys"` prefix.
* **Tenant Mnemonic Invariant**: Tenant mnemonics are stored lowercase and **cannot start with `"sys"`**, guaranteeing complete namespace separation between the system administration realm and customer tenant spaces.

--------------------------------------------------------------------------------

#### 📊 Decoupled OLAP & Analytics Architecture
To keep analytical workloads off transactional request paths, the framework separates **Extraction & Transformation (E+T)** from **Loading (L)** and supports independent database engines for each tier:
* **Tri-Database Separation (`VAPP_OLTP_*`, `VAPP_OLAP_*`, `VAPP_LOG_*`)**:
  * **OLTP DB (`VAPP_OLTP_*`)**: Hosts transactional domain schemas (`<schema>.*`), audit schemas (`<schema>_a_.*`), and E+T spool queues (`olap.<schema>_<table>`).
  * **OLAP DB (`VAPP_OLAP_*`, optional)**: Hosts longitudinal bitemporal SCD Type-2 + MDM analytical schemas (`<schema>_o_.*`). If `VAPP_OLAP_DBCS` is unset, OLAP automatically shares the OLTP database.
  * **Logging DB (`VAPP_LOG_*`, optional)**: Hosts the async structured `application_logs` sink (`runner.olap` defaults to `INFO`).
* **3-Stage DDL Translation (`translatetodb -olap`)**:
  * When OLTP and OLAP point to separate databases, `translatetodb -olap` generates and executes 3 distinct stages: [1] OLTP domain/audit DDLs (`<module>-<schema>-<oltp_dialect>.sql`), [2] OLTP spool & trigger DDLs (`oltp_spool_<module>_<oltp_dialect>.sql`), and [3] OLAP target DDLs (`olap_<module>_<olap_dialect>.sql`). When shared, Stage [2] emits unified `olap_<module>_<dialect>.sql`.
* **In-Database E+T Triggers, Analytical Indexes & Isolated L Daemon (`loadolap` / `olaploader`)**:
  * Dialect-tailored INSERT/UPDATE/DELETE triggers on OLTP capture flattened ancestor/core attributes, date decompositions, UTC temporal bucket keys (`olap_event_hour`, `olap_day_of_week` when event timestamp is `Timestamp`/`DateTime`), measure deltas, and cohort keys into `olap.<schema>_<table>`. String columns declared via `HasOLAPSpec` `scope_cols:"..."` are normalized at E+T time with `UPPER(NULLIF(TRIM(...), ''))` so empty strings collapse to `NULL` and case-folding is eliminated on fresh loads.
  * **Platform Schema Opt-In & Lean Fact Mode (`opt_in:"true"`, `append_only:"true"`, `exclude_cols:"..."`)**: Vertical domain schemas (`hcpayer`, `hcprovider`, `finrbank`) are OLAP-eligible by default; platform schemas (`core`, `agent`, `batch`) are **opt-in per entity** (`IsPlatformOptInSchema` + `IsOLAPEligibleTable`). `core.service_request`, `core.usage_ledger`, `agent.conversation`, and `agent.tool_execution_detail` opt in (`agent.prompt_and_response` remains strictly excluded to keep prose out of OLAP), while `append_only:"true"` emits `AFTER INSERT`-only triggers and skips SCD2 prior-row close-outs in `loadolap`, and `exclude_cols:"input,output"` strips raw JSON payloads from `ToolExecutionDetail`.
  * `buildOLAPIndexSpecs` generates a primary analytical index (`idx_<table>_ana`) on every `<schema>_o_.<table>` keyed on `(tenant_mnemonic, olap_is_current, olap_event_date)` — or `(tenant_mnemonic, olap_is_current, olap_eff_from, olap_eff_to)` when `period_kind:"range"` — with PostgreSQL covering `INCLUDE (<scope_cols>)` columns (enabling index-only scans for arbitrary `COALESCE` fallback chains in 1 index) and a compact composite key on MySQL/MariaDB.
  * The standalone `loadolap` worker (continuous polling by default with SIGINT/SIGTERM graceful shutdown, or `-once`; auto-started in containerized deployments as `olaploader`) drains `olap.*` under per-table advisory locks (`vapp_olap_<spool>`) into `<schema>_o_.*` with `olap_source_spool_sk` idempotency.
  * When spool or target tables are not yet provisioned, `SyncOLAPSpoolPassDetailed` returns `ErrOLAPNotProvisioned` without burning `spool_attempts`, and `loadolap` logs once and backs off exponentially up to 60s until DDLs are applied.
  * Progress logs emit at `INFO` under `runner.olap` every ~50 loaded rows under system tenant context (`sysCtx`).
* **MDM Key Hygiene**:
  * `mdm_party_lineage_key` omits the redundant tenant mnemonic prefix on tenanted tables (`<party_table>:<id>`), as `tenant_id` and `tenant_mnemonic` are already present on every row and lead OLAP indexes.
* **Domain-Agnostic `AnalyticAgent` Two-Stage Pipeline (`modules/agent`, `theui`)**:
  * **Unified JSON Catalogs & Composable Single-Table Additive Cubes (`modules/agent/olapcatalog.go`, `resources/olap_catalog_<module>.json`)**:
    * All embedded domain and platform catalogs (`hcpayer`, `finrbank`, `hcprovider`, `core`, `agent`) converge onto a single strict stdlib `encoding/json` loader (`DisallowUnknownFields()`) per module (retiring the 6 duplicated embedded `.properties` files while preserving `.properties` fallback for external tenant overrides during transition). `AnalyticAgent.enabledDomainModules` always includes `core` (Service Requests + `UsageLedger`) and `agent` (Conversations + Tool-level intent) alongside the tenant's configured vertical domain modules.
    * Each catalog supports both standalone bespoke SQL tools (`"kind": "sql"`, preferring single ANSI `"sql"` via `ROUND(CAST(... AS DECIMAL(18, 2|4)), scale)` and positional `GROUP BY 1, 2, ...`, with `"sql_by_dialect"` using `"postgres"` and `"mysql"` only for true vendor divergences; `"mysql"` is the shared stand-in for both MySQL and MariaDB via `normalizeDialectName` and `MariaDBDialect` embedding `MySQLDialect`) and composable single-table additive cubes (`"kind": "cube"` — e.g., `claims_analysis`, `accounts_analysis`, `clinical_revenue_analysis`).
    * Boot validation strictly enforces single-table-only cubes (zero `1:N` join fanout), mandatory tenant isolation in `base_where`, additive-only aggregations (`COUNT`, `SUM`, `MIN`, `MAX`), `.entity` column cross-checks against `persistence.GetOLAPTableColumnNames`, and dry compilation against every supported `persistence.Dialect`.
    * At runtime, `compileCubeSQL` delegates all identifier quoting, year-month bucketing (`FormatYearMonth`), rounding (`RoundExpr`), aggregations (`BuildAggregateExpr`), and query assembly (`BuildCubeSelect`) to `persistence.Dialect`, resolves deterministic chart types/axes (`line`, `bar`, `pie`, `stacked_bar`, `grid`), and flows directly into the shared dynamic filter pipeline.
  * **Dialect-Driven Dynamic Period & Scope SQL Assembly (`modules/agent/olapsql.go`, `persistence/d*.go`)**: Core SQL templates and compiled cubes remain period-free and scope-free (containing only business logic, mandatory `tenant_mnemonic = :_tenant_mnemonic`, and explicit `/* __FILTERS__ */`, alias-qualified `/* __FILTERS:<alias>__ */`, or `/* __ON_FILTERS:<alias>__ */` markers). At execution time, `buildDynamicOLAPSQL` crafts all date-range (`BuildDateRangePredicate`), effective-range interval overlap (`BuildOverlapRangePredicate` for `period_kind=range`), and geo/org scope (`BuildCoalesceInPredicate`) predicates strictly through `persistence.Dialect` **only** when requested or constrained by role tenure/scope — rejecting generated fragments containing `*/` or `;` and failing closed at boot if `UNION`/`WITH`/`JOIN` queries omit explicit markers. Named parameters compile to positional `$1`/`?` bindings *after* marker expansion, so repeated markers across `UNION ALL` branches bind safely.
  * **Stage 1 (Multi-Tool Planning & Retrieval)**: Context-aware multi-clause `selectCandidateTools` (top-12 / broaden-25) with SHA-256 content-hashed `embedCache` (flushed on `/aa/reload`), compact rich tool cards, stripped `sub_scopes` in `ENTITLEMENTS`, and `ACTIVE_CONTEXT` carry-forward (`OLAPFilterContext` on `ConversationState`) select 1 to max 3 `tool_calls` with raw `period_expr`/`geo_expr`/`role_hint` expressions (omitting period params on open-ended/all-time asks).
  * **Stage 2 (Deterministic Go Resolvers & Query Telemetry)**: `AnalyticToolExecutor.ExecuteWithOptions` deterministically parses `period_expr`, expands `ScopeGroup` hierarchies for `geo_expr`, splits `,`/`;`/`|` CSV scope strings, enforces one-sided/open-ended or bounded grant tenures (`resolveActiveGrantsForToolWithOptions`), filters overlapping grants by requested scope before contiguous tenure stitching, injects `:_scope_mode` / `:_resolved_roles`, validates/coerces typed parameters (including case-insensitive `enum` normalization), emits `olap.sql.fingerprint` query telemetry (`dialect`, `period_kind`, active period/scope modes, `duration_ms`, `rows`) for DBA index tuning, and emits `Detail`-guarded LLM IN/OUT and compiled SQL logs.
  * **Bounded Concurrent Fan-Out & Local Parity**: Up to 3 tool calls run concurrently via `sync.WaitGroup` with graceful partial-denial fulfillment, multi-artifact comparative synthesis (`Artifacts[]` alongside backward-compatible `Artifact`), stacked `OlapChartRenderer` cards in `theui` (sharing the main `AppHeader` top bar, collapsible left conversation history sidebar, and tabbed `Conversation` / `Roles & Geos` / `Metrics` workspace), and full Local Ollama parity via `/aa/execute`.
  * **Pitfalls, Trade-offs & Roadmap**:
    1. *No Mini-DSL Creep*: `.scope_columns` intentionally supports only validated column identifiers, `>` (`COALESCE` precedence), and `|` (`OR` branches). Bespoke predicates, correlated subqueries, or custom SQL expressions stay inline in `.sql`.
    2. *Backward-Compatible `UPPER()` Default vs. ETL Normalization*: Existing databases retain `UPPER(COALESCE(..., ''))` until rebuilt with the Phase 2 ETL triggers; once rebuilt, tools can opt into `.scope_normalized=true` to emit bare `COALESCE(...) IN (:param)` / `col IN (:param)`.
    3. *Dialect Covering Index Asymmetry*: PostgreSQL supports `CREATE INDEX ... INCLUDE (<scope_cols>)` for single-index Index-Only Scans across arbitrary `COALESCE` fallback orders; MySQL/MariaDB lacks `INCLUDE` syntax and relies on the tight `(tenant_mnemonic, olap_is_current, olap_event_date)` composite index plus in-memory scope filtering.
    4. *Fail-Closed Complex SQL Boundaries*: `injectSQLWherePredicates` is retained only for legacy flat single-table `.properties` tools; any query using `UNION`, `WITH`, or `JOIN` must declare explicit `/* __FILTERS__ */` / `/* __FILTERS:<alias>__ */` / `/* __ON_FILTERS:<alias>__ */` markers or fails at catalog load.
    5. *Mandatory Tenant Isolation Invariant*: `tenant_mnemonic = :_tenant_mnemonic` (or `:_tenant_id`) is enforced at catalog load time (`validateReadOnlySQL` / `extractNamedParams`) and is **never** dynamically optional.
    6. *Legacy `.properties` Retirement*: Embedded catalogs now run exclusively on `olap_catalog_<module>.json`; once all external tenant overrides adopt `olap_catalog*.json`, the legacy `.properties` parser fallback in `modules/agent/tools.go` can be deleted outright.

--------------------------------------------------------------------------------

#### 🛡️ Runtime Hardening & Concurrency Design
To preserve Valluvapp's zero-external-dependency ethos while scaling under high concurrent tenant load and clean shutdown requirements, stdlib-only hardening designs govern tenant IPC and background execution:

##### 1. Multiplexed, Per-Request Isolated Tenant IPC (`shared/hook_ipc.go`, `shared/pipeline_types.go`) — Implemented
* **Multiplexed `req_id` Framing over Persistent Socket:** Both `ipcRequest` and `ipcResponse` carry a monotonic `req_id` (`atomic.Uint64`) and per-call `timeout_ms` over a versioned `workerTransport`.
* **Lock-Free Read Fan-Out & Independent Entity Hook Metadata:**
  1. `p.hooksMu` (`sync.RWMutex`) guards `registeredEntityHooks`, decoupling `HasEntityHook` from I/O.
  2. A short-lived `writeMu` guards only `conn.Write(frame)` on the host side, while a dedicated `readLoop` goroutine routes decoded responses to `pending[req_id]` buffered channels (`sync.Mutex`-guarded).
  3. **Strict Failure & Timeout Isolation:** A single request timeout or caller `ctx.Done()` removes only its `req_id` from `pending` without closing the shared socket or killing the worker process—so sibling in-flight requests are never disrupted. True transport EOF/write failures close that transport generation once (`sync.Once`), trigger a serialized single-flight restart, and perform one transparent retry (safe because `Before*` hooks are pure in-memory transforms executed prior to DB writes). Transient first-load failures clear `tenantLoadState[key]` so subsequent requests can retry without restarting `thesvcs`.
* **Bounded Worker Dispatch, Panic Recovery & Log Isolation:** `ServeTenantHooks` handles synchronous `MilestoneHandshake` upfront, dispatches concurrent requests across a bounded worker semaphore (`max(4, runtime.NumCPU()*2)`), propagates per-request deadlines via `context.WithTimeout`, wraps each request goroutine in `defer recover()` so a tenant hook panic returns an error only to that caller, and isolates logs per request via a context-bound `*requestLogBuffer` (`shared/pipeline_types.go`). `thesvcs` invokes `shared.ShutdownTenantHooks()` during graceful server shutdown.

##### 2. Offline Batch Execution & Runtime Panic Hardening (`runner/cmdrunbatch.go`, `modules/batch/processor.go`, `theuserapp/ollama.go`)
* **Offline Batch CLI Model (Implemented):**
  * Mass batch ingestion runs strictly offline via the `runbatch` CLI command (`vapps runbatch`) rather than via HTTP (`POST /batch/run` was removed from `modules/batch/batch.go`; `thesvcs` continues serving read/CRUD status queries on `GET /api/:mnemonic/s/batch/br`). This preserves stateless horizontal scaling in `thesvcs` (where `VAPP_TENANT_DIR` is mounted read-only in containerized deployments).
  * **Graceful Shutdown & Resume Safety (`modules/batch/processor.go`, `runner/cmdrunbatch.go`):** `runbatch` traps `SIGINT`/`SIGTERM` via `signal.NotifyContext`, lets in-flight chunks finish under a bounded `context.WithoutCancel(ctx)` timeout before updating `.ckpt` files so unprocessed rows are never skipped on resume, marks interrupted runs `INTERRUPTED` via a non-canceled save context (leaving files + `.ckpt` in `processing/` for clean restart), flushes async usage telemetry (`modbase.FlushUsage`) and tenant hooks (`shared.ShutdownTenantHooks`), and propagates deterministic scheduler status/exit codes (`0` = `COMPLETED`/`NOOP`, `1` = `FAILED`, `2` = `PARTIAL`, `3` = `INTERRUPTED`, plus optional `-json` output).
  * **Worker/Producer Panic Recovery:** Both chunk workers and stream producers in `streamAndExecuteChunks` recover panics into structured errors instead of crashing the batch run or deadlocking channel waits.

* **Eliminating Runtime Panics in `theuserapp/ollama.go` — Implemented:**
  * Refactor `GetLLMModelsDir()` and `GetOllamaDir()` to return `(string, error)` instead of calling `panic(err)` on `os.MkdirAll` failure.
  * Handle returned errors explicitly at call sites: surface a structured diagnostic and gracefully disable local Ollama mode when running optionally, or exit cleanly via `core.ExitWithMessage` when `-local` was explicitly requested and the runtime directory is unwritable.

--------------------------------------------------------------------------------

#### 🚀 Deployment & Operational Tooling
##### Development Workspace vs. Production Deployment Root
* **Development (Workspace)**: From `<folder>/valluvapp`, `./vapp.sh build [server|local|all]` (invoked via WSL `Ubuntu-26.04` on Windows) assembles frontend assets via Vite, compiles server and desktop binaries into `../runtime/`, and invokes `../example/buildt.sh` to compile tenant hook executables from `../example/<mnemonic>/` into `../runtime/tenants/<mnemonic>/`.
* **Production (Deployment Root)**: Runtime execution boils down to a self-contained deployment root (`<deploy_root>/`) with all runtime assets resolved via relative paths from that root (and `VAPP_TENANT_DIR` / `VAPP_LOG_DIR`):
  * **`vapps.<os>.<arch>` (Central Server Orchestrator)**: Compiled from `themain`. Runs REST pipelines, entity metadata introspection, repository engine, and administrative/offline commands (`startsvcs`, `startadmin`, `startself`, `managetenant`, `translatetodb`, `runbatch`, `loadolap`, `geni18n`, `healthcheck`). See `docs/utils.md` for all CLI flags, scripts, TLS helpers, and environment variable references.
  * **Three Isolated Web Planes (`theapp`, `theadmin`, `theself`)**: `theapp` (`auth_token`, `realm:"app"`) serves staff business operations; `theadmin` (`admin_token`, `realm:"admin"`) manages tenant RBAC, users, reference data, and isolated `SelfCareUser` (`scu`) accounts; `theself` (`sc_token`, `realm:"sc"`, `/api/:mnemonic/sc/*`) provides a Gemini-style two-column RWA customer portal with `SelfCareScope` 3-tier data isolation, entity-anchored SR visibility, and `UserType = "SELFCARE"` DataAgent chat (`Conversation.UserType` defaults to `"STAFF"` for all other flows).
  * **`<deploy_root>/tenants/<mnemonic>/` (Isolated Tenant Deployment Root, addressed via `VAPP_TENANT_DIR`)**: Stages only runtime executables (`<mnemonic>.<os>.<arch>`), `logging.json`, `theme.css`, and `batch/{incoming,processing,finished,failed}` without exposing Go source files. Online services (`thesvcs`, `theui`) mount the tenant deployment root read-only, while offline batch jobs (`vapps runbatch`) require read-write access to `batch/` directories.
  * **`vappu.<os>.<arch>` (Desktop Client Runner)**: Compiled from `theuserapp`. Embeds the compiled web UI (`theui`), enabling lightweight desktop deployment with remote or local Ollama LLM inference relaying.
  * **`<sysid>.env` & `logging.json`**: Discovered recursively via `core.FindAndLoadContents` descending from the deployment/working directory (`.`), binding credentials, DB connections, and optional log level overlays without code changes.
  * **`logs/` (or `VAPP_LOG_DIR`)**: Per-tenant rotating log files (`<tenant>-vapp.log` / `<VAPP_SYSID>-vapp.log`).
