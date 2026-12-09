package core

import (
	"log"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"
)

var (
	sysContext SystemContext
)

const ENV_PREFIX = "VAPP"
const ENV_SYSID = ENV_PREFIX + "_SYSID"
const ENV_OLTP_DBCONNECTSTRING = ENV_PREFIX + "_OLTP_DBCS"
const ENV_OLTP_DBUSER = ENV_PREFIX + "_OLTP_DBU"
const ENV_OLTP_DBPASSWORD = ENV_PREFIX + "_OLTP_DBP"
const ENV_OLTP_DBSERVER = ENV_PREFIX + "_OLTP_DBS"
const ENV_OLAP_DBCONNECTSTRING = ENV_PREFIX + "_OLAP_DBCS"
const ENV_OLAP_DBUSER = ENV_PREFIX + "_OLAP_DBU"
const ENV_OLAP_DBPASSWORD = ENV_PREFIX + "_OLAP_DBP"
const ENV_OLAP_DBSERVER = ENV_PREFIX + "_OLAP_DBS"
const ENV_PATH_TRAVERSAL_MAX_DEPTH = ENV_PREFIX + "_PTMD"
const ENV_MODULES_CSV = ENV_PREFIX + "_MCSV"
const ENV_DEFAULT_LOCALE = ENV_PREFIX + "_DEFAULT_LOCALE"
const ENV_JWT_KEY = ENV_PREFIX + "_JWT_KEY"
const ENV_TENANT_DIR = ENV_PREFIX + "_TENANT_DIR"
const ENV_REQUIRE_SYSCONTEXT = ENV_PREFIX + "_REQUIRE_SYSCONTEXT"

const ALL_TENANTS_ALLOWED_MODULES = "core,batch,agent"
const DEFAULT_MODULES_LIST = "hcpayer,hcprovider,finrbank"

var commonModules = strings.Split(ALL_TENANTS_ALLOWED_MODULES, ",")

// GetDefaultAllowedModules returns the trimmed, lowercase platform modules
// automatically enabled for every tenant alongside its licensed domain modules.
func GetDefaultAllowedModules() []string {
	return slices.Clone(commonModules)
}

// IsDefaultAllowedModule reports whether name is one of the built-in platform
// modules auto-enabled for every tenant.
func IsDefaultAllowedModule(name string) bool {
	clean := strings.ToLower(strings.TrimSpace(name))
	if clean == "" {
		return false
	}
	return slices.Contains(commonModules, clean)
}

// init establishes configuration variables following the precedence: OS environment ->
// system-specific <sys_id>.env -> generic system.env, panicking if any mandatory
// variables remain missing before setting up system context and errors.
func init() {

	var err error
	NOT_DEACTIVATED_DATE, err = time.Parse(time.DateTime, NOT_DEACTIVATED_DATE_STRING)
	if err != nil {
		panic(AsErr(ErrSystem, err, NOT_DEACTIVATED_DATE_STRING))
	}

	M2M_COL_NAMES = make([]string, len(M2M_ATTRS))
	for i, attr := range M2M_ATTRS {
		M2M_COL_NAMES[i] = ToSnakeCase(attr)
	}

	for i := range commonModules {
		commonModules[i] = strings.ToLower(strings.TrimSpace(commonModules[i]))
	}
	RegisterErrors(errorDefinitions)

	requireSysContext := true
	if raw, ok := os.LookupEnv(ENV_REQUIRE_SYSCONTEXT); ok {
		if v, parseErr := strconv.ParseBool(strings.TrimSpace(raw)); parseErr == nil {
			requireSysContext = v
		}
	}
	if !requireSysContext {
		return
	}

	_, skipLoading := checkMandatoryEnv()
	fileNames := []string{"system.env"}
	if v, ok := os.LookupEnv(ENV_SYSID); ok && strings.TrimSpace(v) != "" {
		fileNames = InsertBefore(fileNames, "system.env", strings.TrimSpace(v)+".env")
	}
	for _, fileName := range fileNames {
		var loadErr error
		for _, dir := range []string{"."} {
			loadErr = loadEnvironmentFromFile(dir, fileName, skipLoading)
			if loadErr == nil {
				break
			}
		}
		if loadErr != nil {
			if missing, _ := checkMandatoryEnv(); len(missing) > 0 {
				log.Println(AsErr(ErrReadingEnvFile, loadErr, fileName))
			}
		}
		_, skipLoading = checkMandatoryEnv()
	}
	if missing, _ := checkMandatoryEnv(); len(missing) > 0 {
		panic(AsErr(ErrMissingEnviron, strings.Join(missing, ",")))
	}
	sysc := createSystemConfig()
	sysContext = SystemContext{Context: withSystem(sysc.Mnemonic, sysc.DefaultLocale, sysc)}
}
