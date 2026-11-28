package modules

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"time"
	"valluvapp/common"
	"valluvapp/core"
	"valluvapp/dmodelcore"
	"valluvapp/dmodels/coremodel"
	"valluvapp/persistence"
)

func asModuleName(name string) string {
	return core.PrefixString(NAMESPACE, name)
}

var streamFuncKey = core.TypedContextKey[StreamFunc]{Name: "streamFunc"}

func loadTenant(ctx context.Context, tenantMnemonic string, asOf time.Time) (tenant coremodel.Tenant, cerr core.Err) {
	schema := dmodelcore.GetSchema(coremodel.MODULE_NAME)
	dbCtx, cerr := persistence.GetDatabase(ctx)
	if cerr != nil {
		return tenant, cerr
	}
	now := time.Now()
	if !asOf.IsZero() {
		now = asOf
	}
	// Build dialect-agnostic specification map matching normalizePredicate's expected structure ("and"/"or" slices) and PascalCase field names
	spec := map[string]any{
		"root": map[string]any{
			"type": core.GetUnderlyingType(coremodel.TENANT_TYPE).Name(),
			"where": map[string]any{
				"and": []any{
					map[string]any{"op": "eq", "field": core.MNEMONIC_ATTR_NAME, "value": tenantMnemonic},
					map[string]any{"op": "eq", "field": core.ACTIVE_ATTR_NAME, "value": true},
					map[string]any{
						"or": []any{
							map[string]any{"op": "isnull", "field": core.SINCE_ATTR_NAME},
							map[string]any{"op": "lte", "field": core.SINCE_ATTR_NAME, "value": now},
						},
					},
					map[string]any{
						"or": []any{
							map[string]any{"op": "isnull", "field": core.TILL_ATTR_NAME},
							map[string]any{"op": "gte", "field": core.TILL_ATTR_NAME, "value": now},
						},
					},
				},
			},
		},
	}

	// Engine securely and natively translates the criteria map to parameterized SQL
	querySQL, args, err := dbCtx.Engine.BuildSearchQuery(schema, "root", spec)
	if err != nil {
		return tenant, core.AsErr(core.ErrSystem, "failed to build tenant search query", err)
	}

	rows, err := dbCtx.DB.QueryContext(ctx, querySQL, args...)
	if err != nil {
		return tenant, core.AsErr(core.ErrSystem, "failed to execute tenant search", err)
	}
	defer rows.Close()

	table := schema.GetTableForType(ctx, reflect.TypeFor[coremodel.Tenant]())
	if table == nil {
		return tenant, core.AsErr(dmodelcore.ErrEntityNotFound, "Tenant")
	}

	// Correct exported method to parse sql.Rows directly into model pointers
	results, cerr := dmodelcore.WithRows(rows, table)
	if cerr != nil {
		return tenant, cerr
	}

	if len(results) == 0 {
		return tenant, core.AsErr(dmodelcore.ErrNotFound, "Tenant "+tenantMnemonic)
	}

	v, ok := results[0].(*coremodel.Tenant)
	if !ok {
		return tenant, core.AsErr(core.ErrSystem, "Error reading tenant "+tenantMnemonic)
	} else {
		tenant = *v
	}

	return
}

