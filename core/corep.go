package core

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"time"
	"valluvapp/shared"
)

type registry struct {
	mu    sync.RWMutex
	items map[string]any
}

var _registry = &registry{
	items: make(map[string]any, 0),
}

var ENV_VARIABLES = [][]string{
	{"VAPP_SYSID", ""},
	{"VAPP_OLTP_DBU", ""},
	{"VAPP_OLTP_DBP", ""},
	{"VAPP_OLTP_DBS", ""},
	{"VAPP_OLTP_DBCS", ""},
	{"VAPP_OLAP_DBU"},
	{"VAPP_OLAP_DBP"},
	{"VAPP_OLAP_DBS"},
	{"VAPP_OLAP_DBCS"},
	{"VAPP_JWT_KEY", ""},
	{"VAPP_SYSPASSWORD", ""},
	{"TZ", "Asia/Kolkata"},
	{"VAPP_LOCAL_INFERENCE_URL"},
	{"VAPP_LLM_MODEL"},
	{"VAPP_GEMINI_API_KEY"},
	{"VAPP_CLAUDE_API_KEY"},
	{"VAPP_OPENAI_API_KEY"},
	{"VAPP_TENANT_DIR", "/app/tenants"},
	{"VAPP_HOOK_RELOAD_INTERVAL_MINUTES", "10"},
	{"VAPP_LOG_DIR"},
	{"VAPP_LOG_DBU"},
	{"VAPP_LOG_DBP"},
	{"VAPP_LOG_DBCS"},
	{"VAPP_DEFAULT_LOCALE"},
	{"VAPP_GIN_RECOVER", "true"},
	{"VAPP_GIN_MODE", "release"},
	{"VAPP_SVCS_PORT", "9280"},
	{"VAPP_TRUSTED_PROXIES"},
	{"VAPP_REQUIRE_SYSCONTEXT", "true"},
}

func asNamespacePrefix(prefix string) (string, bool) {
	if prefix == "" || prefix == ":" {
		return prefix, false
	}
	if strings.HasSuffix(prefix, ":") {
		return prefix, true
	}
	return prefix + ":", true
}

// loadEnvironmentFromFile parses key-value pairs from a file, unquotes values
// with escape sequences while handling comments, and populates the OS environment
// while avoiding keys specified in the skipLoading list.
func loadEnvironmentFromFile(startdir string, filename string, skipLoading []string) error {
	_, err := shared.LoadEnvFromFile(startdir, filename, skipLoading)
	return err
}

func getDBDetails() (string, string, string, string) {
	dbcs := GetEnv(ENV_OLTP_DBCONNECTSTRING, "")
	if strings.TrimSpace(dbcs) == "" {
		panic(fmt.Sprintf("%s not set in environment", ENV_OLTP_DBCONNECTSTRING))
	}
	dbu := GetEnv(ENV_OLTP_DBUSER, "")
	if strings.TrimSpace(dbu) == "" {
		panic(fmt.Sprintf("%s not set in environment", ENV_OLTP_DBUSER))
	}
	dbp := GetEnv(ENV_OLTP_DBPASSWORD, "")
	if strings.TrimSpace(dbp) == "" {
		panic(fmt.Sprintf("%s not set in environment", ENV_OLTP_DBPASSWORD))
	}
	dbs := GetEnv(ENV_OLTP_DBSERVER, "")
	if strings.TrimSpace(dbs) == "" {
		panic(fmt.Sprintf("%s not set in environment", ENV_OLTP_DBSERVER))
	}
	return dbcs, dbu, dbp, dbs
}

func resolveOLAPConnectString(oltpCS, oltpU, oltpP, oltpS string) string {
	olapCS := GetEnv(ENV_OLAP_DBCONNECTSTRING, "")
	if olapCS == "" {
		return oltpCS
	}
	u := GetEnv(ENV_OLAP_DBUSER, oltpU)
	p := GetEnv(ENV_OLAP_DBPASSWORD, oltpP)
	s := GetEnv(ENV_OLAP_DBSERVER, oltpS)
	olapCS = ExpandEnvWithDefaults(olapCS)
	olapCS = strings.ReplaceAll(olapCS, fmt.Sprintf("${%s}", ENV_OLAP_DBUSER), u)
	olapCS = strings.ReplaceAll(olapCS, fmt.Sprintf("${%s}", ENV_OLAP_DBPASSWORD), p)
	olapCS = strings.ReplaceAll(olapCS, fmt.Sprintf("${%s}", ENV_OLAP_DBSERVER), s)
	return olapCS
}

