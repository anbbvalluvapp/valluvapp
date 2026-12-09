package modules

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"
	"valluvapp/common"
	"valluvapp/core"
	"valluvapp/dmodelcore"
	"valluvapp/dmodels/coremodel"
	"valluvapp/persistence"
	"valluvapp/shared"
)

type passwordKindSpec struct {
	kind                   AccountKind
	pwdEntity              string
	ownerEntity            string
	ownerFK                string
	ownerField             string
	ownerProjection        []string
	loginField             string
	pwdRoute               string
	requireSelfCareEnabled bool
	notFoundMsg            string
	extractOwnerPKCol      string
	extractLoginCol        string
	extractFirstCol        string
	extractLastCol         string
}

var (
	staffPasswordSpec = passwordKindSpec{
		kind:              AccountKindStaff,
		pwdEntity:         "UserPassword",
		ownerEntity:       "User",
		ownerFK:           "UserId",
		ownerField:        "User",
		ownerProjection:   []string{core.ID_ATTR_NAME, "FirstName", "LastName"},
		loginField:        "UserId",
		pwdRoute:          "/user_password",
		notFoundMsg:       "invalid credentials or user not found",
		extractOwnerPKCol: "User_Id",
		extractFirstCol:   "User_FirstName",
		extractLastCol:    "User_LastName",
	}
	selfCarePasswordSpec = passwordKindSpec{
		kind:                   AccountKindSelfCare,
		pwdEntity:              "SelfCarePassword",
		ownerEntity:            "SelfCareUser",
		ownerFK:                "SelfCareUserId",
		ownerField:             "SelfCareUser",
		ownerProjection:        []string{core.ID_ATTR_NAME, "LoginId", "FirstName", "LastName"},
		loginField:             "LoginId",
		pwdRoute:               "/scp",
		requireSelfCareEnabled: true,
		notFoundMsg:            "invalid credentials or self-care account not found",
		extractOwnerPKCol:      "SelfCareUser_Id",
		extractLoginCol:        "SelfCareUser_LoginId",
		extractFirstCol:        "SelfCareUser_FirstName",
		extractLastCol:         "SelfCareUser_LastName",
	}
)

func resolvePasswordKindSpec(kind AccountKind) (passwordKindSpec, bool) {
	switch AccountKind(strings.ToLower(strings.TrimSpace(string(kind)))) {
	case AccountKindStaff:
		return staffPasswordSpec, true
	case AccountKindSelfCare:
		return selfCarePasswordSpec, true
	default:
		return passwordKindSpec{}, false
	}
}

type accountPasswordRecord struct {
	Id           uint64
	PasswordHash string
	Till         *time.Time
	OwnerPK      uint64
	LoginId      string
	FirstName    string
	LastName     string
	Mnemonic     string
}

func effectiveWindowFilter(today time.Time) []any {
	return []any{
		map[string]any{
			shared.QueryKeyOr: []any{
				map[string]any{shared.QueryKeyOp: string(shared.OpIsNull), shared.QueryKeyField: core.SINCE_ATTR_NAME},
				map[string]any{shared.QueryKeyOp: string(shared.OpLte), shared.QueryKeyField: core.SINCE_ATTR_NAME, shared.QueryKeyValue: today},
			},
		},
		map[string]any{
			shared.QueryKeyOr: []any{
				map[string]any{shared.QueryKeyOp: string(shared.OpIsNull), shared.QueryKeyField: core.TILL_ATTR_NAME},
				map[string]any{shared.QueryKeyOp: string(shared.OpGte), shared.QueryKeyField: core.TILL_ATTR_NAME, shared.QueryKeyValue: today},
			},
		},
	}
}

