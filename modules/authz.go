package modules

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path"
	"sort"
	"strings"
	"time"
	"valluvapp/core"
	"valluvapp/dmodelcore"
)

type AuthzAction string

const (
	ActionRead   AuthzAction = "READ"
	ActionCreate AuthzAction = "CREATE"
	ActionUpdate AuthzAction = "UPDATE"
	ActionDelete AuthzAction = "DELETE"
)

// AuthUserType classifies the acting identity for an authorization policy check.
type AuthUserType string

const (
	UserTypeSys         AuthUserType = "SYS"
	UserTypeTenantAdmin AuthUserType = "TENANT_ADMIN"
	UserTypeSelfCare    AuthUserType = "SELFCARE"
	UserTypeStaff       AuthUserType = "STAFF"
)

// AuthzObject describes the module, entity type, and action targeted by a request.
type AuthzObject struct {
	Module string
	Entity string
	Action AuthzAction
}

// PermissionRule represents one compiled RolePermission grant for runtime evaluation.
type PermissionRule struct {
	Module    string
	Entity    string
	CanRead   bool
	CanCreate bool
	CanUpdate bool
	CanDelete bool
}

// EffectivePermissions holds the union (logical OR) of all active RolePermission rules
// for a single user within a tenant, along with a deterministic hash for HTTP ETag salting.
type EffectivePermissions struct {
	TenantMnemonic string
	UserID         string
	Rules          []PermissionRule
	PermHash       string
	FetchedAt      time.Time
}

// MatchPattern evaluates a case-insensitive comma-separated glob pattern against value.
// Supports "*" (all), wildcard globs ("hc*", "Claim*", "*Bill*"), single-char "?",
// character classes "[a-z]", and comma-separated lists ("Claim*,Policy,Subscriber").
func MatchPattern(pattern, value string) bool {
	p := strings.ToLower(strings.TrimSpace(pattern))
	v := strings.ToLower(strings.TrimSpace(value))
	if p == "" || v == "" {
		return false
	}
	if p == "*" {
		return true
	}
	for _, rawTok := range strings.Split(p, ",") {
		tok := strings.TrimSpace(rawTok)
		if tok == "" {
			continue
		}
		if tok == "*" {
			return true
		}
		if matched, err := path.Match(tok, v); err == nil && matched {
			return true
		}
	}
	return false
}

// ValidatePattern verifies that a module or entity pattern is non-empty and every
// comma-separated glob token has valid syntax for path.Match.
func ValidatePattern(pattern string) error {
	p := strings.TrimSpace(pattern)
	if p == "" {
		return fmt.Errorf("pattern cannot be empty")
	}
	validCount := 0
	for _, rawTok := range strings.Split(p, ",") {
		tok := strings.TrimSpace(rawTok)
		if tok == "" {
			continue
		}
		validCount++
		if _, err := path.Match(tok, ""); err != nil {
			return fmt.Errorf("invalid glob token %q: %w", tok, err)
		}
	}
	if validCount == 0 {
		return fmt.Errorf("pattern must contain at least one token")
	}
	return nil
}

// Allows returns true if any rule in ep matches (module, entity) and grants action.
func (ep *EffectivePermissions) Allows(module, entity string, action AuthzAction) bool {
	if ep == nil || len(ep.Rules) == 0 {
		return false
	}
	for _, r := range ep.Rules {
		if !MatchPattern(r.Module, module) || !MatchPattern(r.Entity, entity) {
			continue
		}
		switch action {
		case ActionRead:
			if r.CanRead {
				return true
			}
		case ActionCreate:
			if r.CanCreate {
				return true
			}
		case ActionUpdate:
			if r.CanUpdate {
				return true
			}
		case ActionDelete:
			if r.CanDelete {
				return true
			}
		}
	}
	return false
}

// AllowedActions returns the ordered slice of permitted actions for (module, entity).
func (ep *EffectivePermissions) AllowedActions(module, entity string) []string {
	var out []string
	for _, act := range []AuthzAction{ActionRead, ActionCreate, ActionUpdate, ActionDelete} {
		if ep.Allows(module, entity, act) {
			out = append(out, string(act))
		}
	}
	return out
}

// ComputePermHash computes a deterministic SHA-256 digest over a slice of PermissionRules.
func ComputePermHash(rules []PermissionRule) string {
	lines := make([]string, len(rules))
	for i, r := range rules {
		lines[i] = fmt.Sprintf("%s|%s|%t|%t|%t|%t",
			strings.ToLower(strings.TrimSpace(r.Module)),
			strings.ToLower(strings.TrimSpace(r.Entity)),
			r.CanRead, r.CanCreate, r.CanUpdate, r.CanDelete,
		)
	}
	sort.Strings(lines)
	sum := sha256.Sum256([]byte(strings.Join(lines, "\n")))
	return hex.EncodeToString(sum[:])
}

