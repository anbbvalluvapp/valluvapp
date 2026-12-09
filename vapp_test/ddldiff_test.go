package vapp_test

import (
	"context"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"valluvapp/dmodelcore"
	_ "valluvapp/dmodels/agentmodel"
	_ "valluvapp/dmodels/coremodel"
	"valluvapp/persistence"
)

func TestDDLDiff_PostgresAuditTriggerExplicitColumns(t *testing.T) {
	pg := persistence.NewPostgresDialect()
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

func TestDDLDiff_ClassifyColumnChange(t *testing.T) {
	cases := []struct {
		name    string
		prev    persistence.ColumnSnapshot
		curr    persistence.ColumnSnapshot
		changed bool
		safe    bool
	}{
		{
			name:    "identical",
			prev:    persistence.ColumnSnapshot{Name: "code", SQLType: "VARCHAR(32)", BaseKind: "string", Size: 32, Nullable: false},
			curr:    persistence.ColumnSnapshot{Name: "code", SQLType: "VARCHAR(32)", BaseKind: "string", Size: 32, Nullable: false},
			changed: false,
			safe:    true,
		},
		{
			name:    "varchar widening",
			prev:    persistence.ColumnSnapshot{Name: "code", SQLType: "VARCHAR(32)", BaseKind: "string", Size: 32, Nullable: false},
			curr:    persistence.ColumnSnapshot{Name: "code", SQLType: "VARCHAR(64)", BaseKind: "string", Size: 64, Nullable: false},
			changed: true,
			safe:    true,
		},
		{
			name:    "varchar to text",
			prev:    persistence.ColumnSnapshot{Name: "notes", SQLType: "VARCHAR(255)", BaseKind: "string", Size: 255, Nullable: true},
			curr:    persistence.ColumnSnapshot{Name: "notes", SQLType: "TEXT", BaseKind: "string", Nullable: true},
			changed: true,
			safe:    true,
		},
		{
			name:    "int widening",
			prev:    persistence.ColumnSnapshot{Name: "seq", SQLType: "SMALLINT", BaseKind: "int", Nullable: false},
			curr:    persistence.ColumnSnapshot{Name: "seq", SQLType: "BIGINT", BaseKind: "int", Nullable: false},
			changed: true,
			safe:    true,
		},
		{
			name:    "relax not null",
			prev:    persistence.ColumnSnapshot{Name: "email", SQLType: "VARCHAR(128)", BaseKind: "string", Size: 128, Nullable: false},
			curr:    persistence.ColumnSnapshot{Name: "email", SQLType: "VARCHAR(128)", BaseKind: "string", Size: 128, Nullable: true},
			changed: true,
			safe:    true,
		},
		{
			name:    "varchar narrowing rejected",
			prev:    persistence.ColumnSnapshot{Name: "code", SQLType: "VARCHAR(64)", BaseKind: "string", Size: 64, Nullable: false},
			curr:    persistence.ColumnSnapshot{Name: "code", SQLType: "VARCHAR(32)", BaseKind: "string", Size: 32, Nullable: false},
			changed: true,
			safe:    false,
		},
		{
			name:    "incompatible type rejected",
			prev:    persistence.ColumnSnapshot{Name: "ref", SQLType: "TEXT", BaseKind: "string", Nullable: true},
			curr:    persistence.ColumnSnapshot{Name: "ref", SQLType: "BIGINT", BaseKind: "int", Nullable: true},
			changed: true,
			safe:    false,
		},
		{
			name:    "tighten null without default rejected",
			prev:    persistence.ColumnSnapshot{Name: "email", SQLType: "VARCHAR(128)", BaseKind: "string", Size: 128, Nullable: true},
			curr:    persistence.ColumnSnapshot{Name: "email", SQLType: "VARCHAR(128)", BaseKind: "string", Size: 128, Nullable: false},
			changed: true,
			safe:    false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			changed, safe, reason := persistence.ClassifyColumnChange(tc.prev, tc.curr)
			if changed != tc.changed || safe != tc.safe {
				t.Fatalf("got (changed=%v, safe=%v, reason=%q), want (changed=%v, safe=%v)", changed, safe, reason, tc.changed, tc.safe)
			}
		})
	}
}

