package persistence

import (
	"context"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"valluvapp/dmodelcore"
)

func TestPostgresAuditTriggerExplicitColumns(t *testing.T) {
	pg := NewPostgresDialect()
	stmts := pg.BuildAuditTrigger("hcpayer", "claim", []string{"id", "claim_number", "status"})
	if len(stmts) != 2 {
		t.Fatalf("expected 2 statements (fn + trigger), got %d", len(stmts))
	}
	if !strings.Contains(stmts[0], "INSERT INTO %s (%s) SELECT %s") {
		t.Fatalf("expected ordinal-independent explicit column list in AUDIT_FN_DDL, got:\n%s", stmts[0])
	}
	if !strings.Contains(stmts[1], `($1)."claim_number"`) {
		t.Fatalf("expected explicit OLD column projection in trigger args, got:\n%s", stmts[1])
	}
}

func TestClassifyColumnChange(t *testing.T) {
	cases := []struct {
		name    string
		prev    ColumnSnapshot
		curr    ColumnSnapshot
		changed bool
		safe    bool
	}{
		{
			name:    "identical",
			prev:    ColumnSnapshot{Name: "code", SQLType: "VARCHAR(32)", BaseKind: "string", Size: 32, Nullable: false},
			curr:    ColumnSnapshot{Name: "code", SQLType: "VARCHAR(32)", BaseKind: "string", Size: 32, Nullable: false},
			changed: false,
			safe:    true,
		},
		{
			name:    "varchar widening",
			prev:    ColumnSnapshot{Name: "code", SQLType: "VARCHAR(32)", BaseKind: "string", Size: 32, Nullable: false},
			curr:    ColumnSnapshot{Name: "code", SQLType: "VARCHAR(64)", BaseKind: "string", Size: 64, Nullable: false},
			changed: true,
			safe:    true,
		},
		{
			name:    "varchar to text",
			prev:    ColumnSnapshot{Name: "notes", SQLType: "VARCHAR(255)", BaseKind: "string", Size: 255, Nullable: true},
			curr:    ColumnSnapshot{Name: "notes", SQLType: "TEXT", BaseKind: "string", Nullable: true},
			changed: true,
			safe:    true,
		},
		{
			name:    "int widening",
			prev:    ColumnSnapshot{Name: "seq", SQLType: "SMALLINT", BaseKind: "int", Nullable: false},
			curr:    ColumnSnapshot{Name: "seq", SQLType: "BIGINT", BaseKind: "int", Nullable: false},
			changed: true,
			safe:    true,
		},
		{
			name:    "relax not null",
			prev:    ColumnSnapshot{Name: "email", SQLType: "VARCHAR(128)", BaseKind: "string", Size: 128, Nullable: false},
			curr:    ColumnSnapshot{Name: "email", SQLType: "VARCHAR(128)", BaseKind: "string", Size: 128, Nullable: true},
			changed: true,
			safe:    true,
		},
		{
			name:    "varchar narrowing rejected",
			prev:    ColumnSnapshot{Name: "code", SQLType: "VARCHAR(64)", BaseKind: "string", Size: 64, Nullable: false},
			curr:    ColumnSnapshot{Name: "code", SQLType: "VARCHAR(32)", BaseKind: "string", Size: 32, Nullable: false},
			changed: true,
			safe:    false,
		},
		{
			name:    "incompatible type rejected",
			prev:    ColumnSnapshot{Name: "ref", SQLType: "TEXT", BaseKind: "string", Nullable: true},
			curr:    ColumnSnapshot{Name: "ref", SQLType: "BIGINT", BaseKind: "int", Nullable: true},
			changed: true,
			safe:    false,
		},
		{
			name:    "tighten null without default rejected",
			prev:    ColumnSnapshot{Name: "email", SQLType: "VARCHAR(128)", BaseKind: "string", Size: 128, Nullable: true},
			curr:    ColumnSnapshot{Name: "email", SQLType: "VARCHAR(128)", BaseKind: "string", Size: 128, Nullable: false},
			changed: true,
			safe:    false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			changed, safe, reason := ClassifyColumnChange(tc.prev, tc.curr)
			if changed != tc.changed || safe != tc.safe {
				t.Fatalf("got (changed=%v, safe=%v, reason=%q), want (changed=%v, safe=%v)", changed, safe, reason, tc.changed, tc.safe)
			}
		})
	}
}

