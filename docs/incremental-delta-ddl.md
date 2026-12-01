# Incremental Delta DDL Evolution (`translatetodb`)

## 1. Purpose & Non-Destructive Principle

While `translatetodb -full` (and `-drop`) bootstraps a virgin database from scratch, live deployments require evolving schemas incrementally as Go domain models change — without wiping data or breaking audit/OLAP history.

Incremental delta mode is the **default** behavior of `translatetodb` whenever `-full` and `-drop` are omitted (with `-delta` acting as an optional explicit assertion flag that rejects accidental combination with `-full` or `-drop`). It enforces **strictly additive (expand-only), non-destructive DDL evolution**:

- **Never drops data structures:** Never emits `DROP TABLE` or `DROP COLUMN` on live (`<schema>.*`), audit (`<schema>_a_.*`), OLAP spool (`olap.*`), or OLAP target (`<schema>_o_.*`) tables.
- **Retains removed objects:** Tables, columns, unique constraints, and foreign keys removed from Go structs are preserved in the physical snapshot (`"retained": true`) with explicit warnings and SQL comments. Removed `NOT NULL` columns without a `DEFAULT` are automatically relaxed to `NULL` so inserts from the updated model continue to succeed.
- **Fails fast on unsafe changes:** Adding any `NOT NULL` column to an existing OLTP or OLAP table (even with a `DEFAULT`), tightening `NULL → NOT NULL` (even with a `DEFAULT`), column narrowing (e.g., `VARCHAR(64) → VARCHAR(32)`), incompatible type conversions (`TEXT → BIGINT`), or changing database dialects relative to prior snapshots are rejected before any DDL is emitted or executed.
- **Keeps triggers & ETL synchronized:** Audit triggers and OLAP E+T triggers are regenerated whenever active columns or trigger SQL change.

---

## 2. Snapshot Layout & Multi-Delta State Assembly

Each `translatetodb` run that emits DDL writes a single JSON snapshot beside its generated `.sql` files:

```text
<outpath>/<mnemonic>/
├── 20261130-155844/                       # Run 1 (bootstrap)
│   ├── core-core-postgres.sql
│   ├── hcpayer-hcpayer-postgres.sql
│   ├── olap_hcpayer_mariadb.sql
│   └── translatedtodb_snapshot.json       # Physical state after Run 1
├── 20261205-101500/                       # Delta #1
│   ├── delta-hcpayer-hcpayer-postgres.sql
│   ├── delta_oltp_spool_hcpayer_postgres.sql
│   ├── delta_olap_hcpayer_mariadb.sql
│   └── translatedtodb_snapshot.json       # Cumulative state after Delta #1
└── 20261212-143022/                       # Delta #2
    └── ...
```

### Key Snapshot Properties
- **Dialect-agnostic filename:** Always named `translatedtodb_snapshot.json` (no dialect suffix, since OLTP and OLAP can target different RDBMS engines). Both `oltp_dialect` and `olap_dialect` are stored inside the JSON.
- **Schema-scoped structure:** Under `schemas.<schema>`, `tables` records OLTP live columns/constraints and `olap` records OLAP spool columns, `<schema>_o_` target columns, analytical indexes, and `trigger_sha256` (hash of the OLTP E+T trigger SQL).
- **Execution & reset metadata:**
  - `executed` (`bool`): `true` only when committed after `-execute` completes without error.
  - `drop_reset` (`bool`, `omitempty`): `true` when produced by `-drop`, marking a full physical reset.
- **Atomic commit:** Written via temporary file + atomic rename (`SavePhysicalSnapshotAtomic`) only **after** all requested SQL executions succeed. A failed `-execute` leaves prior snapshots untouched.

### Chronological State Assembly (`AssemblePhysicalState`)
On every run, `translatetodb` scans `<outpath>/<mnemonic>/*/translatedtodb_snapshot.json`, sorts chronologically by `generated_at` (tie-breaking on directory name), and folds all prior snapshots into the current cumulative physical state (enforcing dialect immutability across all modes and diffing against the assembled state in delta mode):

