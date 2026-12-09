package runner

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"slices"
	"strings"
	"syscall"
	"time"

	"valluvapp/common"
	"valluvapp/core"
	"valluvapp/dmodelcore"
	"valluvapp/dmodels/coremodel"
	"valluvapp/modules"

	"golang.org/x/term"
)

// handleAddTenant runs as two separate transactions: the Tenant record on
// its own, then - only once that succeeds - its system user and first
// password together, via the same provisionUser path add-user uses. The
// system user's id is always the tenant's own mnemonic.
func (c *ManageTenant) handleAddTenant(ctx context.Context, coreMod modules.DomainModule) core.Err {
	ctx = core.WithUserId(ctx, core.GetSysUserId())
	if c.firstName == "" {
		c.firstName = "System"
		c.lastName = strings.ToTitle(c.mnemonic)
	}
	if err := requireNonEmpty(c.action, map[string]string{
		"name":         c.tenantName,
		"firstName":    c.firstName,
		"lastName":     c.lastName,
		"email":        c.email,
		"primaryPhone": c.primaryPhone,
		"meta":         c.meta,
		"config":       c.config,
	}); err != nil {
		return err
	}

	metaDict, err := c.loadMeta()
	if err != nil {
		return err
	}

	// --- Transaction 1: the tenant record, on its own. ---
	tenant, cerr := dmodelcore.New(core.GetSysUserId(), func(t *coremodel.Tenant) core.Err {
		t.Mnemonic = c.mnemonic
		t.Name = c.tenantName
		t.BrandName = c.brandName
		t.Meta = metaDict
		t.Effective.Since = c.Since
		t.Effective.Till = c.Till
		return nil
	})
	if cerr != nil {
		return cerr
	}
	if err := c.syncTenantConfig(tenant); err != nil {
		return err
	}
	body, merr := json.Marshal(tenant)
	if merr != nil {
		return core.AsErr(common.ErrInvalidType, merr)
	}
	resp := coreMod.Execute(ctx, &modules.Request{Path: "/t", Method: http.MethodPost, Body: body})
	if resp.Error != nil {
		return core.AsErr(core.ErrIndeterminate, resp.Error)
	}
	created, ok := resp.Payload.(*coremodel.Tenant)
	if !ok {
		return core.AsErr(core.ErrIndeterminate, "tenant creation did not return a *coremodel.Tenant")
	}
	tenant = created
	fmt.Printf("✅ Tenant created successfully: %s\n", tenant.Mnemonic)
	if cfg, cerr := core.AsConfig(tenant.Config); cerr == nil {
		ctx = core.WithIdentity(ctx, tenant.Mnemonic, tenant.Mnemonic, cfg.DefaultLocale)
	} else {
		return cerr
	}
	if ctx, cerr = modules.InitializeContextForTenant(ctx, tenant.Mnemonic, time.Now()); cerr != nil {
		return cerr
	}
	// --- Transaction 2: the tenant's system user and its password, together. ---
	ctx = core.WithUserId(ctx, core.GetSysUserId())
	user, rawPassword, cerr := c.provisionUser(ctx, coreMod, tenant, tenant.Mnemonic,
		c.firstName, c.lastName, c.email, c.primaryPhone, c.secondaryPhone)
	if cerr != nil {
		return cerr
	}
	fmt.Printf("✅ System User created: %s\n", user.UserId)
	fmt.Printf("🔑 Initial Password (STORE SECURELY): %s\n", rawPassword)
	return nil
}