func TestDiffExistingTableNonDestructive(t *testing.T) {
	for _, dialect := range []Dialect{NewPostgresDialect(), NewMySQLDialect()} {
		t.Run(dialect.Name(), func(t *testing.T) {
			engine := NewRepositoryEngine(dialect)
			tbl := &dmodelcore.Table{
				SchemaName: "demo",
				TableName:  "item",
				Columns: []dmodelcore.Column{
					{FieldName: "Id", ColumnName: "id", IsPK: true, GoType: reflect.TypeFor[uint64]()},
					{FieldName: "Code", ColumnName: "code", Size: 64, Nullable: false, GoType: reflect.TypeFor[string]()},
					{FieldName: "ExtraTag", ColumnName: "extra_tag", Size: 32, Nullable: true, GoType: reflect.TypeFor[string]()},
				},
			}
			prevTbl := TableSnapshot{
				Columns: []ColumnSnapshot{
					columnToSnapshot(dialect, tbl.Columns[0], true, false),
					{Name: "code", SQLType: "VARCHAR(32)", BaseKind: "string", Size: 32, Nullable: false},
					{Name: "legacy_req", SQLType: "VARCHAR(40)", BaseKind: "string", Size: 40, Nullable: false},
				},
			}
			currTbl := TableSnapshot{
				Columns: []ColumnSnapshot{
					columnToSnapshot(dialect, tbl.Columns[0], true, false),
					columnToSnapshot(dialect, tbl.Columns[1], false, false),
					columnToSnapshot(dialect, tbl.Columns[2], false, false),
				},
			}

			stmts, warns, cerr := engine.diffExistingTable(tbl, prevTbl, currTbl)
			if cerr != nil {
				t.Fatalf("unexpected error: %v", cerr)
			}
			joined := strings.Join(stmts, "\n")
			if strings.Contains(strings.ToUpper(joined), "DROP COLUMN") || strings.Contains(strings.ToUpper(joined), "DROP TABLE") {
				t.Fatalf("delta DDL must NEVER contain DROP COLUMN or DROP TABLE:\n%s", joined)
			}
			if !strings.Contains(joined, "extra_tag") {
				t.Fatalf("expected ADD COLUMN for extra_tag:\n%s", joined)
			}
			if !strings.Contains(joined, "RETAINED column demo.item.legacy_req") {
				t.Fatalf("expected RETAINED notice for legacy_req:\n%s", joined)
			}
			if len(warns) == 0 {
				t.Fatalf("expected warning for retained column")
			}
		})
	}
}

func TestPhysicalSnapshotAtomicSaveAndRetainedMerge(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, PhysicalSnapshotFileName)

	prev := NewPhysicalSnapshot("postgres", "postgres")
	prev.Schemas["hcpayer"] = SchemaSnapshot{
		ModelName: "hcpayermodel",
		Tables: map[string]TableSnapshot{
			"claim": {
				Columns: []ColumnSnapshot{
					{Name: "id", SQLType: "BIGINT GENERATED ALWAYS AS IDENTITY", BaseKind: "int", IsPK: true},
					{Name: "legacy_col", SQLType: "VARCHAR(32)", BaseKind: "string", Size: 32, Nullable: false},
				},
			},
			"obsolete_tbl": {
				Columns: []ColumnSnapshot{{Name: "id", SQLType: "BIGINT", BaseKind: "int", IsPK: true}},
			},
		},
		OLAP: map[string]OLAPSnapshot{
			"claim": {SpoolTableName: "hcpayer_claim", TriggerSHA256: "abc123"},
		},
	}

	curr := NewPhysicalSnapshot("postgres", "")
	curr.Schemas["hcpayer"] = SchemaSnapshot{
		ModelName: "hcpayermodel",
		Tables: map[string]TableSnapshot{
			"claim": {
				Columns: []ColumnSnapshot{
					{Name: "id", SQLType: "BIGINT GENERATED ALWAYS AS IDENTITY", BaseKind: "int", IsPK: true},
				},
			},
		},
	}

	merged := MergeRetainedSnapshot(prev, curr, false)
	if err := SavePhysicalSnapshotAtomic(path, merged); err != nil {
		t.Fatalf("SavePhysicalSnapshotAtomic failed: %v", err)
	}
	loaded, exists, err := LoadPhysicalSnapshot(path)
	if err != nil || !exists {
		t.Fatalf("LoadPhysicalSnapshot failed: exists=%v err=%v", exists, err)
	}
	if !loaded.Schemas["hcpayer"].Tables["obsolete_tbl"].Retained {
		t.Fatalf("expected obsolete_tbl to be retained")
	}
	if loaded.Schemas["hcpayer"].OLAP["claim"].TriggerSHA256 != "abc123" {
		t.Fatalf("expected OLAP snapshot to be preserved across OLTP-only run")
	}
	var foundLegacy bool
	for _, c := range loaded.Schemas["hcpayer"].Tables["claim"].Columns {
		if c.Name == "legacy_col" {
			foundLegacy = true
			if !c.Retained || !c.Nullable {
				t.Fatalf("expected legacy_col to be Retained=true and Nullable=true, got %+v", c)
			}
		}
	}
	if !foundLegacy {
		t.Fatalf("expected legacy_col to remain in merged snapshot")
	}
	_ = context.Background()
}

