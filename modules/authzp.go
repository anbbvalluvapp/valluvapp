package modules

import (
	"context"
	"database/sql"
	"errors"
	"sort"
	"strings"
	"sync"
	"time"
	"valluvapp/core"
	"valluvapp/dmodelcore"
	"valluvapp/dmodels/coremodel"
	"valluvapp/persistence"
	"valluvapp/shared"
)

const authzCacheTTL = 60 * time.Second

var (
	authzCacheMu sync.RWMutex
	authzCache   = make(map[string]*EffectivePermissions)
)

func authzCacheKey(mnemonic, userID string) string {
	return strings.ToLower(strings.TrimSpace(mnemonic)) + "|" + strings.ToLower(strings.TrimSpace(userID))
}

func loadEffectivePermissionsFromDB(ctx context.Context, mnemonic, userID string) (*EffectivePermissions, core.Err) {
	tenant, hasTenant := resolveTenantByMnemonic(ctx, mnemonic)
	if !hasTenant || tenant.GetId() == 0 {
		return nil, core.AsErr(core.ErrSystem, "tenant entity missing for RBAC evaluation")
	}

	coreSchema := dmodelcore.GetSchema(coremodel.MODULE_NAME)
	if coreSchema == nil {
		return nil, core.AsErr(core.ErrSystem, "core schema unavailable for RBAC evaluation")
	}
	dbCtx, cerr := persistence.GetDatabase(ctx)
	if cerr != nil || dbCtx == nil || dbCtx.DB == nil || dbCtx.Engine == nil {
		return nil, core.AsErr(core.ErrSystem, "database context unavailable for RBAC evaluation", cerr)
	}

	today := core.ToDate(time.Now().UTC())
	tenantID := tenant.GetId()
	normUserID := strings.ToLower(strings.TrimSpace(userID))

	effectiveWindowPredicates := func() []any {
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

	// 1. Resolve active, in-window core.user PK
	userWhere := append([]any{
		map[string]any{shared.QueryKeyOp: string(shared.OpEq), shared.QueryKeyField: core.TENANT_ID_ATTR_NAME, shared.QueryKeyValue: tenantID},
		map[string]any{shared.QueryKeyOp: string(shared.OpEq), shared.QueryKeyField: "UserId", shared.QueryKeyValue: normUserID},
		map[string]any{shared.QueryKeyOp: string(shared.OpEq), shared.QueryKeyField: core.ACTIVE_ATTR_NAME, shared.QueryKeyValue: true},
	}, effectiveWindowPredicates()...)
	userSpec := map[string]any{
		shared.QueryKeyRoot: map[string]any{
			shared.QueryKeyType:       "User",
			shared.QueryKeyProjection: []string{core.ID_ATTR_NAME},
			shared.QueryKeyWhere:      map[string]any{shared.QueryKeyAnd: userWhere},
		},
	}
	userSQL, userArgs, berr := dbCtx.Engine.BuildSearchQuery(coreSchema, shared.QueryKeyRoot, userSpec)
	if berr != nil {
		return nil, core.AsErr(core.ErrSystem, "failed building user RBAC query", berr)
	}
	var userPK uint64
	if err := dbCtx.DB.QueryRowContext(ctx, userSQL, userArgs...).Scan(&userPK); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return &EffectivePermissions{
				TenantMnemonic: strings.ToLower(strings.TrimSpace(mnemonic)),
				UserID:         userID,
				PermHash:       ComputePermHash(nil),
				FetchedAt:      time.Now(),
			}, nil
		}
		return nil, core.AsErr(core.ErrSystem, "failed loading user for RBAC", err)
	}

	// 2. Resolve active, in-window Role IDs from both user_role (M2M) and user_role_assignment
	roleIDSet := make(map[uint64]bool)
	collectJoinedRoles := func(query string, args ...any) error {
		rows, err := dbCtx.DB.QueryContext(ctx, query, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var rootID, rid uint64
			if scanErr := rows.Scan(&rootID, &rid); scanErr == nil && rid > 0 {
				roleIDSet[rid] = true
			}
		}
		return rows.Err()
	}

	roleWhere := append([]any{
		map[string]any{shared.QueryKeyOp: string(shared.OpEq), shared.QueryKeyField: core.TENANT_ID_ATTR_NAME, shared.QueryKeyValue: tenantID},
		map[string]any{shared.QueryKeyOp: string(shared.OpEq), shared.QueryKeyField: core.ACTIVE_ATTR_NAME, shared.QueryKeyValue: true},
	}, effectiveWindowPredicates()...)

	m2mSpec := map[string]any{
		shared.QueryKeyRoot: map[string]any{
			shared.QueryKeyType:       "User",
			shared.QueryKeyProjection: []string{core.ID_ATTR_NAME},
			shared.QueryKeyWhere: map[string]any{
				shared.QueryKeyAnd: []any{
					map[string]any{shared.QueryKeyOp: string(shared.OpEq), shared.QueryKeyField: core.TENANT_ID_ATTR_NAME, shared.QueryKeyValue: tenantID},
					map[string]any{shared.QueryKeyOp: string(shared.OpEq), shared.QueryKeyField: core.ID_ATTR_NAME, shared.QueryKeyValue: userPK},
				},
			},
			shared.QueryKeyJoins: map[string]any{
				"Roles": map[string]any{
					shared.QueryKeyType:       "Role",
					shared.QueryKeyProjection: []string{core.ID_ATTR_NAME},
					shared.QueryKeyWhere:      map[string]any{shared.QueryKeyAnd: roleWhere},
				},
			},
		},
	}
	m2mSQL, m2mArgs, berr := dbCtx.Engine.BuildSearchQuery(coreSchema, shared.QueryKeyRoot, m2mSpec)
	if berr != nil {
		return nil, core.AsErr(core.ErrSystem, "failed building M2M roles RBAC query", berr)
	}
	if err := collectJoinedRoles(m2mSQL, m2mArgs...); err != nil {
		return nil, core.AsErr(core.ErrSystem, "failed loading M2M roles for RBAC", err)
	}

	uraWhere := append([]any{
		map[string]any{shared.QueryKeyOp: string(shared.OpEq), shared.QueryKeyField: core.TENANT_ID_ATTR_NAME, shared.QueryKeyValue: tenantID},
		map[string]any{shared.QueryKeyOp: string(shared.OpEq), shared.QueryKeyField: "UserId", shared.QueryKeyValue: userPK},
		map[string]any{shared.QueryKeyOp: string(shared.OpEq), shared.QueryKeyField: core.ACTIVE_ATTR_NAME, shared.QueryKeyValue: true},
	}, effectiveWindowPredicates()...)
	uraSpec := map[string]any{
		shared.QueryKeyRoot: map[string]any{
			shared.QueryKeyType:       "UserRoleAssignment",
			shared.QueryKeyProjection: []string{core.ID_ATTR_NAME},
			shared.QueryKeyWhere:      map[string]any{shared.QueryKeyAnd: uraWhere},
			shared.QueryKeyJoins: map[string]any{
				"Role": map[string]any{
					shared.QueryKeyType:       "Role",
					shared.QueryKeyProjection: []string{core.ID_ATTR_NAME},
					shared.QueryKeyWhere:      map[string]any{shared.QueryKeyAnd: roleWhere},
				},
			},
		},
	}
	uraSQL, uraArgs, berr := dbCtx.Engine.BuildSearchQuery(coreSchema, shared.QueryKeyRoot, uraSpec)
	if berr != nil {
		return nil, core.AsErr(core.ErrSystem, "failed building role assignments RBAC query", berr)
	}
	if err := collectJoinedRoles(uraSQL, uraArgs...); err != nil {
		return nil, core.AsErr(core.ErrSystem, "failed loading role assignments for RBAC", err)
	}

	if len(roleIDSet) == 0 {
		return &EffectivePermissions{
			TenantMnemonic: strings.ToLower(strings.TrimSpace(mnemonic)),
			UserID:         userID,
			PermHash:       ComputePermHash(nil),
			FetchedAt:      time.Now(),
		}, nil
	}

	// 3. Load active, in-window RolePermission rules for resolved roles
	roleIDs := make([]uint64, 0, len(roleIDSet))
	for rid := range roleIDSet {
		roleIDs = append(roleIDs, rid)
	}
	sort.Slice(roleIDs, func(i, j int) bool { return roleIDs[i] < roleIDs[j] })

	rpWhere := append([]any{
		map[string]any{shared.QueryKeyOp: string(shared.OpEq), shared.QueryKeyField: core.TENANT_ID_ATTR_NAME, shared.QueryKeyValue: tenantID},
		map[string]any{shared.QueryKeyOp: string(shared.OpEq), shared.QueryKeyField: core.ACTIVE_ATTR_NAME, shared.QueryKeyValue: true},
		map[string]any{shared.QueryKeyOp: string(shared.OpIn), shared.QueryKeyField: "RoleId", shared.QueryKeyValue: roleIDs},
	}, effectiveWindowPredicates()...)
	rpSpec := map[string]any{
		shared.QueryKeyRoot: map[string]any{
			shared.QueryKeyType:       "RolePermission",
			shared.QueryKeyProjection: []string{core.ID_ATTR_NAME, "Module", "Entity", "CanRead", "CanCreate", "CanUpdate", "CanDelete"},
			shared.QueryKeyWhere:      map[string]any{shared.QueryKeyAnd: rpWhere},
		},
	}
	rpSQL, rpArgs, berr := dbCtx.Engine.BuildSearchQuery(coreSchema, shared.QueryKeyRoot, rpSpec)
	if berr != nil {
		return nil, core.AsErr(core.ErrSystem, "failed building role permissions RBAC query", berr)
	}

	rows, err := dbCtx.DB.QueryContext(ctx, rpSQL, rpArgs...)
	if err != nil {
		return nil, core.AsErr(core.ErrSystem, "failed loading role permissions for RBAC", err)
	}
	defer rows.Close()

	var rules []PermissionRule
	for rows.Next() {
		var rpID uint64
		var r PermissionRule
		if scanErr := rows.Scan(&rpID, &r.Module, &r.Entity, &r.CanRead, &r.CanCreate, &r.CanUpdate, &r.CanDelete); scanErr != nil {
			return nil, core.AsErr(core.ErrSystem, "failed scanning role permission row", scanErr)
		}
		rules = append(rules, r)
	}
	if rerr := rows.Err(); rerr != nil {
		return nil, core.AsErr(core.ErrSystem, "failed iterating role permission rows", rerr)
	}

	return &EffectivePermissions{
		TenantMnemonic: strings.ToLower(strings.TrimSpace(mnemonic)),
		UserID:         userID,
		Rules:          rules,
		PermHash:       ComputePermHash(rules),
		FetchedAt:      time.Now(),
	}, nil
}

