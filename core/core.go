package core

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"math/big"
	"os"
	"path"
	"reflect"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"time"
	"valluvapp/shared"
)

type ATTR_INDEX int

const (
	MODULE_NAME = "core"
	MNEMONIC    = shared.MNEMONIC

	MODEL_SUFFIX     = shared.MODEL_SUFFIX
	LEN_MODEL_SUFFIX = shared.LEN_MODEL_SUFFIX

	ID_ATTR_NAME              = shared.ID_ATTR_NAME
	TYPE_NAME_ATTR_NAME       = shared.TYPE_NAME_ATTR_NAME
	TYPE_VERSION_ATTR_NAME    = shared.TYPE_VERSION_ATTR_NAME
	CREATED_AT_ATTR_NAME      = shared.CREATED_AT_ATTR_NAME
	CREATED_BY_ATTR_NAME      = shared.CREATED_BY_ATTR_NAME
	VERSION_ATTR_NAME         = shared.VERSION_ATTR_NAME
	DEACTIVATED_ON_ATTR_NAME  = shared.DEACTIVATED_ON_ATTR_NAME
	ACTIVE_ATTR_NAME          = shared.ACTIVE_ATTR_NAME
	LAST_UPDATED_AT_ATTR_NAME = shared.LAST_UPDATED_AT_ATTR_NAME
	LAST_UPDATED_BY_ATTR_NAME = shared.LAST_UPDATED_BY_ATTR_NAME
	MNEMONIC_ATTR_NAME        = shared.MNEMONIC_ATTR_NAME
	SINCE_ATTR_NAME           = shared.SINCE_ATTR_NAME
	TILL_ATTR_NAME            = shared.TILL_ATTR_NAME

	TENANT_ATTR_NAME            = shared.TENANT_ATTR_NAME
	TENANT_ID_ATTR_NAME         = shared.TENANT_ID_ATTR_NAME
	NOT_DEACTIVATED_DATE_STRING = shared.NOT_DEACTIVATED_DATE_STRING
	UNDERSCORE_RUNE             = shared.UNDERSCORE_RUNE
	UNDERSCORE_STRING           = shared.UNDERSCORE_STRING
)

var PK_TYPE = reflect.TypeFor[uint64]()
var NOT_DEACTIVATED_DATE time.Time

var (
	ToSnakeCase           = shared.ToSnakeCase
	ToPascalCase          = shared.ToPascalCase
	FindAndLoadContents   = shared.FindAndLoadContents
	ExpandEnvWithDefaults = shared.ExpandEnvWithDefaults
)

var ID_ATTR_SUFFIX = UNDERSCORE_STRING + ToSnakeCase(ID_ATTR_NAME)

// ENSURE THESE ARE IN SYNC WITH THE M2M_ATTRS BELOW
const (
	ATTR_INDEX_TYPE_NAME ATTR_INDEX = iota
	ATTR_INDEX_TYPE_VERSION
	ATTR_INDEX_CREATED_AT
	ATTR_INDEX_CREATED_BY
	ATTR_INDEX_VERSION
	ATTR_INDEX_TENANT_ID
	ATTR_INDEX_DEACTIVATED_ON
	ATTR_INDEX_ACTIVE
	ATTR_INDEX_LAST_UPDATED_AT
	ATTR_INDEX_LAST_UPDATED_BY
)

var M2M_ATTRS = []string{
	TYPE_NAME_ATTR_NAME,
	TYPE_VERSION_ATTR_NAME,
	CREATED_AT_ATTR_NAME,
	CREATED_BY_ATTR_NAME,
	VERSION_ATTR_NAME,
	TENANT_ID_ATTR_NAME,
	DEACTIVATED_ON_ATTR_NAME,
	ACTIVE_ATTR_NAME,
	LAST_UPDATED_AT_ATTR_NAME,
	LAST_UPDATED_BY_ATTR_NAME,
}

var M2M_COL_NAMES []string

// Register an item for the given qualifiedName.  The qualifiedName should be
// of the format prefix:name.
func RegisterItem(qualifiedName string, item any) Err {
	if !strings.Contains(qualifiedName, ":") {
		return AsErr(ErrInvalidName, qualifiedName)
	}
	_registry.mu.Lock()
	defer _registry.mu.Unlock()

	if _, exists := _registry.items[qualifiedName]; exists {
		return AsErr(ErrNameRegistered, qualifiedName)
	}
	_registry.items[qualifiedName] = item
	return nil
}

func GetItem(qualifiedName string) (any, bool) {
	_registry.mu.RLock()
	defer _registry.mu.RUnlock()
	item, exists := _registry.items[qualifiedName]
	return item, exists
}