func TestMultiDeltaChainAndRetainedReAdd(t *testing.T) {
	pg := NewPostgresDialect()
	engine := NewRepositoryEngine(pg)

	// State N: virgin bootstrap table
	snapN := NewPhysicalSnapshot("postgres", "mysql")
	snapN.Executed = true
	tblN := TableSnapshot{
		Columns: []ColumnSnapshot{
			{Name: "id", SQLType: "BIGINT GENERATED ALWAYS AS IDENTITY", BaseKind: "int", IsPK: true},
			{Name: "code", SQLType: "VARCHAR(32)", BaseKind: "string", Size: 32, Nullable: false},
			{Name: "legacy_req", SQLType: "VARCHAR(40)", BaseKind: "string", Size: 40, Nullable: false},
		},
		Uniques: []ConstraintSnapshot{
			{Name: "item_code_idx", Columns: []string{"code"}},
		},
		ForeignKeys: []FKSnapshot{
			{Name: "fk_item_org_id", Column: "org_id", TargetTable: "core.org", RefColumn: "id"},
		},
	}
	snapN.Schemas["demo"] = SchemaSnapshot{
		ModelName: "demomodel",
		Tables:    map[string]TableSnapshot{"item": tblN},
	}

	// Delta #1 (N -> N+M): widen code, add extra_tag, remove legacy_req & constraints from Go model
	goTblM := &dmodelcore.Table{
		SchemaName: "demo",
		TableName:  "item",
		Columns: []dmodelcore.Column{
			{FieldName: "Id", ColumnName: "id", IsPK: true, GoType: reflect.TypeFor[uint64]()},
			{FieldName: "Code", ColumnName: "code", Size: 64, Nullable: false, GoType: reflect.TypeFor[string]()},
			{FieldName: "ExtraTag", ColumnName: "extra_tag", Size: 32, Nullable: true, GoType: reflect.TypeFor[string]()},
		},
	}
	currTblM := TableSnapshot{
		Columns: []ColumnSnapshot{
			columnToSnapshot(pg, goTblM.Columns[0], true, false),
			columnToSnapshot(pg, goTblM.Columns[1], false, false),
			columnToSnapshot(pg, goTblM.Columns[2], false, false),
		},
	}
	stmtsM, _, cerr := engine.diffExistingTable(goTblM, tblN, currTblM)
	if cerr != nil {
		t.Fatalf("delta N->N+M failed: %v", cerr)
	}
	joinedM := strings.Join(stmtsM, "\n")
	if !strings.Contains(joinedM, "extra_tag") || !strings.Contains(joinedM, "VARCHAR(64)") {
		t.Fatalf("expected extra_tag addition and code widening in N->N+M:\n%s", joinedM)
	}

	currSnapM := NewPhysicalSnapshot("postgres", "mysql")
	currSnapM.Schemas["demo"] = SchemaSnapshot{
		ModelName: "demomodel",
		Tables:    map[string]TableSnapshot{"item": currTblM},
	}
	mergedM := MergeRetainedSnapshot(snapN, currSnapM, true)
	tblMAfter := mergedM.Schemas["demo"].Tables["item"]
	if len(tblMAfter.Uniques) != 1 || len(tblMAfter.ForeignKeys) != 1 {
		t.Fatalf("expected retained unique & FK constraints in N+M snapshot, got uniques=%d fks=%d", len(tblMAfter.Uniques), len(tblMAfter.ForeignKeys))
	}

	// Delta #2 (N+M -> N+M2): re-add legacy_req (nullable) and same constraints, add second_col
	goTblM2 := &dmodelcore.Table{
		SchemaName: "demo",
		TableName:  "item",
		Columns: []dmodelcore.Column{
			{FieldName: "Id", ColumnName: "id", IsPK: true, GoType: reflect.TypeFor[uint64]()},
			{FieldName: "Code", ColumnName: "code", Size: 64, Nullable: false, GoType: reflect.TypeFor[string]()},
			{FieldName: "ExtraTag", ColumnName: "extra_tag", Size: 32, Nullable: true, GoType: reflect.TypeFor[string]()},
			{FieldName: "LegacyReq", ColumnName: "legacy_req", Size: 40, Nullable: true, GoType: reflect.TypeFor[string]()},
			{FieldName: "SecondCol", ColumnName: "second_col", Size: 16, Nullable: true, GoType: reflect.TypeFor[string]()},
		},
	}
	currTblM2 := TableSnapshot{
		Columns: []ColumnSnapshot{
			columnToSnapshot(pg, goTblM2.Columns[0], true, false),
			columnToSnapshot(pg, goTblM2.Columns[1], false, false),
			columnToSnapshot(pg, goTblM2.Columns[2], false, false),
			columnToSnapshot(pg, goTblM2.Columns[3], false, false),
			columnToSnapshot(pg, goTblM2.Columns[4], false, false),
		},
		Uniques:     tblN.Uniques,
		ForeignKeys: tblN.ForeignKeys,
	}
	stmtsM2, _, cerr := engine.diffExistingTable(goTblM2, tblMAfter, currTblM2)
	if cerr != nil {
		t.Fatalf("delta N+M->N+M2 failed: %v", cerr)
	}
	joinedM2 := strings.Join(stmtsM2, "\n")
	if strings.Contains(joinedM2, `ADD COLUMN "extra_tag"`) {
		t.Fatalf("N+M2 must NOT re-add extra_tag from N+M:\n%s", joinedM2)
	}
	if strings.Contains(joinedM2, `ADD COLUMN "legacy_req"`) {
		t.Fatalf("N+M2 must NOT ADD COLUMN for previously retained legacy_req:\n%s", joinedM2)
	}
	if strings.Contains(joinedM2, "ADD CONSTRAINT") {
		t.Fatalf("N+M2 must NOT re-emit retained constraints:\n%s", joinedM2)
	}
	if !strings.Contains(joinedM2, "second_col") {
		t.Fatalf("N+M2 must add second_col:\n%s", joinedM2)
	}
	if !strings.Contains(joinedM2, `($1)."legacy_req"`) {
		t.Fatalf("N+M2 must refresh audit trigger to resume capturing re-added legacy_req:\n%s", joinedM2)
	}

	// No-op re-diff against N+M2 merged snapshot produces 0 statements
	currSnapM2 := NewPhysicalSnapshot("postgres", "mysql")
	currSnapM2.Schemas["demo"] = SchemaSnapshot{
		ModelName: "demomodel",
		Tables:    map[string]TableSnapshot{"item": currTblM2},
	}
	mergedM2 := MergeRetainedSnapshot(mergedM, currSnapM2, true)
	stmtsNoop, _, cerr := engine.diffExistingTable(goTblM2, mergedM2.Schemas["demo"].Tables["item"], currTblM2)
	if cerr != nil {
		t.Fatalf("no-op diff failed: %v", cerr)
	}
	if len(stmtsNoop) != 0 {
		t.Fatalf("expected 0 statements on no-op re-diff, got:\n%s", strings.Join(stmtsNoop, "\n"))
	}
}