func TestDDLDiff_DiffExistingTableNonDestructive(t *testing.T) {
	for _, dialect := range []persistence.Dialect{persistence.NewPostgresDialect(), persistence.NewMySQLDialect()} {
		t.Run(dialect.Name(), func(t *testing.T) {
			engine := persistence.NewRepositoryEngine(dialect)
			tbl := &dmodelcore.Table{
				SchemaName: "demo",
				TableName:  "item",
				Columns: []dmodelcore.Column{
					{FieldName: "Id", ColumnName: "id", IsPK: true, GoType: reflect.TypeFor[uint64]()},
					{FieldName: "Code", ColumnName: "code", Size: 64, Nullable: false, GoType: reflect.TypeFor[string]()},
					{FieldName: "ExtraTag", ColumnName: "extra_tag", Size: 32, Nullable: true, GoType: reflect.TypeFor[string]()},
				},
			}
			prevTbl := persistence.TableSnapshot{
				Columns: []persistence.ColumnSnapshot{
					persistence.ColumnToSnapshot(dialect, tbl.Columns[0], true, false),
					{Name: "code", SQLType: "VARCHAR(32)", BaseKind: "string", Size: 32, Nullable: false},
					{Name: "legacy_req", SQLType: "VARCHAR(40)", BaseKind: "string", Size: 40, Nullable: false},
				},
			}
			currTbl := persistence.TableSnapshot{
				Columns: []persistence.ColumnSnapshot{
					persistence.ColumnToSnapshot(dialect, tbl.Columns[0], true, false),
					persistence.ColumnToSnapshot(dialect, tbl.Columns[1], false, false),
					persistence.ColumnToSnapshot(dialect, tbl.Columns[2], false, false),
				},
			}

			stmts, warns, cerr := engine.DiffExistingTable(tbl, prevTbl, currTbl)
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

func TestDDLDiff_PhysicalSnapshotAtomicSaveAndRetainedMerge(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, persistence.PhysicalSnapshotFileName)

	prev := persistence.NewPhysicalSnapshot("postgres", "postgres")
	prev.Schemas["hcpayer"] = persistence.SchemaSnapshot{
		ModelName: "hcpayermodel",
		Tables: map[string]persistence.TableSnapshot{
			"claim": {
				Columns: []persistence.ColumnSnapshot{
					{Name: "id", SQLType: "BIGINT GENERATED ALWAYS AS IDENTITY", BaseKind: "int", IsPK: true},
					{Name: "legacy_col", SQLType: "VARCHAR(32)", BaseKind: "string", Size: 32, Nullable: false},
				},
			},
			"obsolete_tbl": {
				Columns: []persistence.ColumnSnapshot{{Name: "id", SQLType: "BIGINT", BaseKind: "int", IsPK: true}},
			},
		},
		OLAP: map[string]persistence.OLAPSnapshot{
			"claim": {SpoolTableName: "hcpayer_claim", TriggerSHA256: "abc123"},
		},
	}

	curr := persistence.NewPhysicalSnapshot("postgres", "")
	curr.Schemas["hcpayer"] = persistence.SchemaSnapshot{
		ModelName: "hcpayermodel",
		Tables: map[string]persistence.TableSnapshot{
			"claim": {
				Columns: []persistence.ColumnSnapshot{
					{Name: "id", SQLType: "BIGINT GENERATED ALWAYS AS IDENTITY", BaseKind: "int", IsPK: true},
				},
			},
		},
	}

	merged := persistence.MergeRetainedSnapshot(prev, curr, false)
	if err := persistence.SavePhysicalSnapshotAtomic(path, merged); err != nil {
		t.Fatalf("SavePhysicalSnapshotAtomic failed: %v", err)
	}
	loaded, exists, err := persistence.LoadPhysicalSnapshot(path)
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

func TestDDLDiff_MultiDeltaChainAndRetainedReAdd(t *testing.T) {
	pg := persistence.NewPostgresDialect()
	engine := persistence.NewRepositoryEngine(pg)

	// State N: virgin bootstrap table
	snapN := persistence.NewPhysicalSnapshot("postgres", "mysql")
	snapN.Executed = true
	tblN := persistence.TableSnapshot{
		Columns: []persistence.ColumnSnapshot{
			{Name: "id", SQLType: "BIGINT GENERATED ALWAYS AS IDENTITY", BaseKind: "int", IsPK: true},
			{Name: "code", SQLType: "VARCHAR(32)", BaseKind: "string", Size: 32, Nullable: false},
			{Name: "legacy_req", SQLType: "VARCHAR(40)", BaseKind: "string", Size: 40, Nullable: false},
		},
		Uniques: []persistence.ConstraintSnapshot{
			{Name: "item_code_idx", Columns: []string{"code"}},
		},
		ForeignKeys: []persistence.FKSnapshot{
			{Name: "fk_item_org_id", Column: "org_id", TargetTable: "core.org", RefColumn: "id"},
		},
	}
	snapN.Schemas["demo"] = persistence.SchemaSnapshot{
		ModelName: "demomodel",
		Tables:    map[string]persistence.TableSnapshot{"item": tblN},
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
	currTblM := persistence.TableSnapshot{
		Columns: []persistence.ColumnSnapshot{
			persistence.ColumnToSnapshot(pg, goTblM.Columns[0], true, false),
			persistence.ColumnToSnapshot(pg, goTblM.Columns[1], false, false),
			persistence.ColumnToSnapshot(pg, goTblM.Columns[2], false, false),
		},
	}
	stmtsM, _, cerr := engine.DiffExistingTable(goTblM, tblN, currTblM)
	if cerr != nil {
		t.Fatalf("delta N->N+M failed: %v", cerr)
	}
	joinedM := strings.Join(stmtsM, "\n")
	if !strings.Contains(joinedM, "extra_tag") || !strings.Contains(joinedM, "VARCHAR(64)") {
		t.Fatalf("expected extra_tag addition and code widening in N->N+M:\n%s", joinedM)
	}

	currSnapM := persistence.NewPhysicalSnapshot("postgres", "mysql")
	currSnapM.Schemas["demo"] = persistence.SchemaSnapshot{
		ModelName: "demomodel",
		Tables:    map[string]persistence.TableSnapshot{"item": currTblM},
	}
	mergedM := persistence.MergeRetainedSnapshot(snapN, currSnapM, true)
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
	currTblM2 := persistence.TableSnapshot{
		Columns: []persistence.ColumnSnapshot{
			persistence.ColumnToSnapshot(pg, goTblM2.Columns[0], true, false),
			persistence.ColumnToSnapshot(pg, goTblM2.Columns[1], false, false),
			persistence.ColumnToSnapshot(pg, goTblM2.Columns[2], false, false),
			persistence.ColumnToSnapshot(pg, goTblM2.Columns[3], false, false),
			persistence.ColumnToSnapshot(pg, goTblM2.Columns[4], false, false),
		},
		Uniques:     tblN.Uniques,
		ForeignKeys: tblN.ForeignKeys,
	}
	stmtsM2, _, cerr := engine.DiffExistingTable(goTblM2, tblMAfter, currTblM2)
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
	currSnapM2 := persistence.NewPhysicalSnapshot("postgres", "mysql")
	currSnapM2.Schemas["demo"] = persistence.SchemaSnapshot{
		ModelName: "demomodel",
		Tables:    map[string]persistence.TableSnapshot{"item": currTblM2},
	}
	mergedM2 := persistence.MergeRetainedSnapshot(mergedM, currSnapM2, true)
	stmtsNoop, _, cerr := engine.DiffExistingTable(goTblM2, mergedM2.Schemas["demo"].Tables["item"], currTblM2)
	if cerr != nil {
		t.Fatalf("no-op diff failed: %v", cerr)
	}
	if len(stmtsNoop) != 0 {
		t.Fatalf("expected 0 statements on no-op re-diff, got:\n%s", strings.Join(stmtsNoop, "\n"))
	}
}

func TestDDLDiff_AssemblePhysicalState(t *testing.T) {
	base := t.TempDir()

	// Empty directory -> no prior state
	snap, path, skipped, err := persistence.AssemblePhysicalState(base, true)
	if err != nil || snap != nil || path != "" || skipped != 0 {
		t.Fatalf("expected empty result, got snap=%v path=%q skipped=%d err=%v", snap, path, skipped, err)
	}

	writeSnap := func(root, dirName string, s *persistence.PhysicalSnapshot) string {
		p := filepath.Join(root, dirName, persistence.PhysicalSnapshotFileName)
		if err := persistence.SavePhysicalSnapshotAtomic(p, s); err != nil {
			t.Fatalf("save %s failed: %v", p, err)
		}
		return p
	}

	// Case 1: Folding multiple past runs chronologically (OLTP+OLAP -> OLTP-only delta)
	s1 := persistence.NewPhysicalSnapshot("postgres", "mysql")
	s1.GeneratedAt = "2026-11-30T10:00:00Z"
	s1.Schemas["hcpayer"] = persistence.SchemaSnapshot{
		ModelName: "hcpayermodel",
		Tables: map[string]persistence.TableSnapshot{
			"claim": {Columns: []persistence.ColumnSnapshot{{Name: "id", SQLType: "BIGINT", BaseKind: "int", IsPK: true}}},
		},
		OLAP: map[string]persistence.OLAPSnapshot{
			"claim": {SpoolTableName: "hcpayer_claim", TriggerSHA256: "olap_hash_1"},
		},
	}
	writeSnap(base, "20261130-100000", s1)

	s2 := persistence.NewPhysicalSnapshot("postgres", "")
	s2.GeneratedAt = "2026-12-05T10:00:00Z"
	s2.Schemas["hcpayer"] = persistence.SchemaSnapshot{
		ModelName: "hcpayermodel",
		Tables: map[string]persistence.TableSnapshot{
			"claim": {Columns: []persistence.ColumnSnapshot{
				{Name: "id", SQLType: "BIGINT", BaseKind: "int", IsPK: true},
				{Name: "notes", SQLType: "TEXT", BaseKind: "string", Nullable: true},
			}},
		},
	}
	p2 := writeSnap(base, "20261205-100000", s2)

	assembled, gotPath, gotSkipped, err := persistence.AssemblePhysicalState(base, false)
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
	e1 := persistence.NewPhysicalSnapshot("postgres", "mysql")
	e1.GeneratedAt = "2026-11-30T10:00:00Z"
	e1.Executed = true
	e1.Schemas["demo"] = persistence.SchemaSnapshot{
		ModelName: "demomodel",
		Tables:    map[string]persistence.TableSnapshot{"old_tbl": {Columns: []persistence.ColumnSnapshot{{Name: "id", SQLType: "BIGINT", BaseKind: "int", IsPK: true}}}},
	}
	writeSnap(base2, "20261130-100000", e1)

	e2 := persistence.NewPhysicalSnapshot("postgres", "mysql")
	e2.GeneratedAt = "2026-12-05T10:00:00Z"
	e2.Executed = true
	e2.DropReset = true
	e2.Schemas["demo"] = persistence.SchemaSnapshot{
		ModelName: "demomodel",
		Tables:    map[string]persistence.TableSnapshot{"fresh_tbl": {Columns: []persistence.ColumnSnapshot{{Name: "id", SQLType: "BIGINT", BaseKind: "int", IsPK: true}}}},
	}
	pDrop := writeSnap(base2, "20261205-100000", e2)

	e3 := persistence.NewPhysicalSnapshot("postgres", "mysql")
	e3.GeneratedAt = "2026-12-12T10:00:00Z"
	e3.Executed = false
	e3.Schemas["demo"] = e2.Schemas["demo"]
	pPreview := writeSnap(base2, "20261212-100000", e3)

	assembledExec, gotPath, gotSkipped, err := persistence.AssemblePhysicalState(base2, true)
	if err != nil || gotPath != pDrop || gotSkipped != 1 {
		t.Fatalf("preferExecuted=true: got (%q, %d, %v), want (%q, 1, nil)", gotPath, gotSkipped, err, pDrop)
	}
	if _, stillHasOld := assembledExec.Schemas["demo"].Tables["old_tbl"]; stillHasOld {
		t.Fatalf("expected DropReset snapshot to clear old_tbl from assembled state")
	}
	_, gotPath, gotSkipped, err = persistence.AssemblePhysicalState(base2, false)
	if err != nil || gotPath != pPreview || gotSkipped != 0 {
		t.Fatalf("preferExecuted=false: got (%q, %d, %v), want (%q, 0, nil)", gotPath, gotSkipped, err, pPreview)
	}

	// Case 3: Sandwiched unexecuted dry-run between two executed snapshots must NOT leak columns
	base3 := t.TempDir()
	r1 := persistence.NewPhysicalSnapshot("postgres", "")
	r1.GeneratedAt = "2026-11-30T10:00:00Z"
	r1.Executed = true
	r1.Schemas["demo"] = persistence.SchemaSnapshot{
		ModelName: "demomodel",
		Tables: map[string]persistence.TableSnapshot{
			"item": {Columns: []persistence.ColumnSnapshot{{Name: "id", SQLType: "BIGINT", BaseKind: "int", IsPK: true}}},
		},
	}
	writeSnap(base3, "20261130-100000", r1)

	r2Preview := persistence.NewPhysicalSnapshot("postgres", "")
	r2Preview.GeneratedAt = "2026-12-01T10:00:00Z"
	r2Preview.Executed = false
	r2Preview.Schemas["demo"] = persistence.SchemaSnapshot{
		ModelName: "demomodel",
		Tables: map[string]persistence.TableSnapshot{
			"item": {Columns: []persistence.ColumnSnapshot{
				{Name: "id", SQLType: "BIGINT", BaseKind: "int", IsPK: true},
				{Name: "abandoned_preview_col", SQLType: "TEXT", BaseKind: "string", Nullable: true},
			}},
		},
	}
	writeSnap(base3, "20261201-100000", r2Preview)

	r3 := persistence.NewPhysicalSnapshot("postgres", "")
	r3.GeneratedAt = "2026-12-02T10:00:00Z"
	r3.Executed = true
	r3.Schemas["demo"] = persistence.SchemaSnapshot{
		ModelName: "demomodel",
		Tables: map[string]persistence.TableSnapshot{
			"item": {Columns: []persistence.ColumnSnapshot{
				{Name: "id", SQLType: "BIGINT", BaseKind: "int", IsPK: true},
				{Name: "real_col", SQLType: "TEXT", BaseKind: "string", Nullable: true},
			}},
		},
	}
	p3 := writeSnap(base3, "20261202-100000", r3)

	assembledSandwiched, gotPath, gotSkipped, err := persistence.AssemblePhysicalState(base3, true)
	if err != nil || gotPath != p3 || gotSkipped != 1 {
		t.Fatalf("sandwiched dry-run: got (%q, %d, %v), want (%q, 1, nil)", gotPath, gotSkipped, err, p3)
	}
	for _, c := range assembledSandwiched.Schemas["demo"].Tables["item"].Columns {
		if c.Name == "abandoned_preview_col" {
			t.Fatalf("sandwiched unexecuted dry-run column leaked into assembled state: %+v", c)
		}
	}
}

func TestDDLDiff_DiffOLAPColumnSetRelaxesRemovedNotNull(t *testing.T) {
	for _, dialect := range []persistence.Dialect{persistence.NewPostgresDialect(), persistence.NewMySQLDialect()} {
		t.Run(dialect.Name(), func(t *testing.T) {
			prevCols := []persistence.ColumnSnapshot{
				{Name: "olap_sk", SQLType: "BIGINT", BaseKind: "int", IsPK: true, Nullable: false},
				{Name: "legacy_req", SQLType: "VARCHAR(32)", BaseKind: "string", Size: 32, Nullable: false},
			}
			currCols := []persistence.ColumnSnapshot{
				{Name: "olap_sk", SQLType: "BIGINT", BaseKind: "int", IsPK: true, Nullable: false},
			}
			stmts, warns, cerr := persistence.DiffOLAPColumnSet(dialect, "hcpayer_o_.claim", prevCols, currCols, map[string]dmodelcore.Column{})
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

func TestDDLDiff_ClassifyColumnChangeRejectsNullToNotNullEvenWithDefault(t *testing.T) {
	prev := persistence.ColumnSnapshot{Name: "status", SQLType: "VARCHAR(24)", BaseKind: "string", Size: 24, Nullable: true}
	curr := persistence.ColumnSnapshot{Name: "status", SQLType: "VARCHAR(24)", BaseKind: "string", Size: 24, Nullable: false, Default: "'ACTIVE'"}

	changed, safe, reason := persistence.ClassifyColumnChange(prev, curr)
	if !changed || safe {
		t.Fatalf("expected NULL -> NOT NULL tightening even with DEFAULT to be rejected, got changed=%v safe=%v reason=%q", changed, safe, reason)
	}
}

func TestDDLDiff_MariaDBSize36AndUUIDWidening(t *testing.T) {
	mdb := persistence.NewMariaDBDialect()
	strCol := dmodelcore.Column{FieldName: "RefCode", ColumnName: "ref_code", Size: 36, GoType: reflect.TypeFor[string]()}
	if got := mdb.SQLType(strCol, false, false); got != "VARCHAR(36)" {
		t.Fatalf("expected VARCHAR(36) for non-UUID size:36 string on MariaDB, got %q", got)
	}
	uuidCol := dmodelcore.Column{FieldName: "Uuid", ColumnName: "uuid", Size: 36, GoType: reflect.TypeFor[string]()}
	if got := mdb.SQLType(uuidCol, false, false); got != "UUID" {
		t.Fatalf("expected UUID for explicit uuid column on MariaDB, got %q", got)
	}
	changed, safe, reason := persistence.ClassifyColumnChange(
		persistence.ColumnSnapshot{Name: "ref_code", SQLType: "UUID", BaseKind: "uuid", Nullable: true},
		persistence.ColumnSnapshot{Name: "ref_code", SQLType: "VARCHAR(64)", BaseKind: "string", Size: 64, Nullable: true},
	)
	if !changed || !safe {
		t.Fatalf("expected UUID -> VARCHAR(64) widening to be safe, got changed=%v safe=%v reason=%q", changed, safe, reason)
	}
}

func TestDDLDiff_DeltaRejectsNewNotNullColumnsEvenWithDefault(t *testing.T) {
	for _, dialect := range []persistence.Dialect{persistence.NewPostgresDialect(), persistence.NewMySQLDialect()} {
		t.Run(dialect.Name(), func(t *testing.T) {
			engine := persistence.NewRepositoryEngine(dialect)

			// 1. OLTP rejects new NOT NULL column (without and with DEFAULT)
			oltpTbl := &dmodelcore.Table{
				SchemaName: "demo",
				TableName:  "item",
				Columns: []dmodelcore.Column{
					{FieldName: "Id", ColumnName: "id", IsPK: true, GoType: reflect.TypeFor[uint64]()},
					{FieldName: "ReqCol", ColumnName: "req_col", Size: 32, Nullable: false, GoType: reflect.TypeFor[string]()},
				},
			}
			prevTbl := persistence.TableSnapshot{
				Columns: []persistence.ColumnSnapshot{persistence.ColumnToSnapshot(dialect, oltpTbl.Columns[0], true, false)},
			}
			currTbl := persistence.TableSnapshot{
				Columns: []persistence.ColumnSnapshot{
					persistence.ColumnToSnapshot(dialect, oltpTbl.Columns[0], true, false),
					persistence.ColumnToSnapshot(dialect, oltpTbl.Columns[1], false, false),
				},
			}
			if _, _, cerr := engine.DiffExistingTable(oltpTbl, prevTbl, currTbl); cerr == nil || cerr.Code() != persistence.ErrDeltaUnsafeChange {
				t.Fatalf("expected ErrDeltaUnsafeChange for OLTP new NOT NULL column without DEFAULT, got %v", cerr)
			}

			oltpTbl.Columns[1].Default = "'OPEN'"
			currTbl.Columns[1] = persistence.ColumnToSnapshot(dialect, oltpTbl.Columns[1], false, false)
			if _, _, cerr := engine.DiffExistingTable(oltpTbl, prevTbl, currTbl); cerr == nil || cerr.Code() != persistence.ErrDeltaUnsafeChange {
				t.Fatalf("expected ErrDeltaUnsafeChange for OLTP new NOT NULL column even WITH DEFAULT, got %v", cerr)
			}

			// 2. OLAP rejects new NOT NULL column (without and with DEFAULT)
			prevOlapCols := []persistence.ColumnSnapshot{
				{Name: "olap_sk", SQLType: "BIGINT", BaseKind: "int", IsPK: true, Nullable: false},
			}
			olapReqCol := dmodelcore.Column{FieldName: "ReqCol", ColumnName: "req_col", Size: 32, Nullable: false, GoType: reflect.TypeFor[string]()}
			currOlapCols := []persistence.ColumnSnapshot{
				prevOlapCols[0],
				persistence.ColumnToSnapshot(dialect, olapReqCol, false, false),
			}
			if _, _, cerr := persistence.DiffOLAPColumnSet(dialect, "demo_o_.item", prevOlapCols, currOlapCols, map[string]dmodelcore.Column{"req_col": olapReqCol}); cerr == nil || cerr.Code() != persistence.ErrDeltaUnsafeChange {
				t.Fatalf("expected ErrDeltaUnsafeChange for OLAP new NOT NULL column without DEFAULT, got %v", cerr)
			}

			olapReqCol.Default = "'OPEN'"
			currOlapCols[1] = persistence.ColumnToSnapshot(dialect, olapReqCol, false, false)
			if _, _, cerr := persistence.DiffOLAPColumnSet(dialect, "demo_o_.item", prevOlapCols, currOlapCols, map[string]dmodelcore.Column{"req_col": olapReqCol}); cerr == nil || cerr.Code() != persistence.ErrDeltaUnsafeChange {
				t.Fatalf("expected ErrDeltaUnsafeChange for OLAP new NOT NULL column even WITH DEFAULT, got %v", cerr)
			}
		})
	}
}

func TestDDLDiff_MergeRetainedSnapshotMarksRetainedConstraints(t *testing.T) {
	prev := persistence.NewPhysicalSnapshot("postgres", "mariadb")
	prev.Schemas["hcpayer"] = persistence.SchemaSnapshot{
		ModelName: "hcpayermodel",
		Tables: map[string]persistence.TableSnapshot{
			"claim": {
				Columns:     []persistence.ColumnSnapshot{{Name: "id", SQLType: "BIGINT", BaseKind: "int", IsPK: true}},
				Uniques:     []persistence.ConstraintSnapshot{{Name: "claim_num_idx", Columns: []string{"claim_num"}}},
				ForeignKeys: []persistence.FKSnapshot{{Name: "fk_claim_sub", Column: "subscriber_id", TargetTable: "hcpayer.subscriber", RefColumn: "id"}},
			},
		},
		OLAP: map[string]persistence.OLAPSnapshot{
			"claim": {
				SpoolTableName: "hcpayer_claim",
				SpoolColumns:   []persistence.ColumnSnapshot{{Name: "olap_sk", SQLType: "BIGINT", BaseKind: "int", IsPK: true}},
				TargetColumns:  []persistence.ColumnSnapshot{{Name: "olap_sk", SQLType: "BIGINT", BaseKind: "int", IsPK: true}},
			},
		},
	}

	curr := persistence.NewPhysicalSnapshot("postgres", "mariadb")
	curr.Schemas["hcpayer"] = persistence.SchemaSnapshot{
		ModelName: "hcpayermodel",
		Tables: map[string]persistence.TableSnapshot{
			"claim": {Columns: []persistence.ColumnSnapshot{{Name: "id", SQLType: "BIGINT", BaseKind: "int", IsPK: true}}},
		},
		OLAP: map[string]persistence.OLAPSnapshot{
			"claim": {
				SpoolTableName: "hcpayer_claim",
				SpoolColumns:   []persistence.ColumnSnapshot{{Name: "olap_sk", SQLType: "BIGINT", BaseKind: "int", IsPK: true}},
				TargetColumns:  []persistence.ColumnSnapshot{{Name: "olap_sk", SQLType: "BIGINT", BaseKind: "int", IsPK: true}},
			},
		},
	}

	merged := persistence.MergeRetainedSnapshot(prev, curr, true)
	tbl := merged.Schemas["hcpayer"].Tables["claim"]
	if len(tbl.Uniques) != 1 || !tbl.Uniques[0].Retained {
		t.Fatalf("expected removed unique constraint to be retained with Retained=true, got %+v", tbl.Uniques)
	}
	if len(tbl.ForeignKeys) != 1 || !tbl.ForeignKeys[0].Retained {
		t.Fatalf("expected removed FK constraint to be retained with Retained=true, got %+v", tbl.ForeignKeys)
	}
}

func TestDDLDiff_GenerateDeltaDeduplicatesMultiAliasTables(t *testing.T) {
	coreSchema, foundCore, cerr := dmodelcore.GetDataModel("coremodel")
	if cerr != nil || !foundCore || coreSchema == nil {
		t.Fatalf("expected coremodel schema to be registered, found=%v err=%v", foundCore, cerr)
	}
	agentSchema, foundAgent, cerr := dmodelcore.GetDataModel("agentmodel")
	if cerr != nil || !foundAgent || agentSchema == nil {
		t.Fatalf("expected agentmodel schema to be registered, found=%v err=%v", foundAgent, cerr)
	}

	// Ensure agentSchema.GetTables() returns duplicate *Table pointers across aliases so the regression is exercised.
	pgSnap := persistence.BuildSchemaSnapshot(persistence.NewPostgresDialect(), agentSchema)
	if len(agentSchema.GetTables()) <= len(pgSnap.Tables) {
		t.Fatalf("expected agentSchema.GetTables() (%d) to exceed unique table count (%d)", len(agentSchema.GetTables()), len(pgSnap.Tables))
	}

	filterCols := func(cols []persistence.ColumnSnapshot, drop ...string) []persistence.ColumnSnapshot {
		dropSet := make(map[string]bool, len(drop))
		for _, d := range drop {
			dropSet[strings.ToLower(d)] = true
		}
		out := make([]persistence.ColumnSnapshot, 0, len(cols))
		for _, c := range cols {
			if !dropSet[strings.ToLower(c.Name)] {
				out = append(out, c)
			}
		}
		return out
	}

	dialects := []persistence.Dialect{
		persistence.NewPostgresDialect(),
		persistence.NewMariaDBDialect(),
		persistence.NewMySQLDialect(),
	}
	byDialect := make(map[string][]string, len(dialects))

	for _, dialect := range dialects {
		dName := dialect.Name()
		t.Run(dName, func(t *testing.T) {
			prev := persistence.NewPhysicalSnapshot(dName, dName)
			prev.Schemas["core"] = persistence.BuildSchemaSnapshot(dialect, coreSchema)
			agentPrev := persistence.BuildSchemaSnapshot(dialect, agentSchema)

			convSnap := agentPrev.Tables["conversation"]
			convSnap.Columns = filterCols(convSnap.Columns, "user_type")
			agentPrev.Tables["conversation"] = convSnap

			tedSnap := agentPrev.Tables["tool_execution_detail"]
			tedSnap.Columns = filterCols(tedSnap.Columns, "module_name", "tool_name", "success", "duration_ms")
			agentPrev.Tables["tool_execution_detail"] = tedSnap

			prev.Schemas["agent"] = agentPrev

			engine := persistence.NewRepositoryEngine(dialect)
			res, _, derr := engine.GenerateDeltaDDL(context.Background(), agentSchema, prev)
			if derr != nil {
				t.Fatalf("GenerateDeltaDDL(%s) failed: %v", dName, derr)
			}
			if res == nil {
				t.Fatalf("GenerateDeltaDDL(%s) returned nil result", dName)
			}

			stmts := res.TableStatements["agent"]
			if len(stmts) == 0 {
				t.Fatalf("expected non-empty delta statements for agent on %s", dName)
			}

			seen := make(map[string]int, len(stmts))
			for _, s := range stmts {
				norm := strings.TrimSpace(s)
				if norm == "" {
					continue
				}
				upper := strings.ToUpper(norm)
				if strings.Contains(upper, "DROP TABLE") || strings.Contains(upper, "DROP COLUMN") {
					t.Fatalf("delta DDL on %s must never DROP TABLE or DROP COLUMN:\n%s", dName, s)
				}
				seen[norm]++
				if seen[norm] > 1 {
					t.Fatalf("duplicate delta statement emitted on %s (count=%d):\n%s", dName, seen[norm], s)
				}
			}

			addedCols := []string{"user_type", "module_name", "tool_name", "success", "duration_ms"}
			for _, col := range addedCols {
				addCount := 0
				for _, s := range stmts {
					upper := strings.ToUpper(s)
					if strings.Contains(upper, "ADD COLUMN") && strings.Contains(strings.ToLower(s), col) {
						addCount++
						if dName == "postgres" && !strings.Contains(upper, "ADD COLUMN IF NOT EXISTS") {
							t.Fatalf("expected Postgres ADD COLUMN IF NOT EXISTS for %s, got:\n%s", col, s)
						}
					}
				}
				if addCount != 2 {
					t.Fatalf("expected exactly 2 ADD COLUMN statements (live + _a_ audit) for %s on %s, got %d", col, dName, addCount)
				}
			}

			expectedTrgTokens := map[string]int{
				"conversation_bu_atrg":          2, // DROP TRIGGER IF EXISTS + CREATE TRIGGER
				"conversation_bd_atrg":          2,
				"tool_execution_detail_bu_atrg": 2,
				"tool_execution_detail_bd_atrg": 2,
			}
			if dName == "postgres" {
				expectedTrgTokens = map[string]int{
					"agent_conversation_atrg":          1, // CREATE OR REPLACE TRIGGER
					"agent_tool_execution_detail_atrg": 1,
				}
			}
			for trg, expectedTrgCount := range expectedTrgTokens {
				trgCount := 0
				for _, s := range stmts {
					if strings.Contains(s, trg) {
						trgCount++
					}
				}
				if trgCount != expectedTrgCount {
					t.Fatalf("expected %d trigger statements for %s on %s, got %d", expectedTrgCount, trg, dName, trgCount)
				}
			}

			byDialect[dName] = stmts
		})
	}

	if !slices.Equal(byDialect["mariadb"], byDialect["mysql"]) {
		t.Fatalf("expected identical delta statements between mariadb and mysql;\nmariadb=%v\nmysql=%v", byDialect["mariadb"], byDialect["mysql"])
	}
}