func DeregisterItem(qualifiedName string) {
	_registry.mu.Lock()
	defer _registry.mu.Unlock()
	delete(_registry.items, qualifiedName)
}

// Get the map of registered types
// If a prefix is not an empty string, all registered items of
// name starting with prefix is included.  If prefix is empty
// all name and mapped types are returned
func GetRegisteredTypes(prefix string) map[string]reflect.Type {
	result := make(map[string]reflect.Type)

	_registry.mu.RLock()
	defer _registry.mu.RUnlock()
	prefix, filter := asNamespacePrefix(prefix)

	for k, v := range _registry.items {
		if filter && !strings.HasPrefix(k, prefix) {
			continue
		}
		if v == nil {
			result[k] = nil
		} else {
			result[k] = UnwrapType(reflect.TypeOf(v))
		}
	}

	return result
}

// Get the map of registered types
// If a prefix is not an empty string, all registered items of
// name starting with prefix is included.  If prefix is empty
// all name and mapped types are returned
func GetRegisteredObjects(prefix string) map[string]any {
	result := make(map[string]any)

	_registry.mu.RLock()
	defer _registry.mu.RUnlock()
	prefix, filter := asNamespacePrefix(prefix)

	for k, v := range _registry.items {
		if filter && !strings.HasPrefix(k, prefix) {
			continue
		}
		result[k] = v
	}

	return result
}