// handleUpdateTenant never touches Mnemonic (it is only ever the lookup
// key) and only changes fields the operator actually supplied - see
// explicitFlags. Whatever Name ends up being, syncTenantConfig keeps the
// tenant's Config blob in lockstep with it before persisting.
func (c *ManageTenant) handleUpdateTenant(ctx context.Context, coreMod modules.DomainModule) core.Err {
	ctx = core.WithUserId(ctx, core.GetSysUserId())
	tenant, err := c.fetchTenant(ctx, coreMod)
	if err != nil {
		return err
	}

	if c.explicitFlags["name"] {
		tenant.Name = c.tenantName
	}
	if c.explicitFlags["brandName"] {
		tenant.BrandName = c.brandName
	}
	if c.explicitFlags["meta"] {
		metaDict, merr := c.loadMeta()
		if merr != nil {
			return merr
		}
		tenant.Meta = metaDict
	}
	if c.explicitFlags["since"] {
		tenant.Effective.Since = c.Since
	}
	if c.explicitFlags["till"] {
		tenant.Effective.Till = c.Till
	}
	if err := c.syncTenantConfig(tenant); err != nil {
		return err
	}

	body, merr := json.Marshal(tenant)
	if merr != nil {
		return core.AsErr(common.ErrInvalidType, merr)
	}
	resp := coreMod.Execute(ctx, &modules.Request{
		Path:   fmt.Sprintf("/t/%d", tenant.GetId()),
		Method: http.MethodPost,
		Body:   body,
	})
	if resp.Error != nil {
		return core.AsErr(core.ErrIndeterminate, resp.Error)
	}
	fmt.Printf("✅ Tenant %s updated successfully.\n", c.mnemonic)
	return nil
}

// handleRemoveTenant soft-deletes via DELETE /t/:id:
// executeCRUDChain's DELETE case executes soft-delete for any Deletable entity.
func (c *ManageTenant) handleRemoveTenant(ctx context.Context, coreMod modules.DomainModule) core.Err {
	ctx = core.WithUserId(ctx, core.GetSysUserId())
	tenant, err := c.fetchTenant(ctx, coreMod)
	if err != nil {
		return err
	}
	resp := coreMod.Execute(ctx, &modules.Request{
		Path:   fmt.Sprintf("/t/%d", tenant.GetId()),
		Method: http.MethodDelete,
	})
	if resp.Error != nil {
		return core.AsErr(core.ErrSystem, resp.Error)
	}
	fmt.Printf("✅ Tenant %s deactivated (soft-deleted) successfully.\n", c.mnemonic)
	return nil
}

// handleAddUser adds a user directly to an existing tenant via the same
// provisionUser path used internally by add-tenant, so user creation (and
// its password) behaves identically either way.
func (c *ManageTenant) handleAddUser(ctx context.Context, coreMod modules.DomainModule) core.Err {
	cerr := requireNonEmpty(c.action, map[string]string{
		"username":     c.username,
		"firstName":    c.firstName,
		"lastName":     c.lastName,
		"email":        c.email,
		"primaryPhone": c.primaryPhone,
	})
	if cerr != nil {
		return cerr
	}

	tenant, err := c.fetchTenant(ctx, coreMod)
	if err != nil {
		return err
	}

	if ctx, cerr = modules.InitializeContextForTenant(ctx, tenant.Mnemonic, time.Now()); cerr != nil {
		return cerr
	}
	adminUserId := tenant.Mnemonic
	locale := "en-US"
	if cfg, ok := core.GetTenantConfig(ctx); ok && cfg.DefaultLocale != "" {
		locale = cfg.DefaultLocale
	}
	ctx = core.WithIdentity(ctx, tenant.Mnemonic, adminUserId, locale)
	ctx = core.WithUserId(ctx, adminUserId)

	user, rawPassword, cerr := c.provisionUser(ctx, coreMod, tenant, c.username,
		c.firstName, c.lastName, c.email, c.primaryPhone, c.secondaryPhone)
	if cerr != nil {
		return cerr
	}
	fmt.Printf("✅ User %s created successfully for tenant %s.\n", user.UserId, c.mnemonic)
	fmt.Printf("🔑 Initial Password (STORE SECURELY): %s\n", rawPassword)
	return nil
}

