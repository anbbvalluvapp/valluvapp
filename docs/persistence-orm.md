# Persistence & ORM Framework (OLTP & OLAP)

This document details the data persistence layer in **AnBB valluvapp** across both transactional (**OLTP**) and analytical (**OLAP**) tiers. Rather than a traditional ORM, the system is a **Metadata-Aware Repository Engine** (`persistence`) that enforces security policies, dialect abstraction, and automated SQL/DDL compilation directly from Go domain models (`dmodelcore` / `dmodels`).

## 🏛 Core Philosophy: Plan & Execute

The persistence layer separates the *intent* of a database operation from its *execution*. Instead of executing queries immediately, the `RepositoryEngine` generates an `ExecutionPlan`.

An `ExecutionPlan` is a sequence of `SQLOperation` objects. This separation allows the system to:
1. **Enforce Security**: Inject tenant and state filters before any SQL reaches the driver.
2. **Optimize Mutations**: Perform dirty-checking (diffing) to minimize the number of columns updated in a request.
3. **Ensure Consistency**: Group multiple operations into a single transaction handled by the `Dialect`.

---

## 🔍 The Read Path: Safe & Hydrated

Read operations are designed to be "secure by default," ensuring that developers cannot accidentally query data across tenants or fetch deleted records.

### 1. Automatic Policy Injection
Whenever an entity is fetched or mutated, the engine automatically enforces operational and security boundaries:
- **Universal Multi-Tenant Isolation**: For all entities marked as tenanted (`table.IsTenanted()`), isolation is enforced across all operations:
  - **Read (`SELECT`)**: Injects `WHERE tenant_id = ?` into queries. The tenant ID is retrieved from `coremodel.TenantKey` in context; if missing or invalid, the operation fails closed. *(System-level records like `Tenant` are untenanted and exempt).*
  - **Create (`INSERT`)**: The DML resolver unconditionally stamps the context tenant ID into the record, overwriting any user-supplied payload values and preventing tenant spoofing.
  - **Update (`UPDATE`)**: The query builder appends `AND tenant_id = ?` to `WHERE id = ?`. Cross-tenant mutations are prevented at the SQL level.
  - **Delete (`DELETE`)**: Soft-delete queries append `AND tenant_id = ?`.
  - **ManyToMany Bridges**: Junction lookups and orphan deactivations are strictly scoped by `tenant_id`.
- **Soft-Delete Filtering**: If an entity implements `IsDeletable`, select queries automatically inject `active = true` unless the context explicitly flags `IncludeDeleted`.

### 2. Graph Hydration (Recursive Loading & Batch Hydration)
To solve the N+1 query problem, valluvapp provides two hydration mechanisms:
- **Single Entity Hydration (`FetchOne`)**: Populates defined relations (`@rel` tags) recursively up to a configurable maximum depth of 3 (`HYDRATION_GRAPH_DEPTH`).
- **Bulk Batch Hydration (`HydrateEntities`)**: When querying multiple rows (e.g. search or list operations), `HydrateEntities` collects foreign keys across the entire entity collection and loads related child graphs via batch SQL `IN (?, ?, ...)` queries, eliminating serial N+1 fetch loops.

*Distinction: This hydration process occurs after the root records are resolved. It is separate from API path traversal (e.g., `/entityA/{id}/entityB`), where parent segments are resolved sequentially to validate the request path before the leaf query is executed.*

---

## ✍️ The Write Path: Precision Mutations

The mutation pipeline uses a "diff-and-update" strategy to ensure data integrity, tenant isolation, and performance.

### 1. Identity & Primary Key Model
The framework standardizes on a single `uint64` primary key model:
- `0`: Represents a new, unpersisted entity (dispatches `INSERT` with `tenant_id` injection).
- `>0`: Represents an existing, persisted entity (dispatches `UPDATE` with `WHERE id = ? AND tenant_id = ?`).
- No UUID or composite primary keys. Composite business uniqueness is declared at the schema level using `HasUnique`.

### 2. Dirty Checking with `Tracker`
To avoid overwriting entire rows, the system uses a snapshot-based `Tracker`:
- **Snapshotting**: When an entity is loaded, a snapshot of its state is captured.
- **Diffing**: During the build phase of an execution plan, the engine compares the current state against the snapshot. Only fields that have genuinely changed are included in the resulting SQL `SET` clause.

### 3. Optimistic Locking (Versioning)
To prevent "lost updates" in concurrent environments, entities implementing `IsVersioned` utilize optimistic locking:
- **Procedural Increment**: The generated SQL does not send a new version number from the client; instead, it uses an atomic database increment: `SET version = version + 1`.
- **Verification**: The `WHERE` clause includes the version number that was originally read by the client (`AND version = ?`). If another process has updated the row in the meantime, the update fails.