func TestAssemblePhysicalState(t *testing.T) {
	base := t.TempDir()

	// Empty directory -> no prior state
	snap, path, skipped, err := AssemblePhysicalState(base, true)
	if err != nil || snap != nil || path != "" || skipped != 0 {
		t.Fatalf("expected empty result, got snap=%v path=%q skipped=%d err=%v", snap, path, skipped, err)
	}

	writeSnap := func(root, dirName string, s *PhysicalSnapshot) string {
		p := filepath.Join(root, dirName, PhysicalSnapshotFileName)
		if err := SavePhysicalSnapshotAtomic(p, s); err != nil {
			t.Fatalf("save %s failed: %v", p, err)
		}
		return p
	}

	// Case 1: Folding multiple past runs chronologically (OLTP+OLAP -> OLTP-only delta)
	s1 := NewPhysicalSnapshot("postgres", "mysql")
	s1.GeneratedAt = "2026-11-30T10:00:00Z"
	s1.Schemas["hcpayer"] = SchemaSnapshot{
		ModelName: "hcpayermodel",
		Tables: map[string]TableSnapshot{
			"claim": {Columns: []ColumnSnapshot{{Name: "id", SQLType: "BIGINT", BaseKind: "int", IsPK: true}}},
		},
		OLAP: map[string]OLAPSnapshot{
			"claim": {SpoolTableName: "hcpayer_claim", TriggerSHA256: "olap_hash_1"},
		},
	}
	writeSnap(base, "20261130-100000", s1)

	s2 := NewPhysicalSnapshot("postgres", "")
	s2.GeneratedAt = "2026-12-05T10:00:00Z"
	s2.Schemas["hcpayer"] = SchemaSnapshot{
		ModelName: "hcpayermodel",
		Tables: map[string]TableSnapshot{
			"claim": {Columns: []ColumnSnapshot{
				{Name: "id", SQLType: "BIGINT", BaseKind: "int", IsPK: true},
				{Name: "notes", SQLType: "TEXT", BaseKind: "string", Nullable: true},
			}},
		},
	}
	p2 := writeSnap(base, "20261205-100000", s2)

	assembled, gotPath, gotSkipped, err := AssemblePhysicalState(base, false)
	if err != nil || gotPath != p2 || gotSkipped != 0 {
		t.Fatalf("assemble generate-only: got (%q, %d, %v), want (%q, 0, nil)", gotPath, gotSkipped, err, p2)
	}
	if assembled.Schemas["hcpayer"].OLAP["claim"].TriggerSHA256 != "olap_hash_1" {
		t.Fatalf("expected OLAP state from run 1 to be preserved in assembled state")
	}
	if len(assembled.Schemas["hcpayer"].Tables["claim"].Columns) != 2 {
		t.Fatalf("expected notes column from run 2 in assembled state")
	}

	// Case 2: Executed baseline + DropReset + newer dry-run previews skipped when preferExecuted=true
	base2 := t.TempDir()
	e1 := NewPhysicalSnapshot("postgres", "mysql")
	e1.GeneratedAt = "2026-11-30T10:00:00Z"
	e1.Executed = true
	e1.Schemas["demo"] = SchemaSnapshot{
		ModelName: "demomodel",
		Tables:    map[string]TableSnapshot{"old_tbl": {Columns: []ColumnSnapshot{{Name: "id", SQLType: "BIGINT", BaseKind: "int", IsPK: true}}}},
	}
	writeSnap(base2, "20261130-100000", e1)

	e2 := NewPhysicalSnapshot("postgres", "mysql")
	e2.GeneratedAt = "2026-12-05T10:00:00Z"
	e2.Executed = true
	e2.DropReset = true
	e2.Schemas["demo"] = SchemaSnapshot{
		ModelName: "demomodel",
		Tables:    map[string]TableSnapshot{"fresh_tbl": {Columns: []ColumnSnapshot{{Name: "id", SQLType: "BIGINT", BaseKind: "int", IsPK: true}}}},
	}
	pDrop := writeSnap(base2, "20261205-100000", e2)

	e3 := NewPhysicalSnapshot("postgres", "mysql")
	e3.GeneratedAt = "2026-12-12T10:00:00Z"
	e3.Executed = false
	e3.Schemas["demo"] = e2.Schemas["demo"]
	pPreview := writeSnap(base2, "20261212-100000", e3)

	assembledExec, gotPath, gotSkipped, err := AssemblePhysicalState(base2, true)
	if err != nil || gotPath != pDrop || gotSkipped != 1 {
		t.Fatalf("preferExecuted=true: got (%q, %d, %v), want (%q, 1, nil)", gotPath, gotSkipped, err, pDrop)
	}
	if _, stillHasOld := assembledExec.Schemas["demo"].Tables["old_tbl"]; stillHasOld {
		t.Fatalf("expected DropReset snapshot to clear old_tbl from assembled state")
	}
	_, gotPath, gotSkipped, err = AssemblePhysicalState(base2, false)
	if err != nil || gotPath != pPreview || gotSkipped != 0 {
		t.Fatalf("preferExecuted=false: got (%q, %d, %v), want (%q, 0, nil)", gotPath, gotSkipped, err, pPreview)
	}

	// Case 3: Sandwiched unexecuted dry-run between two executed snapshots must NOT leak columns
	base3 := t.TempDir()
	r1 := NewPhysicalSnapshot("postgres", "")
	r1.GeneratedAt = "2026-11-30T10:00:00Z"
	r1.Executed = true
	r1.Schemas["demo"] = SchemaSnapshot{
		ModelName: "demomodel",
		Tables: map[string]TableSnapshot{
			"item": {Columns: []ColumnSnapshot{{Name: "id", SQLType: "BIGINT", BaseKind: "int", IsPK: true}}},
		},
	}
	writeSnap(base3, "20261130-100000", r1)

	r2Preview := NewPhysicalSnapshot("postgres", "")
	r2Preview.GeneratedAt = "2026-12-01T10:00:00Z"
	r2Preview.Executed = false
	r2Preview.Schemas["demo"] = SchemaSnapshot{
		ModelName: "demomodel",
		Tables: map[string]TableSnapshot{
			"item": {Columns: []ColumnSnapshot{
				{Name: "id", SQLType: "BIGINT", BaseKind: "int", IsPK: true},
				{Name: "abandoned_preview_col", SQLType: "TEXT", BaseKind: "string", Nullable: true},
			}},
		},
	}
	writeSnap(base3, "20261201-100000", r2Preview)

	r3 := NewPhysicalSnapshot("postgres", "")
	r3.GeneratedAt = "2026-12-02T10:00:00Z"
	r3.Executed = true
	r3.Schemas["demo"] = SchemaSnapshot{
		ModelName: "demomodel",
		Tables: map[string]TableSnapshot{
			"item": {Columns: []ColumnSnapshot{
				{Name: "id", SQLType: "BIGINT", BaseKind: "int", IsPK: true},
				{Name: "real_col", SQLType: "TEXT", BaseKind: "string", Nullable: true},
			}},
		},
	}
	p3 := writeSnap(base3, "20261202-100000", r3)

	assembledSandwiched, gotPath, gotSkipped, err := AssemblePhysicalState(base3, true)
	if err != nil || gotPath != p3 || gotSkipped != 1 {
		t.Fatalf("sandwiched dry-run: got (%q, %d, %v), want (%q, 1, nil)", gotPath, gotSkipped, err, p3)
	}
	for _, c := range assembledSandwiched.Schemas["demo"].Tables["item"].Columns {
		if c.Name == "abandoned_preview_col" {
			t.Fatalf("sandwiched unexecuted dry-run column leaked into assembled state: %+v", c)
		}
	}
}