// handleChangePassword rotates a password by inserting a new one - it never
// mutates an existing one. If -password or -p was passed on the command line,
// that password is used directly; otherwise it prompts securely on stdin.
func (c *ManageTenant) handleChangePassword(ctx context.Context, coreMod modules.DomainModule) core.Err {
	tenant, cerr := c.fetchTenant(ctx, coreMod)
	if cerr != nil {
		return cerr
	}
	if ctx, cerr = modules.InitializeContextForTenant(ctx, tenant.Mnemonic, time.Now()); cerr != nil {
		return cerr
	}
	userId := c.username
	if userId == "" {
		userId = c.mnemonic
	}
	user, err := c.fetchUser(ctx, coreMod, userId)
	if err != nil {
		return err
	}

	rawPassword := strings.TrimSpace(c.password)
	if rawPassword == "" {
		fmt.Printf("Enter new password for %s: ", userId)
		rawBytes, rerr := term.ReadPassword(int(syscall.Stdin))
		fmt.Println()
		if rerr != nil {
			return core.AsErr(core.ErrSystem, rerr)
		}
		rawPassword = strings.TrimSpace(string(rawBytes))
	}
	if rawPassword == "" {
		return core.AsErr(ErrInvalidPassword, "password cannot be empty")
	}

	if latestHash, ferr := modules.FetchLatestPasswordHashByUserPK(ctx, user.Id); ferr == nil && latestHash != "" {
		if same, _ := common.VerifyPassword(latestHash, rawPassword); same {
			return core.AsErr(dmodelcore.ErrInvalidInput, "New password cannot be the same as the current password")
		}
	}
	hashedPassword, herr := common.HashPassword(rawPassword)
	if herr != nil {
		return core.AsErr(core.ErrSystem, herr)
	}
	password, cerr := dmodelcore.New(core.GetSysUserId(), func(p *coremodel.UserPassword) core.Err {
		p.User = user
		p.Tenant = tenant
		p.PasswordHash = hashedPassword
		return nil
	})
	if cerr != nil {
		return cerr
	}
	body, merr := json.Marshal(password)
	if merr != nil {
		return core.AsErr(common.ErrInvalidType, merr)
	}
	resp := coreMod.Execute(ctx, &modules.Request{Path: "/user_password", Method: http.MethodPost, Body: body})
	if resp.Error != nil {
		if ce, ok := resp.Error.(core.Err); ok {
			return ce
		}
		return core.AsErr(core.ErrSystem, resp.Error)
	}
	sinceStr := core.ToDate(time.Now().UTC()).Format(time.DateOnly)
	tillStr := ""
	if created, ok := resp.Payload.(*coremodel.UserPassword); ok && created != nil {
		if !created.Since.IsZero() {
			sinceStr = created.Since.Format(time.DateOnly)
		}
		if created.Till != nil {
			tillStr = created.Till.Format(time.DateOnly)
		}
	}
	fmt.Printf("✅ Password changed for %s; new password is valid from %s to %s (prior active passwords end-dated).\n",
		userId, sinceStr, tillStr)
	return nil
}