### 4. Execution Planning (Linear & Recursive)
- **Linear Plans**: Simple sets of entities are mapped to a sequence of INSERTs or UPDATEs.
- **Recursive Plans**: For complex object graphs, `BuildExecutionPlanRecursive` performs a depth-first traversal. It ensures that child entities are placed in the plan *before* their parents (topological order), ensuring foreign key constraints are satisfied upon execution.

---

## 🛠 Dialect Abstraction & DDL

The system is database-agnostic, supporting **PostgreSQL**, **MySQL**, and **MariaDB** through a `Dialect` interface.

### 1. SQL Generation
The `Dialect` handles the "last mile" of SQL production:
- **Identifier Quoting**: Correctly applying `"` for Postgres or `` ` `` for MySQL/MariaDB.
- **Placeholders**: Mapping parameters to `$1, $2` (Postgres) or `?` (MySQL/MariaDB).
- **PK Writeback & Upsert Logic**: `EnhanceInsert` appends `RETURNING id` for PostgreSQL primary-key writeback on `INSERT`, while dialect-specific upsert ("on conflict" / "on duplicate key") statements are built via `Dialect.BuildUpsert`.

### 2. Automated DDL Generation
The system can automatically generate the physical database schema from Go structs by analyzing `@attr` and `@rel` tags in `dmodelcore`, mapping them to Primary Keys, Foreign Keys, and Unique constraints.

---

## 🚀 Practical Usage Examples

These examples use generic entities (`EntityA`, `EntityB`) as the framework is model-agnostic.

### Reading with Hydration
To fetch a root entity and populate its related graph:

```go
// 1. Resolve the root entity (e.g., via findByID)
// System automatically injects: WHERE id = ? AND tenant_id = ? AND active = true
root, err := repo.FetchEntityA(ctx, id)

// 2. Hydrate relations to depth 2 (Root -> Child -> GrandChild)
// This performs batch fetches for all related entities in the graph
err = engine.FetchOne(ctx, db, schema, tableA, root, 2)
```

### Writing with Dirty Checking & Versioning
Updates only touch modified columns and protect against concurrent writes.

```go
// 1. Load entity and capture snapshot for diffing
entity, err := repo.FetchEntityA(ctx, id)
tracker := dmodelcore.NewTracker()
tracker.Snapshot(entity)

// 2. Modify a specific field
entity.SomeField = "New Value"

// 3. Build Execution Plan
// The engine diffs current state vs snapshot.
// SQL: UPDATE entity_a SET some_field = ?, version = version + 1 
//      WHERE id = ? AND version = <original_version>
plan, err := engine.BuildExecutionPlan(ctx, schema, []any{entity}, tracker)

// 4. Execute within a transaction
err = dialect.ExecutePlan(ctx, db, plan, schema)
```

### Recursive Save (Topological Order)
When saving a graph, children are persisted before parents to satisfy foreign keys.

```go
// Create a root entity and a related child
root := dmodelcore.NewEntityA(actor)
child := dmodelcore.NewEntityB(actor)
root.RelatedChild = child