func fetchLatestAccountPasswordRecord(ctx context.Context, spec passwordKindSpec, mnemonic, loginID string) (*accountPasswordRecord, core.Err) {
	if coreModule == nil {
		return nil, core.AsErr(core.ErrSystem, "core module unavailable")
	}
	today := core.ToDate(time.Now().UTC())
	loginID = strings.TrimSpace(loginID)

	ownerWhere := append([]any{
		map[string]any{shared.QueryKeyOp: string(shared.OpEq), shared.QueryKeyField: spec.loginField, shared.QueryKeyValue: loginID},
	}, effectiveWindowFilter(today)...)
	tenantWhere := append([]any{
		map[string]any{shared.QueryKeyOp: string(shared.OpEq), shared.QueryKeyField: core.MNEMONIC_ATTR_NAME, shared.QueryKeyValue: mnemonic},
	}, effectiveWindowFilter(today)...)

	searchSpec := map[string]any{
		shared.QueryKeyRoot: map[string]any{
			shared.QueryKeyType:       spec.pwdEntity,
			shared.QueryKeyProjection: []string{core.ID_ATTR_NAME, "PasswordHash", core.SINCE_ATTR_NAME, core.TILL_ATTR_NAME},
			shared.QueryKeyWhere: map[string]any{
				shared.QueryKeyOr: []any{
					map[string]any{shared.QueryKeyOp: string(shared.OpIsNull), shared.QueryKeyField: core.SINCE_ATTR_NAME},
					map[string]any{shared.QueryKeyOp: string(shared.OpLte), shared.QueryKeyField: core.SINCE_ATTR_NAME, shared.QueryKeyValue: today},
				},
			},
			shared.QueryKeyJoins: map[string]any{
				spec.ownerEntity: map[string]any{
					shared.QueryKeyType:       spec.ownerEntity,
					shared.QueryKeyProjection: spec.ownerProjection,
					shared.QueryKeyWhere:      map[string]any{shared.QueryKeyAnd: ownerWhere},
					shared.QueryKeyJoins: map[string]any{
						"Tenant": map[string]any{
							shared.QueryKeyType:       "Tenant",
							shared.QueryKeyProjection: []string{core.MNEMONIC_ATTR_NAME, "Name"},
							shared.QueryKeyWhere:      map[string]any{shared.QueryKeyAnd: tenantWhere},
						},
					},
				},
			},
		},
	}

	reqBody, err := json.Marshal(searchSpec)
	if err != nil {
		return nil, core.AsErr(core.ErrSystem, fmt.Errorf("failed to marshal search spec: %w", err))
	}

	resp := coreModule.Execute(core.WithAuthChannel(ctx, core.ChannelInternal), &Request{
		Path:   "/" + shared.PathLibrary + "/",
		Method: http.MethodPost,
		Body:   reqBody,
	})
	if resp == nil || resp.Error != nil {
		var rerr error
		if resp != nil {
			rerr = resp.Error
		}
		return nil, core.AsErr(core.ErrSystem, rerr)
	}

	respBytes, err := json.Marshal(resp.Payload)
	if err != nil {
		return nil, core.AsErr(core.ErrSystem, fmt.Errorf("failed to marshal auth response payload: %w", err))
	}

	var results []map[string]any
	if err := json.Unmarshal(respBytes, &results); err != nil {
		var paged struct {
			Records []map[string]any `json:"records"`
		}
		if pErr := json.Unmarshal(respBytes, &paged); pErr == nil && paged.Records != nil {
			results = paged.Records
		} else {
			return nil, core.AsErr(core.ErrSystem, fmt.Errorf("failed to unmarshal auth results: %w", err))
		}
	}

	if len(results) == 0 {
		return nil, core.AsErr(common.ErrAuthentication, spec.notFoundMsg)
	}

	var latest *accountPasswordRecord
	for _, rec := range results {
		rowID := core.Extract[uint64](rec[core.ID_ATTR_NAME])
		if latest == nil || rowID > latest.Id {
			recLogin := loginID
			if spec.extractLoginCol != "" {
				if extracted := core.Extract[string](rec[spec.extractLoginCol]); extracted != "" {
					recLogin = extracted
				}
			}
			latest = &accountPasswordRecord{
				Id:           rowID,
				PasswordHash: core.Extract[string](rec["PasswordHash"]),
				Till:         core.Extract[*time.Time](rec[core.TILL_ATTR_NAME]),
				OwnerPK:      core.Extract[uint64](rec[spec.extractOwnerPKCol]),
				LoginId:      recLogin,
				FirstName:    core.Extract[string](rec[spec.extractFirstCol]),
				LastName:     core.Extract[string](rec[spec.extractLastCol]),
				Mnemonic:     core.Extract[string](rec["Tenant_Mnemonic"]),
			}
		}
	}
	if latest == nil {
		return nil, core.AsErr(common.ErrAuthentication, spec.notFoundMsg)
	}
	return latest, nil
}

