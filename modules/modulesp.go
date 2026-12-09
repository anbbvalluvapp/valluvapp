package modules

import (
	"context"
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
	"valluvapp/shared"
)

func asModuleName(name string) string {
	return core.PrefixString(NAMESPACE, name)
}

var coreModule DomainModule

type cachedTenantEntry struct {
	tenant    coremodel.Tenant
	fetchedAt time.Time
}

const tenantCacheTTL = 60 * time.Second

func asTenantName(value string) string {
	return core.PrefixString("vatenant", value)
}

func asTenantCacheKey(value string) string {
	return core.PrefixString("vatenantttl", value)
}

func resolveTenantByMnemonic(ctx context.Context, mnemonicHint string) (coremodel.Tenant, bool) {
	if tenant, hasTenant := core.GetValue(ctx, coremodel.TenantKey); hasTenant && tenant.GetId() > 0 {
		return tenant, true
	}
	mnemonic := strings.TrimSpace(mnemonicHint)
	if mnemonic == "" {
		if cfg, ok := core.GetTenantConfig(ctx); ok && cfg.Mnemonic != "" {
			mnemonic = cfg.Mnemonic
		} else if m, ok := core.GetTenantMnemonic(ctx); ok && m != "" {
			mnemonic = m
		}
	}
	if mnemonic != "" {
		if t, found, _ := core.GetItemForName[coremodel.Tenant](asTenantName(mnemonic)); found && t != nil && t.GetId() > 0 {
			return *t, true
		}
	}
	return coremodel.Tenant{}, false
}

func resolveTenant(ctx context.Context) (coremodel.Tenant, bool) {
	return resolveTenantByMnemonic(ctx, "")
}

var srTriageFunc SRTriageFunc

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
		shared.QueryKeyRoot: map[string]any{
			shared.QueryKeyType: core.GetUnderlyingType(coremodel.TENANT_TYPE).Name(),
			shared.QueryKeyWhere: map[string]any{
				shared.QueryKeyAnd: []any{
					map[string]any{shared.QueryKeyOp: string(shared.OpEq), shared.QueryKeyField: core.MNEMONIC_ATTR_NAME, shared.QueryKeyValue: tenantMnemonic},
					map[string]any{shared.QueryKeyOp: string(shared.OpEq), shared.QueryKeyField: core.ACTIVE_ATTR_NAME, shared.QueryKeyValue: true},
					map[string]any{
						shared.QueryKeyOr: []any{
							map[string]any{shared.QueryKeyOp: string(shared.OpIsNull), shared.QueryKeyField: core.SINCE_ATTR_NAME},
							map[string]any{shared.QueryKeyOp: string(shared.OpLte), shared.QueryKeyField: core.SINCE_ATTR_NAME, shared.QueryKeyValue: now},
						},
					},
					map[string]any{
						shared.QueryKeyOr: []any{
							map[string]any{shared.QueryKeyOp: string(shared.OpIsNull), shared.QueryKeyField: core.TILL_ATTR_NAME},
							map[string]any{shared.QueryKeyOp: string(shared.OpGte), shared.QueryKeyField: core.TILL_ATTR_NAME, shared.QueryKeyValue: now},
						},
					},
				},
			},
		},
	}

	// Engine securely and natively translates the criteria map to parameterized SQL
	querySQL, args, err := dbCtx.Engine.BuildSearchQuery(schema, shared.QueryKeyRoot, spec)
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
	uResp := coreModule.Execute(core.WithAuthChannel(ctx, core.ChannelInternal), &Request{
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
	latest, cerr := fetchLatestAccountPasswordRecord(ctx, staffPasswordSpec, mnemonic, userId)
	if cerr != nil {
		return nil, cerr
	}

	ok, needsUpgrade := common.VerifyPassword(latest.PasswordHash, password)
	if latest.Mnemonic != mnemonic || !ok {
		return nil, core.AsErr(common.ErrAuthentication, fmt.Errorf("invalid credentials"))
	}

	today := core.ToDate(time.Now().UTC())
	if latest.Till != nil && today.After(core.ToDate(latest.Till.UTC())) {
		return nil, core.AsErr(common.ErrPasswordExpired, "Password has expired. Please change your password.")
	}

	if needsUpgrade && latest.Id > 0 {
		upgradeAccountPasswordHashInPlace(ctx, staffPasswordSpec, latest.Id, password)
	}

	var u *coremodel.User
	if latest.OwnerPK > 0 {
		u = fetchHydratedUser(ctx, fmt.Sprintf("u/%d", latest.OwnerPK))
	}
	uRole, uPrefs := hydrateUserRoleAndPrefs(u, userId, latest.Mnemonic)

	return &common.User{
		Id:           latest.OwnerPK,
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