// Build recursive plan: [EntityB INSERT] -> [EntityA INSERT]
plan, err := engine.BuildExecutionPlanRecursive(ctx, schema, root, nil)
err = dialect.ExecutePlan(ctx, db, plan, schema)
```

---

## 🧬 Metadata Framework (`dmodelcore`)

The persistence layer relies on the `dmodelcore` package for its structural definitions:
- **Table/Column Registry**: Maps Go types to physical table names and column specifications.
- **Capability Interfaces**:
    - `IsUpdatable`: Enables snapshot diffing.
    - `IsDeletable`: Enables soft-delete logic (`active = true/false`). Attempting `DELETE` on non-deletable entities (e.g., immutable financial/audit records) is rejected with `405 Method Not Allowed`.
    - `IsVersioned`: Enables optimistic locking via version columns.
    - `Polymorphic` (`rel:"linked_to"`): Cross-domain linkage via `(EntityTypeName, EntityTypeVersion, EntityId)` without per-entity bridge tables (used by `WithAttachments` and `ServiceRequest`), complete with batched hydration and cascading soft-deletes.
    - `HasUnique`: Declares composite business uniqueness; the DDL compiler automatically prepends `tenant_id` on all tenanted tables.
    - `HasReadOnlyVirtual`: Maps parent/related attributes into bridge/junction table grids without entity bloat.
- **Relationship Conventions**:
    - `b belongs_to a`: Child `b` carries the FK column `a_id` to `a(id)` (intra-schema and cross-schema, e.g., `WithTenant`).
    - `a has_many b`: Intra-schema mirror of `belongs_to`; child holds the FK with no bridge table.
    - `a linked_to b`: Polymorphic cross-domain linkage via `(entity_type_name, entity_type_version, entity_id)`.
    - Bridge Tables (`schemaa.a_b`): For Many-to-Many or decoupled cross-schema links, the declaring entity's schema (`schemaa`) hosts `schemaa.a_b` referencing `schemab.b(id)`, scoped by `tenant_id` and `active = true`.
- **UTC Date Normalization & Payload Hygiene**: Calendar dates (`yyyy-mm-dd`) and timestamps are normalized to UTC across all dialects. Non-core entities suppress redundant tenant object serialization on reads/writes.
- **Unified Search, Sorting & Pagination (`/library` & Criteria)**: Criteria queries and `/library` projection searches default to root `LastUpdatedAt DESC` with `alias.FieldName` multi-column sorting, `PagedResult` envelopes, case-insensitive `FieldName`/`ColumnName` resolution, and automatic root primary-key inclusion in explicit top-level projections.

---

## 📊 OLAP Persistence & Analytical Pipeline

To keep analytical workloads off transactional request paths, the persistence layer decouples **Extraction & Transformation (E+T)** from **Loading (L)** and supports independent database engines for OLTP, OLAP, and Logging.

### 1. Tri-Database Separation (`VAPP_OLTP_*`, `VAPP_OLAP_*`, `VAPP_LOG_*`)
- **OLTP DB (`VAPP_OLTP_*`)**: Hosts transactional domain schemas (`<schema>.*`), audit schemas (`<schema>_a_.*`), and E+T spool queues (`olap.<schema>_<table>`).
- **OLAP DB (`VAPP_OLAP_*`, optional)**: Hosts longitudinal bitemporal SCD Type-2 + MDM analytical schemas (`<schema>_o_.*`). When `VAPP_OLAP_DBCS` is unset, OLAP automatically shares the OLTP database.
- **Logging DB (`VAPP_LOG_*`, optional)**: Hosts the asynchronous `application_logs` sink.

### 2. 3-Stage DDL Translation (`translatetodb -olap`)
When OLTP and OLAP target separate databases, `translatetodb -olap` generates and executes three distinct stages:
1. **OLTP Domain & Audit DDLs**: `<module>-<schema>-<oltp_dialect>.sql` (plus optional drops) on `VAPP_OLTP_*`.
2. **OLTP Spool & E+T Trigger DDLs**: `oltp_spool_<module>_<oltp_dialect>.sql` on `VAPP_OLTP_*`.
3. **OLAP Target DDLs**: `olap_<module>_<olap_dialect>.sql` creating `<schema>_o_.<table>` and analytical indexes on `VAPP_OLAP_*`.

When OLAP shares the OLTP database, Stage 2 emits a unified `olap_<module>_<dialect>.sql` script.

### 3. In-Database E+T Triggers, MDM & SCD Type-2 Loading (`loadolap`)
- **E+T Triggers**: Dialect-tailored `INSERT`/`UPDATE`/`DELETE` triggers on OLTP tables capture flattened ancestor/core attributes, date decompositions, measure deltas, and normalized scope columns (`UPPER(NULLIF(TRIM(...), ''))` for `HasOLAPSpec` `scope_cols`) into `olap.<schema>_<table>`.
- **MDM Lineage Keys**: Tenanted OLAP tables emit compact `mdm_party_lineage_key` values (`<party_table>:<id>`) without duplicating `tenant_mnemonic`, as `tenant_id` and `tenant_mnemonic` already lead OLAP indexes.
- **Isolated `L` Daemon (`loadolap`)**: Runs completely decoupled from `startsvcs` (continuous polling or `-once` single-shot drain). Drains `olap.*` under per-table advisory locks (`vapp_olap_<spool>`) into idempotent bitemporal SCD Type-2 slices in `<schema>_o_.*` using `olap_source_spool_sk`. Quietly backs off up to `60s` (`ErrOLAPNotProvisioned`) if spool/target tables are not yet provisioned.
- **Unified Usage Metering (`coremodel.UsageLedger`)**: Append-only OLAP fact table buffered asynchronously to capture both `Pipeline.Execute` API telemetry (`API_EXEC`) and per-call LLM token/model telemetry (`LLM_CALL`).

### 4. Dialect-Driven Analytical Indexes, Dynamic SQL & Composable Cubes
- **Primary Analytical Index (`idx_<table>_ana`)**: Built via `persistence.Dialect` on `(tenant_mnemonic, olap_is_current, olap_event_date)` — or `(tenant_mnemonic, olap_is_current, olap_eff_from, olap_eff_to)` for `period_kind:"range"` — with PostgreSQL covering `INCLUDE (<scope_cols>)` columns for index-only scans and compact composite keys on MySQL/MariaDB.
- **Dialect-Crafted Dynamic Predicates**: `persistence.Dialect` supplies `CastDate`, `BuildDateRangePredicate`, `BuildOverlapRangePredicate`, `BuildCoalesceInPredicate`, `BuildNormalizedTextExpr`, `FormatYearMonth`, `RoundExpr`, `BuildAggregateExpr`, and `BuildCubeSelect`, keeping both bespoke SQL tools and composable single-table additive JSON cubes (`olap_catalog_<module>.json`) dialect-agnostic across PostgreSQL, MySQL, and MariaDB.