1. **Multi-delta continuity:** Interleaved runs (e.g., OLTP+OLAP at Run 1, OLTP-only at Run 2, OLTP+OLAP at Run 3) are folded via `MergeRetainedSnapshot`, preserving prior OLAP state across OLTP-only runs so the next `-olap` run catches up all accumulated OLAP/ETL changes.
2. **`-drop` resets:** Encountering a snapshot with `drop_reset: true` resets the fold accumulator to that snapshot so previously retained columns wiped by `-drop` are not carried forward.
3. **Dry-run preview safety:** When running with `-execute=true`, assembly folds only `executed: true` snapshots (skipping any unexecuted dry-run previews, whether trailing or interleaved, and reporting how many were skipped) so previewing SQL never causes a subsequent `-execute` run to miss unapplied DDL or leak abandoned columns. If no `executed: true` snapshot exists (e.g., DBA-applied SQL workflow), it folds all snapshots.
4. **No prior snapshots (0 found):**
   - In an interactive terminal, prompts: `Switch to -full DDL generation? [y/N]:`.
   - In a non-interactive environment (CI/containers), fails fast instructing the operator to pass `-full`.

---

## 3. Diff Classification & Generated Operations

### OLTP Live (`<schema>.*`) & Audit (`<schema>_a_.*`)

| Model Change | Delta Behavior |
|---|---|
| New schema | Full schema bootstrap (`<schema>` + `<schema>_a_`) + all tables |
| New table | Full `CREATE TABLE` (live + audit), uniques, FKs, audit triggers in FK-topological order **before** existing-table diffs |
| New column | `ALTER TABLE ADD COLUMN` on live & audit + refresh audit trigger (new columns on existing tables must be `nullable`; `NOT NULL` fails fast even with a `DEFAULT`) |
| Safe widening | `BuildWidenColumn` on live (and audit if SQL type widened): `VARCHAR(m) → VARCHAR(n)` (`n > m`), `VARCHAR → TEXT`, `SMALLINT → INT → BIGINT`, `REAL → DOUBLE`, `DECIMAL(p1,s1) → DECIMAL(p2,s2)` (`s2 >= s1` and `p2-s2 >= p1-s1`), `NOT NULL → NULL`, or `DEFAULT` change |
| New FK / UNIQUE | `ALTER TABLE ADD CONSTRAINT` (safe because new target tables are emitted first) |
| Removed column | Warning + `-- RETAINED column` comment; relaxes `NOT NULL` (without `DEFAULT`) to `NULL` on live; refreshes audit trigger; retained in snapshot |
| Re-added retained column | Skips `ADD COLUMN` (physical column still exists), validates compatibility/widening, and refreshes audit trigger to resume capturing it |
| Removed table / constraint | Warning + `-- RETAINED` comment; preserved in snapshot (never dropped) |
| New `NOT NULL` column / `NULL → NOT NULL` / narrowing / incompatible type | **Fail fast** (`ErrDeltaUnsafeChange`) |

**Ordinal-Independent Audit Triggers:** PostgreSQL `AUDIT_FN_DDL` uses explicit column lists (`INSERT INTO <audit> (<cols>) SELECT <cols>`) rather than `INSERT INTO <audit> SELECT ($1).*`, guaranteeing safety even when column order diverges after retained columns or additive `ALTER TABLE ADD COLUMN`.

### OLAP Spool (`olap.<schema>_<table>`), Target (`<schema>_o_.<table>`) & E+T Triggers

| Model / Spec Change | Delta Behavior |
|---|---|
| New OLAP-eligible table | Full spool table (`olap.*`), target table (`<schema>_o_.*`), indexes, and E+T triggers |
| New OLAP column | `ALTER TABLE ADD COLUMN` on spool (OLTP dialect) & target (OLAP dialect); new columns on existing tables must be `nullable` (`NOT NULL` fails fast even with a `DEFAULT`) |
| Safe widening | `BuildWidenColumn` on spool & target using each DB's native dialect |
| Removed OLAP column | Warning + `-- RETAINED OLAP column` comment; relaxes `NOT NULL` (without `DEFAULT`) to `NULL` on spool & target so E+T triggers & `loadolap` inserts continue working |
| Index change | Non-destructive `DROP INDEX` + `CREATE INDEX` on `<schema>_o_.<table>` |
| Trigger SQL change / re-enabled retained table | Detected via `Retained`, `trigger_sha256`, or spool column changes; drops and recreates OLTP E+T triggers |

