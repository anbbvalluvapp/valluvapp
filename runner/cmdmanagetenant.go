package runner

import (
	"context"
	"encoding/json"
	"flag"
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
	_ "valluvapp/modules/core"

	"golang.org/x/term"
)

// ManageTenant implements the Command interface for tenant/user lifecycle
// operations: add-tenant, update-tenant, remove-tenant, add-user, and
// change-password. Every action is located by -mnemonic; add-tenant and
// add-user share a single, reused user-provisioning path (see
// provisionUser) so a user and its first password are always created
// together. The password can be set upfront via -password / -p, or will be
// automatically generated if omitted.
type ManageTenant struct {
	action string

	mnemonic   string
	tenantName string
	brandName  string
	since      string
	till       string
	Since      time.Time
	Till       *time.Time

	meta   string
	config string

	username       string
	password       string
	firstName      string
	lastName       string
	email          string
	primaryPhone   string
	secondaryPhone string
	role           string

	// explicitFlags records which flags were actually passed on the command
	// line (via fs.Visit, which - unlike VisitAll - only visits flags that
	// were set). Several flags (since, till, name, meta) carry non-empty
	// defaults or double as identifiers, so "was this explicitly given" is
	// not the same question as "is the value empty", and update-tenant in
	// particular must not silently reset fields the operator never touched.
	explicitFlags map[string]bool

	fs            *flag.FlagSet
	requiredFlags []string
	name          string
	description   string
}

const SINCE_TILL_FORMAT = time.DateOnly

// DEFAULT_PASSWORD_VALIDITY_DAYS is how long a freshly issued password
// remains within its effective window before it should be rotated again via
// change-password.
const DEFAULT_PASSWORD_VALIDITY_DAYS = 90

// GENERATED_PASSWORD_LENGTH is the length of every auto-generated password
// issued at account-creation time when no password is explicitly supplied.
const GENERATED_PASSWORD_LENGTH = 12

func (c *ManageTenant) InitFlags() *flag.FlagSet {
	c.fs = flag.NewFlagSet(c.Name(), flag.ExitOnError)
	today := time.Now().Local()
	since := core.ToDate(today).Format(time.DateOnly)
	till := core.ToDate(today.AddDate(1, 0, 0)).Format(time.DateOnly)

	c.fs.StringVar(&c.action, "action", "", "Action to perform: add-tenant, update-tenant, remove-tenant, add-user, change-password")
	c.fs.StringVar(&c.mnemonic, "mnemonic", "", "Mnemonic for the tenant (required for every action; never updatable once the tenant exists)")
	c.fs.StringVar(&c.tenantName, "name", "", "Name of the tenant (required for add-tenant; optional change for update-tenant)")
	c.fs.StringVar(&c.brandName, "brandName", "", "Short brand name of the tenant (optional; defaults to brand_name in config file if omitted)")
	c.fs.StringVar(&c.since, "since", since, "Since date, YYYY-MM-DD (tenant window on add/update-tenant; user/password window on add-tenant/add-user)")
	c.fs.StringVar(&c.till, "till", till, "Till date, YYYY-MM-DD (tenant window on add/update-tenant; user window on add-tenant/add-user)")
	c.fs.StringVar(&c.meta, "meta", "", `Tenant meta data as a JSON object string, e.g. {"key":"value"} (required for add-tenant)`)
	c.fs.StringVar(&c.config, "config", "", "Path to the tenant's JSON configuration file (required for add-tenant; its mnemonic/name are always forced to match the tenant record before it is persisted)")

	c.fs.StringVar(&c.username, "username", "", "UserId (required for add-user; defaults to the tenant mnemonic for change-password)")
	c.fs.StringVar(&c.password, "password", "", "User password (optional for add-tenant/add-user/change-password; if omitted for add-tenant/add-user, randomly generated)")
	c.fs.StringVar(&c.password, "p", "", "User password shorthand (equivalent to -password / --password)")
	c.fs.StringVar(&c.firstName, "firstName", "", "First name of the user (required for add-tenant and add-user)")
	c.fs.StringVar(&c.lastName, "lastName", "", "Last name of the user (required for add-tenant and add-user)")
	c.fs.StringVar(&c.email, "email", "", "Email address of the user (required for add-tenant and add-user)")
	c.fs.StringVar(&c.primaryPhone, "primaryPhone", "", "Primary phone number of the user (required for add-tenant and add-user)")
	c.fs.StringVar(&c.secondaryPhone, "secondaryPhone", "", "Secondary phone number of the user (optional)")
	c.fs.StringVar(&c.role, "role", "", "System role of the user: USER, MANAGER, ADMIN (optional; defaults to ADMIN for tenant system user, USER otherwise)")

	c.requiredFlags = []string{"action", "mnemonic"}
	c.fs.Usage = createUsageFunc(c.fs)
	return c.fs
}