func GetRegisteredNames() []string {
	_registry.mu.RLock()
	defer _registry.mu.RUnlock()
	keys := make([]string, 0, len(_registry.items))
	for k := range _registry.items {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys

}

// Given a splitChar, joinChar and a set of strings, return a string
// constructed as
// each empty string given is skipped
// for every non-empty string, split by splitChar
// all such parts, left to right, join with joinChar
// return the result
func SplitAndJoinStrings(splitChar, joinChar string, strs ...string) string {
	var parts []string

	for _, s := range strs {
		// Skip empty input strings completely
		if s == "" {
			continue
		}

		// Split the string
		tokens := strings.Split(s, splitChar)

		// Filter out empty substrings (e.g., consecutive dots or leading/trailing dots)
		for _, token := range tokens {
			if token != "" {
				parts = append(parts, token)
			}
		}
	}

	// If no valid tokens were collected, strings.Join will naturally return ""
	return strings.Join(parts, joinChar)
}

// Concatenate prefix and str with a : separator in between
// if prefix is empty, just reutrn str
func PrefixString(prefix, str string) string {
	if prefix == "" {
		return str
	}
	return fmt.Sprintf("%s:%s", prefix, str)
}

// Helper: Get env string with default value
// if the value is defined, return the trimmed value
// else return the trimmed defaultValue
func GetEnv(key, defaultValue string) string {
	if val, defined := os.LookupEnv(key); defined {
		return strings.TrimSpace(val)
	}
	return strings.TrimSpace(defaultValue)
}

// Helper: Get env bool with default value
// any error in processing the value into bool will result in false
func GetEnvAsBool(key string, defaultValue bool) bool {
	if v, e := strconv.ParseBool(GetEnv(key, strconv.FormatBool(defaultValue))); e != nil {
		return false
	} else {
		return v
	}
}

const PATH_TRAVERSAL_MAX_DEPTH = 5 * 2
const PATH_TRAVERSAL_DEFAULT_DEPTH = 3 * 2

const (
	DEFAULT_PASSWORD_VALIDITY_DAYS = 90
	MAX_PASSWORD_VALIDITY_DAYS     = 90
	DEFAULT_LIMIT_PER_FETCH        = 200
	DEFAULT_PAGE_SIZE              = 20

	AUTH_MODE_LOCAL = "local"
	AUTH_MODE_OIDC  = "oidc"

	RBAC_MODE_AUDIT   = "audit"
	RBAC_MODE_ENFORCE = "enforce"

	REALM_APP   = "app"
	REALM_ADMIN = "admin"
	REALM_SELF  = "sc"

	ChannelApp      = shared.ChannelApp
	ChannelAdmin    = shared.ChannelAdmin
	ChannelSelfCare = shared.ChannelSelfCare
	ChannelInternal = shared.ChannelInternal
)

type AuthChannel = shared.AuthChannel

// IsTenantAdminUser reports whether userID is the tenant's built-in administrator
// account (userId == mnemonic, case-insensitive).
func IsTenantAdminUser(userID, mnemonic string) bool {
	u := strings.TrimSpace(userID)
	m := strings.TrimSpace(mnemonic)
	return u != "" && m != "" && strings.EqualFold(u, m)
}

type OIDCConfig struct {
	IssuerURL         string   `json:"issuer_url,omitempty"`
	InternalIssuerURL string   `json:"internal_issuer_url,omitempty"`
	ClientID          string   `json:"client_id,omitempty"`
	ClientSecret      string   `json:"client_secret,omitempty"`
	ClientSecretEnv   string   `json:"client_secret_env,omitempty"`
	RedirectURL       string   `json:"redirect_url,omitempty"`
	Scopes            []string `json:"scopes,omitempty"`
	UserIDClaim       string   `json:"user_id_claim,omitempty"`
	Label             string   `json:"label,omitempty"`
}

func (o *OIDCConfig) ResolveClientSecret() string {
	if o == nil {
		return ""
	}
	if envName := strings.TrimSpace(o.ClientSecretEnv); envName != "" {
		if val := strings.TrimSpace(os.Getenv(envName)); val != "" {
			return val
		}
	}
	return strings.TrimSpace(o.ClientSecret)
}

func (o *OIDCConfig) ResolveBackchannelIssuer() string {
	if o == nil {
		return ""
	}
	if v := strings.TrimSpace(o.InternalIssuerURL); v != "" {
		return strings.TrimRight(v, "/")
	}
	return strings.TrimRight(strings.TrimSpace(o.IssuerURL), "/")
}

type ModuleConfig struct {
	Name                  string `json:"name"`
	Path                  string `json:"path,omitempty"`
	Mode                  string `json:"mode,omitempty"`
	BaseURL               string `json:"base_url,omitempty"`
	PathTraversalMaxDepth uint8  `json:"path_traversal_max_depth,omitempty"`
	DefaultLocale         string `json:"default_locale,omitempty"`
}

type TenantConfig struct {
	Mnemonic                  string         `json:"mnemonic"`
	Name                      string         `json:"name"`
	BrandName                 string         `json:"brand_name,omitempty"`
	SignKey                   string         `json:"sign_key,omitempty"`
	Modules                   []ModuleConfig `json:"modules"`
	BaseURL                   string         `json:"base_url,omitempty"`
	DefaultLocale             string         `json:"default_locale,omitempty"`
	PathTraversalMaxDepth     uint8          `json:"path_traversal_max_depth,omitempty"`
	DatabaseConnectString     string         `json:"db_connect_string,omitempty"`
	OLAPDatabaseConnectString string         `json:"olap_db_connect_string,omitempty"`
	TimeZone                  string         `json:"timezone,omitempty"`
	GeminiAPIKey              string         `json:"gemini_api_key,omitempty"`
	ClaudeAPIKey              string         `json:"claude_api_key,omitempty"`
	OpenAIAPIKey              string         `json:"openai_api_key,omitempty"`
	LocalInferenceURL         string         `json:"local_inference_url,omitempty"`
	LLMModel                  string         `json:"llm_model,omitempty"`
	AgentMaxLoops             int            `json:"agent_max_loops,omitempty"`
	LongRunningTimeoutSeconds int            `json:"long_running_timeout_seconds,omitempty"`
	LimitPerFetch             int            `json:"limit_per_fetch,omitempty"`
	PageSize                  int            `json:"page_size,omitempty"`
	PasswordValidityDays      int            `json:"password_validity_days,omitempty"`
	AuthMode                  string         `json:"auth_mode,omitempty"`
	RBACMode                  string         `json:"rbac_mode,omitempty"`
	OIDC                      *OIDCConfig      `json:"oidc,omitempty"`
	SelfCare                  *SelfCareConfig  `json:"selfcare,omitempty"`
	RateLimit                 *RateLimitConfig `json:"rate_limit,omitempty"`
}

// RateLimitConfig allows optional per-tenant overrides of API, per-user, long-running, and auth rate limits.
// Zero values inherit server-level VAPP_RATE_LIMIT_* defaults.
type RateLimitConfig struct {
	Enabled               *bool   `json:"enabled,omitempty"`
	RequestsPerSecond     float64 `json:"requests_per_second,omitempty"`
	Burst                 int     `json:"burst,omitempty"`
	UserRequestsPerSecond float64 `json:"user_requests_per_second,omitempty"`
	UserBurst             int     `json:"user_burst,omitempty"`
	LongRunningRPS        float64 `json:"long_running_rps,omitempty"`
	LongRunningBurst      int     `json:"long_running_burst,omitempty"`
	LongRunningUserRPS    float64 `json:"long_running_user_rps,omitempty"`
	LongRunningUserBurst  int     `json:"long_running_user_burst,omitempty"`
	AuthRPS               float64 `json:"auth_rps,omitempty"`
	AuthBurst             int     `json:"auth_burst,omitempty"`
	AuthTenantRPS         float64 `json:"auth_tenant_rps,omitempty"`
	AuthTenantBurst       int     `json:"auth_tenant_burst,omitempty"`
}

// SelfCareConfig controls the isolated customer self-care portal (theself / /api/:mnemonic/sc/*).
type SelfCareConfig struct {
	Enabled              bool                `json:"enabled"`
	SelfRegisterEnabled  bool                `json:"self_register_enabled"`
	AllowMultiplePerRoot bool                `json:"allow_multiple_per_root,omitempty"`
	RootModule           string              `json:"root_module"`
	RootEntity           string              `json:"root_entity"`
	MatchFields          []string            `json:"match_fields,omitempty"`
	OwnershipM2M         []string            `json:"ownership_m2m,omitempty"`
	AllowedChildTypes    []string            `json:"allowed_child_types,omitempty"`
	CatalogChildren      map[string][]string `json:"catalog_children,omitempty"`
	HiddenEntities       []string            `json:"hidden_entities,omitempty"`
	HiddenFields         map[string][]string `json:"hidden_fields,omitempty"`
	ChatEnabled          *bool               `json:"chat_enabled,omitempty"`
	ChatAllowSRCreate    *bool               `json:"chat_allow_sr_create,omitempty"`
}

func (s *SelfCareConfig) IsEnabled() bool {
	return s != nil && s.Enabled && strings.TrimSpace(s.RootModule) != "" && strings.TrimSpace(s.RootEntity) != ""
}

func (s *SelfCareConfig) IsChatEnabled() bool {
	if s == nil {
		return false
	}
	if s.ChatEnabled == nil {
		return true
	}
	return *s.ChatEnabled
}

func (s *SelfCareConfig) IsChatSRCreateAllowed() bool {
	if s == nil || !s.IsChatEnabled() {
		return false
	}
	if s.ChatAllowSRCreate == nil {
		return true
	}
	return *s.ChatAllowSRCreate
}

// SelfCareScope binds an authenticated external self-care customer to a single domain root entity.
type SelfCareScope struct {
	SelfUserID uint64
	LoginID    string
	RootModule string
	RootEntity string
	RootID     uint64
	RootLabel  string
	Config     SelfCareConfig
}

var SelfCareScopeKey = TypedContextKey[SelfCareScope]{Name: "selfCareScope"}

func WithSelfCareScope(ctx context.Context, scope SelfCareScope) context.Context {
	return WithValue(ctx, SelfCareScopeKey, scope)
}

func GetSelfCareScope(ctx context.Context) (SelfCareScope, bool) {
	if ctx == nil {
		return SelfCareScope{}, false
	}
	s, ok := GetValue(ctx, SelfCareScopeKey)
	if !ok || s.SelfUserID == 0 || s.RootID == 0 || strings.TrimSpace(s.RootModule) == "" || strings.TrimSpace(s.RootEntity) == "" {
		return SelfCareScope{}, false
	}
	return s, true
}

func IsSelfCareContext(ctx context.Context) bool {
	_, ok := GetSelfCareScope(ctx)
	return ok
}

func (c TenantConfig) GetRBACMode() string {
	switch strings.ToLower(strings.TrimSpace(c.RBACMode)) {
	case RBAC_MODE_AUDIT:
		return RBAC_MODE_AUDIT
	default:
		return RBAC_MODE_ENFORCE
	}
}

func (c TenantConfig) GetAuthMode() string {
	if strings.EqualFold(strings.TrimSpace(c.AuthMode), AUTH_MODE_OIDC) {
		if c.OIDC != nil && strings.TrimSpace(c.OIDC.IssuerURL) != "" && strings.TrimSpace(c.OIDC.ClientID) != "" {
			return AUTH_MODE_OIDC
		}
	}
	return AUTH_MODE_LOCAL
}

func (c TenantConfig) GetOLTPConnectString() string {
	return strings.TrimSpace(c.DatabaseConnectString)
}

func (c TenantConfig) GetOLAPConnectString() string {
	if olapCS := strings.TrimSpace(c.OLAPDatabaseConnectString); olapCS != "" {
		return olapCS
	}
	return c.GetOLTPConnectString()
}

func (c TenantConfig) HasSeparateOLAPDatabase() bool {
	oltp := c.GetOLTPConnectString()
	olap := c.GetOLAPConnectString()
	return olap != "" && olap != oltp
}

// GetLimitPerFetch returns the tenant's configured fetch limit, or DEFAULT_LIMIT_PER_FETCH.
func (c TenantConfig) GetLimitPerFetch() int {
	if c.LimitPerFetch > 0 {
		return c.LimitPerFetch
	}
	return DEFAULT_LIMIT_PER_FETCH
}

// GetPageSize returns the tenant's configured page size, or DEFAULT_PAGE_SIZE.
func (c TenantConfig) GetPageSize() int {
	if c.PageSize > 0 {
		return c.PageSize
	}
	return DEFAULT_PAGE_SIZE
}

// HasModule reports whether moduleName is permitted for this tenant (either a built-in
// platform module or explicitly licensed in c.Modules).
func (c TenantConfig) HasModule(moduleName string) bool {
	if IsDefaultAllowedModule(moduleName) {
		return true
	}
	trimmed := strings.TrimSpace(moduleName)
	if trimmed == "" {
		return false
	}
	for _, m := range c.Modules {
		if strings.EqualFold(strings.TrimSpace(m.Name), trimmed) {
			return true
		}
	}
	return false
}

// Context Keys
type TypedContextKey[T any] = shared.TypedContextKey[T]

func WithValue[T any](ctx context.Context, key TypedContextKey[T], val T) context.Context {
	return shared.WithValue(ctx, key, val)
}

func GetValue[T any](ctx context.Context, key TypedContextKey[T]) (T, bool) {
	return shared.GetValue(ctx, key)
}

var (
	systemMnemonicKey = TypedContextKey[string]{Name: "sysMnemonic"}
	systemConfigKey   = TypedContextKey[TenantConfig]{Name: "sysConfig"}
	systemLocaleKey   = TypedContextKey[string]{Name: "sysLocale"}

	TenantConfigKey   = TypedContextKey[TenantConfig]{Name: "tenantConfig"}
	UserIdKey         = shared.UserIdKey
	TenantLocaleKey   = shared.TenantLocaleKey
	TenantMnemonicKey = shared.TenantMnemonicKey
	CaseSensitiveKey  = shared.CaseSensitiveKey
	IncludeDeletedKey = shared.IncludeDeletedKey
)

type SystemContext struct {
	context.Context
}

func (c SystemContext) GetMnemonic() string {
	if c.Context == nil {
		return ""
	}
	v, _ := GetValue(c.Context, systemMnemonicKey)
	return v
}

func (c SystemContext) GetConfig() TenantConfig {
	if c.Context == nil {
		return TenantConfig{}
	}
	v, _ := GetValue(c.Context, systemConfigKey)
	return v
}

func (c SystemContext) GetLocale() string {
	if c.Context == nil {
		return ""
	}
	v, _ := GetValue(c.Context, systemLocaleKey)
	return v
}

func GetSysContext() SystemContext {
	if sysContext.GetMnemonic() == "" {
		panic("sysContext uninitialized")
	}
	return sysContext
}

func GetSysMnemonic() string {
	return sysContext.GetMnemonic()
}

func GetSysUserId() string {
	return sysContext.GetMnemonic()
}

func GetSystemConfig(ctx context.Context) (TenantConfig, bool) {
	return GetValue(ctx, systemConfigKey)
}

func WithTenantConfig(ctx context.Context, cfg TenantConfig) context.Context {
	return WithValue(ctx, TenantConfigKey, cfg)
}

func GetTenantConfig(ctx context.Context) (TenantConfig, bool) {
	return GetValue(ctx, TenantConfigKey)
}

// ResolvePasswordValidityDays returns the effective password validity window in days
// from the active TenantConfig, defaulting to DEFAULT_PASSWORD_VALIDITY_DAYS (90)
// and strictly capped at MAX_PASSWORD_VALIDITY_DAYS (90).
func ResolvePasswordValidityDays(ctx context.Context) int {
	if cfg, ok := GetTenantConfig(ctx); ok && cfg.PasswordValidityDays > 0 {
		if cfg.PasswordValidityDays > MAX_PASSWORD_VALIDITY_DAYS {
			return MAX_PASSWORD_VALIDITY_DAYS
		}
		return cfg.PasswordValidityDays
	}
	return DEFAULT_PASSWORD_VALIDITY_DAYS
}

// ResolveLimitPerFetch returns the active tenant's fetch limit from ctx, defaulting to DEFAULT_LIMIT_PER_FETCH.
func ResolveLimitPerFetch(ctx context.Context) int {
	if cfg, ok := GetTenantConfig(ctx); ok {
		return cfg.GetLimitPerFetch()
	}
	return DEFAULT_LIMIT_PER_FETCH
}

// ResolvePageSize returns the active tenant's page size from ctx, defaulting to DEFAULT_PAGE_SIZE.
func ResolvePageSize(ctx context.Context) int {
	if cfg, ok := GetTenantConfig(ctx); ok {
		return cfg.GetPageSize()
	}
	return DEFAULT_PAGE_SIZE
}

// ResolveActor returns the trimmed user ID from ctx, falling back to GetSysUserId() or "system".
func ResolveActor(ctx context.Context) string {
	if actor, ok := GetUserId(ctx); ok {
		if trimmed := strings.TrimSpace(actor); trimmed != "" {
			return trimmed
		}
	}
	if sysUser := strings.TrimSpace(GetSysUserId()); sysUser != "" {
		return sysUser
	}
	return "system"
}

var (
	WithTenantMnemonic = shared.WithTenantMnemonic
	GetTenantMnemonic  = shared.GetTenantMnemonic
	WithUserId         = shared.WithUserId
	GetUserId          = shared.GetUserId
	WithLocale         = shared.WithLocale
	GetLocale          = shared.GetLocale
	WithCaseSensitive  = shared.WithCaseSensitive
	IsCaseSensitive    = shared.IsCaseSensitive
	WithIncludeDeleted = shared.WithIncludeDeleted
	IsIncludeDeleted   = shared.IsIncludeDeleted
	WithAuthChannel    = shared.WithAuthChannel
	GetAuthChannel     = shared.GetAuthChannel
	WithIdentity       = shared.WithIdentity
)

func PrintBuildInfo() {
	if info, ok := debug.ReadBuildInfo(); ok {
		fmt.Printf("App Module Path : %s\n", info.Main.Path)
		fmt.Printf("Main Version    : %s\n", info.Main.Version)
		fmt.Printf("Go Version      : %s\n", info.GoVersion)
		for _, setting := range info.Settings {
			if setting.Key == "vcs.revision" || setting.Key == "vcs.time" || setting.Key == "vcs.modified" {
				fmt.Printf("  %s: %s\n", setting.Key, setting.Value)
			}
		}
	}
}

func GetUnderlyingType(v any) reflect.Type {
	if v == nil {
		return nil
	}
	var t reflect.Type
	if rt, ok := v.(reflect.Type); ok {
		t = rt
	} else {
		t = reflect.TypeOf(v)
	}
	if t == nil {
		return nil
	}

	for t.Kind() == reflect.Pointer || t.Kind() == reflect.Slice ||
		t.Kind() == reflect.Array || t.Kind() == reflect.Chan ||
		t.Kind() == reflect.Map {
		t = t.Elem()
	}
	return t
}

// GetPackageName accepts any runtime value (or reflect.Type) and returns:
// 1. The full package import path (e.g., "database/sql")
// 2. The short package name (e.g., "sql")
func GetPackageName(v any) (fullPath string, shortName string) {
	t := GetUnderlyingType(v)
	if v == nil {
		return "", ""
	}

	fullPath = t.PkgPath()
	if fullPath == "" {
		return
	}

	return fullPath, path.Base(fullPath)
}

func GetQualifiedName(v any) (fullPath string, base string, qualifiedName string) {
	t := GetUnderlyingType(v)
	fullPath, base = GetPackageName(t)
	if base == "" {
		return fullPath, base, t.Name()
	}
	return fullPath, base, fmt.Sprintf("%s.%s", base, t.Name())
}

// Given a slice, insert newItem before target.  The insertion happens
// before the first instance of target string.  Assuming that there
// is only one target in the slice.  If target doesn't exist, append
// newItem to the slice
func InsertBefore(slice []string, target string, newItem string) []string {
	if slices.Contains(slice, newItem) {
		return slice
	}
	for i, v := range slice {
		if v == target {
			slice = append(slice, "")
			copy(slice[i+1:], slice[i:])
			slice[i] = newItem
			return slice
		}
	}
	return append(slice, newItem)
}

// Parse a string into map of map[string]any
func ParseMap(input []byte) (map[string]any, error) {
	data := make(map[string]any)
	err := json.Unmarshal(input, &data)
	return data, err
}

// ToDate normalizes any Go time.Time to midnight UTC (YYYY-MM-DD 00:00:00 UTC)
func ToDate(t time.Time) time.Time {
	if t.IsZero() {
		return t
	}
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
}

func ExitWithMessage(exitCode int, err error) {
	fmt.Fprintf(os.Stderr, "%v\n", err)
	os.Exit(exitCode)
}

func IsPointerOrSliceOfPointers(t reflect.Type) bool {
	if t == nil {
		return false
	}
	switch t.Kind() {
	case reflect.Pointer:
		return true
	case reflect.Slice, reflect.Array:
		return t.Elem().Kind() == reflect.Pointer
	case reflect.Map:
		return t.Elem().Kind() == reflect.Pointer
	default:
		return false
	}
}

var IsPointer = IsPointerOrSliceOfPointers

// UnwrapType strips Pointers, Slices, Maps, and Arrays to get the underlying reflect.Type
func UnwrapType(t reflect.Type) reflect.Type {
	if t != nil && (t.Kind() == reflect.Pointer || t.Kind() == reflect.Slice || t.Kind() == reflect.Array || t.Kind() == reflect.Map) {
		t = t.Elem()
	}
	if t != nil && t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	return t
}

// Non-generic version (unwraps pointers on target and v)
func IsType(target reflect.Type, v any) bool {
	if v == nil {
		return UnwrapType(target) == nil
	}
	return target == UnwrapType(reflect.TypeOf(v))
}

// Generic version (unwraps pointers on T and v)
func IsOfType[T any](v any) bool {
	return IsType(reflect.TypeFor[T](), v)
}

func CastToBaseValue(target reflect.Type, v any) (reflect.Value, bool) {
	if v == nil {
		return reflect.Value{}, false
	}

	val := reflect.ValueOf(v)

	// Unwrap target and v pointers
	for target != nil && target.Kind() == reflect.Pointer {
		target = target.Elem()
	}
	for val.Kind() == reflect.Pointer {
		if val.IsNil() {
			return reflect.Value{}, false
		}
		val = val.Elem()
	}

	if val.Type() == target {
		return val, true
	}

	return reflect.Value{}, false
}

// Extract coerces an untyped value (e.g. from JSON maps or projected rows) into T.
// Supports pointer unwrapping/wrapping (e.g. Extract[*time.Time]), numeric coercions,
// ISO/date string parsing for time.Time, bool, and string. Returns the zero value of T
// if val is nil or cannot be converted.
func Extract[T any](val any) T {
	var zero T
	if val == nil {
		return zero
	}
	if direct, ok := val.(T); ok {
		return direct
	}

	target := reflect.TypeFor[T]()
	wantPtr := target.Kind() == reflect.Pointer
	elemType := target
	if wantPtr {
		elemType = target.Elem()
	}

	rv, ok := extractAs(val, elemType)
	if !ok {
		return zero
	}
	if wantPtr {
		ptr := reflect.New(elemType)
		ptr.Elem().Set(rv)
		return ptr.Interface().(T)
	}
	return rv.Interface().(T)
}

func GetDatabaseName(connectString string) string {
	if dialect, err := InferDialectFromDBCS(connectString); err == nil {
		return dialect
	}
	return strings.Split(connectString, "://")[0]
}

// InferDialectFromDBCS infers and normalizes the database dialect name ("postgres", "mysql", "mariadb")
// from a connection specification scheme.
func InferDialectFromDBCS(connectionSpec string) (string, Err) {
	before, after, found := strings.Cut(strings.TrimSpace(connectionSpec), DB_SPEC_SEPARATOR)
	if !found || after == "" {
		return "", AsErr(ErrInvalidDatabase, connectionSpec)
	}
	switch strings.ToLower(strings.TrimSpace(before)) {
	case POSTGRES_DIALECT, "postgresql":
		return POSTGRES_DIALECT, nil
	case MYSQL_DIALECT:
		return MYSQL_DIALECT, nil
	case MARIADB_DIALECT:
		return MARIADB_DIALECT, nil
	default:
		return "", AsErr(ErrUnsupportedDatabase, connectionSpec)
	}
}

// MaskDBSpec redacts the password segment in a database connection string for safe logging.
func MaskDBSpec(connectionSpec string) string {
	s := strings.TrimSpace(connectionSpec)
	if s == "" {
		return ""
	}
	scheme := ""
	rest := s
	if before, after, ok := strings.Cut(s, DB_SPEC_SEPARATOR); ok {
		scheme = before + DB_SPEC_SEPARATOR
		rest = after
	}
	atIdx := strings.Index(rest, "@")
	if atIdx <= 0 {
		return s
	}
	userInfo := rest[:atIdx]
	colonIdx := strings.Index(userInfo, ":")
	if colonIdx < 0 {
		return s
	}
	return scheme + userInfo[:colonIdx+1] + "***" + rest[atIdx:]
}

// GenerateRandomString generates a random string of the specified length.
// It includes lowercase/uppercase letters, numbers, and the symbols !@$%^*_-|
func GenerateRandomString(length uint8) string {
	if length < 8 {
		length = 8
	}
	b := make([]byte, length)
	charsetLen := big.NewInt(int64(len(charset)))
	var i uint8
	i = 0
	for i < length {
		// Generate a secure random index for the charset
		randomIndex, err := rand.Int(rand.Reader, charsetLen)
		// ignore error and continue with the next random read
		if err != nil {
			continue
		}
		b[i] = charset[randomIndex.Int64()]
		i++
	}

	return string(b)
}

const DEFAULT_TIMEZONE = "+05:30"

func VerifyConfig(cfg *TenantConfig) *TenantConfig {
	if cfg.DefaultLocale != "" {
		for _, m := range cfg.Modules {
			if m.DefaultLocale == "" {
				m.DefaultLocale = cfg.DefaultLocale
			}
		}
	}
	if cfg.AgentMaxLoops <= 0 || cfg.AgentMaxLoops > 6 {
		cfg.AgentMaxLoops = 4
	}
	if cfg.LimitPerFetch <= 0 || cfg.LimitPerFetch > 200 {
		cfg.LimitPerFetch = 200
	}
	if cfg.PageSize <= 0 || cfg.PageSize > 20 {
		cfg.PageSize = 20
	}
	if cfg.PasswordValidityDays <= 0 || cfg.PasswordValidityDays > MAX_PASSWORD_VALIDITY_DAYS {
		cfg.PasswordValidityDays = DEFAULT_PASSWORD_VALIDITY_DAYS
	}
	cfg.AuthMode = cfg.GetAuthMode()
	if cfg.PathTraversalMaxDepth < PATH_TRAVERSAL_DEFAULT_DEPTH {
		cfg.PathTraversalMaxDepth = PATH_TRAVERSAL_DEFAULT_DEPTH
	}
	if cfg.PathTraversalMaxDepth > PATH_TRAVERSAL_MAX_DEPTH {
		cfg.PathTraversalMaxDepth = PATH_TRAVERSAL_MAX_DEPTH
	}
	for _, m := range cfg.Modules {
		if m.PathTraversalMaxDepth < cfg.PathTraversalMaxDepth {
			m.PathTraversalMaxDepth = cfg.PathTraversalMaxDepth
		}
		if m.PathTraversalMaxDepth > cfg.PathTraversalMaxDepth {
			m.PathTraversalMaxDepth = cfg.PathTraversalMaxDepth
		}
	}
	if cfg.SignKey == "" {
		cfg.SignKey = GenerateRandomString(64)
	}
	if cfg.TimeZone == "" {
		cfg.TimeZone = DEFAULT_TIMEZONE
	}
	return cfg
}

func AsConfig(data map[string]any) (TenantConfig, Err) {
	var cfg TenantConfig
	if bytes, err := json.Marshal(data); err != nil {
		return cfg, AsErr(ErrSystem, err)
	} else {
		if err := json.Unmarshal(bytes, &cfg); err != nil {
			return cfg, AsErr(ErrSystem, err)
		}
	}
	return *VerifyConfig(&cfg), nil
}

const DB_SPEC_SEPARATOR = "://"
const POSTGRES_DRIVER = "pgx"
const MYSQL_DRIVER = "mysql"
const MARIADB_DRIVER = MYSQL_DRIVER

const POSTGRES_DIALECT = "postgres"
const MYSQL_DIALECT = "mysql"
const MARIADB_DIALECT = "mariadb"

var SUPPORTED_DRIVERS = []string{POSTGRES_DRIVER, MYSQL_DRIVER, MARIADB_DRIVER}

func ValidateDBSpec(connectionSpec string) (validatedSpec, driverName, dialectName string, cerr Err) {
	connectionSpec = strings.TrimSpace(connectionSpec)
	dialectName, cerr = InferDialectFromDBCS(connectionSpec)
	if cerr != nil {
		return "", "", "", cerr
	}
	before, after, _ := strings.Cut(connectionSpec, DB_SPEC_SEPARATOR)

	switch dialectName {
	case POSTGRES_DIALECT:
		if !strings.EqualFold(before, POSTGRES_DIALECT) {
			connectionSpec = POSTGRES_DIALECT + DB_SPEC_SEPARATOR + after
		}
		return connectionSpec, POSTGRES_DRIVER, POSTGRES_DIALECT, nil
	case MYSQL_DIALECT:
		return after, MYSQL_DRIVER, MYSQL_DIALECT, nil
	case MARIADB_DIALECT:
		return after, MARIADB_DRIVER, MARIADB_DIALECT, nil
	default:
		return "", "", "", AsErr(ErrUnsupportedDatabase, connectionSpec)
	}
}

func GetItemForName[T any](qualifiedName string) (*T, bool, Err) {
	v, exists := GetItem(qualifiedName)
	if !exists {
		return nil, exists, nil
	}

	if ptr, ok := v.(*T); ok {
		return ptr, true, nil
	}

	if val, ok := v.(T); ok {
		return &val, true, nil
	}

	return nil, false, AsErr(ErrInvalidValue, fmt.Sprintf("%s is not of the type %T", qualifiedName, reflect.TypeFor[T]()))
}