func TestDiffOLAPColumnSetRelaxesRemovedNotNull(t *testing.T) {
	for _, dialect := range []Dialect{NewPostgresDialect(), NewMySQLDialect()} {
		t.Run(dialect.Name(), func(t *testing.T) {
			prevCols := []ColumnSnapshot{
				{Name: "olap_sk", SQLType: "BIGINT", BaseKind: "int", IsPK: true, Nullable: false},
				{Name: "legacy_req", SQLType: "VARCHAR(32)", BaseKind: "string", Size: 32, Nullable: false},
			}
			currCols := []ColumnSnapshot{
				{Name: "olap_sk", SQLType: "BIGINT", BaseKind: "int", IsPK: true, Nullable: false},
			}
			stmts, warns, cerr := diffOLAPColumnSet(dialect, "hcpayer_o_.claim", prevCols, currCols, map[string]dmodelcore.Column{})
			if cerr != nil {
				t.Fatalf("unexpected error: %v", cerr)
			}
			joined := strings.Join(stmts, "\n")
			if strings.Contains(strings.ToUpper(joined), "DROP COLUMN") {
				t.Fatalf("OLAP delta must NEVER DROP COLUMN:\n%s", joined)
			}
			if !strings.Contains(joined, "RETAINED OLAP column hcpayer_o_.claim.legacy_req") || len(warns) == 0 {
				t.Fatalf("expected RETAINED warning for legacy_req:\n%s", joined)
			}
			if !strings.Contains(strings.ToUpper(joined), "NULL") {
				t.Fatalf("expected NOT NULL relaxation statement for removed OLAP column:\n%s", joined)
			}
		})
	}
}

