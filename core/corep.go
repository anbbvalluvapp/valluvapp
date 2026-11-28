package core

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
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
	contents, _, cerr := FindAndLoadContents(startdir, filename)
	if cerr != nil {
		return cerr
	}
	for _, line := range strings.Split(string(contents), "\n") {
		line := strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		key = strings.TrimSpace(key)
		if !ok || key == "" {
			continue
		}
		if strings.Contains(value, "#") {
			value, _, _ = strings.Cut(value, "#")
		}
		trimmedRaw := strings.TrimSpace(value)
		var unquoted string
		var err error
		switch {
		case len(trimmedRaw) >= 2 && strings.HasPrefix(trimmedRaw, `"`) && strings.HasSuffix(trimmedRaw, `"`):
			unquoted, err = strconv.Unquote(trimmedRaw)
		case len(trimmedRaw) >= 2 && strings.HasPrefix(trimmedRaw, `'`) && strings.HasSuffix(trimmedRaw, `'`):
			unquoted = trimmedRaw[1 : len(trimmedRaw)-1]
		default:
			unquoted, err = strconv.Unquote(`"` + trimmedRaw + `"`)
		}
		if err == nil {
			trimmedVal := strings.TrimSpace(unquoted)
			if trimmedVal == "" {
				continue
			}
			if slices.Contains(skipLoading, key) {
				continue
			}
			if val, exists := os.LookupEnv(key); exists && strings.TrimSpace(val) != "" {
				continue
			}
			os.Setenv(key, ExpandEnvWithDefaults(trimmedVal))
		} else {
			log.Printf("Key %s ignored. error %v", key, err)
		}
	}
	return cerr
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