func upgradeAccountPasswordHashInPlace(ctx context.Context, spec passwordKindSpec, pwdID uint64, plaintext string) {
	if pwdID == 0 || plaintext == "" {
		return
	}
	tenant, hasTenant := resolveTenant(ctx)
	if !hasTenant || tenant.GetId() == 0 {
		return
	}
	newHash, err := common.HashPassword(plaintext)
	if err != nil {
		return
	}
	dbCtx, cerr := persistence.GetDatabase(ctx)
	if cerr != nil || dbCtx == nil || dbCtx.DB == nil || dbCtx.Dialect == nil {
		return
	}
	tableName := dmodelcore.FullTableName(coremodel.SCHEMA_NAME, dmodelcore.ToSnakeCase(spec.pwdEntity))
	d := dbCtx.Dialect
	setClause := []string{
		fmt.Sprintf("%s = %s", d.QuoteIdentifier(dmodelcore.ToSnakeCase("PasswordHash")), d.Placeholder(1)),
	}
	whereClause := fmt.Sprintf(
		"%s = %s AND %s = %s",
		d.QuoteIdentifier(dmodelcore.ToSnakeCase(core.ID_ATTR_NAME)), d.Placeholder(2),
		d.QuoteIdentifier(dmodelcore.GetTenantColName()), d.Placeholder(3),
	)
	updateSQL := d.BuildUpdate(tableName, setClause, whereClause)
	_, _ = dbCtx.DB.ExecContext(ctx, updateSQL, newHash, pwdID, tenant.GetId())
}

func fetchRecentAccountPasswordHashesByPK(ctx context.Context, spec passwordKindSpec, accountPK uint64, limit int) ([]string, core.Err) {
	if accountPK == 0 {
		return nil, nil
	}
	if limit <= 0 {
		limit = 1
	}
	tenant, hasTenant := resolveTenant(ctx)
	if !hasTenant || tenant.GetId() == 0 {
		return nil, core.AsErr(core.ErrSystem, "tenant context missing")
	}
	coreSchema := dmodelcore.GetSchema(coremodel.MODULE_NAME)
	if coreSchema == nil {
		return nil, core.AsErr(core.ErrSystem, "core schema unavailable")
	}
	dbCtx, cerr := persistence.GetDatabase(ctx)
	if cerr != nil || dbCtx == nil || dbCtx.DB == nil || dbCtx.Engine == nil {
		return nil, core.AsErr(core.ErrSystem, "database context unavailable", cerr)
	}
	searchSpec := map[string]any{
		shared.QueryKeyRoot: map[string]any{
			shared.QueryKeyType:       spec.pwdEntity,
			shared.QueryKeyProjection: []string{core.ID_ATTR_NAME, "PasswordHash"},
			shared.QueryKeyWhere: map[string]any{
				shared.QueryKeyAnd: []any{
					map[string]any{shared.QueryKeyOp: string(shared.OpEq), shared.QueryKeyField: core.TENANT_ID_ATTR_NAME, shared.QueryKeyValue: tenant.GetId()},
					map[string]any{shared.QueryKeyOp: string(shared.OpEq), shared.QueryKeyField: spec.ownerFK, shared.QueryKeyValue: accountPK},
				},
			},
		},
	}
	querySQL, args, err := dbCtx.Engine.BuildSearchWindowQuery(coreSchema, shared.QueryKeyRoot, searchSpec, "-"+core.ID_ATTR_NAME, limit, 0)
	if err != nil {
		return nil, core.AsErr(core.ErrSystem, "failed building password history query", err)
	}
	rows, qerr := dbCtx.DB.QueryContext(ctx, querySQL, args...)
	if qerr != nil {
		return nil, core.AsErr(core.ErrSystem, "failed loading password history", qerr)
	}
	defer rows.Close()

	var hashes []string
	for rows.Next() {
		var id uint64
		var hash string
		if serr := rows.Scan(&id, &hash); serr != nil {
			return nil, core.AsErr(core.ErrSystem, "failed scanning password history", serr)
		}
		if trimmed := strings.TrimSpace(hash); trimmed != "" {
			hashes = append(hashes, trimmed)
		}
	}
	if rerr := rows.Err(); rerr != nil {
		return nil, core.AsErr(core.ErrSystem, "failed reading password history", rerr)
	}
	return hashes, nil
}

