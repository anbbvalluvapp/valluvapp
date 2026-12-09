package runner

import (
	"flag"
	"fmt"
	"strings"
	"time"

	"valluvapp/common"
	"valluvapp/core"
	"valluvapp/modules"
	_ "valluvapp/modules/core"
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
