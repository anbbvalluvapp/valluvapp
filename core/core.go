package core

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io/fs"
	"math/big"
	"os"
	"path"
	"path/filepath"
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
	ToSnakeCase  = shared.ToSnakeCase
	ToPascalCase = shared.ToPascalCase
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
		if filter && strings.HasPrefix(k, prefix) {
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
	keys := make([]string, len(_registry.items))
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

// FindAndLoadLicense scans the startDir and all subfolders for the target file
func FindAndLoadContents(startDir string, targetFilename string) (contents []byte, pathFound string, err Err) {
	// WalkDir recursively traverses the directory tree
	e := filepath.WalkDir(startDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err // Prevent panicking on permission errors
		}

		// Check if we found the file
		if !d.IsDir() && d.Name() == targetFilename {
			pathFound = path

			// Read the file content
			data, readErr := os.ReadFile(path)
			if readErr != nil {
				return readErr
			}
			contents = data

			// Return a special error to stop searching immediately once found
			return filepath.SkipAll
		}
		return nil
	})

	if pathFound == "" {
		err = AsErr(ErrNotFound, startDir+":"+targetFilename, e)
	}

	return contents, pathFound, err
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

const charset = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789!@$%^*_-|"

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

// ExpandEnvWithDefaults expands $VAR, ${VAR}, ${VAR:-default} (when unset or empty),
// and ${VAR-default} (when unset) using POSIX parameter-expansion semantics.
func ExpandEnvWithDefaults(s string) string {
	return os.Expand(s, func(expr string) string {
		if name, def, ok := strings.Cut(expr, ":-"); ok {
			if val, exists := os.LookupEnv(name); exists && val != "" {
				return val
			}
			return ExpandEnvWithDefaults(def)
		}
		if name, def, ok := strings.Cut(expr, "-"); ok {
			if val, exists := os.LookupEnv(name); exists {
				return val
			}
			return ExpandEnvWithDefaults(def)
		}
		return os.Getenv(expr)
	})
}