func fetchLatestAccountPasswordHashByPK(ctx context.Context, spec passwordKindSpec, accountPK uint64) (string, core.Err) {
	hashes, cerr := fetchRecentAccountPasswordHashesByPK(ctx, spec, accountPK, 1)
	if cerr != nil || len(hashes) == 0 {
		return "", cerr
	}
	return hashes[0], nil
}

func verifyPasswordNotRecentlyUsed(ctx context.Context, spec passwordKindSpec, accountPK uint64, plaintext string) core.Err {
	if accountPK == 0 || plaintext == "" {
		return nil
	}
	hashes, cerr := fetchRecentAccountPasswordHashesByPK(ctx, spec, accountPK, PasswordHistoryDepth)
	if cerr != nil || len(hashes) == 0 {
		return nil
	}
	for idx, h := range hashes {
		if match, _ := common.VerifyPassword(h, plaintext); match {
			if idx == 0 {
				return core.AsErr(dmodelcore.ErrInvalidInput, "New password cannot be the same as the current password")
			}
			return core.AsErr(dmodelcore.ErrInvalidInput, "New password cannot reuse a recent password")
		}
	}
	return nil
}

func extractRotatedPasswordTill(ctx context.Context, payload any) time.Time {
	switch p := payload.(type) {
	case *coremodel.UserPassword:
		if p != nil && p.Till != nil {
			return *p.Till
		}
	case *coremodel.SelfCarePassword:
		if p != nil && p.Till != nil {
			return *p.Till
		}
	}
	return core.ToDate(time.Now().UTC()).AddDate(0, 0, core.ResolvePasswordValidityDays(ctx))
}

