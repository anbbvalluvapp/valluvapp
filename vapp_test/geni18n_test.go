package vapp_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"

	_ "valluvapp/dmodels/coremodel"
	"valluvapp/modules/agent"
	"valluvapp/runner"
)

func TestGenI18n_HumanizeLeaf(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"Id", "ID"},
		{"DateOfBirth", "Date Of Birth"},
		{"claim_count", "Claim Count"},
		{"NpiNumber", "NPI Number"},
		{"FirstName", "First Name"},
	}
	for _, tc := range cases {
		if got := runner.HumanizeI18nLeaf(tc.in); got != tc.want {
			t.Errorf("HumanizeI18nLeaf(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestGenI18n_ExtractSQLOutputAliasesIgnoresNestedCast(t *testing.T) {
	sqlStr := `
		WITH scoped AS (
			SELECT id AS internal_id, amt AS inner_amt
			FROM ClaimsFact
		)
		SELECT
			CAST(s.inner_amt AS DECIMAL(12,2)) AS total_amount,
			COUNT(*) AS claim_count,
			s.status
		FROM scoped s
		GROUP BY s.status
	`
	aliases := agent.ExtractSQLOutputAliases(sqlStr)
	want := []string{"total_amount", "claim_count", "status"}
	if !slices.Equal(aliases, want) {
		t.Fatalf("ExtractSQLOutputAliases = %v, want %v", aliases, want)
	}
	for _, bad := range []string{"DECIMAL", "internal_id", "inner_amt"} {
		if slices.Contains(aliases, bad) {
			t.Fatalf("ExtractSQLOutputAliases leaked nested/CTE token %q in %v", bad, aliases)
		}
	}
}

func TestGenI18n_SyncPreservePruneScaffoldAndStrict(t *testing.T) {
	tmpDir := t.TempDir()
	enDir := filepath.Join(tmpDir, "en")
	deDir := filepath.Join(tmpDir, "de")
	if err := os.MkdirAll(enDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(deDir, 0o755); err != nil {
		t.Fatal(err)
	}

	readJSONMap := func(p string) map[string]string {
		t.Helper()
		raw, err := os.ReadFile(p)
		if err != nil {
			t.Fatalf("read %s: %v", p, err)
		}
		var m map[string]string
		if err := json.Unmarshal(raw, &m); err != nil {
			t.Fatalf("unmarshal %s: %v", p, err)
		}
		return m
	}
	writeSeed := func(p string, m map[string]string) {
		t.Helper()
		raw, _ := json.MarshalIndent(m, "", "  ")
		if err := os.WriteFile(p, raw, 0o644); err != nil {
			t.Fatal(err)
		}
	}

	writeSeed(filepath.Join(enDir, "grid.json"), map[string]string{
		"common.FirstName":   "Custom Given Name",
		"obsolete.DeadField": "Should Be Pruned",
	})
	writeSeed(filepath.Join(deDir, "grid.json"), map[string]string{
		"common.FirstName":   "Vorname",
		"obsolete.DeadField": "Veraltet",
	})

	if err := runner.RunGenI18n(tmpDir, false); err != nil {
		t.Fatalf("RunGenI18n(strict=false) failed: %v", err)
	}

	enAfter := readJSONMap(filepath.Join(enDir, "grid.json"))
	if enAfter["common.FirstName"] != "Custom Given Name" {
		t.Fatalf("expected manual EN override preserved, got %q", enAfter["common.FirstName"])
	}
	if _, exists := enAfter["obsolete.DeadField"]; exists {
		t.Fatal("expected obsolete key pruned from en/grid.json")
	}
	if enAfter["core.User.UserId"] == "" {
		t.Fatal("expected coremodel OLTP key core.User.UserId generated")
	}

	deAfter := readJSONMap(filepath.Join(deDir, "grid.json"))
	if deAfter["common.FirstName"] != "Vorname" {
		t.Fatalf("expected DE translation preserved, got %q", deAfter["common.FirstName"])
	}
	if _, exists := deAfter["obsolete.DeadField"]; exists {
		t.Fatal("expected obsolete key pruned from de/grid.json")
	}
	val, scaffolded := deAfter["core.User.UserId"]
	if !scaffolded || val != "" {
		t.Fatalf("expected missing key scaffolded as empty string in de/grid.json, got exists=%v val=%q", scaffolded, val)
	}

	strictErr := runner.RunGenI18n(tmpDir, true)
	if strictErr == nil {
		t.Fatal("expected RunGenI18n(strict=true) to fail when target locale has empty translations")
	}
	ec, ok := strictErr.(runner.ExitCoder)
	if !ok || ec.ExitCode() == 0 {
		t.Fatalf("expected non-zero ExitCoder error, got %T (%v)", strictErr, strictErr)
	}

	for k := range enAfter {
		if deAfter[k] == "" {
			deAfter[k] = "DE_" + enAfter[k]
		}
	}
	writeSeed(filepath.Join(deDir, "grid.json"), deAfter)
	if err := runner.RunGenI18n(tmpDir, true); err != nil {
		t.Fatalf("expected RunGenI18n(strict=true) to succeed once translated, got: %v", err)
	}
}

func TestGenI18n_ExtraOLAPDirsAndNoPrune(t *testing.T) {
	tmpDir := t.TempDir()
	localesDir := filepath.Join(tmpDir, "locales")
	enDir := filepath.Join(localesDir, "en")
	frDir := filepath.Join(localesDir, "fr")
	customOLAPDir := filepath.Join(tmpDir, "tenant_olap")
	for _, d := range []string{enDir, frDir, customOLAPDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	catalogJSON := `{
  "module": "custom",
  "tools": [
    {
      "name": "tenant_custom_metric",
      "description": "Custom tenant metric",
      "kind": "sql",
      "sql": "SELECT region_name, COUNT(*) AS custom_total FROM core_o_.users WHERE tenant_mnemonic = :_tenant_mnemonic GROUP BY 1"
    }
  ]
}`
	if err := os.WriteFile(filepath.Join(customOLAPDir, "olap_catalog_custom.json"), []byte(catalogJSON), 0o644); err != nil {
		t.Fatal(err)
	}

	seedJSON := func(p string, m map[string]string) {
		raw, _ := json.MarshalIndent(m, "", "  ")
		if err := os.WriteFile(p, raw, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	seedJSON(filepath.Join(enDir, "grid.json"), map[string]string{
		"custom.UnprunedKey": "Custom Unpruned Label",
	})
	seedJSON(filepath.Join(frDir, "grid.json"), map[string]string{
		"custom.UnprunedKey": "Libelle Personnalise",
	})

	err := runner.RunGenI18nWithOptions(runner.GenI18nOptions{
		LocalesDir:    localesDir,
		Strict:        false,
		ExtraOLAPDirs: []string{customOLAPDir},
		NoPrune:       true,
	})
	if err != nil {
		t.Fatalf("RunGenI18nWithOptions failed: %v", err)
	}

	readMap := func(p string) map[string]string {
		raw, rerr := os.ReadFile(p)
		if rerr != nil {
			t.Fatalf("read %s: %v", p, rerr)
		}
		var out map[string]string
		if uerr := json.Unmarshal(raw, &out); uerr != nil {
			t.Fatalf("unmarshal %s: %v", p, uerr)
		}
		return out
	}

	enMap := readMap(filepath.Join(enDir, "grid.json"))
	if enMap["custom.UnprunedKey"] != "Custom Unpruned Label" {
		t.Fatalf("expected NoPrune to keep custom key in en/grid.json, got %q", enMap["custom.UnprunedKey"])
	}
	if enMap["olap.tenant_custom_metric.region_name"] != "Region Name" || enMap["olap.tenant_custom_metric.custom_total"] != "Custom Total" {
		t.Fatalf("expected custom OLAP tool keys in en/grid.json, got region=%q total=%q",
			enMap["olap.tenant_custom_metric.region_name"], enMap["olap.tenant_custom_metric.custom_total"])
	}

	frMap := readMap(filepath.Join(frDir, "grid.json"))
	if frMap["custom.UnprunedKey"] != "Libelle Personnalise" {
		t.Fatalf("expected NoPrune to keep custom key in fr/grid.json, got %q", frMap["custom.UnprunedKey"])
	}
	if _, ok := frMap["olap.tenant_custom_metric.custom_total"]; !ok {
		t.Fatal("expected custom OLAP tool key scaffolded into fr/grid.json")
	}
}
