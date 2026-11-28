# Metadata-Driven Domain Framework (`modules/base`)

## Overview
The Domain Framework is a generic request-processing **Pipeline** implemented in `modules/base` (`base.go` / `basep.go`) that enables any domain module to expose full 3-verb CRUD, recursive relationship traversal, `/library` projection searches, and pluggable tenant hooks without writing per-entity handlers. It relies on reflection metadata compiled from domain structs (`dmodelcore` / `dmodels`) to resolve paths, enforce multi-tenant isolation, validate constraints, and drive the adaptive UI.

---

## Core Concepts

### 1. Strict 3-Verb REST Contract
All domain modules standardize on three HTTP verbs (`PUT` and `PATCH` are rejected with `405 Method Not Allowed`):
- **`GET`**: Primary-key lookup, criteria search, recursive relation traversal (with `?depth=0..3` batch hydration), or `/library` search.
- **`POST`**: Universal mutation endpoint accepting a single entity or slice (`[...]`). Performs transactional deep-diff upserts with sparse-presence merging (`presenceRegistryKey` / `entityPresence`), automatic ancestor `BelongsTo` context wiring (`injectContextMap`), and URL selector binding. Explicit `Active=false` payloads on `POST` are rejected to enforce `DELETE` for soft-deletes.
- **`DELETE`**: Universal soft-delete within tenant boundaries (`active=false`, `deactivated_on=UTC now`, `version = version + 1`), cascading to `HasMany` and polymorphic `LinkedTo` children. Entities not implementing `dmodelcore.IsDeletable` are rejected with `405 Method Not Allowed`.

### 2. Recursive Path Resolution (`parsePath` & `traverseParents`)
The pipeline parses incoming paths as alternating `[Entity] / [Selector]` segments bounded by `TenantConfig.PathTraversalMaxDepth` (e.g., `/subscriber/1/dependent/2/claim/3` or shorthand aliases `/s/1/d/2/c/3`):
- **Alias & Cross-Schema Resolution**: Entity tokens resolve case-insensitively against the module's `EntitiesMap`, schema table names, and cross-schema relation targets (`dmodelcore.GetSchemas()`).
- **ID vs. Criteria Selectors**:
  - **ID Selector** (no operator): Resolves via `fetchByID` on the table's primary key (`col.IsPK`).
  - **Criteria Selector** (contains `=`, `!=`, `<>`, `>`, `>=`, `<`, `<=`, joined by `&`): Parsed by `parseCriteriaToNodes` into AST predicates and executed via `fetchByCriteria`, returning a paginated `*modules.PagedResult`.
- **Dot-Notation Relation Criteria (`processCriteriaAndJoins`)**: Criteria fields containing `.` (e.g., `Address.ZipCode=12345`) automatically walk `Table.Relations` across schemas, constructing SQL joins aliased by `rel.FieldName` and converting query values to target Go column types.
- **Parent Context Constraints (`buildParentPredicate`)**: During multi-hop traversal, parent entities resolved by `traverseParents` automatically constrain child queries via `BelongsTo` FK, `HasMany` child FK, `ManyToMany` `in_subquery` on the bridge table (`schemaa.a_b`), or `LinkedTo` polymorphic tuple `(EntityTypeName, EntityTypeVersion, EntityId)`.

### 3. `/library` Projection Search (`doSearch`)
Requests prefixed with `library` bypass parent traversal and route directly to `searchGet` / `searchPost`, executing dialect-agnostic multi-entity joins and scalar projections via `persistence.RepositoryEngine.BuildSearchWindowQuery`. Top-level explicit projections automatically include the root entity's primary key (`col.IsPK`) as the first column so UI projection grids always render clickable record links.

### 4. Pluggable Interceptors & Entity Lifecycle Hooks (`shared`)
Extensibility is split cleanly into request-level interceptors and per-entity lifecycle hooks:
- **Request Interceptors (`shared.Interceptor`, `BuildInterceptorChain`)**:
  - `BeforeParse` $\rightarrow$ `AfterParse` $\rightarrow$ `BeforeExecute` $\rightarrow$ `AfterExecute`
  - Runs Common interceptors (`ContextBindingInterceptor`) followed by out-of-process Tenant interceptors over Unix Domain Socket IPC (`shared/hook_ipc.go`).
- **Entity Lifecycle Hooks (`shared.EntityHook` / `TypedEntityHook[T]`)**:
  - `BeforeCreate`, `AfterCreate`, `BeforeUpdate`, `AfterUpdate`, `BeforeDelete`, `AfterDelete`.
  - Schema validation (`validateStruct`) runs inside `persistSingleEntity` *after* `BeforeCreate`/`BeforeUpdate` so tenant hooks can normalize or default fields before validation.
  - `After*` hooks are deferred until after `tx.Commit()` / `tx.Rollback()` and receive execution outcome status (`execErr`).

### 5. Runtime Metadata for the UI
Rather than per-entity UI endpoints, runtime schema metadata is published once per session via `/api/:mnemonic/s/agent/da/schema` (and module route contracts via `/api/:mnemonic/i/:module`), exposing Go reflection types (`GoType`, `Size`, `Precision`, `Scale`, `Min`, `Max`, `Nullable`), `HasDisplaySpec`, `HasReadOnlyVirtual`, `IsDeletable`, `_system` fields, and `_linked_to` targets.

---

## Pipeline Execution Flow

```text
  Incoming Request (GET / POST / DELETE / /library)
                         │
                         ▼
         modbase.Process -> Pipeline.Execute
                         │
         ┌───────────────┴───────────────┐
         ▼                               ▼
  BeforeParse Interceptors      /library -> doSearch (searchGet / searchPost)
         │                               │
         ▼                               ▼
     parsePath                  AfterExecute Interceptors
         │
         ▼
  AfterParse Interceptors & Depth Guard
         │
         ▼
  Payload Decode, Date Normalization & Presence Registry (POST)
         │
         ▼
  traverseParents -> injectContextMap (POST) -> BeforeExecute Interceptors
         │
         ▼
  executeCRUDChain (Transactional DML + Before/After Entity Hooks + Validation)
         │
         ▼
  AfterExecute Interceptors -> UsageLedger Metering -> JSON / PagedResult Response
```

---

## Implementation Naming Convention
Across `modules/base` and sibling packages, Go files follow the repository's public/private pair convention:
- `<name>.go` (e.g., `base.go`, `interceptor.go`): Exported types, interfaces, and public entry points.
- `<name>p.go` (e.g., `basep.go`, `interceptorp.go`): Internal execution helpers, reflection utilities, and persistence orchestration.