// InvalidateAuthzCache clears cached permissions for all users in the specified tenant.
func InvalidateAuthzCache(mnemonic string) {
	prefix := strings.ToLower(strings.TrimSpace(mnemonic)) + "|"
	if prefix == "|" {
		return
	}
	authzCacheMu.Lock()
	for k := range authzCache {
		if strings.HasPrefix(k, prefix) {
			delete(authzCache, k)
		}
	}
	authzCacheMu.Unlock()
}

// InvalidateUserAuthzCache clears cached permissions for a specific user in a tenant.
func InvalidateUserAuthzCache(mnemonic, userID string) {
	key := authzCacheKey(mnemonic, userID)
	authzCacheMu.Lock()
	delete(authzCache, key)
	authzCacheMu.Unlock()
}

// SetCachedPermissionsForTest seeds the in-memory permissions cache (intended for unit tests).
func SetCachedPermissionsForTest(mnemonic, userID string, rules []PermissionRule) *EffectivePermissions {
	ep := &EffectivePermissions{
		TenantMnemonic: strings.ToLower(strings.TrimSpace(mnemonic)),
		UserID:         strings.TrimSpace(userID),
		Rules:          rules,
		PermHash:       ComputePermHash(rules),
		FetchedAt:      time.Now(),
	}
	authzCacheMu.Lock()
	authzCache[authzCacheKey(mnemonic, userID)] = ep
	authzCacheMu.Unlock()
	return ep
}

// GetEffectivePermissions returns cached or DB-resolved entity permissions for the caller.
func GetEffectivePermissions(ctx context.Context) (*EffectivePermissions, core.Err) {
	mnemonic := resolveAuthzTenantMnemonic(ctx)
	if mnemonic == "" {
		return nil, core.AsErr(core.ErrSystem, "tenant config missing for RBAC evaluation")
	}
	userID, hasUser := core.GetUserId(ctx)
	if !hasUser || strings.TrimSpace(userID) == "" {
		return nil, core.AsErr(core.ErrAuthorization, "user identity missing for RBAC evaluation")
	}

	key := authzCacheKey(mnemonic, userID)
	authzCacheMu.RLock()
	cached := authzCache[key]
	authzCacheMu.RUnlock()
	if cached != nil && time.Since(cached.FetchedAt) < authzCacheTTL {
		return cached, nil
	}

	ep, cerr := loadEffectivePermissionsFromDB(ctx, mnemonic, userID)
	if cerr != nil {
		return nil, cerr
	}
	authzCacheMu.Lock()
	authzCache[key] = ep
	authzCacheMu.Unlock()
	return ep, nil
}

// ResolveAuthUserType classifies the caller in ctx into SYS, TENANT_ADMIN, SELFCARE, or STAFF.
func ResolveAuthUserType(ctx context.Context) AuthUserType {
	if core.IsSelfCareContext(ctx) {
		return UserTypeSelfCare
	}
	userID, _ := core.GetUserId(ctx)
	userID = strings.TrimSpace(userID)
	_, hasSysCfg := core.GetSystemConfig(ctx)
	if userID == "" {
		if hasSysCfg {
			return UserTypeSys
		}
		return UserTypeStaff
	}
	if strings.EqualFold(userID, core.GetSysUserId()) || (hasSysCfg && strings.HasPrefix(strings.ToLower(userID), "sys")) {
		return UserTypeSys
	}
	mnemonic := resolveAuthzTenantMnemonic(ctx)
	if core.IsTenantAdminUser(userID, mnemonic) {
		return UserTypeTenantAdmin
	}
	return UserTypeStaff
}

// ResolveAuthChannel returns the explicit AuthChannel carried on ctx, or infers a safe default:
// self-care contexts map to ChannelSelfCare, system actors map to ChannelInternal, and all other
// callers default to ChannelApp so business-plane RBAC is never skipped implicitly.
func ResolveAuthChannel(ctx context.Context) core.AuthChannel {
	if ch, ok := core.GetAuthChannel(ctx); ok {
		return ch
	}
	switch ResolveAuthUserType(ctx) {
	case UserTypeSelfCare:
		return core.ChannelSelfCare
	case UserTypeSys:
		return core.ChannelInternal
	default:
		return core.ChannelApp
	}
}

