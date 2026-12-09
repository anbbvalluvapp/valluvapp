package modcore

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"math/big"
	"net/http"
	"strconv"
	"strings"
	"time"
	"valluvapp/core"
	"valluvapp/dmodelcore"
	"valluvapp/dmodels/coremodel"
	"valluvapp/modules"
	"valluvapp/persistence"
	"valluvapp/shared"
)

func invalidateTenantAuthzFromCtx(ctx context.Context) {
	if mnemonic, ok := core.GetTenantMnemonic(ctx); ok && mnemonic != "" {
		modules.InvalidateAuthzCache(mnemonic)
		return
	}
	if cfg, ok := core.GetTenantConfig(ctx); ok && cfg.Mnemonic != "" {
		modules.InvalidateAuthzCache(cfg.Mnemonic)
		return
	}
	if t, ok := core.GetValue(ctx, coremodel.TenantKey); ok && t.Mnemonic != "" {
		modules.InvalidateAuthzCache(t.Mnemonic)
	}
}

func (m *CoreModule) registerLifecycleHooks() {
	shared.RegisterDefaultTypedEntityHook[coremodel.Role](&roleLifecycleHook{module: m})
	shared.RegisterDefaultTypedEntityHook[coremodel.RolePermission](&rolePermissionLifecycleHook{module: m})
	shared.RegisterDefaultTypedEntityHook[coremodel.Address](&addressLifecycleHook{module: m})
	shared.RegisterDefaultTypedEntityHook[coremodel.ScopeGroup](&scopeGroupLifecycleHook{module: m})
	shared.RegisterDefaultTypedEntityHook[coremodel.UserRoleAssignment](&userRoleAssignmentLifecycleHook{module: m})
	shared.RegisterDefaultTypedEntityHook[coremodel.UserGroup](&userGroupLifecycleHook{module: m})
	shared.RegisterDefaultTypedEntityHook[coremodel.User](&userLifecycleHook{module: m})
	shared.RegisterDefaultTypedEntityHook[coremodel.UserPassword](&userPasswordLifecycleHook{module: m})
	shared.RegisterDefaultTypedEntityHook[coremodel.SelfCareUser](&selfCareUserLifecycleHook{module: m})
	shared.RegisterDefaultTypedEntityHook[coremodel.SelfCarePassword](&selfCarePasswordLifecycleHook{module: m})
	shared.RegisterDefaultTypedEntityHook[coremodel.ServiceRequest](&srLifecycleHook{module: m})
}

func fetchList[T any](m *CoreModule, ctx context.Context, path string, params map[string][]string) ([]*T, error) {
	reqParams := map[string][]string{"depth": {"1"}}
	for k, v := range params {
		reqParams[k] = v
	}
	depth := 1
	if v, ok := reqParams["depth"]; ok && len(v) > 0 {
		if d, err := strconv.Atoi(v[0]); err == nil && d >= 0 {
			depth = d
		}
	}
	resp := m.Execute(core.WithAuthChannel(ctx, core.ChannelInternal), &modules.Request{
		Path:         path,
		Method:       http.MethodGet,
		Params:       reqParams,
		HydrateDepth: depth,
	})
	if resp == nil || resp.StatusCode != http.StatusOK || resp.Payload == nil {
		if resp != nil && resp.Error != nil {
			return nil, resp.Error
		}
		return nil, fmt.Errorf("not found: %s", path)
	}
	payload := resp.Payload
	if paged, ok := payload.(*modules.PagedResult); ok && paged != nil {
		payload = paged.Records
	}
	items, _, err := modules.Extract[T](payload)
	return items, err
}

func fetchOne[T any](m *CoreModule, ctx context.Context, path string, params map[string][]string) (*T, error) {
	items, err := fetchList[T](m, ctx, path, params)
	if err != nil || len(items) == 0 {
		if err != nil {
			return nil, err
		}
		return nil, fmt.Errorf("not found: %s", path)
	}
	return items[0], nil
}

type roleLifecycleHook struct {
	shared.BaseTypedEntityHook[coremodel.Role]
	module *CoreModule
}

func (h *roleLifecycleHook) BeforeCreate(ctx context.Context, r *coremodel.Role) shared.Err {
	return h.validateAndNormalize(r)
}

func (h *roleLifecycleHook) BeforeUpdate(ctx context.Context, before *coremodel.Role, current *coremodel.Role) shared.Err {
	return h.validateAndNormalize(current)
}

func (h *roleLifecycleHook) validateAndNormalize(r *coremodel.Role) shared.Err {
	if r == nil {
		return nil
	}
	r.Category = strings.ToUpper(strings.TrimSpace(r.Category))
	r.Code = strings.ToUpper(strings.TrimSpace(r.Code))
	r.Name = strings.TrimSpace(r.Name)
	r.Description = strings.TrimSpace(r.Description)
	if r.Category == "" {
		r.Category = "SYSTEM"
	}
	if r.Code == "" {
		return core.AsErr(dmodelcore.ErrInvalidInput, "Role code cannot be empty")
	}
	if r.Name == "" {
		r.Name = r.Code
	}
	return nil
}

func (h *roleLifecycleHook) AfterCreate(ctx context.Context, _ *coremodel.Role, err shared.Err) {
	if err == nil {
		invalidateTenantAuthzFromCtx(ctx)
	}
}

func (h *roleLifecycleHook) AfterUpdate(ctx context.Context, _ *coremodel.Role, _ *coremodel.Role, err shared.Err) {
	if err == nil {
		invalidateTenantAuthzFromCtx(ctx)
	}
}

func (h *roleLifecycleHook) AfterDelete(ctx context.Context, _ *coremodel.Role, err shared.Err) {
	if err == nil {
		invalidateTenantAuthzFromCtx(ctx)
	}
}

type rolePermissionLifecycleHook struct {
	shared.BaseTypedEntityHook[coremodel.RolePermission]
	module *CoreModule
}

func (h *rolePermissionLifecycleHook) BeforeCreate(ctx context.Context, rp *coremodel.RolePermission) shared.Err {
	return h.validateAndNormalize(rp)
}

func (h *rolePermissionLifecycleHook) BeforeUpdate(ctx context.Context, _ *coremodel.RolePermission, current *coremodel.RolePermission) shared.Err {
	return h.validateAndNormalize(current)
}

func (h *rolePermissionLifecycleHook) validateAndNormalize(rp *coremodel.RolePermission) shared.Err {
	if rp == nil {
		return nil
	}
	rp.Module = strings.ToLower(strings.TrimSpace(rp.Module))
	rp.Entity = strings.TrimSpace(rp.Entity)
	if err := modules.ValidatePattern(rp.Module); err != nil {
		return core.AsErr(dmodelcore.ErrInvalidInput, fmt.Sprintf("invalid module pattern %q: %v", rp.Module, err))
	}
	if err := modules.ValidatePattern(rp.Entity); err != nil {
		return core.AsErr(dmodelcore.ErrInvalidInput, fmt.Sprintf("invalid entity pattern %q: %v", rp.Entity, err))
	}
	return nil
}

func (h *rolePermissionLifecycleHook) AfterCreate(ctx context.Context, _ *coremodel.RolePermission, err shared.Err) {
	if err == nil {
		invalidateTenantAuthzFromCtx(ctx)
	}
}

func (h *rolePermissionLifecycleHook) AfterUpdate(ctx context.Context, _ *coremodel.RolePermission, _ *coremodel.RolePermission, err shared.Err) {
	if err == nil {
		invalidateTenantAuthzFromCtx(ctx)
	}
}

func (h *rolePermissionLifecycleHook) AfterDelete(ctx context.Context, _ *coremodel.RolePermission, err shared.Err) {
	if err == nil {
		invalidateTenantAuthzFromCtx(ctx)
	}
}