// provisionUser is the single reused pathway for creating a user together
// with its first password, called both for a tenant's auto-provisioned
// system user and for a directly added user. If c.password was provided,
// it is used upfront; otherwise, a random password is generated.
func (c *ManageTenant) provisionUser(
	ctx context.Context,
	coreMod modules.DomainModule,
	tenant *coremodel.Tenant,
	userId, firstName, lastName, email, primaryPhone, secondaryPhone string,
) (*coremodel.User, string, core.Err) {
	if existing, _ := c.fetchUser(ctx, coreMod, userId); existing != nil {
		return nil, "", core.AsErr(common.ErrInvalidData,
			fmt.Sprintf("user %q already exists for tenant %q", userId, tenant.Mnemonic))
	}

	actor, ok := core.GetUserId(ctx)
	if userId == tenant.Mnemonic { //the user with the same id as the mnemonic
		actor = core.GetSysUserId()
	}
	if !ok {
		return nil, "", core.AsErr(core.ErrSystem, "tenant userid not found")
	}
	user, cerr := dmodelcore.New(actor, func(u *coremodel.User) core.Err {
		u.UserId = userId
		u.FirstName = firstName
		u.LastName = lastName
		u.Email = email
		u.PrimaryPhone = primaryPhone
		u.SecondaryPhone = secondaryPhone
		var roleCode string
		if strings.TrimSpace(c.role) != "" {
			roleCode = strings.ToUpper(strings.TrimSpace(c.role))
		} else if strings.EqualFold(userId, tenant.Mnemonic) {
			roleCode = coremodel.UserRoleAdmin
		} else {
			roleCode = coremodel.UserRoleUser
		}
		if r, rerr := dmodelcore.New(actor, func(r *coremodel.Role) core.Err {
			r.Category = "SYSTEM"
			r.Code = roleCode
			r.Name = roleCode
			r.Tenant = tenant
			r.Since = c.Since
			r.Till = c.Till
			return nil
		}); rerr == nil && r != nil {
			u.Roles = []*coremodel.Role{r}
		}
		u.Tenant = tenant
		u.Since = c.Since
		u.Till = c.Till
		return nil
	})
	if cerr != nil {
		return nil, "", cerr
	}

	rawPassword := strings.TrimSpace(c.password)
	if rawPassword == "" {
		rawPassword = core.GenerateRandomString(GENERATED_PASSWORD_LENGTH)
	}
	hashedPassword, herr := common.HashPassword(rawPassword)
	if herr != nil {
		return nil, "", core.AsErr(core.ErrSystem, herr)
	}
	validityDays := core.ResolvePasswordValidityDays(ctx)
	password, cerr := dmodelcore.New(actor, func(p *coremodel.UserPassword) core.Err {
		p.PasswordHash = hashedPassword
		p.Tenant = tenant
		p.Since = c.Since
		tillAnchor := c.Since
		if now := core.ToDate(time.Now().UTC()); now.After(tillAnchor) {
			tillAnchor = now
		}
		till := tillAnchor.AddDate(0, 0, validityDays)
		p.Till = &till
		return nil
	})
	if cerr != nil {
		return nil, "", cerr
	}
	user.Passwords = []*coremodel.UserPassword{password}

	body, merr := json.Marshal(user)
	if merr != nil {
		return nil, "", core.AsErr(common.ErrInvalidType, merr)
	}
	resp := coreMod.Execute(ctx, &modules.Request{
		Path:   fmt.Sprintf("/t/%d/u", tenant.Id),
		Method: http.MethodPost,
		Body:   body,
	})
	if resp.Error != nil {
		return nil, "", core.AsErr(core.ErrIndeterminate, resp.Error)
	}
	created, ok := resp.Payload.(*coremodel.User)
	if !ok {
		return nil, "", core.AsErr(core.ErrIndeterminate, "user creation did not return a *coremodel.User")
	}
	return created, rawPassword, nil
}

// syncTenantConfig keeps the Mnemonic/Name embedded in tenant.Config in
// lockstep with the tenant record's own authoritative values - the ones
// that are actually persisted on the Tenant row itself. When -config points
// to a file it is loaded, verified, and its identity fields are forced to
// match before conversion; otherwise the identity fields already embedded
// in the tenant's existing Config (if any) are patched in place, so a stale
// upload or a manually-edited config can never leave the two out of sync.
func (c *ManageTenant) syncTenantConfig(tenant *coremodel.Tenant) core.Err {
	tenant.Mnemonic = strings.ToLower(strings.TrimSpace(tenant.Mnemonic))
	if c.config != "" {
		fileBytes, ferr := os.ReadFile(c.config)
		if ferr != nil {
			return core.AsErr(ErrConfigReadFail, "config", ferr)
		}
		var cfg core.TenantConfig
		if uerr := json.Unmarshal(fileBytes, &cfg); uerr != nil {
			return core.AsErr(ErrConfigParseFail, "config", uerr)
		}
		cfg.Mnemonic = tenant.Mnemonic
		cfg.Name = tenant.Name
		if tenant.BrandName != "" {
			cfg.BrandName = tenant.BrandName
		} else if cfg.BrandName != "" {
			tenant.BrandName = strings.TrimSpace(cfg.BrandName)
		}
		if verified := core.VerifyConfig(&cfg); verified != nil {
			cfg = *verified
		}
		verifiedBytes, merr := json.Marshal(cfg)
		if merr != nil {
			return core.AsErr(ErrConfigParseFail, "config", merr)
		}
		var confDict coremodel.JSON
		if uerr := json.Unmarshal(verifiedBytes, &confDict); uerr != nil {
			return core.AsErr(ErrConfigParseFail, "config", uerr)
		}
		tenant.Config = confDict
		return nil
	}
	if tenant.Config != nil {
		tenant.Config["mnemonic"] = tenant.Mnemonic
		tenant.Config["name"] = tenant.Name
		if tenant.BrandName != "" {
			tenant.Config["brand_name"] = tenant.BrandName
		}
	}
	return nil
}