func validateCredentials(ctx context.Context, mnemonic, userId, password string) (*common.User, core.Err) {
	now := time.Now()

	// 2. Build the complex search spec
	// Added "projection" arrays to limit columns retrieved.
	spec := map[string]any{
		"root": map[string]any{
			"type":       "UserPassword",
			"projection": []string{"PasswordHash"},
			"where": map[string]any{
				"and": []any{
					map[string]any{
						"or": []any{
							map[string]any{"op": "isnull", "field": "Since"},
							map[string]any{"op": "lte", "field": "Since", "value": now},
						},
					},
					map[string]any{
						"or": []any{
							map[string]any{"op": "isnull", "field": "Till"},
							map[string]any{"op": "gte", "field": "Till", "value": now},
						},
					},
				},
			},
			"joins": map[string]any{
				"User": map[string]any{
					"type":       "User",
					"projection": []string{"Id", "FirstName", "LastName"},
					"where": map[string]any{
						"and": []any{
							map[string]any{"op": "eq", "field": "UserId", "value": userId},
							map[string]any{
								"or": []any{
									map[string]any{"op": "isnull", "field": "Since"},
									map[string]any{"op": "lte", "field": "Since", "value": now},
								},
							},
							map[string]any{
								"or": []any{
									map[string]any{"op": "isnull", "field": "Till"},
									map[string]any{"op": "gte", "field": "Till", "value": now},
								},
							},
						},
					},
					"joins": map[string]any{
						"Tenant": map[string]any{
							"type":       "Tenant",
							"projection": []string{"Mnemonic", "Name"},
							"where": map[string]any{
								"and": []any{
									map[string]any{"op": "eq", "field": "Mnemonic", "value": mnemonic},
									map[string]any{
										"or": []any{
											map[string]any{"op": "isnull", "field": "Since"},
											map[string]any{"op": "lte", "field": "Since", "value": now},
										},
									},
									map[string]any{
										"or": []any{
											map[string]any{"op": "isnull", "field": "Till"},
											map[string]any{"op": "gte", "field": "Till", "value": now},
										},
									},
								},
							},
						},
					},
				},
			},
		},
	}

	// 3. Marshal the spec into the request body
	reqBody, err := json.Marshal(spec)
	if err != nil {
		return nil, core.AsErr(core.ErrSystem, fmt.Errorf("failed to marshal search spec: %w", err))
	}

	// 4. Execute the complex search via POST /library/
	req := &Request{
		Path:   "/library/",
		Method: http.MethodPost,
		Body:   reqBody,
	}

	resp := coreModule.Execute(ctx, req)
	if resp.Error != nil {
		return nil, core.AsErr(core.ErrSystem, resp.Error)
	}

	// 5. Parse the projected flattened data
	respBytes, err := json.Marshal(resp.Payload)
	if err != nil {
		return nil, core.AsErr(core.ErrSystem, fmt.Errorf("failed to process response payload: %w", err))
	}

	var results []map[string]any
	if err := json.Unmarshal(respBytes, &results); err != nil {
		var paged struct {
			Records []map[string]any `json:"records"`
		}
		if pErr := json.Unmarshal(respBytes, &paged); pErr == nil && paged.Records != nil {
			results = paged.Records
		} else {
			return nil, core.AsErr(core.ErrSystem, fmt.Errorf("failed to unmarshal results: %w", err))
		}
	}

	if len(results) == 0 {
		return nil, core.AsErr(common.ErrAuthentication, fmt.Errorf("invalid credentials or user not found"))
	}

	record := results[0]

	pwdHash, _ := record["PasswordHash"].(string)
	fName, _ := record["User_FirstName"].(string)
	lName, _ := record["User_LastName"].(string)
	tMnemonic, _ := record["Tenant_Mnemonic"].(string)

	var uId uint64
	switch v := record["User_Id"].(type) {
	case float64:
		uId = uint64(v)
	case uint64:
		uId = v
	case int64:
		uId = uint64(v)
	}

	if tMnemonic != mnemonic || pwdHash != common.HashWithSHA256(password) {
		return nil, core.AsErr(common.ErrAuthentication, fmt.Errorf("invalid credentials"))
	}

	var uRole string
	var uPrefs map[string]any
	if uId > 0 {
		uResp := coreModule.Execute(ctx, &Request{
			Path:         fmt.Sprintf("u/%d", uId),
			Method:       http.MethodGet,
			Params:       map[string][]string{"depth": {"1"}},
			HydrateDepth: 1,
		})
		if uResp != nil && uResp.StatusCode == http.StatusOK && uResp.Payload != nil {
			if users, _, uerr := Extract[coremodel.User](uResp.Payload); uerr == nil && len(users) > 0 && users[0] != nil {
				u := users[0]
				if len(u.Preferences) > 0 {
					uPrefs = map[string]any(u.Preferences)
				}
				switch {
				case u.HasRole(coremodel.UserRoleAdmin):
					uRole = coremodel.UserRoleAdmin
				case u.HasRole(coremodel.UserRoleManager):
					uRole = coremodel.UserRoleManager
				default:
					for _, r := range u.Roles {
						if r != nil && r.IsActive() && strings.TrimSpace(r.Code) != "" {
							uRole = strings.ToUpper(strings.TrimSpace(r.Code))
							break
						}
					}
				}
			}
		}
	}
	if uRole == "" {
		if strings.EqualFold(userId, tMnemonic) {
			uRole = coremodel.UserRoleAdmin
		} else {
			uRole = coremodel.UserRoleUser
		}
	}

	return &common.User{
		Id:          uId,
		Mnemonic:    tMnemonic,
		UserID:      userId,
		Username:    fName + " " + lName,
		Role:        uRole,
		Preferences: uPrefs,
	}, nil

}
