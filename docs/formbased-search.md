# Model-Driven Form-Based Search (`HasSearchParams` & Quick Search)

## 1. Purpose & Design Philosophy

Alongside conversational AI querying (**Jeeboombaa**), business users frequently need fast, deterministic, form-based search over core operational records (e.g., looking up a `Subscriber` by `LastName` + `DateOfBirth`, or a `Claim` by `ClaimNumber`, `ServiceDate`, or `Dependent.DependentNumber`).

Following the framework's **model-driven single-source-of-truth** architecture (and KISS / DRY / YAGNI):

- **Zero hardcoded UI schemas or heuristics:** The frontend contains no entity allowlists/denylists, no regex column scoring, and no hardcoded field names.
- **Opt-in on key entities only:** Domain structs declare their searchable attributes directly in Go using `shared.HasSearchParams`. Supporting/infrastructure entities without `HasSearchParams` automatically stay out of the Quick Search dropdown.
- **Reuses existing infrastructure end-to-end:** Reuses `/s/agent/da/schema` for metadata delivery, `POST /api/:mnemonic/s/:module/library` for multi-predicate & 1-level join querying, and `ProjectionGridView` for results rendering and drill-down.

---

## 2. Declarative Model Tag (`shared.HasSearchParams`)

Key domain structs embed `shared.HasSearchParams` with a `fields` CSV tag listing up to **`MAX_SEARCH_PARAMS = 5`** Go attribute names:

```go
type Subscriber struct {
    // ...
    shared.HasUnique       `unique:"MemberNumber"`
    shared.HasDisplaySpec  `fields:"MemberNumber,FirstName,LastName" format:"%s %s %s"`
    shared.HasSearchParams `fields:"MemberNumber,LastName,FirstName,DateOfBirth,IdValue"`
    // ...
}

type Claim struct {
    // ...
    shared.HasUnique       `unique:"ClaimNumber"`
    shared.HasSearchParams `fields:"ClaimNumber,ServiceDate,Status,Subscriber.MemberNumber,Dependent.DependentNumber"`
    // ...
}
```

### Tag Rules (`Table.ParseSearchParams`)
- **Direct attributes:** Exact Go field names on the struct (including embedded traits such as `coremodel.Person` fields `FirstName`, `LastName`, `DateOfBirth`).
- **1-level relation paths (`Rel.Attr`):** Supports crossing at most 1 relation hop (e.g., `Subscriber.MemberNumber`, `Patient.MRN`, `Plan.Mnemonic`, `Account.AccountNumber`). Deeper paths (`A.B.C`) or malformed segments are ignored.
- **Bounded & deduplicated:** Trims whitespace, deduplicates case-insensitively, and caps entries at `MAX_SEARCH_PARAMS` (`5`).

---

## 3. End-to-End Metadata & Execution Pipeline

```mermaid
flowchart LR
    A["Go Struct<br/>shared.HasSearchParams"] --> B["dmodelcore.parseFields<br/>Table.SearchParams"]
    B --> C["GET /s/agent/da/schema<br/>TableDTO.searchParams"]
    C --> D["DashboardSearch.jsx<br/>(Collapsible Quick Search)"]
    D --> E["POST /api/:mnemonic/s/:module/library"]
    E -->|"rows > 0"| F["Workspace Tab<br/>(ProjectionGridView)"]
```

1. **Trait Definition (`shared/model_types.go`, re-exported in `dmodelcore/dmodelcore.go`):**
   - Defines `HasSearchParams`, `HASSEARCHPARAMS_TYPE`, `MAX_SEARCH_PARAMS = 5`, `Table.SearchParams`, and `Table.ParseSearchParams`.
2. **Schema Parsing & Validation (`dmodelcore/modelp.go`, `dmodelcore/schema.go`):**
   - `parseFields` recognizes `HASSEARCHPARAMS_TYPE` and parses the existing `DISPLAY_FIELDS_TAG` (`fields`) into `table.SearchParams`.
   - Once `RegisterTypes` finishes walking and registering the type graph, it validates any tables carrying `SearchParams` (`validateSearchParams`) and `EnsureModelSchemasRegistered` fails fast on any error.
3. **Schema Transport (`modules/agent/dataagent.go`):**
   - `DataAgent.BuildSchema` emits `searchParams` (`omitempty`), temporal-only column `temporality` (emitted solely for `time.Time` columns), and unwrapped primitive `goType`s on `TableDTO` inside `/s/agent/da/schema` (already ETag-cached by `loadTenantSchema(mnemonic)` in `theui/theapp/src/services/entityMetadata.js`).