func (c *ManageTenant) loadMeta() (coremodel.JSON, core.Err) {
	if c.meta == "" {
		return nil, nil
	}
	data, err := core.ParseMap([]byte(c.meta))
	if err != nil {
		return nil, core.AsErr(common.ErrInvalidData, "meta", err)
	}
	return data, nil
}

// fetchTenant loads the tenant identified by c.mnemonic, the single lookup
// key shared by every operation except add-tenant.
func (c *ManageTenant) fetchTenant(ctx context.Context, coreMod modules.DomainModule) (*coremodel.Tenant, core.Err) {
	resp := coreMod.Execute(ctx, &modules.Request{
		Path:   "/t/mnemonic=" + c.mnemonic,
		Method: http.MethodGet,
	})
	if resp.Error != nil {
		return nil, core.AsErr(ErrTenantNotFound, fmt.Sprintf("tenant %s not found", c.mnemonic),
			map[string]any{"core.Err": resp.Error.Error()})
	}
	tenant, err := extractTenant(resp.Payload)
	if err != nil || tenant == nil {
		return nil, core.AsErr(ErrTenantNotFound, fmt.Sprintf("tenant %s not found", c.mnemonic))
	}
	return tenant, nil
}

// fetchUser loads a user of the current tenant by business userId. The
// underscore-free "up"/"userpassword" style path is deliberately not used
// anywhere in this file for the UserPassword entity: GetTableForName's
// fallback reconstruction (ToPascalCase) only capitalizes the first letter
// of each underscore-delimited segment, so a compound type name reached
// without underscores never resolves - only "/user_password" does.
func (c *ManageTenant) fetchUser(ctx context.Context, coreMod modules.DomainModule, userId string) (*coremodel.User, core.Err) {
	resp := coreMod.Execute(ctx, &modules.Request{
		Path:   "/u/user_id=" + userId,
		Method: http.MethodGet,
	})
	if resp.Error != nil {
		return nil, core.AsErr(ErrAdminUserNotFound, fmt.Sprintf("user %s not found", userId),
			map[string]any{"core.Err": resp.Error.Error()})
	}
	user, err := extractUser(resp.Payload)
	if err != nil || user == nil {
		return nil, core.AsErr(ErrAdminUserNotFound, fmt.Sprintf("user %s not found", userId))
	}
	return user, nil
}

// requireNonEmpty validates that each named field has a non-blank value,
// returning a single error naming every missing one. Called at the top of
// each action handler, since the shared FlagSet cannot express "required
// for THIS action only".
func requireNonEmpty(action string, fields map[string]string) core.Err {
	var missing []string
	for name, val := range fields {
		if strings.TrimSpace(val) == "" {
			missing = append(missing, name)
		}
	}
	if len(missing) == 0 {
		return nil
	}
	slices.Sort(missing)
	return core.AsErr(ErrMissingArgs, fmt.Sprintf("%s requires: %s", action, strings.Join(missing, ", ")))
}

func extractTenant(data any) (*coremodel.Tenant, core.Err) {
	tenants, count, err := modules.Extract[coremodel.Tenant](data)
	if err != nil {
		return nil, err
	}
	if count != 1 {
		return nil, core.AsErr(ErrExecutionFail, fmt.Sprintf("Matched tenants: %d", count))
	}
	return tenants[0], nil
}

func extractUser(data any) (*coremodel.User, core.Err) {
	users, count, err := modules.Extract[coremodel.User](data)
	if err != nil {
		return nil, err
	}
	if count != 1 {
		return nil, core.AsErr(ErrExecutionFail, fmt.Sprintf("Matched users: %d", count))
	}
	return users[0], nil
}

var manageTenantCommand *ManageTenant

func init() {
	manageTenantCommand = &ManageTenant{
		name:        "managetenant",
		description: "Manage a tenant - add-tenant, update-tenant, remove-tenant, add-user, change-password",
	}
	manageTenantCommand.InitFlags()
	RegisterCommand("managetenant", manageTenantCommand)
}
