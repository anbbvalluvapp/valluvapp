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

type latestPasswordRecord struct {
	Id           uint64
	PasswordHash string
	Till         *time.Time
	UserPK       uint64
	FirstName    string
	LastName     string
	Mnemonic     string
}

func fetchLatestPasswordRecord(ctx context.Context, mnemonic, userId string) (*latestPasswordRecord, core.Err) {
	today := core.ToDate(time.Now().UTC())

	spec := map[string]any{
		"root": map[string]any{
			"type":       "UserPassword",
			"projection": []string{"Id", "PasswordHash", "Since", "Till"},
			"where": map[string]any{
				"or": []any{
					map[string]any{"op": "isnull", "field": "Since"},
					map[string]any{"op": "lte", "field": "Since", "value": today},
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
									map[string]any{"op": "lte", "field": "Since", "value": today},
								},
							},
							map[string]any{
								"or": []any{
									map[string]any{"op": "isnull", "field": "Till"},
									map[string]any{"op": "gte", "field": "Till", "value": today},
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
											map[string]any{"op": "lte", "field": "Since", "value": today},
										},
									},
									map[string]any{
										"or": []any{
											map[string]any{"op": "isnull", "field": "Till"},
											map[string]any{"op": "gte", "field": "Till", "value": today},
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

	reqBody, err := json.Marshal(spec)
	if err != nil {
		return nil, core.AsErr(core.ErrSystem, fmt.Errorf("failed to marshal search spec: %w", err))
	}

	resp := coreModule.Execute(ctx, &Request{
		Path:   "/library/",
		Method: http.MethodPost,
		Body:   reqBody,
	})
	if resp.Error != nil {
		return nil, core.AsErr(core.ErrSystem, resp.Error)
	}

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

	// Pick the latest UserPassword row (highest primary key Id)
	var latest *latestPasswordRecord
	for _, rec := range results {
		rowId := core.Extract[uint64](rec["Id"])
		if latest == nil || rowId > latest.Id {
			latest = &latestPasswordRecord{
				Id:           rowId,
				PasswordHash: core.Extract[string](rec["PasswordHash"]),
				Till:         core.Extract[*time.Time](rec["Till"]),
				UserPK:       core.Extract[uint64](rec["User_Id"]),
				FirstName:    core.Extract[string](rec["User_FirstName"]),
				LastName:     core.Extract[string](rec["User_LastName"]),
				Mnemonic:     core.Extract[string](rec["Tenant_Mnemonic"]),
			}
		}
	}

	if latest == nil {
		return nil, core.AsErr(common.ErrAuthentication, fmt.Errorf("invalid credentials or user not found"))
	}
	return latest, nil
}

func hydrateUserRoleAndPrefs(u *coremodel.User, userId, mnemonic string) (string, map[string]any) {
	var uRole string
	var uPrefs map[string]any
	if u != nil {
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
	if uRole == "" {
		if strings.EqualFold(userId, mnemonic) {
			uRole = coremodel.UserRoleAdmin
		} else {
			uRole = coremodel.UserRoleUser
		}
	}
	return uRole, uPrefs
}

func fetchHydratedUser(ctx context.Context, path string) *coremodel.User {
	uResp := coreModule.Execute(ctx, &Request{
		Path:         path,
		Method:       http.MethodGet,
		Params:       map[string][]string{"depth": {"1"}},
		HydrateDepth: 1,
	})
	if uResp != nil && uResp.StatusCode == http.StatusOK && uResp.Payload != nil {
		if users, _, uerr := Extract[coremodel.User](uResp.Payload); uerr == nil && len(users) > 0 && users[0] != nil {
			return users[0]
		}
	}
	return nil
}

func validateCredentials(ctx context.Context, mnemonic, userId, password string) (*common.User, core.Err) {
	latest, cerr := fetchLatestPasswordRecord(ctx, mnemonic, userId)
	if cerr != nil {
		return nil, cerr
	}

	if latest.Mnemonic != mnemonic || !strings.EqualFold(latest.PasswordHash, common.HashWithSHA256(password)) {
		return nil, core.AsErr(common.ErrAuthentication, fmt.Errorf("invalid credentials"))
	}

	today := core.ToDate(time.Now().UTC())
	if latest.Till != nil && today.After(core.ToDate(latest.Till.UTC())) {
		return nil, core.AsErr(common.ErrPasswordExpired, "Password has expired. Please change your password.")
	}

	var u *coremodel.User
	if latest.UserPK > 0 {
		u = fetchHydratedUser(ctx, fmt.Sprintf("u/%d", latest.UserPK))
	}
	uRole, uPrefs := hydrateUserRoleAndPrefs(u, userId, latest.Mnemonic)

	return &common.User{
		Id:           latest.UserPK,
		Mnemonic:     latest.Mnemonic,
		UserID:       userId,
		Username:     latest.FirstName + " " + latest.LastName,
		Role:         uRole,
		AuthProvider: core.AUTH_MODE_LOCAL,
		Preferences:  uPrefs,
	}, nil
}

func resolveSSOUser(ctx context.Context, mnemonic, candidateUserID, email string) (*common.User, core.Err) {
	candidateUserID = strings.TrimSpace(candidateUserID)
	email = strings.TrimSpace(email)
	if candidateUserID == "" && email == "" {
		return nil, core.AsErr(common.ErrAuthentication, "SSO token missing user identifier")
	}

	var u *coremodel.User
	if candidateUserID != "" {
		u = fetchHydratedUser(ctx, "u/UserId="+candidateUserID)
	}
	if u == nil && email != "" {
		u = fetchHydratedUser(ctx, "u/Email="+email)
	}
	if u == nil {
		return nil, core.AsErr(common.ErrAuthentication, fmt.Sprintf("user %q is not provisioned in tenant %q", candidateUserID, mnemonic))
	}
	today := core.ToDate(time.Now().UTC())
	if !u.IsActive() || !u.IsBetween(today) {
		return nil, core.AsErr(common.ErrAuthentication, fmt.Sprintf("user %q is inactive or expired", u.UserId))
	}

	uRole, uPrefs := hydrateUserRoleAndPrefs(u, u.UserId, mnemonic)
	return &common.User{
		Id:           u.Id,
		Mnemonic:     mnemonic,
		UserID:       u.UserId,
		Username:     strings.TrimSpace(u.FirstName + " " + u.LastName),
		Role:         uRole,
		AuthProvider: core.AUTH_MODE_OIDC,
		Preferences:  uPrefs,
	}, nil
}

func changePassword(ctx context.Context, mnemonic, userId, currentPassword, newPassword string) (time.Time, core.Err) {
	userId = strings.TrimSpace(userId)
	if userId == "" || currentPassword == "" || newPassword == "" {
		return time.Time{}, core.AsErr(common.ErrInvalidData, "userId, currentPassword, and newPassword are required")
	}
	if len(newPassword) < 8 {
		return time.Time{}, core.AsErr(common.ErrInvalidData, "New password must be at least 8 characters long")
	}

	latest, cerr := fetchLatestPasswordRecord(ctx, mnemonic, userId)
	if cerr != nil {
		return time.Time{}, cerr
	}
	if latest.Mnemonic != mnemonic || !strings.EqualFold(latest.PasswordHash, common.HashWithSHA256(currentPassword)) {
		return time.Time{}, core.AsErr(common.ErrAuthentication, "Current password is incorrect")
	}

	tenant, tok := core.GetValue(ctx, coremodel.TenantKey)
	if !tok || tenant.GetId() == 0 {
		return time.Time{}, core.AsErr(common.ErrInvalidTenant, mnemonic)
	}

	ctx = core.WithUserId(ctx, userId)
	userRef := &coremodel.User{}
	userRef.Id = latest.UserPK

	// Since/Till defaulting, capping, hash-reuse check, and end-dating of prior
	// active passwords are enforced centrally by userPasswordLifecycleHook.
	pwdEntity, cerr := dmodelcore.New(userId, func(p *coremodel.UserPassword) core.Err {
		p.User = userRef
		p.Tenant = &tenant
		p.PasswordHash = common.HashWithSHA256(newPassword)
		return nil
	})
	if cerr != nil {
		return time.Time{}, cerr
	}

	body, err := json.Marshal(pwdEntity)
	if err != nil {
		return time.Time{}, core.AsErr(core.ErrSystem, err)
	}
	resp := coreModule.Execute(ctx, &Request{
		Path:   "/user_password",
		Method: http.MethodPost,
		Body:   body,
	})
	if resp == nil || resp.Error != nil {
		if resp != nil && resp.Error != nil {
			if ce, ok := resp.Error.(core.Err); ok {
				return time.Time{}, ce
			}
			return time.Time{}, core.AsErr(core.ErrSystem, resp.Error)
		}
		return time.Time{}, core.AsErr(core.ErrSystem, "failed to save new password")
	}
	if created, ok := resp.Payload.(*coremodel.UserPassword); ok && created != nil && created.Till != nil {
		return *created.Till, nil
	}
	return core.ToDate(time.Now().UTC()).AddDate(0, 0, core.ResolvePasswordValidityDays(ctx)), nil
}