// VerifyArgs handles only what is common to every action: parsing flags,
// recording which were explicitly given, normalizing identifiers, and
// parsing dates. Per-action mandatory-field checks cannot live here (the
// same shared FlagSet backs every action) - see requireNonEmpty, called at
// the top of each handleXxx below.
func (c *ManageTenant) VerifyArgs(ctx core.SystemContext, args []string) core.Err {
	if err := VerifyArguments(ctx, c, args); err != nil {
		return err
	}
	c.explicitFlags = make(map[string]bool)
	c.fs.Visit(func(f *flag.Flag) { c.explicitFlags[f.Name] = true })

	c.action = strings.ToLower(strings.TrimSpace(c.action))
	c.mnemonic = strings.ToLower(strings.TrimSpace(c.mnemonic))
	if strings.HasPrefix(c.mnemonic, "sys") {
		return core.AsErr(core.ErrUser, fmt.Sprintf("tenant mnemonic %q cannot start with 'sys'", c.mnemonic))
	}
	c.tenantName = strings.TrimSpace(c.tenantName)
	c.brandName = strings.TrimSpace(c.brandName)

	v, e := time.Parse(SINCE_TILL_FORMAT, c.since)
	if e != nil {
		return core.AsErr(common.ErrInvalidData, "since", e)
	}
	c.Since = v
	v, e = time.Parse(SINCE_TILL_FORMAT, c.till)
	if e != nil {
		return core.AsErr(common.ErrInvalidData, "till", e)
	}
	c.Till = &v
	return nil
}

func (c *ManageTenant) Name() string {
	return c.name
}

func (c *ManageTenant) Description() string {
	return c.description
}

func (c *ManageTenant) GetFlags() *flag.FlagSet {
	return c.fs
}

func (c *ManageTenant) GetRequiredFlags() []string {
	return c.requiredFlags
}

func (c *ManageTenant) AreRequiredFlagsPresent() (bool, []string) {
	return anyMissingArguments(c)
}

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

	since := time.Now()
	password, cerr := dmodelcore.New(core.GetSysUserId(), func(p *coremodel.UserPassword) core.Err {
		p.User = user
		p.Tenant = tenant
		p.PasswordHash = common.HashWithSHA256(rawPassword)
		p.Since = since
		till := since.AddDate(0, 0, DEFAULT_PASSWORD_VALIDITY_DAYS)
		p.Till = &till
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
		return core.AsErr(core.ErrSystem, resp.Error)
	}
	fmt.Printf("✅ Password changed for %s; new password is valid from %s to %s.\n",
		userId, since.Format(time.DateOnly), password.Till.Format(time.DateOnly))
	fmt.Println("ℹ️  UserPassword rows are append-only in this schema, so the prior password's own Till could not be end-dated in place; treat the row above as the sole valid credential going forward.")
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
	password, cerr := dmodelcore.New(actor, func(p *coremodel.UserPassword) core.Err {
		p.PasswordHash = common.HashWithSHA256(rawPassword)
		p.Tenant = tenant
		p.Since = c.Since
		tillAnchor := c.Since
		if now := core.ToDate(time.Now().UTC()); now.After(tillAnchor) {
			tillAnchor = now
		}
		till := tillAnchor.AddDate(0, 0, DEFAULT_PASSWORD_VALIDITY_DAYS)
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

func (c *ManageTenant) Run(sysContext core.SystemContext, cfg core.TenantConfig, _ []string) core.Err {
	ctx := core.WithIdentity(sysContext, c.mnemonic, c.mnemonic, cfg.DefaultLocale)

	coreMod, cerr := modules.GetCoreModule()
	if cerr != nil {
		return cerr
	}

	switch c.action {
	case "add-tenant", "addtenant":
		return c.handleAddTenant(ctx, coreMod)
	case "update-tenant", "updatetenant":
		return c.handleUpdateTenant(ctx, coreMod)
	case "remove-tenant", "removetenant":
		return c.handleRemoveTenant(ctx, coreMod)
	case "add-user", "adduser":
		return c.handleAddUser(ctx, coreMod)
	case "change-password", "changepassword":
		return c.handleChangePassword(ctx, coreMod)
	default:
		return core.AsErr(ErrInvalidAction, fmt.Sprintf("invalid action %q. Use add-tenant, update-tenant, remove-tenant, add-user, or change-password", c.action))
	}
}