func TestClassifyColumnChangeRejectsNullToNotNullEvenWithDefault(t *testing.T) {
	prev := ColumnSnapshot{Name: "status", SQLType: "VARCHAR(24)", BaseKind: "string", Size: 24, Nullable: true}
	curr := ColumnSnapshot{Name: "status", SQLType: "VARCHAR(24)", BaseKind: "string", Size: 24, Nullable: false, Default: "'ACTIVE'"}

	changed, safe, reason := ClassifyColumnChange(prev, curr)
	if !changed || safe {
		t.Fatalf("expected NULL -> NOT NULL tightening even with DEFAULT to be rejected, got changed=%v safe=%v reason=%q", changed, safe, reason)
	}
}

func TestMariaDBSize36AndUUIDWidening(t *testing.T) {
	mdb := NewMariaDBDialect()
	strCol := dmodelcore.Column{FieldName: "RefCode", ColumnName: "ref_code", Size: 36, GoType: reflect.TypeFor[string]()}
	if got := mdb.SQLType(strCol, false, false); got != "VARCHAR(36)" {
		t.Fatalf("expected VARCHAR(36) for non-UUID size:36 string on MariaDB, got %q", got)
	}
	uuidCol := dmodelcore.Column{FieldName: "Uuid", ColumnName: "uuid", Size: 36, GoType: reflect.TypeFor[string]()}
	if got := mdb.SQLType(uuidCol, false, false); got != "UUID" {
		t.Fatalf("expected UUID for explicit uuid column on MariaDB, got %q", got)
	}
	changed, safe, reason := ClassifyColumnChange(
		ColumnSnapshot{Name: "ref_code", SQLType: "UUID", BaseKind: "uuid", Nullable: true},
		ColumnSnapshot{Name: "ref_code", SQLType: "VARCHAR(64)", BaseKind: "string", Size: 64, Nullable: true},
	)
	if !changed || !safe {
		t.Fatalf("expected UUID -> VARCHAR(64) widening to be safe, got changed=%v safe=%v reason=%q", changed, safe, reason)
	}
}