func normalizeCSVUpper(raw string) string {
	if strings.TrimSpace(raw) == "" {
		return ""
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	seen := make(map[string]bool, len(parts))
	for _, p := range parts {
		v := strings.ToUpper(strings.TrimSpace(p))
		if v != "" && !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	return strings.Join(out, ",")
}

func validateAndNormalizeSex(sex string) (string, shared.Err) {
	s := strings.ToUpper(strings.TrimSpace(sex))
	if s == "" {
		return "", nil
	}
	switch s {
	case coremodel.SexMale, coremodel.SexFemale, coremodel.SexThird:
		return s, nil
	default:
		return "", core.AsErr(dmodelcore.ErrInvalidInput, "Sex must be M (Male), F (Female), or T (Third)")
	}
}

type addressLifecycleHook struct {
	shared.BaseTypedEntityHook[coremodel.Address]
	module *CoreModule
}

func (h *addressLifecycleHook) BeforeCreate(ctx context.Context, a *coremodel.Address) shared.Err {
	return h.validateAndNormalize(a)
}

func (h *addressLifecycleHook) BeforeUpdate(ctx context.Context, before *coremodel.Address, current *coremodel.Address) shared.Err {
	return h.validateAndNormalize(current)
}

func (h *addressLifecycleHook) validateAndNormalize(a *coremodel.Address) shared.Err {
	if a == nil {
		return nil
	}
	a.AddressType = strings.ToUpper(strings.TrimSpace(a.AddressType))
	if a.AddressType == "" {
		a.AddressType = "PRIMARY"
	}
	if a.AddressType == "PRIMARY" {
		a.IsPrimary = true
	}
	a.State = strings.ToUpper(strings.TrimSpace(a.State))
	a.Country = strings.ToUpper(strings.TrimSpace(a.Country))
	a.City = strings.TrimSpace(a.City)
	a.District = strings.TrimSpace(a.District)
	a.PostalCode = strings.TrimSpace(a.PostalCode)
	return nil
}

type scopeGroupLifecycleHook struct {
	shared.BaseTypedEntityHook[coremodel.ScopeGroup]
	module *CoreModule
}

func (h *scopeGroupLifecycleHook) BeforeCreate(ctx context.Context, sg *coremodel.ScopeGroup) shared.Err {
	return h.validateAndNormalize(sg)
}

func (h *scopeGroupLifecycleHook) BeforeUpdate(ctx context.Context, before *coremodel.ScopeGroup, current *coremodel.ScopeGroup) shared.Err {
	return h.validateAndNormalize(current)
}

func (h *scopeGroupLifecycleHook) validateAndNormalize(sg *coremodel.ScopeGroup) shared.Err {
	if sg == nil {
		return nil
	}
	sg.Kind = strings.ToUpper(strings.TrimSpace(sg.Kind))
	sg.Code = strings.ToUpper(strings.TrimSpace(sg.Code))
	sg.Name = strings.TrimSpace(sg.Name)
	if sg.Kind == "" {
		sg.Kind = "REGION"
	}
	if sg.Code == "" {
		return core.AsErr(dmodelcore.ErrInvalidInput, "ScopeGroup code cannot be empty")
	}
	if sg.Name == "" {
		sg.Name = sg.Code
	}
	sg.States = normalizeCSVUpper(sg.States)
	sg.Cities = normalizeCSVUpper(sg.Cities)
	sg.Branches = normalizeCSVUpper(sg.Branches)
	sg.Facilities = normalizeCSVUpper(sg.Facilities)
	return nil
}

type userRoleAssignmentLifecycleHook struct {
	shared.BaseTypedEntityHook[coremodel.UserRoleAssignment]
	module *CoreModule
}

func (h *userRoleAssignmentLifecycleHook) BeforeCreate(ctx context.Context, ura *coremodel.UserRoleAssignment) shared.Err {
	return h.validateAndNormalize(ura)
}

func (h *userRoleAssignmentLifecycleHook) BeforeUpdate(ctx context.Context, before *coremodel.UserRoleAssignment, current *coremodel.UserRoleAssignment) shared.Err {
	return h.validateAndNormalize(current)
}

func (h *userRoleAssignmentLifecycleHook) validateAndNormalize(ura *coremodel.UserRoleAssignment) shared.Err {
	if ura == nil {
		return nil
	}
	mode := strings.ToUpper(strings.TrimSpace(ura.ScopeMode))
	if mode == "" {
		mode = coremodel.ScopeModeAny
	}
	switch mode {
	case coremodel.ScopeModeAny, coremodel.ScopeModeOps, coremodel.ScopeModeParty:
		ura.ScopeMode = mode
	default:
		return core.AsErr(dmodelcore.ErrInvalidInput, "ScopeMode must be ANY, OPS, or PARTY")
	}
	ura.States = normalizeCSVUpper(ura.States)
	ura.Branches = normalizeCSVUpper(ura.Branches)
	ura.Facilities = normalizeCSVUpper(ura.Facilities)
	return nil
}

func (h *userRoleAssignmentLifecycleHook) AfterCreate(ctx context.Context, _ *coremodel.UserRoleAssignment, err shared.Err) {
	if err == nil {
		invalidateTenantAuthzFromCtx(ctx)
	}
}

func (h *userRoleAssignmentLifecycleHook) AfterUpdate(ctx context.Context, _ *coremodel.UserRoleAssignment, _ *coremodel.UserRoleAssignment, err shared.Err) {
	if err == nil {
		invalidateTenantAuthzFromCtx(ctx)
	}
}

func (h *userRoleAssignmentLifecycleHook) AfterDelete(ctx context.Context, _ *coremodel.UserRoleAssignment, err shared.Err) {
	if err == nil {
		invalidateTenantAuthzFromCtx(ctx)
	}
}

type userGroupLifecycleHook struct {
	shared.BaseTypedEntityHook[coremodel.UserGroup]
	module *CoreModule
}

func (h *userGroupLifecycleHook) BeforeCreate(ctx context.Context, ug *coremodel.UserGroup) shared.Err {
	return h.validateAndNormalize(ctx, ug)
}

func (h *userGroupLifecycleHook) BeforeUpdate(ctx context.Context, before *coremodel.UserGroup, current *coremodel.UserGroup) shared.Err {
	return h.validateAndNormalize(ctx, current)
}

func (h *userGroupLifecycleHook) validateAndNormalize(ctx context.Context, ug *coremodel.UserGroup) shared.Err {
	if ug == nil {
		return nil
	}
	ug.Code = strings.ToUpper(strings.TrimSpace(ug.Code))
	ug.Name = strings.TrimSpace(ug.Name)
	ug.Description = strings.TrimSpace(ug.Description)
	ug.AssignmentStrategy = strings.ToUpper(strings.TrimSpace(ug.AssignmentStrategy))
	if ug.AssignmentStrategy == "" {
		ug.AssignmentStrategy = coremodel.GroupStrategySelfAssign
	}
	if ug.AssignmentStrategy != coremodel.GroupStrategySelfAssign && ug.AssignmentStrategy != coremodel.GroupStrategyRandom {
		return core.AsErr(dmodelcore.ErrInvalidInput, fmt.Sprintf("AssignmentStrategy must be %s or %s", coremodel.GroupStrategySelfAssign, coremodel.GroupStrategyRandom))
	}
	if ug.Manager != nil {
		if ug.Manager.Id > 0 {
			u, err := h.module.findActiveUserById(ctx, ug.Manager.Id)
			if err != nil || u == nil {
				return core.AsErr(dmodelcore.ErrInvalidInput, fmt.Sprintf("Manager user #%d does not match an active user in this tenant", ug.Manager.Id))
			}
			ug.Manager = u
		} else if strings.TrimSpace(ug.Manager.UserId) != "" {
			u, err := h.module.findActiveUserByUserId(ctx, ug.Manager.UserId)
			if err != nil || u == nil {
				return core.AsErr(dmodelcore.ErrInvalidInput, fmt.Sprintf("Manager UserId %q does not match an active user in this tenant", ug.Manager.UserId))
			}
			ug.Manager = u
		}
	}
	return nil
}

type userLifecycleHook struct {
	shared.BaseTypedEntityHook[coremodel.User]
	module *CoreModule
}

func (h *userLifecycleHook) BeforeCreate(ctx context.Context, u *coremodel.User) shared.Err {
	if u == nil {
		return nil
	}
	if sex, cerr := validateAndNormalizeSex(u.Sex); cerr != nil {
		return cerr
	} else {
		u.Sex = sex
	}
	mnemonic, _ := core.GetTenantMnemonic(ctx)
	if mnemonic == "" {
		if t, ok := core.GetValue(ctx, coremodel.TenantKey); ok {
			mnemonic = t.Mnemonic
		}
	}
	cfg, _ := core.GetTenantConfig(ctx)
	isSSO := cfg.GetAuthMode() == core.AUTH_MODE_OIDC
	if (!isSSO || core.IsTenantAdminUser(u.UserId, mnemonic)) && len(u.Passwords) == 0 {
		return core.AsErr(dmodelcore.ErrInvalidInput, "Passwords is mandatory")
	}
	if len(u.Roles) == 0 {
		roleCode := coremodel.UserRoleUser
		if mnemonic != "" && strings.EqualFold(u.UserId, mnemonic) {
			roleCode = coremodel.UserRoleAdmin
		}
		u.Roles = []*coremodel.Role{{Category: "SYSTEM", Code: roleCode, Name: roleCode}}
	}
	return h.resolveRoles(ctx, u)
}

func (h *userLifecycleHook) BeforeUpdate(ctx context.Context, before *coremodel.User, current *coremodel.User) shared.Err {
	if current != nil {
		if len(current.Passwords) > 0 {
			for _, p := range current.Passwords {
				if p != nil && p.Id == 0 {
					return core.AsErr(dmodelcore.ErrInvalidInput, "Passwords must be rotated via /admin/set-password or /creds/change-password")
				}
			}
		}
		if sex, cerr := validateAndNormalizeSex(current.Sex); cerr != nil {
			return cerr
		} else {
			current.Sex = sex
		}
	}
	return h.resolveRoles(ctx, current)
}

func (h *userLifecycleHook) resolveRoles(ctx context.Context, u *coremodel.User) shared.Err {
	if u == nil || len(u.Roles) == 0 {
		return nil
	}
	actor, ok := core.GetUserId(ctx)
	if !ok || strings.TrimSpace(actor) == "" {
		actor = core.GetSysUserId()
	}
	tenant, _ := core.GetValue(ctx, coremodel.TenantKey)
	for i, r := range u.Roles {
		if r == nil || r.Id > 0 {
			continue
		}
		code := strings.ToUpper(strings.TrimSpace(r.Code))
		if code == "" {
			continue
		}
		if existing, err := fetchOne[coremodel.Role](h.module, ctx, "r/Code="+code, nil); err == nil && existing != nil {
			u.Roles[i] = existing
			continue
		}
		cat := strings.ToUpper(strings.TrimSpace(r.Category))
		if cat == "" {
			cat = "SYSTEM"
		}
		name := strings.TrimSpace(r.Name)
		if name == "" {
			name = code
		}
		desc := strings.TrimSpace(r.Description)
		if newRole, nerr := dmodelcore.New(actor, func(nr *coremodel.Role) core.Err {
			nr.Category = cat
			nr.Code = code
			nr.Name = name
			nr.Description = desc
			nr.Tenant = &tenant
			nr.Since = time.Now().UTC()
			return nil
		}); nerr == nil && newRole != nil {
			u.Roles[i] = newRole
		}
	}
	return nil
}

func (h *userLifecycleHook) AfterCreate(ctx context.Context, _ *coremodel.User, err shared.Err) {
	if err == nil {
		invalidateTenantAuthzFromCtx(ctx)
	}
}

func (h *userLifecycleHook) AfterUpdate(ctx context.Context, _ *coremodel.User, _ *coremodel.User, err shared.Err) {
	if err == nil {
		invalidateTenantAuthzFromCtx(ctx)
	}
}

func (h *userLifecycleHook) AfterDelete(ctx context.Context, u *coremodel.User, err shared.Err) {
	if err != nil || u == nil || u.Id == 0 {
		return
	}
	invalidateTenantAuthzFromCtx(ctx)
	_ = h.module.deactivateUserGroupMemberships(ctx, u.Id)
	_, _, _ = h.module.transferUserOpenRequests(ctx, u, nil, 0, fmt.Sprintf("Automatic reassignment following deactivation of user %s", u.UserId))
}

type userPasswordLifecycleHook struct {
	shared.BaseTypedEntityHook[coremodel.UserPassword]
	module *CoreModule
}

func normalizePasswordDates(ctx context.Context, since time.Time, till *time.Time) (time.Time, *time.Time, shared.Err) {
	today := core.ToDate(time.Now().UTC())
	if since.IsZero() {
		since = today
	} else {
		since = core.ToDate(since.UTC())
	}

	validityDays := core.ResolvePasswordValidityDays(ctx)
	tillAnchor := since
	if today.After(tillAnchor) {
		tillAnchor = today
	}
	maxTill := tillAnchor.AddDate(0, 0, validityDays)
	if till == nil || till.IsZero() {
		return since, &maxTill, nil
	}
	tillDate := core.ToDate(till.UTC())
	if tillDate.Before(since) {
		return since, till, core.AsErr(dmodelcore.ErrInvalidInput, "Password expiry date (Till) cannot be before Since date")
	}
	if tillDate.After(maxTill) {
		tillDate = maxTill
	}
	return since, &tillDate, nil
}

// normalizePasswordWindow applies tenant password validity rules purely in memory
// (used both when creating a brand-new User with an inline initial password and
// during transactional rotation in CoreModule.handleSetUserPassword).
func normalizePasswordWindow(ctx context.Context, up *coremodel.UserPassword) shared.Err {
	if up == nil {
		return nil
	}
	s, t, err := normalizePasswordDates(ctx, up.Since, up.Till)
	if err != nil {
		return err
	}
	up.Since = s
	up.Till = t
	return nil
}

func (h *userPasswordLifecycleHook) BeforeCreate(ctx context.Context, up *coremodel.UserPassword) shared.Err {
	return normalizePasswordWindow(ctx, up)
}

type selfCareUserLifecycleHook struct {
	shared.BaseTypedEntityHook[coremodel.SelfCareUser]
	module *CoreModule
}

func (h *selfCareUserLifecycleHook) BeforeCreate(ctx context.Context, scu *coremodel.SelfCareUser) shared.Err {
	if scu == nil {
		return nil
	}
	cfg, hasCfg := core.GetTenantConfig(ctx)
	if !hasCfg || cfg.SelfCare == nil || !cfg.SelfCare.IsEnabled() {
		return core.AsErr(ErrAuthorization, "Self-care portal is not enabled for this tenant")
	}
	scu.LoginId = strings.TrimSpace(scu.LoginId)
	scu.FirstName = strings.TrimSpace(scu.FirstName)
	scu.LastName = strings.TrimSpace(scu.LastName)
	scu.Email = strings.TrimSpace(scu.Email)
	scu.RootModule = strings.ToLower(strings.TrimSpace(scu.RootModule))
	scu.RootEntity = strings.TrimSpace(scu.RootEntity)
	if scu.LoginId == "" {
		return core.AsErr(dmodelcore.ErrInvalidInput, "LoginId is required")
	}
	if core.IsTenantAdminUser(scu.LoginId, cfg.Mnemonic) || strings.HasPrefix(strings.ToLower(scu.LoginId), "sys") {
		return core.AsErr(dmodelcore.ErrInvalidInput, "Reserved LoginId cannot be used for self-care accounts")
	}
	if !strings.EqualFold(scu.RootModule, cfg.SelfCare.RootModule) || !strings.EqualFold(scu.RootEntity, cfg.SelfCare.RootEntity) {
		return core.AsErr(dmodelcore.ErrInvalidInput, fmt.Sprintf("SelfCareUser root must match configured %s.%s", cfg.SelfCare.RootModule, cfg.SelfCare.RootEntity))
	}
	if scu.RootEntityId == 0 {
		return core.AsErr(dmodelcore.ErrInvalidInput, "RootEntityId is required")
	}
	if len(scu.Passwords) == 0 {
		return core.AsErr(dmodelcore.ErrInvalidInput, "Passwords is mandatory")
	}
	return nil
}

func (h *selfCareUserLifecycleHook) BeforeUpdate(ctx context.Context, _ *coremodel.SelfCareUser, current *coremodel.SelfCareUser) shared.Err {
	if current != nil && len(current.Passwords) > 0 {
		for _, p := range current.Passwords {
			if p != nil && p.Id == 0 {
				return core.AsErr(dmodelcore.ErrInvalidInput, "Passwords must be rotated via /admin/set-password or /sc/change-password")
			}
		}
	}
	return nil
}

type selfCarePasswordLifecycleHook struct {
	shared.BaseTypedEntityHook[coremodel.SelfCarePassword]
	module *CoreModule
}

func normalizeSelfCarePasswordWindow(ctx context.Context, scp *coremodel.SelfCarePassword) shared.Err {
	if scp == nil {
		return nil
	}
	s, t, err := normalizePasswordDates(ctx, scp.Since, scp.Till)
	if err != nil {
		return err
	}
	scp.Since = s
	scp.Till = t
	return nil
}

func (h *selfCarePasswordLifecycleHook) BeforeCreate(ctx context.Context, scp *coremodel.SelfCarePassword) shared.Err {
	return normalizeSelfCarePasswordWindow(ctx, scp)
}

func parseOptionalDateStr(raw string) (*time.Time, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil, nil
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		d := core.ToDate(t.UTC())
		return &d, nil
	}
	if t, err := time.Parse(time.DateOnly, s); err == nil {
		d := core.ToDate(t.UTC())
		return &d, nil
	}
	return nil, fmt.Errorf("invalid date %q", raw)
}

func (m *CoreModule) findActiveSelfCareUserById(ctx context.Context, id uint64) (*coremodel.SelfCareUser, error) {
	if id == 0 {
		return nil, fmt.Errorf("invalid self-care user id")
	}
	return fetchOne[coremodel.SelfCareUser](m, ctx, fmt.Sprintf("scu/%d", id), nil)
}

// handleSetAccountPassword atomically end-dates prior active/open-ended password rows and inserts the
// new UserPassword (isSelfCare=false) or SelfCarePassword (isSelfCare=true) row in one DB transaction.
// Both self-service ChangePassword and admin /set-password flows route through this handler;
// salted hash non-reuse against recent history is enforced before hashing in modules/passwordp.go.
func (m *CoreModule) handleSetAccountPassword(ctx context.Context, req *modules.Request, isSelfCare bool) *modules.Response {
	if isSelfCare {
		if cfg, hasCfg := core.GetTenantConfig(ctx); !hasCfg || cfg.SelfCare == nil || !cfg.SelfCare.IsEnabled() {
			return modules.CreateResponse(http.StatusForbidden, core.AsErr(ErrAuthorization, "Self-care portal is not enabled for this tenant"))
		}
	}
	if req == nil || len(req.Body) == 0 {
		return modules.CreateResponse(http.StatusBadRequest, core.AsErr(dmodelcore.ErrInvalidInput, "empty password payload"))
	}

	var payload struct {
		User struct {
			Id uint64 `json:"Id"`
		} `json:"User"`
		SelfCareUser struct {
			Id uint64 `json:"Id"`
		} `json:"SelfCareUser"`
		PasswordHash string `json:"PasswordHash"`
		Since        string `json:"Since"`
		Till         string `json:"Till"`
	}
	if err := json.Unmarshal(req.Body, &payload); err != nil {
		return modules.CreateResponse(http.StatusBadRequest, core.AsErr(dmodelcore.ErrInvalidInput, fmt.Sprintf("invalid password payload: %v", err)))
	}

	ownerID := payload.User.Id
	ownerFieldName := "User.Id"
	ownerFKAttr := "UserId"
	pwdEntityName := "UserPassword"
	if isSelfCare {
		ownerID = payload.SelfCareUser.Id
		ownerFieldName = "SelfCareUser.Id"
		ownerFKAttr = "SelfCareUserId"
		pwdEntityName = "SelfCarePassword"
	}
	hash := strings.TrimSpace(payload.PasswordHash)
	if ownerID == 0 || hash == "" {
		return modules.CreateResponse(http.StatusBadRequest, core.AsErr(dmodelcore.ErrInvalidInput, fmt.Sprintf("%s and PasswordHash are required", ownerFieldName)))
	}

	sinceDate, err := parseOptionalDateStr(payload.Since)
	if err != nil {
		return modules.CreateResponse(http.StatusBadRequest, core.AsErr(dmodelcore.ErrInvalidInput, err.Error()))
	}
	tillDate, err := parseOptionalDateStr(payload.Till)
	if err != nil {
		return modules.CreateResponse(http.StatusBadRequest, core.AsErr(dmodelcore.ErrInvalidInput, err.Error()))
	}

	tenant, tok := modules.ResolveTenant(ctx)
	if !tok || tenant.GetId() == 0 {
		return modules.CreateResponse(http.StatusInternalServerError, core.AsErr(core.ErrSystem, "tenant context missing"))
	}

	if isSelfCare {
		targetSCU, uerr := m.findActiveSelfCareUserById(ctx, ownerID)
		if uerr != nil || targetSCU == nil {
			return modules.CreateResponse(http.StatusNotFound, core.AsErr(dmodelcore.ErrInvalidInput, fmt.Sprintf("active self-care user #%d not found", ownerID)))
		}
		ownerID = targetSCU.Id
	} else {
		targetUser, uerr := m.findActiveUserById(ctx, ownerID)
		if uerr != nil || targetUser == nil {
			return modules.CreateResponse(http.StatusNotFound, core.AsErr(dmodelcore.ErrInvalidInput, fmt.Sprintf("active user #%d not found", ownerID)))
		}
		ownerID = targetUser.Id
	}

	dbctx, cerr := persistence.GetDatabase(ctx)
	if cerr != nil || dbctx == nil || dbctx.DB == nil {
		return modules.CreateResponse(http.StatusInternalServerError, core.AsErr(core.ErrSystem, "database unavailable"))
	}
	table := m.GetEntityDefinition(pwdEntityName)
	if table == nil {
		return modules.CreateResponse(http.StatusInternalServerError, core.AsErr(core.ErrSystem, fmt.Sprintf("%s table definition not found", pwdEntityName)))
	}

	actor := core.ResolveActor(ctx)
	tenantCopy := tenant

	var newPwdModel any
	var normalizedSince time.Time
	if isSelfCare {
		scuRef := &coremodel.SelfCareUser{}
		scuRef.Id = ownerID
		newSCP, nerr := dmodelcore.New(actor, func(scp *coremodel.SelfCarePassword) core.Err {
			scp.Tenant = &tenantCopy
			scp.SelfCareUser = scuRef
			scp.PasswordHash = hash
			if sinceDate != nil {
				scp.Since = *sinceDate
			}
			if tillDate != nil {
				scp.Till = tillDate
			}
			return nil
		})
		if nerr != nil || newSCP == nil {
			return modules.CreateResponse(http.StatusBadRequest, nerr)
		}
		if werr := normalizeSelfCarePasswordWindow(ctx, newSCP); werr != nil {
			return modules.CreateResponse(core.ResolveHttpStatus(werr.Code()), werr)
		}
		normalizedSince = newSCP.Since
		newPwdModel = newSCP
	} else {
		userRef := &coremodel.User{}
		userRef.Id = ownerID
		newUP, nerr := dmodelcore.New(actor, func(up *coremodel.UserPassword) core.Err {
			up.Tenant = &tenantCopy
			up.User = userRef
			up.PasswordHash = hash
			if sinceDate != nil {
				up.Since = *sinceDate
			}
			if tillDate != nil {
				up.Till = tillDate
			}
			return nil
		})
		if nerr != nil || newUP == nil {
			return modules.CreateResponse(http.StatusBadRequest, nerr)
		}
		if werr := normalizePasswordWindow(ctx, newUP); werr != nil {
			return modules.CreateResponse(core.ResolveHttpStatus(werr.Code()), werr)
		}
		normalizedSince = newUP.Since
		newPwdModel = newUP
	}

	tx, txErr := dbctx.DB.BeginTx(ctx, nil)
	if txErr != nil {
		return modules.CreateResponse(http.StatusInternalServerError, core.AsErr(core.ErrSystem, txErr))
	}
	defer tx.Rollback()
	for _, stmt := range dbctx.Dialect.GetInitCommands(ctx) {
		_, _ = tx.ExecContext(ctx, stmt)
	}

	sinceCol := dbctx.Dialect.QuoteIdentifier(dmodelcore.ToSnakeCase(core.SINCE_ATTR_NAME))
	tillCol := dbctx.Dialect.QuoteIdentifier(dmodelcore.ToSnakeCase(core.TILL_ATTR_NAME))
	tenantCol := dbctx.Dialect.QuoteIdentifier(dmodelcore.GetTenantColName())
	ownerCol := dbctx.Dialect.QuoteIdentifier(dmodelcore.ToSnakeCase(ownerFKAttr))

	// End-date prior active/open-ended password rows in the same transaction, clamping with CASE WHEN
	// since > endDate THEN since ELSE endDate END so same-day rotations never invert (till < since).
	endDate := normalizedSince.AddDate(0, 0, -1)
	updateSets := []string{
		fmt.Sprintf("%s = CASE WHEN %s > %s THEN %s ELSE %s END",
			tillCol, sinceCol, dbctx.Dialect.Placeholder(1), sinceCol, dbctx.Dialect.Placeholder(2)),
	}
	updateWhere := fmt.Sprintf(
		"%s = %s AND %s = %s AND (%s IS NULL OR %s >= %s)",
		tenantCol, dbctx.Dialect.Placeholder(3),
		ownerCol, dbctx.Dialect.Placeholder(4),
		tillCol, tillCol, dbctx.Dialect.Placeholder(5),
	)
	updateSQL := dbctx.Dialect.BuildUpdate(table.FullTableName(), updateSets, updateWhere)
	if _, uerr := tx.ExecContext(ctx, updateSQL, endDate, endDate, tenant.GetId(), ownerID, normalizedSince); uerr != nil {
		return modules.CreateResponse(http.StatusInternalServerError, core.AsErr(core.ErrSystem, fmt.Sprintf("failed to end-date prior passwords: %v", uerr)))
	}

	insSQL, insArgs, berr := dbctx.Engine.BuildInsertQuery(ctx, m.GetSchema(), newPwdModel)
	if berr != nil {
		return modules.CreateResponse(http.StatusInternalServerError, core.AsErr(core.ErrSystem, berr))
	}
	op := persistence.SQLOperation{
		TableName: table.FullTableName(),
		Query:     insSQL,
		Args:      insArgs,
		Model:     newPwdModel,
	}
	if eerr := dbctx.Dialect.ExecuteOperation(ctx, tx, op, m.GetSchema()); eerr != nil {
		return modules.CreateResponse(http.StatusInternalServerError, core.AsErr(core.ErrSystem, eerr))
	}

	if err := tx.Commit(); err != nil {
		return modules.CreateResponse(http.StatusInternalServerError, core.AsErr(core.ErrSystem, err))
	}
	return modules.CreateResponse(http.StatusCreated, newPwdModel)
}

type srLifecycleHook struct {
	shared.BaseTypedEntityHook[coremodel.ServiceRequest]
	module *CoreModule
}

func (h *srLifecycleHook) BeforeCreate(ctx context.Context, sr *coremodel.ServiceRequest) shared.Err {
	if sr == nil {
		return nil
	}
	var auditLines []string

	// 1. Resolve explicit AssignedGroup and AssignedUser first
	groupId := getGroupId(sr.AssignedGroup)
	if groupId == 0 && sr.AssignedGroup != nil && strings.TrimSpace(sr.AssignedGroup.Code) != "" {
		if g, err := h.module.findActiveGroupByCode(ctx, sr.AssignedGroup.Code); err == nil && g != nil {
			sr.AssignedGroup = g
			groupId = g.Id
		}
	}

	userId := getUserIdPK(sr.AssignedUser)
	if userId == 0 && sr.AssignedUser != nil && strings.TrimSpace(sr.AssignedUser.UserId) != "" {
		if u, err := h.module.findActiveUserByUserId(ctx, sr.AssignedUser.UserId); err == nil && u != nil {
			sr.AssignedUser = u
			userId = u.Id
		}
	}

	// Only invoke AI Triage when neither a group nor a direct assignee was specified
	if groupId == 0 && userId == 0 {
		groups, err := h.module.listActiveGroups(ctx)
		if err == nil && len(groups) > 0 {
			candidates := make([]modules.GroupCandidate, 0, len(groups))
			for _, g := range groups {
				candidates = append(candidates, modules.GroupCandidate{
					Id:          g.Id,
					Code:        g.Code,
					Name:        g.Name,
					Description: g.Description,
				})
			}
			catName, subCatName := h.module.resolveCategoryNames(ctx, sr)
			triageRes, terr := modules.TriageServiceRequest(ctx, modules.SRTriageInput{
				Kind:           sr.Kind,
				Severity:       sr.Severity,
				Priority:       sr.Priority,
				Category:       catName,
				SubCategory:    subCatName,
				EntityTypeName: sr.EntityTypeName,
				Title:          sr.Title,
				Description:    sr.Description,
				Candidates:     candidates,
			})
			if terr == nil && triageRes != nil && strings.TrimSpace(triageRes.GroupCode) != "" {
				var matchedGroup *coremodel.UserGroup
				for _, g := range groups {
					if strings.EqualFold(g.Code, strings.TrimSpace(triageRes.GroupCode)) {
						matchedGroup = g
						break
					}
				}
				if matchedGroup != nil {
					sr.AssignedGroup = matchedGroup
					groupId = matchedGroup.Id
					reason := strings.TrimSpace(triageRes.Reason)
					if reason == "" {
						reason = "Matched ticket attributes to group responsibilities."
					}
					auditLines = append(auditLines, fmt.Sprintf("[AI Triage] Routed to group [%s] %s: %s", matchedGroup.Code, matchedGroup.Name, reason))
				}
			} else if terr != nil {
				logger.Warning(MODULE_NAME, "sr.triage.fallback", ctx, sr.RequestNumber, terr)
			}
		}
	}

	// 2. Validate Group and apply within-group assignment strategy
	if groupId > 0 {
		group, err := h.module.findActiveGroupById(ctx, groupId)
		if err != nil || group == nil {
			return core.AsErr(dmodelcore.ErrInvalidInput, fmt.Sprintf("AssignedGroup #%d is not an active group in this tenant", groupId))
		}
		sr.AssignedGroup = group

		if userId > 0 {
			u, uerr := h.module.findActiveUserById(ctx, userId)
			if uerr != nil || u == nil {
				return core.AsErr(dmodelcore.ErrInvalidInput, fmt.Sprintf("AssignedUser #%d is not an active user in this tenant", userId))
			}
			if !isUserMemberOfGroup(group, u.Id) {
				return core.AsErr(dmodelcore.ErrInvalidInput, fmt.Sprintf("User %q is not an active member of group [%s]", u.UserId, group.Code))
			}
			sr.AssignedUser = u
			auditLines = append(auditLines, fmt.Sprintf("[Assignment] Explicitly assigned to user %s in group [%s].", u.UserId, group.Code))
		} else {
			if strings.EqualFold(group.AssignmentStrategy, coremodel.GroupStrategyRandom) {
				if picked := pickRandomActiveGroupMember(group, 0); picked != nil {
					sr.AssignedUser = picked
					auditLines = append(auditLines, fmt.Sprintf("[Auto-Assign] Randomly assigned to user %s via group [%s] RANDOM strategy.", picked.UserId, group.Code))
				} else {
					sr.AssignedUser = nil
					auditLines = append(auditLines, fmt.Sprintf("[Queue] Queued in group [%s] (no active members available for random assignment).", group.Code))
				}
			} else {
				sr.AssignedUser = nil
				auditLines = append(auditLines, fmt.Sprintf("[Queue] Queued in group [%s] for member self-assignment (%s).", group.Code, coremodel.GroupStrategySelfAssign))
			}
		}
	} else if userId > 0 {
		u, uerr := h.module.findActiveUserById(ctx, userId)
		if uerr != nil || u == nil {
			return core.AsErr(dmodelcore.ErrInvalidInput, fmt.Sprintf("AssignedUser #%d is not an active user in this tenant", userId))
		}
		sr.AssignedUser = u
		auditLines = append(auditLines, fmt.Sprintf("[Assignment] Assigned directly to user %s.", u.UserId))
	}

	if len(auditLines) > 0 {
		appendAuditNote(ctx, sr, strings.Join(auditLines, " "))
	}
	return nil
}

func (h *srLifecycleHook) BeforeUpdate(ctx context.Context, before *coremodel.ServiceRequest, current *coremodel.ServiceRequest) shared.Err {
	if before == nil || current == nil {
		return nil
	}

	if getGroupId(current.AssignedGroup) == 0 && current.AssignedGroup != nil && strings.TrimSpace(current.AssignedGroup.Code) != "" {
		if g, err := h.module.findActiveGroupByCode(ctx, current.AssignedGroup.Code); err == nil && g != nil {
			current.AssignedGroup = g
		}
	}
	if getUserIdPK(current.AssignedUser) == 0 && current.AssignedUser != nil && strings.TrimSpace(current.AssignedUser.UserId) != "" {
		if u, err := h.module.findActiveUserByUserId(ctx, current.AssignedUser.UserId); err == nil && u != nil {
			current.AssignedUser = u
		}
	}

	beforeGroupId := getGroupId(before.AssignedGroup)
	currGroupId := getGroupId(current.AssignedGroup)
	beforeUserId := getUserIdPK(before.AssignedUser)
	currUserId := getUserIdPK(current.AssignedUser)

	if beforeGroupId == currGroupId && beforeUserId == currUserId {
		return nil
	}

	actorUserIdStr, _ := core.GetUserId(ctx)
	actorUser, _ := h.module.findActiveUserByUserId(ctx, actorUserIdStr)

	var beforeGroup, currGroup *coremodel.UserGroup
	if beforeGroupId > 0 {
		beforeGroup, _ = h.module.findActiveGroupById(ctx, beforeGroupId)
	}
	if currGroupId > 0 {
		var err error
		currGroup, err = h.module.findActiveGroupById(ctx, currGroupId)
		if err != nil || currGroup == nil {
			return core.AsErr(dmodelcore.ErrInvalidInput, fmt.Sprintf("AssignedGroup #%d is not an active group in this tenant", currGroupId))
		}
		current.AssignedGroup = currGroup
	}

	isManager := h.module.isActorManagerOrAdmin(ctx, actorUserIdStr, actorUser, beforeGroup, currGroup)
	isCurrentAssignee := actorUser != nil && beforeUserId > 0 && actorUser.Id == beforeUserId

	var auditLines []string

	// 1. Handle Group Transition
	groupChanged := beforeGroupId != currGroupId
	userAutoHandledByGroupChange := false
	if groupChanged {
		canRerouteGroup := isManager || isCurrentAssignee
		if !canRerouteGroup && beforeUserId == 0 {
			if beforeGroupId == 0 {
				canRerouteGroup = true
			} else if actorUser != nil && isUserMemberOfGroup(beforeGroup, actorUser.Id) {
				canRerouteGroup = true
			}
		}
		if !canRerouteGroup {
			return core.AsErr(ErrAuthorization, "not authorized to reroute service request to a different group")
		}
		if currGroupId == 0 && !isManager {
			return core.AsErr(ErrAuthorization, "only a manager or administrator can clear the assigned group")
		}

		oldGroupLabel := "Unassigned"
		if beforeGroup != nil {
			oldGroupLabel = fmt.Sprintf("[%s] %s", beforeGroup.Code, beforeGroup.Name)
		} else if beforeGroupId > 0 {
			oldGroupLabel = fmt.Sprintf("#%d", beforeGroupId)
		}

		if currGroup != nil {
			if currUserId > 0 && currUserId == beforeUserId && !isUserMemberOfGroup(currGroup, currUserId) {
				current.AssignedUser = nil
				currUserId = 0
			}
			if currUserId == 0 {
				userAutoHandledByGroupChange = true
				if strings.EqualFold(currGroup.AssignmentStrategy, coremodel.GroupStrategyRandom) {
					if picked := pickRandomActiveGroupMember(currGroup, 0); picked != nil {
						current.AssignedUser = picked
						currUserId = picked.Id
						auditLines = append(auditLines, fmt.Sprintf("[Group Reroute] Routed from %s to [%s] %s by %s; randomly assigned to %s.", oldGroupLabel, currGroup.Code, currGroup.Name, actorUserIdStr, picked.UserId))
					} else {
						current.AssignedUser = nil
						auditLines = append(auditLines, fmt.Sprintf("[Group Reroute] Routed from %s to [%s] %s by %s (queued).", oldGroupLabel, currGroup.Code, currGroup.Name, actorUserIdStr))
					}
				} else {
					current.AssignedUser = nil
					auditLines = append(auditLines, fmt.Sprintf("[Group Reroute] Routed from %s to [%s] %s by %s (queued for self-assignment).", oldGroupLabel, currGroup.Code, currGroup.Name, actorUserIdStr))
				}
			} else {
				auditLines = append(auditLines, fmt.Sprintf("[Group Reroute] Routed from %s to [%s] %s by %s.", oldGroupLabel, currGroup.Code, currGroup.Name, actorUserIdStr))
			}
		} else {
			auditLines = append(auditLines, fmt.Sprintf("[Group Reroute] Group %s cleared by %s.", oldGroupLabel, actorUserIdStr))
		}
	}

	// 2. Handle User Assignment / Reassignment Transition
	if !userAutoHandledByGroupChange && beforeUserId != currUserId {
		var beforeUser, currUser *coremodel.User
		if beforeUserId > 0 {
			beforeUser, _ = h.module.findActiveUserById(ctx, beforeUserId)
		}
		if currUserId > 0 {
			var uerr error
			currUser, uerr = h.module.findActiveUserById(ctx, currUserId)
			if uerr != nil || currUser == nil {
				return core.AsErr(dmodelcore.ErrInvalidInput, fmt.Sprintf("AssignedUser #%d is not an active user in this tenant", currUserId))
			}
			if currGroup != nil && !isUserMemberOfGroup(currGroup, currUser.Id) {
				return core.AsErr(dmodelcore.ErrInvalidInput, fmt.Sprintf("User %q is not an active member of group [%s]", currUser.UserId, currGroup.Code))
			}
			current.AssignedUser = currUser
		}

		isSelfAssign := actorUser != nil && currUserId > 0 && actorUser.Id == currUserId

		if beforeUserId == 0 && currUserId > 0 {
			if isSelfAssign {
				if currGroup != nil && !isManager && !isUserMemberOfGroup(currGroup, actorUser.Id) {
					return core.AsErr(ErrAuthorization, "only active members of the assigned group or managers can self-assign this service request")
				}
				if strings.EqualFold(before.Status, "OPEN") && strings.EqualFold(current.Status, "OPEN") {
					current.Status = "IN_PROGRESS"
				}
				auditLines = append(auditLines, fmt.Sprintf("[Self-Assign] User %s self-assigned the request.", currUser.UserId))
			} else {
				if !isManager {
					return core.AsErr(ErrAuthorization, "only a manager or administrator can assign a service request to another user")
				}
				auditLines = append(auditLines, fmt.Sprintf("[Manager Assign] %s assigned the request to %s.", actorUserIdStr, currUser.UserId))
			}
		} else if beforeUserId > 0 {
			beforeAssigneeStillValid := beforeUser != nil && beforeUser.IsActive()
			if beforeAssigneeStillValid && currGroup != nil && !isUserMemberOfGroup(currGroup, beforeUserId) {
				beforeAssigneeStillValid = false
			}

			authorized := isManager || isCurrentAssignee
			if !authorized && !beforeAssigneeStillValid && isSelfAssign {
				authorized = currGroup == nil || isUserMemberOfGroup(currGroup, actorUser.Id)
			}
			if !authorized {
				return core.AsErr(ErrAuthorization, "cannot reassign or claim a service request currently assigned to another active user")
			}

			oldUserLabel := fmt.Sprintf("#%d", beforeUserId)
			if beforeUser != nil && beforeUser.UserId != "" {
				oldUserLabel = beforeUser.UserId
			}
			if currUser != nil {
				auditLines = append(auditLines, fmt.Sprintf("[Reassign] Reassigned from %s to %s by %s.", oldUserLabel, currUser.UserId, actorUserIdStr))
			} else {
				auditLines = append(auditLines, fmt.Sprintf("[Release] Released from %s back to group queue by %s.", oldUserLabel, actorUserIdStr))
			}
		}
	}

	if len(auditLines) > 0 {
		appendAuditNote(ctx, current, strings.Join(auditLines, " "))
	}
	return nil
}

func appendAuditNote(ctx context.Context, sr *coremodel.ServiceRequest, text string) {
	if sr == nil || strings.TrimSpace(text) == "" {
		return
	}
	actor, ok := core.GetUserId(ctx)
	if !ok || strings.TrimSpace(actor) == "" {
		actor = "system"
	}
	note, err := dmodelcore.New(actor, func(n *coremodel.ServiceRequestNote) core.Err {
		srRef := &coremodel.ServiceRequest{}
		srRef.Id = sr.Id
		n.ServiceRequest = srRef
		n.NoteText = text
		return nil
	})
	if err == nil && note != nil {
		sr.Notes = append(sr.Notes, note)
	}
}

func getGroupId(g *coremodel.UserGroup) uint64 {
	if g == nil {
		return 0
	}
	return g.Id
}

func getUserIdPK(u *coremodel.User) uint64 {
	if u == nil {
		return 0
	}
	return u.Id
}

func (m *CoreModule) isActorManagerOrAdmin(ctx context.Context, actorUserId string, actorUser *coremodel.User, groups ...*coremodel.UserGroup) bool {
	actorUserId = strings.TrimSpace(actorUserId)
	if actorUserId == "" {
		return false
	}
	if strings.EqualFold(actorUserId, core.GetSysUserId()) {
		return true
	}
	if t, ok := core.GetValue(ctx, coremodel.TenantKey); ok && strings.EqualFold(actorUserId, t.Mnemonic) {
		return true
	}
	if mnemonic, ok := core.GetTenantMnemonic(ctx); ok && strings.EqualFold(actorUserId, mnemonic) {
		return true
	}
	if actorUser != nil && (actorUser.HasRole(coremodel.UserRoleAdmin) || actorUser.HasRole(coremodel.UserRoleManager)) {
		return true
	}
	for _, g := range groups {
		if g != nil && g.Manager != nil {
			if strings.EqualFold(actorUserId, g.Manager.UserId) || (actorUser != nil && g.Manager.Id > 0 && actorUser.Id == g.Manager.Id) {
				return true
			}
		}
	}
	return false
}

func (m *CoreModule) findActiveUserByUserId(ctx context.Context, userId string) (*coremodel.User, error) {
	userId = strings.TrimSpace(userId)
	if userId == "" {
		return nil, fmt.Errorf("empty userId")
	}
	u, err := fetchOne[coremodel.User](m, ctx, "u/UserId="+userId, nil)
	if err != nil || u == nil || !u.IsActive() {
		return nil, fmt.Errorf("active user %q not found", userId)
	}
	return u, nil
}

func (m *CoreModule) findActiveUserById(ctx context.Context, id uint64) (*coremodel.User, error) {
	if id == 0 {
		return nil, fmt.Errorf("empty id")
	}
	u, err := fetchOne[coremodel.User](m, ctx, fmt.Sprintf("u/%d", id), nil)
	if err != nil || u == nil || !u.IsActive() {
		return nil, fmt.Errorf("active user #%d not found", id)
	}
	return u, nil
}

func (m *CoreModule) findActiveGroupById(ctx context.Context, id uint64) (*coremodel.UserGroup, error) {
	if id == 0 {
		return nil, fmt.Errorf("empty id")
	}
	g, err := fetchOne[coremodel.UserGroup](m, ctx, fmt.Sprintf("ug/%d", id), nil)
	if err != nil || g == nil || !g.IsActive() {
		return nil, fmt.Errorf("active group #%d not found", id)
	}
	return g, nil
}

func (m *CoreModule) findActiveGroupByCode(ctx context.Context, code string) (*coremodel.UserGroup, error) {
	code = strings.ToUpper(strings.TrimSpace(code))
	if code == "" {
		return nil, fmt.Errorf("empty code")
	}
	g, err := fetchOne[coremodel.UserGroup](m, ctx, "ug/Code="+code, nil)
	if err != nil || g == nil || !g.IsActive() {
		return nil, fmt.Errorf("active group %q not found", code)
	}
	return g, nil
}

func (m *CoreModule) listActiveGroups(ctx context.Context) ([]*coremodel.UserGroup, error) {
	groups, err := fetchList[coremodel.UserGroup](m, ctx, "ug", nil)
	if err != nil {
		return nil, err
	}
	var active []*coremodel.UserGroup
	for _, g := range groups {
		if g != nil && g.IsActive() {
			active = append(active, g)
		}
	}
	return active, nil
}

func isUserMemberOfGroup(group *coremodel.UserGroup, userId uint64) bool {
	if group == nil || userId == 0 {
		return false
	}
	for _, u := range group.Users {
		if u != nil && u.Id == userId && u.IsActive() {
			return true
		}
	}
	return false
}

func pickRandomActiveGroupMember(group *coremodel.UserGroup, excludeUserId uint64) *coremodel.User {
	if group == nil {
		return nil
	}
	var members []*coremodel.User
	for _, u := range group.Users {
		if u != nil && u.IsActive() && u.Id != excludeUserId {
			members = append(members, u)
		}
	}
	if len(members) == 0 {
		return nil
	}
	if len(members) == 1 {
		return members[0]
	}
	n, rerr := rand.Int(rand.Reader, big.NewInt(int64(len(members))))
	if rerr != nil {
		return members[0]
	}
	return members[n.Int64()]
}

func (m *CoreModule) resolveCategoryNames(ctx context.Context, sr *coremodel.ServiceRequest) (string, string) {
	if sr == nil {
		return "", ""
	}
	var catName, subCatName string
	if sr.Category != nil {
		if sr.Category.Name != "" {
			catName = sr.Category.Name
		} else if sr.Category.Id > 0 {
			if c, err := fetchOne[coremodel.Category](m, ctx, fmt.Sprintf("cat/%d", sr.Category.Id), nil); err == nil && c != nil {
				catName = fmt.Sprintf("%s (%s)", c.Name, c.Code)
			}
		}
	}
	if sr.SubCategory != nil {
		if sr.SubCategory.Name != "" {
			subCatName = sr.SubCategory.Name
		} else if sr.SubCategory.Id > 0 {
			if sc, err := fetchOne[coremodel.SubCategory](m, ctx, fmt.Sprintf("scat/%d", sr.SubCategory.Id), nil); err == nil && sc != nil {
				subCatName = fmt.Sprintf("%s (%s)", sc.Name, sc.Code)
			}
		}
	}
	return catName, subCatName
}

func (m *CoreModule) deactivateUserGroupMemberships(ctx context.Context, userId uint64) error {
	tenant, tok := core.GetValue(ctx, coremodel.TenantKey)
	if !tok || tenant.GetId() == 0 {
		return fmt.Errorf("tenant context missing")
	}
	dbctx, cerr := persistence.GetDatabase(ctx)
	if cerr != nil {
		return cerr
	}
	actor, aok := core.GetUserId(ctx)
	if !aok || strings.TrimSpace(actor) == "" {
		actor = "system"
	}
	now := time.Now().UTC()
	bridgeTable := dmodelcore.FullTableName("core", "user_group_user")

	activeCol := dbctx.Dialect.QuoteIdentifier("active")
	deactCol := dbctx.Dialect.QuoteIdentifier("deactivated_on")
	updAtCol := dbctx.Dialect.QuoteIdentifier("last_updated_at")
	updByCol := dbctx.Dialect.QuoteIdentifier("last_updated_by")
	verCol := dbctx.Dialect.QuoteIdentifier("version")
	userCol := dbctx.Dialect.QuoteIdentifier("user_id")
	tenantCol := dbctx.Dialect.QuoteIdentifier(dmodelcore.GetTenantColName())

	sets := []string{
		fmt.Sprintf("%s = %s", activeCol, dbctx.Dialect.Placeholder(1)),
		fmt.Sprintf("%s = %s", deactCol, dbctx.Dialect.Placeholder(2)),
		fmt.Sprintf("%s = %s", updAtCol, dbctx.Dialect.Placeholder(3)),
		fmt.Sprintf("%s = %s", updByCol, dbctx.Dialect.Placeholder(4)),
		fmt.Sprintf("%s = %s + 1", verCol, verCol),
	}
	whereClause := fmt.Sprintf(
		"%s = %s AND %s = %s AND %s = %s",
		userCol, dbctx.Dialect.Placeholder(5),
		tenantCol, dbctx.Dialect.Placeholder(6),
		activeCol, dbctx.Dialect.Placeholder(7),
	)
	updateSQL := dbctx.Dialect.BuildUpdate(bridgeTable, sets, whereClause)
	_, err := dbctx.DB.ExecContext(ctx, updateSQL, false, now, now, actor, userId, tenant.GetId(), true)
	return err
}

type srTransferRequest struct {
	FromUserId  string `json:"from_user_id"`
	ToUserId    string `json:"to_user_id"`
	UserGroupId uint64 `json:"user_group_id"`
	Reason      string `json:"reason"`
}

func (m *CoreModule) handleSRTransfer(ctx context.Context, req *modules.Request) *modules.Response {
	var payload srTransferRequest
	if err := json.Unmarshal(req.Body, &payload); err != nil {
		return modules.CreateResponse(http.StatusBadRequest, core.AsErr(dmodelcore.ErrInvalidInput, fmt.Sprintf("invalid transfer payload: %v", err)))
	}
	payload.FromUserId = strings.TrimSpace(payload.FromUserId)
	payload.ToUserId = strings.TrimSpace(payload.ToUserId)
	payload.Reason = strings.TrimSpace(payload.Reason)
	if payload.FromUserId == "" {
		return modules.CreateResponse(http.StatusBadRequest, core.AsErr(dmodelcore.ErrInvalidInput, "from_user_id is required"))
	}

	fromUser, err := m.resolveUserAnyState(ctx, payload.FromUserId)
	if err != nil || fromUser == nil {
		return modules.CreateResponse(http.StatusNotFound, core.AsErr(core.ErrNotFound, fmt.Sprintf("source user %q not found", payload.FromUserId)))
	}

	var toUser *coremodel.User
	if payload.ToUserId != "" {
		toUser, err = m.resolveActiveUser(ctx, payload.ToUserId)
		if err != nil || toUser == nil {
			return modules.CreateResponse(http.StatusBadRequest, core.AsErr(dmodelcore.ErrInvalidInput, fmt.Sprintf("target user %q is not an active user in this tenant", payload.ToUserId)))
		}
	}

	actorUserIdStr, _ := core.GetUserId(ctx)
	actorUser, _ := m.findActiveUserByUserId(ctx, actorUserIdStr)
	var filterGroup *coremodel.UserGroup
	if payload.UserGroupId > 0 {
		filterGroup, _ = m.findActiveGroupById(ctx, payload.UserGroupId)
	}

	isManager := m.isActorManagerOrAdmin(ctx, actorUserIdStr, actorUser, filterGroup)
	isSelf := strings.EqualFold(actorUserIdStr, fromUser.UserId)
	if !isManager && !isSelf {
		return modules.CreateResponse(http.StatusForbidden, core.AsErr(ErrAuthorization, "only a manager, administrator, or the assigned user can bulk-transfer service requests"))
	}

	ids, cerr, status := m.transferUserOpenRequests(ctx, fromUser, toUser, payload.UserGroupId, payload.Reason)
	if cerr != nil {
		return modules.CreateResponse(status, cerr)
	}

	toUserIdOut := ""
	if toUser != nil {
		toUserIdOut = toUser.UserId
	}
	return modules.CreateResponse(http.StatusOK, map[string]any{
		"status":            "ok",
		"from_user_id":      fromUser.UserId,
		"to_user_id":        toUserIdOut,
		"transferred_count": len(ids),
		"request_ids":       ids,
	})
}

func (m *CoreModule) resolveActiveUser(ctx context.Context, ident string) (*coremodel.User, error) {
	if id, err := strconv.ParseUint(ident, 10, 64); err == nil && id > 0 {
		if u, uerr := m.findActiveUserById(ctx, id); uerr == nil && u != nil {
			return u, nil
		}
	}
	return m.findActiveUserByUserId(ctx, ident)
}

func (m *CoreModule) resolveUserAnyState(ctx context.Context, ident string) (*coremodel.User, error) {
	if u, err := m.resolveActiveUser(ctx, ident); err == nil && u != nil {
		return u, nil
	}
	params := map[string][]string{"include_deleted": {"true"}}
	if id, err := strconv.ParseUint(ident, 10, 64); err == nil && id > 0 {
		if u, uerr := fetchOne[coremodel.User](m, ctx, fmt.Sprintf("u/%d", id), params); uerr == nil && u != nil {
			return u, nil
		}
	}
	return fetchOne[coremodel.User](m, ctx, "u/UserId="+ident, params)
}

func (m *CoreModule) transferUserOpenRequests(
	ctx context.Context,
	fromUser *coremodel.User,
	toUser *coremodel.User,
	filterGroupId uint64,
	reason string,
) ([]uint64, core.Err, int) {
	tenant, tok := core.GetValue(ctx, coremodel.TenantKey)
	if !tok || tenant.GetId() == 0 {
		return nil, core.AsErr(core.ErrSystem, "tenant context missing"), http.StatusInternalServerError
	}
	dbctx, cerr := persistence.GetDatabase(ctx)
	if cerr != nil {
		return nil, cerr, http.StatusInternalServerError
	}
	srTable := m.GetEntityDefinition("ServiceRequest")
	noteTable := m.GetEntityDefinition("ServiceRequestNote")
	if srTable == nil || noteTable == nil {
		return nil, core.AsErr(core.ErrSystem, "ServiceRequest table definitions missing"), http.StatusInternalServerError
	}

	srs, _ := fetchList[coremodel.ServiceRequest](m, ctx, fmt.Sprintf("sr/AssignedUserId=%d", fromUser.Id), nil)
	var candidates []*coremodel.ServiceRequest
	for _, sr := range srs {
		if sr == nil || !sr.Active {
			continue
		}
		if filterGroupId > 0 && getGroupId(sr.AssignedGroup) != filterGroupId {
			continue
		}
		st := strings.ToUpper(strings.TrimSpace(sr.Status))
		if st != "RESOLVED" && st != "CLOSED" {
			candidates = append(candidates, sr)
		}
	}
	if len(candidates) == 0 {
		return []uint64{}, nil, http.StatusOK
	}

	groupsById := make(map[uint64]*coremodel.UserGroup)
	for _, sr := range candidates {
		gid := getGroupId(sr.AssignedGroup)
		if gid > 0 && groupsById[gid] == nil {
			if grp, gerr := m.findActiveGroupById(ctx, gid); gerr == nil && grp != nil {
				groupsById[gid] = grp
			}
		}
	}

	if toUser != nil {
		for _, sr := range candidates {
			if gid := getGroupId(sr.AssignedGroup); gid > 0 {
				if grp := groupsById[gid]; grp == nil || !isUserMemberOfGroup(grp, toUser.Id) {
					return nil, core.AsErr(dmodelcore.ErrInvalidInput, fmt.Sprintf("target user %q is not an active member of group #%d on request %s", toUser.UserId, gid, sr.RequestNumber)), http.StatusBadRequest
				}
			}
		}
	}

	actor, aok := core.GetUserId(ctx)
	if !aok || strings.TrimSpace(actor) == "" {
		actor = "system"
	}
	now := time.Now().UTC()

	tx, txErr := dbctx.DB.BeginTx(ctx, nil)
	if txErr != nil {
		return nil, core.AsErr(core.ErrSystem, txErr), http.StatusInternalServerError
	}
	defer tx.Rollback()

	assignedUserColName := "assigned_user_id"
	if rel, ok := srTable.FindRelation("AssignedUser"); ok && rel.ForeignKey != "" {
		assignedUserColName = rel.ForeignKey
	}
	userCol := dbctx.Dialect.QuoteIdentifier(assignedUserColName)
	updAtCol := dbctx.Dialect.QuoteIdentifier("last_updated_at")
	updByCol := dbctx.Dialect.QuoteIdentifier("last_updated_by")
	verCol := dbctx.Dialect.QuoteIdentifier("version")
	idCol := dbctx.Dialect.QuoteIdentifier("id")
	tenantCol := dbctx.Dialect.QuoteIdentifier(dmodelcore.GetTenantColName())

	sets := []string{
		fmt.Sprintf("%s = %s", userCol, dbctx.Dialect.Placeholder(1)),
		fmt.Sprintf("%s = %s", updAtCol, dbctx.Dialect.Placeholder(2)),
		fmt.Sprintf("%s = %s", updByCol, dbctx.Dialect.Placeholder(3)),
		fmt.Sprintf("%s = %s + 1", verCol, verCol),
	}
	whereClause := fmt.Sprintf("%s = %s AND %s = %s", idCol, dbctx.Dialect.Placeholder(4), tenantCol, dbctx.Dialect.Placeholder(5))
	updateSQL := dbctx.Dialect.BuildUpdate(srTable.FullTableName(), sets, whereClause)

	var transferredIDs []uint64
	for _, sr := range candidates {
		var newUser *coremodel.User
		if toUser != nil {
			newUser = toUser
		} else if gid := getGroupId(sr.AssignedGroup); gid > 0 {
			if grp := groupsById[gid]; grp != nil && strings.EqualFold(grp.AssignmentStrategy, coremodel.GroupStrategyRandom) {
				newUser = pickRandomActiveGroupMember(grp, fromUser.Id)
			}
		}

		var newUserArg any
		if newUser != nil && newUser.Id > 0 {
			newUserArg = newUser.Id
		}

		if _, uerr := tx.ExecContext(ctx, updateSQL, newUserArg, now, actor, sr.Id, tenant.GetId()); uerr != nil {
			return nil, core.AsErr(core.ErrSystem, uerr), http.StatusInternalServerError
		}

		reasonSuffix := ""
		if reason != "" {
			reasonSuffix = fmt.Sprintf(" (Reason: %s)", reason)
		}
		var noteMsg string
		if newUser != nil {
			noteMsg = fmt.Sprintf("[Bulk Transfer] Transferred from %s to %s by %s%s.", fromUser.UserId, newUser.UserId, actor, reasonSuffix)
		} else {
			noteMsg = fmt.Sprintf("[Bulk Transfer] Released from %s back to group queue by %s%s.", fromUser.UserId, actor, reasonSuffix)
		}

		noteModel, nerr := dmodelcore.New(actor, func(n *coremodel.ServiceRequestNote) core.Err {
			srRef := &coremodel.ServiceRequest{}
			srRef.Id = sr.Id
			n.ServiceRequest = srRef
			n.NoteText = noteMsg
			return nil
		})
		if nerr == nil && noteModel != nil {
			insSQL, insArgs, berr := dbctx.Engine.BuildInsertQuery(ctx, m.GetSchema(), noteModel)
			if berr == nil && insSQL != "" {
				op := persistence.SQLOperation{
					TableName: noteTable.FullTableName(),
					Query:     insSQL,
					Args:      insArgs,
					Model:     noteModel,
				}
				_ = dbctx.Dialect.ExecuteOperation(ctx, tx, op, m.GetSchema())
			}
		}
		transferredIDs = append(transferredIDs, sr.Id)
	}

	if err := tx.Commit(); err != nil {
		return nil, core.AsErr(core.ErrSystem, err), http.StatusInternalServerError
	}
	return transferredIDs, nil, http.StatusOK
}