func parseModule(value string, defaultLocale string, pathTraversalMaxDepth uint8, mode string) (mc ModuleConfig, err Err) {
	value = strings.TrimSpace(value)
	if value == "" {
		err = AsErr(ErrInvalidValue, "Module name or spec missing")
		return
	}
	if strings.HasPrefix(value, "{") && strings.HasSuffix(value, "}") {
		if e := json.Unmarshal([]byte(value), &mc); e != nil {
			err = AsErr(ErrInvalidValue, e)
		}
		return
	}
	mc.Mode = mode
	mc.Name = value
	mc.Path = "/" + value
	mc.PathTraversalMaxDepth = pathTraversalMaxDepth
	mc.DefaultLocale = defaultLocale
	return
}

func createSystemConfig() TenantConfig {
	cs, u, p, s := getDBDetails()
	cs = ExpandEnvWithDefaults(cs)
	database := GetDatabaseName(cs)
	cs = strings.ReplaceAll(cs, fmt.Sprintf("${%s}", ENV_OLTP_DBUSER), u)
	cs = strings.ReplaceAll(cs, fmt.Sprintf("${%s}", ENV_OLTP_DBPASSWORD), p)
	cs = strings.ReplaceAll(cs, fmt.Sprintf("${%s}", ENV_OLTP_DBSERVER), s)
	olapCS := resolveOLAPConnectString(cs, u, p, s)

	ptmd, err := strconv.Atoi(GetEnv(ENV_PATH_TRAVERSAL_MAX_DEPTH, strconv.Itoa(PATH_TRAVERSAL_DEFAULT_DEPTH)))
	if err != nil || ptmd > PATH_TRAVERSAL_MAX_DEPTH || ptmd < 0 {
		ptmd = PATH_TRAVERSAL_DEFAULT_DEPTH
	}

	modules := make([]ModuleConfig, 0)
	defaultLocale := strings.TrimSpace(GetEnv(ENV_DEFAULT_LOCALE, ""))
	for i, n := range strings.Split(GetEnv(ENV_MODULES_CSV, DEFAULT_MODULES_LIST), ",") {
		if strings.TrimSpace(n) == "" {
			continue
		}
		m, e := parseModule(n, defaultLocale, uint8(ptmd), "local")
		if m.Name == "" || e != nil {
			log.Printf("%d specification for module invalid, err: %v\n", i, e)
			continue
		}
		modules = append(modules, m)
	}

	sysid := strings.ToLower(GetEnv(ENV_SYSID, ""))
	if sysid == "" || !strings.HasPrefix(sysid, "sys") {
		panic(AsErr(ErrInvalidMnemonic, fmt.Sprintf("system id %q must start with 'sys'", sysid)))
	}

	cfg := TenantConfig{
		Mnemonic:                  sysid,
		Name:                      fmt.Sprintf("Āṅgirasa, Bārhaspatya, Bhāradvāja Valluvapp - sysid:[%s], db:[%s]", sysid, database),
		DatabaseConnectString:     cs,
		OLAPDatabaseConnectString: olapCS,
		DefaultLocale:             defaultLocale,
		PathTraversalMaxDepth:     uint8(ptmd),
		SignKey:                   os.Getenv(ENV_JWT_KEY),
		Modules:                   modules,
	}
	return *VerifyConfig(&cfg)
}

var (
	envMandatoryOnce sync.Once
	envMandatoryKeys map[string]bool
)

var timeType = reflect.TypeFor[time.Time]()

const charset = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789!@$%^*_-|"