func TestDeltaRejectsNewNotNullColumnsEvenWithDefault(t *testing.T) {
	for _, dialect := range []Dialect{NewPostgresDialect(), NewMySQLDialect()} {
		t.Run(dialect.Name(), func(t *testing.T) {
			engine := NewRepositoryEngine(dialect)

			// 1. OLTP rejects new NOT NULL column (without and with DEFAULT)
			oltpTbl := &dmodelcore.Table{
				SchemaName: "demo",
				TableName:  "item",
				Columns: []dmodelcore.Column{
					{FieldName: "Id", ColumnName: "id", IsPK: true, GoType: reflect.TypeFor[uint64]()},
					{FieldName: "ReqCol", ColumnName: "req_col", Size: 32, Nullable: false, GoType: reflect.TypeFor[string]()},
				},
			}
			prevTbl := TableSnapshot{
				Columns: []ColumnSnapshot{columnToSnapshot(dialect, oltpTbl.Columns[0], true, false)},
			}
			currTbl := TableSnapshot{
				Columns: []ColumnSnapshot{
					columnToSnapshot(dialect, oltpTbl.Columns[0], true, false),
					columnToSnapshot(dialect, oltpTbl.Columns[1], false, false),
				},
			}
			if _, _, cerr := engine.diffExistingTable(oltpTbl, prevTbl, currTbl); cerr == nil || cerr.Code() != ErrDeltaUnsafeChange {
				t.Fatalf("expected ErrDeltaUnsafeChange for OLTP new NOT NULL column without DEFAULT, got %v", cerr)
			}

			oltpTbl.Columns[1].Default = "'OPEN'"
			currTbl.Columns[1] = columnToSnapshot(dialect, oltpTbl.Columns[1], false, false)
			if _, _, cerr := engine.diffExistingTable(oltpTbl, prevTbl, currTbl); cerr == nil || cerr.Code() != ErrDeltaUnsafeChange {
				t.Fatalf("expected ErrDeltaUnsafeChange for OLTP new NOT NULL column even WITH DEFAULT, got %v", cerr)
			}

			// 2. OLAP rejects new NOT NULL column (without and with DEFAULT)
			prevOlapCols := []ColumnSnapshot{
				{Name: "olap_sk", SQLType: "BIGINT", BaseKind: "int", IsPK: true, Nullable: false},
			}
			olapReqCol := dmodelcore.Column{FieldName: "ReqCol", ColumnName: "req_col", Size: 32, Nullable: false, GoType: reflect.TypeFor[string]()}
			currOlapCols := []ColumnSnapshot{
				prevOlapCols[0],
				columnToSnapshot(dialect, olapReqCol, false, false),
			}
			if _, _, cerr := diffOLAPColumnSet(dialect, "demo_o_.item", prevOlapCols, currOlapCols, map[string]dmodelcore.Column{"req_col": olapReqCol}); cerr == nil || cerr.Code() != ErrDeltaUnsafeChange {
				t.Fatalf("expected ErrDeltaUnsafeChange for OLAP new NOT NULL column without DEFAULT, got %v", cerr)
			}

			olapReqCol.Default = "'OPEN'"
			currOlapCols[1] = columnToSnapshot(dialect, olapReqCol, false, false)
			if _, _, cerr := diffOLAPColumnSet(dialect, "demo_o_.item", prevOlapCols, currOlapCols, map[string]dmodelcore.Column{"req_col": olapReqCol}); cerr == nil || cerr.Code() != ErrDeltaUnsafeChange {
				t.Fatalf("expected ErrDeltaUnsafeChange for OLAP new NOT NULL column even WITH DEFAULT, got %v", cerr)
			}
		})
	}
}