func isImplicitCoreReadAllowed(perms *EffectivePermissions, module, entity string, action AuthzAction) bool {
	if action != ActionRead || !strings.EqualFold(strings.TrimSpace(module), "core") || perms == nil {
		return false
	}
	norm := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(entity), "_", ""))
	switch norm {
	case "user", "tenant":
		return len(perms.Rules) > 0
	case "usergroup":
		return perms.Allows("core", "ServiceRequest", ActionRead)
	default:
		return false
	}
}

func resolveAuthzTenantMnemonic(ctx context.Context) string {
	if m, ok := core.GetTenantMnemonic(ctx); ok {
		clean := strings.TrimSpace(m)
		if clean != "" && !strings.HasPrefix(strings.ToLower(clean), "sys") {
			return clean
		}
	}
	if cfg, ok := core.GetTenantConfig(ctx); ok && strings.TrimSpace(cfg.Mnemonic) != "" {
		return strings.TrimSpace(cfg.Mnemonic)
	}
	if t, ok := core.GetValue(ctx, coremodel.TenantKey); ok && strings.TrimSpace(t.Mnemonic) != "" {
		return strings.TrimSpace(t.Mnemonic)
	}
	return ""
}

func evaluateAuthzGate(ctx context.Context, obj AuthzObject) (mode string, cfg core.TenantConfig, userID string, exempted bool) {
	cfg, ok := core.GetTenantConfig(ctx)
	if !ok {
		return "", core.TenantConfig{}, "", true
	}
	mode = cfg.GetRBACMode()
	userID, _ = core.GetUserId(ctx)
	userID = strings.TrimSpace(userID)
	channel := ResolveAuthChannel(ctx)
	userType := ResolveAuthUserType(ctx)
	if IsAuthzExempted(ctx, channel, userType, obj) {
		return mode, cfg, userID, true
	}
	return mode, cfg, userID, false
}