// IsAuthzExempted evaluates the declarative exemption policy for staff RolePermission RBAC
// given the originating execution channel, classified userType, and target AuthzObject:
//
//  1. System & Internal Orchestration (userType == UserTypeSys || channel == ChannelInternal):
//     Exempted for all objects. Covers CLI/batch commands (managetenant, runbatch), lifecycle
//     hooks, trusted internal server helpers (such as self-service user preferences after JWT
//     verification), and self-care account registration.
//  2. Admin Plane & Built-in Tenant Administrator (channel == ChannelAdmin || userType == UserTypeTenantAdmin):
//     Exempted from entity RolePermission checks. Admin console routes are already locked at the
//     HTTP middleware boundary (validateAdminIdentityMiddleware) to the tenant administrator token.
//  3. Customer Self-Care Portal (channel == ChannelSelfCare && userType == UserTypeSelfCare):
//     Exempted from staff RolePermission lookups only when a verified core.SelfCareScope is bound
//     on ctx; customer data isolation is enforced independently by self-care topology/hierarchy guards
//     in modules/selfscope* and thesvcs/self*. Requests carrying ChannelSelfCare without a valid
//     SelfCareScope are never exempted.
//  4. Standard Business Staff (channel == ChannelApp && userType == UserTypeStaff):
//     Never exempted; requests always evaluate RolePermission rules (in ENFORCE or AUDIT mode).
func IsAuthzExempted(ctx context.Context, channel core.AuthChannel, userType AuthUserType, obj AuthzObject) bool {
	_ = obj
	if userType == UserTypeSys || channel == core.ChannelInternal {
		return true
	}
	if channel == core.ChannelAdmin || userType == UserTypeTenantAdmin {
		return true
	}
	if channel == core.ChannelSelfCare && userType == UserTypeSelfCare && core.IsSelfCareContext(ctx) {
		return true
	}
	return false
}

// Authorize checks whether the current request identity may perform action on (module, entity).
// Respects IsAuthzExempted and TenantConfig.RBACMode ("enforce" | "audit").
func Authorize(ctx context.Context, module, entity string, action AuthzAction) core.Err {
	mod := strings.TrimSpace(module)
	ent := strings.TrimSpace(entity)
	if ent != "" && (mod == "" || strings.Contains(ent, ".")) {
		if _, _, tbl, err := ResolveForName(ent); err == nil && tbl != nil {
			if mod == "" {
				mod = tbl.SchemaName
			}
			ent = tbl.TypeName
		}
	}

	mode, _, userID, exempted := evaluateAuthzGate(ctx, AuthzObject{Module: mod, Entity: ent, Action: action})
	if exempted {
		return nil
	}

	perms, cerr := GetEffectivePermissions(ctx)
	if cerr != nil {
		if mode == core.RBAC_MODE_AUDIT {
			if logger != nil {
				logger.Warning(MODULE_NAME, "rbac.audit.eval_error", ctx, userID, string(action), mod, ent, cerr)
			}
			return nil
		}
		return core.AsErr(core.ErrAuthorization, "failed to evaluate permissions", cerr)
	}

	if perms.Allows(mod, ent, action) || isImplicitCoreReadAllowed(perms, mod, ent, action) {
		return nil
	}

	if mode == core.RBAC_MODE_AUDIT {
		if logger != nil {
			logger.Warning(MODULE_NAME, "rbac.audit.would_deny", ctx, userID, string(action), mod, ent)
		}
		return nil
	}
	return core.AsErr(core.ErrAuthorization, fmt.Sprintf("access denied: %s on %s.%s", action, mod, ent))
}

// EffectivePermissionsForSchema returns (perms, true) only when rbac_mode is "enforce"
// and the caller is a non-exempted business user. Used to filter /da/schema and DataTools.
func EffectivePermissionsForSchema(ctx context.Context) (*EffectivePermissions, bool) {
	mode, _, _, exempted := evaluateAuthzGate(ctx, AuthzObject{})
	if exempted || mode != core.RBAC_MODE_ENFORCE {
		return nil, false
	}
	perms, cerr := GetEffectivePermissions(ctx)
	if cerr != nil || perms == nil {
		return &EffectivePermissions{}, true
	}
	return perms, true
}

// ResolveTableAuthzTarget normalizes schema and entity type name for a dmodelcore.Table.
func ResolveTableAuthzTarget(tbl *dmodelcore.Table, fallbackModule string) (string, string) {
	if tbl == nil {
		return strings.TrimSpace(fallbackModule), ""
	}
	mod := strings.TrimSpace(tbl.SchemaName)
	if mod == "" {
		mod = strings.TrimSpace(fallbackModule)
	}
	ent := strings.TrimSpace(tbl.TypeName)
	if ent == "" && tbl.Type != nil {
		ent = tbl.Type.Name()
	}
	return mod, ent
}
