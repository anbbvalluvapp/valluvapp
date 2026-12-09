package vapp_test

import (
	"testing"

	"valluvapp/dmodelcore"
	_ "valluvapp/dmodels/coremodel"
	"valluvapp/persistence"
	"valluvapp/shared"
)

func findGridColumn(cols []shared.GridColumn, field string) (shared.GridColumn, bool) {
	for _, c := range cols {
		if c.Field == field {
			return c, true
		}
	}
	return shared.GridColumn{}, false
}

func TestSearchColumns_BuildSearchWindowQueryWithColumns(t *testing.T) {
	dmodelcore.EnsureModelSchemasRegistered()
	schema := dmodelcore.GetSchema("coremodel")
	if schema == nil {
		t.Fatal("expected coremodel schema to be registered")
	}
	engine := persistence.NewRepositoryEngine(persistence.NewPostgresDialect())

	t.Run("explicit root projection preserves Go types and canonical i18n keys", func(t *testing.T) {
		spec := map[string]any{
			"root": map[string]any{
				"type":       "ServiceRequest",
				"projection": []any{"Id", "RequestNumber", "OpeningDate", "IsBlocking"},
			},
		}
		_, _, cols, err := engine.BuildSearchWindowQueryWithColumns(schema, "root", spec, "", 20, 0)
		if err != nil {
			t.Fatalf("BuildSearchWindowQueryWithColumns failed: %v", err)
		}

		cID, ok := findGridColumn(cols, "Id")
		if !ok || cID.I18nKey != "core.ServiceRequest.Id" || cID.GoType != "uint64" {
			t.Fatalf("unexpected Id column metadata: %+v (found=%v)", cID, ok)
		}
		cNum, ok := findGridColumn(cols, "RequestNumber")
		if !ok || cNum.I18nKey != "core.ServiceRequest.RequestNumber" || cNum.GoType != "string" {
			t.Fatalf("unexpected RequestNumber column metadata: %+v (found=%v)", cNum, ok)
		}
		cOpen, ok := findGridColumn(cols, "OpeningDate")
		if !ok || cOpen.I18nKey != "core.ServiceRequest.OpeningDate" || cOpen.GoType == "" || cOpen.GoType == "string" {
			t.Fatalf("unexpected OpeningDate column metadata: %+v (found=%v)", cOpen, ok)
		}
		cBlock, ok := findGridColumn(cols, "IsBlocking")
		if !ok || cBlock.I18nKey != "core.ServiceRequest.IsBlocking" || cBlock.GoType != "bool" {
			t.Fatalf("unexpected IsBlocking column metadata: %+v (found=%v)", cBlock, ok)
		}
	})

	t.Run("wildcard root projection expands columns", func(t *testing.T) {
		spec := map[string]any{
			"root": map[string]any{
				"type":       "ServiceRequest",
				"projection": []any{"*"},
			},
		}
		_, _, cols, err := engine.BuildSearchWindowQueryWithColumns(schema, "root", spec, "", 20, 0)
		if err != nil {
			t.Fatalf("BuildSearchWindowQueryWithColumns failed: %v", err)
		}
		cNum, ok := findGridColumn(cols, "request_number")
		if !ok || cNum.I18nKey != "core.ServiceRequest.RequestNumber" {
			t.Fatalf("expected expanded request_number column with canonical key core.ServiceRequest.RequestNumber, got %+v (found=%v)", cNum, ok)
		}
	})

	t.Run("named relation join and self-join preserve canonical parent-relation keys", func(t *testing.T) {
		spec := map[string]any{
			"root": map[string]any{
				"type":       "ServiceRequest",
				"projection": []any{"Id"},
				"joins": map[string]any{
					"AssignedUser": map[string]any{
						"type":       "User",
						"projection": []any{"FirstName"},
					},
					"Parent": map[string]any{
						"type":       "ServiceRequest",
						"projection": []any{"RequestNumber"},
					},
				},
			},
		}
		_, _, cols, err := engine.BuildSearchWindowQueryWithColumns(schema, "root", spec, "", 20, 0)
		if err != nil {
			t.Fatalf("BuildSearchWindowQueryWithColumns failed: %v", err)
		}

		cUser, ok := findGridColumn(cols, "User_FirstName")
		if !ok || cUser.I18nKey != "core.ServiceRequest.AssignedUser.FirstName" {
			t.Fatalf("unexpected joined AssignedUser column: %+v (found=%v)", cUser, ok)
		}
		cParent, ok := findGridColumn(cols, "ServiceRequest_RequestNumber")
		if !ok || cParent.I18nKey != "core.ServiceRequest.Parent.RequestNumber" {
			t.Fatalf("unexpected self-join Parent column: %+v (found=%v)", cParent, ok)
		}
	})

	t.Run("multi-role join onto same target entity disambiguates output columns without collision", func(t *testing.T) {
		spec := map[string]any{
			"root": map[string]any{
				"type":       "UserGroup",
				"projection": []any{"Id", "Code"},
				"joins": map[string]any{
					"Manager": map[string]any{
						"type":       "User",
						"projection": []any{"FirstName"},
					},
					"Users": map[string]any{
						"type":       "User",
						"projection": []any{"FirstName"},
					},
				},
			},
		}
		_, _, cols, err := engine.BuildSearchWindowQueryWithColumns(schema, "root", spec, "", 20, 0)
		if err != nil {
			t.Fatalf("BuildSearchWindowQueryWithColumns failed: %v", err)
		}

		cMgr, ok := findGridColumn(cols, "Manager_FirstName")
		if !ok || cMgr.I18nKey != "core.UserGroup.Manager.FirstName" {
			t.Fatalf("unexpected Manager join column: %+v (found=%v)", cMgr, ok)
		}
		cUsers, ok := findGridColumn(cols, "Users_FirstName")
		if !ok || cUsers.I18nKey != "core.UserGroup.Users.FirstName" {
			t.Fatalf("unexpected Users join column: %+v (found=%v)", cUsers, ok)
		}
	})
}