4. **Frontend Quick Search (`theui/theapp/src/components/DashboardSearch.jsx`):**
   - Mounted as a collapsible **Quick Search** panel on the dashboard inside `theui/theapp/src/components/WorkspaceShell.jsx`.
   - Indexes all tenant schema tables for relation lookup, then lists **only** entities with non-empty `tbl.searchParams` (primary domain modules sorted before `core`).
   - Resolves each `searchParams` entry against `table.columns` (for direct fields) or `table.relations` → `targetTable.columns` (for 1-level `Rel.Attr` entries) to determine:
     - Human-readable label (`formatFieldLabel`)
     - Input control type from `goType` / `temporality`: `date`, `number`, `bool`, or `text`
     - Type-bound operators: `text` (`contains` / `starts with` / `ends with` via case-insensitive `ilike`, `=`, `!=`); `number` & `date` (`=`, `!=`, `>`, `>=`, `<`, `<=`); `bool` (`=`, `!=`).
   - Supports combining up to 5 filter rows with **`ALL (AND)`** or **`ANY (OR)`** (automatically using `LEFT JOIN` via `join_type: "LEFT"` for `OR` queries so unmatched joined rows do not drop root matches), and expands date-only picks on `timestamp`/`datetime` columns into half-open UTC day intervals `[dayStart, nextDayStart)`.
   - Builds a standard `/library` `searchSpec` payload, attaching `root.joins[rel.fieldName]` **only** when an active predicate references a 1-level relation attribute, and respects the tenant's configured fetch limit (`getTenantLimitPerFetch()`).
   - Opens non-empty results in a dedicated workspace tab via `emitOpenEntityTab` (`WorkspaceShell` → `ProjectionGridView`), allowing multiple independent server-paginated search result tabs to stay open concurrently (0-row searches display an inline localized notice without opening an empty tab).

---

## 4. Currently Annotated Key Entities

| Module | Entity | `HasSearchParams` (`fields`) |
|---|---|---|
| `hcpayer` | `Subscriber` | `MemberNumber, LastName, FirstName, DateOfBirth, IdValue` |
| `hcpayer` | `Dependent` | `DependentNumber, LastName, FirstName, DateOfBirth, Subscriber.MemberNumber` |
| `hcpayer` | `Claim` | `ClaimNumber, ServiceDate, Status, Subscriber.MemberNumber, Dependent.DependentNumber` |
| `hcpayer` | `Authorization` | `AuthNumber, ProcedureCode, Status, Subscriber.MemberNumber, Dependent.DependentNumber` |
| `hcpayer` | `Policy` | `PolicyNumber, PlanName, PlanTier, PolicyGroupNo` |
| `hcpayer` | `Enrollment` | `CertificateNumber, Status, Subscriber.MemberNumber, Policy.PolicyNumber` |
| `hcpayer` | `PremiumBill` | `BillNumber, BillDate, Status, Subscriber.MemberNumber, Policy.PolicyNumber` |
| `hcpayer` | `BrokerAgent` | `AgentCode, AgencyName, LastName, Status, Channel` |
| `finrbank` | `Customer` | `CIF, LastName, FirstName, DateOfBirth, Email` |
| `finrbank` | `Account` | `AccountNumber, AccountType, BranchCode, Status, Plan.Mnemonic` |
| `finrbank` | `AccountPlan` | `Mnemonic, PlanName, AccountType` |
| `finrbank` | `TransactionLedger` | `TransactionDate, TxnType, TxnCategory, Amount, Account.AccountNumber` |
| `hcprovider` | `Patient` | `MRN, LastName, FirstName, DateOfBirth, IdValue` |
| `hcprovider` | `Staff` | `StaffNumber, LastName, FirstName, Role, Specialization` |
| `hcprovider` | `Visit` | `VisitNumber, FacilityCode, Setting, Status, Patient.MRN` |
| `hcprovider` | `Admission` | `AdmissionNumber, FacilityCode, Status, WardClass, Patient.MRN` |
| `hcprovider` | `Order` | `OrderType, Status, Priority, Patient.MRN, Doctor.StaffNumber` |
| `hcprovider` | `EncounterCharge` | `ChargeDate, BillableStatus, Patient.MRN, Visit.VisitNumber, Admission.AdmissionNumber` |
| `hcprovider` | `ServiceItem` | `ServiceCode, ServiceName, ServiceCategory, Department` |
| `hcprovider` | `TreatmentPackage` | `PackageCode, PackageName, CareSetting` |
| `core` | `ServiceRequest` | `RequestNumber, Title, Status, Priority, OpeningDate` |
| `core` | `Product` | `ProductCode, Name, ProductCategory, LifecycleStatus` |

---

## 5. Adding or Changing Searchable Entities

To expose a new entity or adjust its searchable fields:

1. Add or edit `shared.HasSearchParams \`fields:"..."\`` (up to 5 direct or 1-level `Rel.Attr` Go attribute names) on the entity struct in `dmodels/<module>model/`.
2. Rebuild the server (`./vapp.sh build server`). No frontend changes are required; the UI picks up the updated schema automatically on next load.

---

## 6. Implementation Map

- `shared/model_types.go` — `HasSearchParams`, `HASSEARCHPARAMS_TYPE`, `MAX_SEARCH_PARAMS`, `Table.SearchParams`, `Table.ParseSearchParams`.
- `dmodelcore/dmodelcore.go`, `dmodelcore/modelp.go` — Re-exports and struct-tag parsing.
- `modules/agent/dataagent.go` — `TableDTO.SearchParams` emitted by `/s/agent/da/schema`.
- `dmodels/hcpayermodel/hcpayermodel.go`, `dmodels/finrbankmodel/finrbankmodel.go`, `dmodels/hcprovidermodel/hcprovidermodel.go`, `dmodels/coremodel/coremodel.go` — Key entity `HasSearchParams` annotations.
- `theui/theapp/src/components/DashboardSearch.jsx`, `theui/theapp/src/components/WorkspaceShell.jsx` — Metadata-driven Quick Search UI and dashboard integration.