func extractAs(val any, target reflect.Type) (reflect.Value, bool) {
	if val == nil || target == nil {
		return reflect.Value{}, false
	}
	rv := reflect.ValueOf(val)
	for rv.Kind() == reflect.Pointer {
		if rv.IsNil() {
			return reflect.Value{}, false
		}
		rv = rv.Elem()
	}
	val = rv.Interface()

	if target == timeType {
		if t, ok := val.(time.Time); ok {
			if t.IsZero() {
				return reflect.Value{}, false
			}
			return reflect.ValueOf(t), true
		}
		if s, ok := val.(string); ok {
			s = strings.TrimSpace(s)
			for _, layout := range []string{time.RFC3339Nano, time.RFC3339, time.DateOnly, "2006-01-02 15:04:05"} {
				if parsed, err := time.Parse(layout, s); err == nil {
					return reflect.ValueOf(parsed), true
				}
			}
		}
		return reflect.Value{}, false
	}

	if rv.Type().AssignableTo(target) {
		return rv, true
	}

	switch target.Kind() {
	case reflect.String:
		return reflect.ValueOf(fmt.Sprint(val)).Convert(target), true

	case reflect.Bool:
		if s, ok := val.(string); ok {
			if b, err := strconv.ParseBool(strings.TrimSpace(s)); err == nil {
				return reflect.ValueOf(b).Convert(target), true
			}
		}

	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		var u uint64
		var ok bool
		switch v := val.(type) {
		case json.Number:
			if parsed, err := strconv.ParseUint(strings.TrimSpace(v.String()), 10, 64); err == nil {
				u, ok = parsed, true
			}
		case string:
			if parsed, err := strconv.ParseUint(strings.TrimSpace(v), 10, 64); err == nil {
				u, ok = parsed, true
			}
		default:
			switch rv.Kind() {
			case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
				u, ok = rv.Uint(), true
			case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
				if i := rv.Int(); i >= 0 {
					u, ok = uint64(i), true
				}
			case reflect.Float32, reflect.Float64:
				if f := rv.Float(); f >= 0 {
					u, ok = uint64(f), true
				}
			}
		}
		if ok {
			out := reflect.New(target).Elem()
			out.SetUint(u)
			return out, true
		}

	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		var i int64
		var ok bool
		switch v := val.(type) {
		case json.Number:
			if parsed, err := v.Int64(); err == nil {
				i, ok = parsed, true
			}
		case string:
			if parsed, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64); err == nil {
				i, ok = parsed, true
			}
		default:
			switch rv.Kind() {
			case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
				i, ok = rv.Int(), true
			case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
				i, ok = int64(rv.Uint()), true
			case reflect.Float32, reflect.Float64:
				i, ok = int64(rv.Float()), true
			}
		}
		if ok {
			out := reflect.New(target).Elem()
			out.SetInt(i)
			return out, true
		}

	case reflect.Float32, reflect.Float64:
		var f float64
		var ok bool
		switch v := val.(type) {
		case json.Number:
			if parsed, err := v.Float64(); err == nil {
				f, ok = parsed, true
			}
		case string:
			if parsed, err := strconv.ParseFloat(strings.TrimSpace(v), 64); err == nil {
				f, ok = parsed, true
			}
		default:
			switch rv.Kind() {
			case reflect.Float32, reflect.Float64:
				f, ok = rv.Float(), true
			case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
				f, ok = float64(rv.Int()), true
			case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
				f, ok = float64(rv.Uint()), true
			}
		}
		if ok {
			out := reflect.New(target).Elem()
			out.SetFloat(f)
			return out, true
		}
	}

	return reflect.Value{}, false
}

func checkMandatoryEnv() (missing []string, found []string) {
	envMandatoryOnce.Do(func() {
		envMandatoryKeys = make(map[string]bool, len(ENV_VARIABLES))
		for _, entry := range ENV_VARIABLES {
			if len(entry) >= 2 && entry[1] == "" {
				if key := strings.ToUpper(strings.TrimSpace(entry[0])); key != "" {
					envMandatoryKeys[key] = true
				}
			}
		}
	})

	for i, entry := range ENV_VARIABLES {
		if len(entry) == 0 {
			continue
		}
		key := strings.ToUpper(strings.TrimSpace(entry[0]))
		if key == "" {
			continue
		}
		v, ok := os.LookupEnv(key)
		hasEnvVal := ok && strings.TrimSpace(v) != ""
		if hasEnvVal {
			if len(entry) == 1 {
				ENV_VARIABLES[i] = append(entry, v)
			} else {
				ENV_VARIABLES[i][1] = v
			}
		}
		if envMandatoryKeys[key] {
			if !hasEnvVal {
				missing = append(missing, key)
			} else {
				found = append(found, key)
			}
		}
	}
	return
}

func withSystem(mnemonic string, defaultLocale string, cfg TenantConfig) (ctx context.Context) {
	ctx = context.Background()
	ctx = WithValue(ctx, systemMnemonicKey, mnemonic)
	ctx = WithValue(ctx, systemConfigKey, cfg)
	ctx = WithValue(ctx, TenantConfigKey, cfg)
	ctx = WithValue(ctx, systemLocaleKey, defaultLocale)
	return ctx
}