func TestMergeRetainedSnapshotMarksRetainedConstraints(t *testing.T) {
	prev := NewPhysicalSnapshot("postgres", "mariadb")
	prev.Schemas["hcpayer"] = SchemaSnapshot{
		ModelName: "hcpayermodel",
		Tables: map[string]TableSnapshot{
			"claim": {
				Columns:     []ColumnSnapshot{{Name: "id", SQLType: "BIGINT", BaseKind: "int", IsPK: true}},
				Uniques:     []ConstraintSnapshot{{Name: "claim_num_idx", Columns: []string{"claim_num"}}},
				ForeignKeys: []FKSnapshot{{Name: "fk_claim_sub", Column: "subscriber_id", TargetTable: "hcpayer.subscriber", RefColumn: "id"}},
			},
		},
		OLAP: map[string]OLAPSnapshot{
			"claim": {
				SpoolTableName: "hcpayer_claim",
				SpoolColumns:   []ColumnSnapshot{{Name: "olap_sk", SQLType: "BIGINT", BaseKind: "int", IsPK: true}},
				TargetColumns:  []ColumnSnapshot{{Name: "olap_sk", SQLType: "BIGINT", BaseKind: "int", IsPK: true}},
			},
		},
	}

	curr := NewPhysicalSnapshot("postgres", "mariadb")
	curr.Schemas["hcpayer"] = SchemaSnapshot{
		ModelName: "hcpayermodel",
		Tables: map[string]TableSnapshot{
			"claim": {Columns: []ColumnSnapshot{{Name: "id", SQLType: "BIGINT", BaseKind: "int", IsPK: true}}},
		},
		OLAP: map[string]OLAPSnapshot{
			"claim": {
				SpoolTableName: "hcpayer_claim",
				SpoolColumns:   []ColumnSnapshot{{Name: "olap_sk", SQLType: "BIGINT", BaseKind: "int", IsPK: true}},
				TargetColumns:  []ColumnSnapshot{{Name: "olap_sk", SQLType: "BIGINT", BaseKind: "int", IsPK: true}},
			},
		},
	}

	merged := MergeRetainedSnapshot(prev, curr, true)
	tbl := merged.Schemas["hcpayer"].Tables["claim"]
	if len(tbl.Uniques) != 1 || !tbl.Uniques[0].Retained {
		t.Fatalf("expected removed unique constraint to be retained with Retained=true, got %+v", tbl.Uniques)
	}
	if len(tbl.ForeignKeys) != 1 || !tbl.ForeignKeys[0].Retained {
		t.Fatalf("expected removed FK constraint to be retained with Retained=true, got %+v", tbl.ForeignKeys)
	}
}