### Dialect Immutability
Once a baseline snapshot exists under `<outpath>/<mnemonic>`, `oltp_dialect` (and `olap_dialect` once OLAP has been initialized) is immutable. Any attempt to run `translatetodb` (whether `-delta`, `-full`, or `-drop`) with a different dialect fails fast before generating or executing SQL; switching database engines requires a separate data migration with a clean `-outpath` directory.

---

## 4. CLI Usage & Flags

Incremental delta mode is the **default** whenever neither `-full` nor `-drop` is passed (with `-delta` acting as an explicit flag that guards against accidentally combining with `-full` or `-drop`):

```text
translatetodb flags:
  -delta       Explicitly assert incremental delta DDL mode (default when -full/-drop are omitted; mutually exclusive with -full/-drop)
  -full        Generate full DDL from scratch (bypasses delta diffing)
  -drop        Include schema DROP statements (implies -full; marks drop_reset in snapshot)
  -olap        Include OLAP spool (olap.*), E+T triggers, and target (<schema>_o_.*) DDLs
  -execute     Execute generated SQL against configured OLTP (and OLAP) database(s)
  -outpath     Output root directory (default: ./ddls)
  -outsuffix   Timestamp directory format (default: 20060102-150405)
```

`-delta` cannot be combined with `-full` or `-drop`.

### Common Workflows

```sh
# 1. Virgin DB bootstrap (OLTP + OLAP, execute immediately)
./vapp.sh <sysid> run translatetodb -full -olap -execute

# 2. Preview incremental delta after model changes (delta is default when -full/-drop are omitted)
./vapp.sh <sysid> run translatetodb -olap

# 3. Apply incremental delta to DB (folds Executed=true snapshots only, skipping dry-run previews; -delta is optional)
./vapp.sh <sysid> run translatetodb -delta -olap -execute

# 4. No-op re-run (0 changes -> emits no folder, no SQL, no redundant snapshot)
./vapp.sh <sysid> run translatetodb -olap
```

---

## 5. Implementation Map

- `persistence/ddlsnapshot.go` — `PhysicalSnapshot` types, `PhysicalSnapshotFileName` (`translatedtodb_snapshot.json`), `SavePhysicalSnapshotAtomic`, `AssemblePhysicalState`, `BuildSchemaSnapshot`, `BuildOLAPSchemaSnapshot`, `ClassifyColumnChange`, `MergeRetainedSnapshot`.
- `persistence/ddldiff.go` — `GenerateDeltaDDL`, `diffExistingTable`, `GenerateOLAPDeltaDDLForTarget` (dropping OLTP E+T triggers without emitting comment-only OLAP target files when retaining removed OLAP tables), `diffOLAPColumnSet`.
- `persistence/ddl.go`, `persistence/dansi.go`, `persistence/dpostgres.go`, `persistence/dmysql.go` — Dialect DDL primitives (`BuildAddColumn`, `BuildWidenColumn`, `BuildAddConstraint`, `BuildDropIndex`, `BuildDropAuditTrigger`) and explicit-column Postgres audit trigger function (`persistence/dmariadb.go` inherits these delta primitives via embedded `MySQLDialect` / `ANSIDialect`).
- `runner/cmdtranslatetodb.go`, `runner/olap.go` — CLI flag orchestration (delta-by-default), state assembly, interactive switch-to-`-full` prompt, cross-mode dialect immutability guards, SQL file output (`delta-*.sql`, `delta_oltp_spool_*.sql`, `delta_olap_*.sql`), execution, and atomic snapshot commit.
- `persistence/ddldiff_test.go` — Unit tests covering explicit-column audit triggers, widening/narrowing classification, strict no-`NOT NULL` delta rejection, multi-delta retention & re-add chains, `AssemblePhysicalState` `Executed=true`-only folding / `DropReset` / interleaved preview skipping, and removed-column `NOT NULL` relaxation.