func rotateAccountPasswordViaCore(ctx context.Context, spec passwordKindSpec, actor string, accountPK uint64, passwordHash, since, till string) (time.Time, core.Err) {
	if coreModule == nil {
		return time.Time{}, core.AsErr(core.ErrSystem, "core module unavailable")
	}
	if actor != "" {
		ctx = core.WithUserId(ctx, actor)
	}
	payload := map[string]any{
		spec.ownerField: map[string]any{core.ID_ATTR_NAME: accountPK},
		"PasswordHash":  passwordHash,
	}
	if s := strings.TrimSpace(since); s != "" {
		payload[core.SINCE_ATTR_NAME] = s
	}
	if t := strings.TrimSpace(till); t != "" {
		payload[core.TILL_ATTR_NAME] = t
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return time.Time{}, core.AsErr(core.ErrSystem, err)
	}

	resp := coreModule.Execute(core.WithAuthChannel(ctx, core.ChannelInternal), &Request{
		Path:   spec.pwdRoute,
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
	return extractRotatedPasswordTill(ctx, resp.Payload), nil
}

func changeAccountPassword(ctx context.Context, spec passwordKindSpec, mnemonic, loginID, currentPassword, newPassword string) (time.Time, core.Err) {
	loginID = strings.TrimSpace(loginID)
	if loginID == "" || currentPassword == "" || newPassword == "" {
		return time.Time{}, core.AsErr(common.ErrInvalidData, fmt.Sprintf("%s, currentPassword, and newPassword are required", spec.loginField))
	}
	if len(newPassword) < common.MinPasswordLength {
		return time.Time{}, core.AsErr(dmodelcore.ErrInvalidInput, fmt.Sprintf("New password must be at least %d characters long", common.MinPasswordLength))
	}
	if newPassword == currentPassword {
		return time.Time{}, core.AsErr(dmodelcore.ErrInvalidInput, "New password cannot be the same as the current password")
	}

	latest, cerr := fetchLatestAccountPasswordRecord(ctx, spec, mnemonic, loginID)
	if cerr != nil {
		return time.Time{}, cerr
	}
	if ok, _ := common.VerifyPassword(latest.PasswordHash, currentPassword); !strings.EqualFold(latest.Mnemonic, mnemonic) || !ok {
		return time.Time{}, core.AsErr(common.ErrAuthentication, "Current password is incorrect")
	}

	if rerr := verifyPasswordNotRecentlyUsed(ctx, spec, latest.OwnerPK, newPassword); rerr != nil {
		return time.Time{}, rerr
	}

	newHash, herr := common.HashPassword(newPassword)
	if herr != nil {
		return time.Time{}, core.AsErr(core.ErrSystem, herr)
	}
	return rotateAccountPasswordViaCore(ctx, spec, loginID, latest.OwnerPK, newHash, "", "")
}

func changeAccountPasswordWithHash(ctx context.Context, spec passwordKindSpec, mnemonic, loginID, currentPassword, newPasswordHash string) (time.Time, core.Err) {
	loginID = strings.TrimSpace(loginID)
	newPasswordHash = strings.TrimSpace(newPasswordHash)
	if loginID == "" || currentPassword == "" || newPasswordHash == "" {
		return time.Time{}, core.AsErr(common.ErrInvalidData, fmt.Sprintf("%s, currentPassword, and newPasswordHash are required", spec.loginField))
	}

	latest, cerr := fetchLatestAccountPasswordRecord(ctx, spec, mnemonic, loginID)
	if cerr != nil {
		return time.Time{}, cerr
	}
	if ok, _ := common.VerifyPassword(latest.PasswordHash, currentPassword); !strings.EqualFold(latest.Mnemonic, mnemonic) || !ok {
		return time.Time{}, core.AsErr(common.ErrAuthentication, "Current password is incorrect")
	}
	return rotateAccountPasswordViaCore(ctx, spec, loginID, latest.OwnerPK, newPasswordHash, "", "")
}

func adminSetAccountPassword(ctx context.Context, kind AccountKind, accountPK uint64, newPassword, since, till string) (time.Time, core.Err) {
	spec, ok := resolvePasswordKindSpec(kind)
	if !ok {
		return time.Time{}, core.AsErr(dmodelcore.ErrInvalidInput, fmt.Sprintf("invalid targetType %q: expected %q or %q", kind, AccountKindStaff, AccountKindSelfCare))
	}
	if accountPK == 0 {
		return time.Time{}, core.AsErr(dmodelcore.ErrInvalidInput, "target account id is required")
	}
	if strings.TrimSpace(newPassword) == "" {
		return time.Time{}, core.AsErr(dmodelcore.ErrInvalidInput, "newPassword cannot be blank")
	}
	if len(newPassword) < common.MinPasswordLength {
		return time.Time{}, core.AsErr(dmodelcore.ErrInvalidInput, fmt.Sprintf("New password must be at least %d characters long", common.MinPasswordLength))
	}
	if spec.requireSelfCareEnabled {
		if cfg, hasCfg := core.GetTenantConfig(ctx); !hasCfg || cfg.SelfCare == nil || !cfg.SelfCare.IsEnabled() {
			return time.Time{}, core.AsErr(core.ErrAuthorization, "Self-care portal is not enabled for this tenant")
		}
	}

	if rerr := verifyPasswordNotRecentlyUsed(ctx, spec, accountPK, newPassword); rerr != nil {
		return time.Time{}, rerr
	}
	newHash, herr := common.HashPassword(newPassword)
	if herr != nil {
		return time.Time{}, core.AsErr(core.ErrSystem, herr)
	}
	return rotateAccountPasswordViaCore(ctx, spec, core.ResolveActor(ctx), accountPK, newHash, since, till)
}
