package logging

import (
	"bufio"
	"context"
	"database/sql"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
	"valluvapp/core"
)

var (
	levelToString = map[Level]string{
		LevelVerbose: "VERBOSE",
		LevelDebug:   "DEBUG",
		LevelDetail:  "DETAIL",
		LevelInfo:    "INFO",
		LevelWarning: "WARNING",
		LevelError:   "ERROR",
		LevelPerf:    "PERF",
		LevelFatal:   "FATAL",
	}

	stringToLevel = map[string]Level{
		"VERBOSE": LevelVerbose,
		"DEBUG":   LevelDebug,
		"DETAIL":  LevelDetail,
		"INFO":    LevelInfo,
		"WARNING": LevelWarning,
		"WARN":    LevelWarning,
		"ERROR":   LevelError,
		"PERF":    LevelPerf,
		"FATAL":   LevelFatal,
	}

	shortenedLevel = map[string]string{}
)

type sharedState struct {
	mu sync.RWMutex

	fileCache map[string]map[string]string

	defaultLevel     Level
	configuredLevels map[string]Level
	tenantLevels     map[string]map[string]Level
	resolvedLevels   map[string]Level

	configSource  string
	stopReload    chan struct{}
	reloadStarted bool

	messageFormat     string
	fileMessageFormat string

	asyncapp          *asyncAppender
	isErrorAndAbove   bool
	showLogsOnStartup bool
	stdout            io.Writer
	stderr            io.Writer
}

var reSeparator = regexp.MustCompile(`\s+`)

const defaultLogConfig = "resources/logging.json"

func asLoggingName(ns string) string {
	return core.PrefixString(NAMESPACE, ns)
}

func getLoggerSharedState() *sharedState {
	lssOnce.Do(func() {
		ss = &sharedState{
			fileCache:         make(map[string]map[string]string),
			configuredLevels:  make(map[string]Level),
			tenantLevels:      make(map[string]map[string]Level),
			resolvedLevels:    make(map[string]Level),
			stopReload:        make(chan struct{}),
			asyncapp:          nil,
			messageFormat:     "",
			fileMessageFormat: "",
			stdout:            os.Stdout,
			stderr:            os.Stderr,
			isErrorAndAbove:   true,
		}
	})
	return ss
}

// logging/loggingp.go

func (l *Logger) configureFileAppender(showLogInit bool, cfg ConfigSchema) {
	if cfg.FileConfig == nil || cfg.FileConfig.Directory == "" {
		if showLogInit {
			log.Println("Empty file name in logging config. Ignored configuration..")
		}
		return
	}
	if showLogInit {
		log.Printf("Using tenant-aware file configuration %#v\n", cfg.FileConfig)
	}

	l.sharedState.asyncapp.fileMu.Lock()
	defer l.sharedState.asyncapp.fileMu.Unlock()

	// Store base configuration template for dynamic per-tenant instantiation
	l.sharedState.asyncapp.fileCfg = *cfg.FileConfig
}

func (l *Logger) runDDL(dbdriver string, db *sql.DB) error {
	var ddlFile fs.File
	var err error
	switch dbdriver {
	case "pgx":
		ddlFile, err = embeddedResources.Open("resources/postgres.sql")
	case "mysql":
		ddlFile, err = embeddedResources.Open("resources/mysql.sql")
	case "mariadb":
		ddlFile, err = embeddedResources.Open("resources/mariadb.sql")
	}
	if err != nil {
		return err
	}
	defer ddlFile.Close()
	if bytes, err := io.ReadAll(ddlFile); err == nil {
		_, err = db.Exec(string(bytes))
	}
	return err
}

func (l *Logger) configureDB(showLogInit bool, cfg ConfigSchema) {
	if cfg.DBConfig == nil || cfg.DBConfig.ConnectionString == "" {
		return
	}
	if showLogInit {
		log.Printf("Using db configuration %#v\n", cfg.DBConfig)
	}
	validatedSpec, driverName, dialectName, cerr := core.ValidateDBSpec(cfg.DBConfig.ConnectionString)
	if cerr != nil {
		log.Panic(cerr)
	}
	l.sharedState.asyncapp.dbDriverName = driverName
	switch dialectName {
	case core.POSTGRES_DIALECT:
		l.sharedState.asyncapp.dbdml = `INSERT INTO application_logs 
			(timestamp, tenant, level, caller, namespace, message_key, message) 
            VALUES ($1, $2, $3, $4, $5, $6, $7)`
	case core.MARIADB_DIALECT, core.MYSQL_DIALECT:
		l.sharedState.asyncapp.dbdml = `INSERT INTO application_logs 
			(timestamp, tenant, level, caller, namespace, message_key, message) 
            VALUES (?, ?, ?, ?, ?, ?, ?)`
	default:
		log.Panic(core.AsErr(ErrUnsupportedDatabase, dialectName))
	}

	db, err := sql.Open(l.sharedState.asyncapp.dbDriverName, validatedSpec)
	if err != nil {
		panic(core.AsErr(ErrConnectingToDatabase, err))
	}
	if err = db.Ping(); err != nil {
		panic(core.AsErr(ErrConnectingToDatabase, err))
	}
	if err := l.runDDL(l.sharedState.asyncapp.dbDriverName, db); err != nil {
		panic(core.AsErr(ErrConnectingToDatabase, err))
	}
	l.sharedState.asyncapp.dbwriter = db
	l.sharedState.asyncapp.dbstmt, err = db.Prepare(l.sharedState.asyncapp.dbdml)
	if err != nil {
		panic(core.AsErr(ErrConnectingToDatabase, err))
	}
}

func (l *Logger) initHandler(cfg ConfigSchema) {
	handler := &customSlogHandler{
		asyncapp:          l.sharedState.asyncapp,
		messageFormat:     "",
		fileMessageFormat: "",
	}
	if cfg.IncludeStd {
		handler.stdout = l.sharedState.stdout
		handler.stderr = l.sharedState.stderr
	}
	l.slogger = slog.New(handler)
}

const CHANNEL_BUFFER_SIZE = 8192

func (l *Logger) configureFromMergedConfig(source string, merged ConfigSchema) error {
	showLogString, ok := os.LookupEnv("VAPP_SHOW_STARTUP_LOGS")
	initOnce.Do(func() {
		ss.showLogsOnStartup = false
		if ok {
			if showLog, err := strconv.ParseBool(showLogString); err == nil {
				ss.showLogsOnStartup = showLog
			}
		}
		if ss.showLogsOnStartup {
			log.Printf("Configuring logging with %s merged to default logging config", source)
			b, _ := json.MarshalIndent(merged, "", "  ")
			log.Printf("Logging config in use %s", b)
		}
		l.sharedState.asyncapp = newAsyncAppender(CHANNEL_BUFFER_SIZE, nil, nil, "", "")
		cfg = merged

		if envLogDBCS := strings.TrimSpace(core.ExpandEnvWithDefaults("${VAPP_LOG_DBCS-}")); envLogDBCS != "" {
			if cfg.DBConfig == nil {
				cfg.DBConfig = &DBConfig{}
			}
			cfg.DBConfig.ConnectionString = envLogDBCS
		}
		if envLogDir := strings.TrimSpace(core.ExpandEnvWithDefaults("${VAPP_LOG_DIR-}")); envLogDir != "" {
			if cfg.FileConfig == nil {
				cfg.FileConfig = &FileConfig{
					MaxSizeMB:  32,
					MaxBackups: 5,
					MaxAgeDays: 30,
					Compress:   false,
					TimeFormat: time.RFC3339,
				}
			}
			cfg.FileConfig.Directory = envLogDir
		}
		if ss.showLogsOnStartup {
			log.Printf("Logging configuration after environment variable expansion file: %#v\n", cfg.FileConfig)
			log.Printf("Logging configuration after environment variable expansion db: %#v\n", cfg.DBConfig)
			log.Printf("Logging configuration after environment variable expansion: %#v\n", cfg)
		}
		l.configureFileAppender(ss.showLogsOnStartup, cfg)
		l.configureDB(ss.showLogsOnStartup, cfg)

		for name, levelStr := range cfg.Levels {
			level, err := ParseLevel(levelStr)
			if err != nil {
				if ok {
					log.Printf("Error in logging level specified for %q : %s. Defaulting to %s\n", name, levelStr, levelToString[LevelInfo])
				}
				level = LevelInfo
			}
			if name == "root" {
				l.sharedState.defaultLevel = level
			} else {
				l.sharedState.configuredLevels[name] = level
			}
		}
		l.sharedState.configSource = source
		l.sharedState.tenantLevels = loadAllTenantLevels()
		l.sharedState.resolvedLevels = make(map[string]Level)

		intervalMinutes := cfg.ReloadIntervalMinutes
		if intervalMinutes == 0 {
			intervalMinutes = 5 // Default: 5 minutes periodic live reload
		}
		if intervalMinutes > 10 {
			intervalMinutes = 10
		}
		if intervalMinutes > 0 {
			l.startReloadWorker(time.Duration(intervalMinutes) * time.Minute)
		}
	})

	l.initHandler(cfg)
	return nil
}

//go:embed resources
var embeddedResources embed.FS

// loadMergedConfig loads the embedded logging.json baseline first and then overlays
// any external jsonFile found on disk so external configs can override levels or specific
// fields without duplicating env-driven FileConfig/DBConfig settings.
func loadMergedConfig(jsonFile string) (string, ConfigSchema, error) {
	logConfig := ConfigSchema{}
	ereader, err := embeddedResources.Open(defaultLogConfig)
	if err != nil {
		return "", logConfig, err
	}
	embBytes, err := io.ReadAll(ereader)
	_ = ereader.Close()
	if err != nil {
		return defaultLogConfig, logConfig, err
	}
	if err := json.Unmarshal(embBytes, &logConfig); err != nil {
		return defaultLogConfig, logConfig, err
	}

	source := defaultLogConfig
	if jsonFile != "" && jsonFile != defaultLogConfig {
		extBytes, _, err := core.FindAndLoadContents(".", jsonFile)
		if err == nil {
			if uerr := json.Unmarshal(extBytes, &logConfig); uerr != nil {
				return jsonFile, logConfig, uerr
			}
			source = jsonFile
		} else if !errors.Is(err, os.ErrNotExist) {
			return jsonFile, logConfig, err
		}
	}
	return source, logConfig, nil
}

func (l *Logger) configure(jsonFile string) error {
	source, merged, err := loadMergedConfig(jsonFile)
	if err != nil {
		log.Panicf("Error opening logging configuration file %q: %v\n", jsonFile, err)
		return err
	}
	return l.configureFromMergedConfig(source, merged)
}

func (l *Logger) getEffectiveLevel(tenant, namespace string) Level {
	tenant = strings.ToLower(strings.TrimSpace(tenant))
	cacheKey := tenant + ":" + namespace

	l.sharedState.mu.RLock()
	lvl, cached := l.sharedState.resolvedLevels[cacheKey]
	l.sharedState.mu.RUnlock()
	if cached {
		return lvl
	}

	l.sharedState.mu.Lock()
	defer l.sharedState.mu.Unlock()

	if lvl, cached = l.sharedState.resolvedLevels[cacheKey]; cached {
		return lvl
	}

	// 1. Check tenant-specific level hierarchy for specific namespace (tenant namespace > global namespace)
	if tenant != "" {
		if tmap, ok := l.sharedState.tenantLevels[tenant]; ok && len(tmap) > 0 {
			path := namespace
			for {
				if configuredLvl, exists := tmap[path]; exists && path != "root" && path != "" {
					l.sharedState.resolvedLevels[cacheKey] = configuredLvl
					return configuredLvl
				}
				if path == "" {
					break
				}
				idx := strings.LastIndex(path, ".")
				if idx == -1 {
					path = ""
				} else {
					path = path[:idx]
				}
			}
		}
	}

	// 2. Check global configuredLevels hierarchy for specific namespace (global namespace > tenant root)
	path := namespace
	for {
		if configuredLvl, exists := l.sharedState.configuredLevels[path]; exists && path != "root" && path != "" {
			l.sharedState.resolvedLevels[cacheKey] = configuredLvl
			return configuredLvl
		}
		if path == "" {
			break
		}
		idx := strings.LastIndex(path, ".")
		if idx == -1 {
			path = ""
		} else {
			path = path[:idx]
		}
	}

	// 3. Fall back to tenant root default if tenant configured one
	if tenant != "" {
		if tmap, ok := l.sharedState.tenantLevels[tenant]; ok && len(tmap) > 0 {
			if rootLvl, exists := tmap["root"]; exists {
				l.sharedState.resolvedLevels[cacheKey] = rootLvl
				return rootLvl
			}
		}
	}

	// 4. Fall back to global root default
	l.sharedState.resolvedLevels[cacheKey] = l.sharedState.defaultLevel
	return l.sharedState.defaultLevel
}

type tenantLogSchema struct {
	Levels map[string]string `json:"levels"`
}

func discoverTenantConfigFiles() map[string]string {
	results := make(map[string]string)
	var candidateDirs []string

	if v := os.Getenv("VAPP_TENANT_DIR"); v != "" {
		candidateDirs = append(candidateDirs, v)
	}
	// for _, defaultDir := range []string{"/app/tenants", "/app/tenant"} {
	// 	if fi, err := os.Stat(defaultDir); err == nil && fi.IsDir() {
	// 		candidateDirs = append(candidateDirs, defaultDir)
	// 	}
	// }
	// if cwd, err := os.Getwd(); err == nil {
	// 	for _, localDir := range []string{
	// 		filepath.Join(cwd, "tenants"),
	// 		filepath.Join(cwd, "zbuilds", "tenant"),
	// 		filepath.Join(cwd, "tenant"),
	// 	} {
	// 		if fi, err := os.Stat(localDir); err == nil && fi.IsDir() {
	// 			candidateDirs = append(candidateDirs, localDir)
	// 		}
	// 	}
	// }
	if len(candidateDirs) == 0 {
		return results
	}

	seen := make(map[string]bool)
	for _, root := range candidateDirs {
		entries, err := os.ReadDir(root)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			mnemonic := strings.ToLower(entry.Name())
			if !entry.IsDir() {
				continue
			}
			if seen[mnemonic] {
				continue
			}
			cfgPath := filepath.Join(root, entry.Name(), "logging.json")
			if fi, err := os.Stat(cfgPath); err == nil && !fi.IsDir() {
				results[mnemonic] = cfgPath
				seen[mnemonic] = true
			}
		}
	}
	return results
}

func loadAllTenantLevels() map[string]map[string]Level {
	tenantConfigs := discoverTenantConfigFiles()
	out := make(map[string]map[string]Level, len(tenantConfigs))

	for mnemonic, filePath := range tenantConfigs {
		data, err := os.ReadFile(filePath)
		if err != nil {
			continue
		}
		var ts tenantLogSchema
		if err := json.Unmarshal(data, &ts); err != nil || len(ts.Levels) == 0 {
			continue
		}
		tlevels := make(map[string]Level, len(ts.Levels))
		for name, lvlStr := range ts.Levels {
			if lvl, err := ParseLevel(lvlStr); err == nil {
				tlevels[name] = lvl
			}
		}
		if len(tlevels) > 0 {
			out[mnemonic] = tlevels
		}
	}
	return out
}

func (l *Logger) ReloadLevels() {
	newGlobalLevels := make(map[string]Level)
	newDefaultLevel := LevelInfo

	if l.sharedState.configSource != "" {
		if _, merged, err := loadMergedConfig(l.sharedState.configSource); err == nil {
			for name, levelStr := range merged.Levels {
				if lvl, err := ParseLevel(levelStr); err == nil {
					if name == "root" {
						newDefaultLevel = lvl
					} else {
						newGlobalLevels[name] = lvl
					}
				}
			}
		}
	}

	newTenantLevels := loadAllTenantLevels()

	l.sharedState.mu.Lock()
	l.sharedState.defaultLevel = newDefaultLevel
	l.sharedState.configuredLevels = newGlobalLevels
	l.sharedState.tenantLevels = newTenantLevels
	l.sharedState.resolvedLevels = make(map[string]Level)
	l.sharedState.mu.Unlock()
}

func (l *Logger) startReloadWorker(interval time.Duration) {
	if interval <= 0 {
		return
	}
	l.sharedState.mu.Lock()
	if l.sharedState.reloadStarted {
		l.sharedState.mu.Unlock()
		return
	}
	l.sharedState.reloadStarted = true
	l.sharedState.mu.Unlock()

	ticker := time.NewTicker(interval)
	go func() {
		for {
			select {
			case <-ticker.C:
				l.ReloadLevels()
			case <-l.sharedState.stopReload:
				ticker.Stop()
				return
			}
		}
	}()
}

func (l *Logger) parseBundleFile(namespace, locale string) (string, map[string]string, core.Err) {
	var fileName string
	rootNs := strings.Split(namespace, ".")[0]
	fs, found := l.GetLoggerFS(rootNs)
	if !found {
		return fileName, nil, core.AsErr(core.ErrNotFound)
	}
	path := core.SplitAndJoinStrings(".", "/", append([]string{"resources"}, strings.Split(namespace, ".")[1:]...)...)
	if locale != "" {
		fileName = fmt.Sprintf("%s/messages_%s.properties", path, locale)
	} else {
		fileName = fmt.Sprintf("%s/messages.properties", path)
	}

	file, err := fs.Open(fileName)
	if err != nil {
		return fileName, nil, core.AsErr(core.ErrSystem, err)
	}
	defer file.Close()

	props := make(map[string]string)
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "!") {
			continue
		}
		parts := reSeparator.Split(line, 2)
		if len(parts) == 2 {
			props[parts[0]] = parts[1]
		}
	}
	if err := scanner.Err(); err != nil {
		return fileName, nil, core.AsErr(core.ErrSystem, err)
	}
	return fileName, props, nil
}

func mergeUniversalDefaults(props map[string]string) map[string]string {
	defaults := map[string]string{
		"print.message": "%s",
		"message.1":     "[%+v]",
		"message.2":     "[%+v], [%+v]",
		"message.3":     "[%+v], [%+v], [%+v]",
		"message.kv":    "[%+v] => [%+v]",
	}
	out := make(map[string]string, len(defaults)+len(props))
	for k, v := range defaults {
		out[k] = v
	}
	for k, v := range props {
		out[k] = v
	}
	return out
}

func (l *Logger) getProperties(namespace, locale string) map[string]string {
	var keys [][]string
	if strings.Contains(locale, "_") {
		keys = [][]string{{namespace, locale}, {namespace, strings.Split(locale, "_")[0]}, {namespace, ""}}
	} else {
		keys = [][]string{{namespace, locale}, {namespace, ""}}
	}
	var props map[string]string
	var loaded bool
	var err error
	var errs []error
	var fileName string

	for _, parts := range keys {
		key := fmt.Sprintf("%s:%s", parts[0], parts[1])
		l.sharedState.mu.RLock()
		props, loaded = l.sharedState.fileCache[key]
		l.sharedState.mu.RUnlock()

		if !loaded {
			l.sharedState.mu.Lock()
			props, loaded = l.sharedState.fileCache[key]
			if !loaded {
				if pMap, pFound := l.GetLoggerPropertiesForLocale(parts[0], parts[1]); pFound {
					props = pMap
					l.sharedState.fileCache[key] = props
					loaded = true
				} else {
					fileName, props, err = l.parseBundleFile(parts[0], parts[1])
					if err == nil {
						props = mergeUniversalDefaults(props)
						l.sharedState.fileCache[key] = props
						loaded = true
					} else {
						errs = append(errs, core.AsErr(ErrNamespaceNotFound, fmt.Sprintf("namespace %s, file %s : %v", namespace, fileName, err), nil))
					}
				}
			}
			l.sharedState.mu.Unlock()
		}

		if loaded {
			break
		}
	}
	if !loaded {
		rootNs := strings.Split(namespace, ".")[0]
		if _, found := l.GetLoggerFS(rootNs); !found {
			if _, propsFound := l.GetLoggerProperties(rootNs); !propsFound {
				props = mergeUniversalDefaults(nil)
				l.sharedState.mu.Lock()
				l.sharedState.fileCache[fmt.Sprintf("%s:", namespace)] = props
				l.sharedState.mu.Unlock()
				return props
			}
		}
		log.Panicf("Error loading properties, %q", errs)
	}
	return props
}

func shortenMessageKey(key string) string {
	n := cfg.ShortenPrefixLength
	if n < 1 {
		return key
	}

	parts := strings.Split(key, ".")
	if len(parts) <= 1 {
		return key
	}

	for i := 0; i < len(parts)-1; i++ {
		runes := []rune(parts[i])
		if len(runes) > n {
			parts[i] = string(runes[:n])
		}
	}

	return strings.Join(parts, ".")
}

func (l *Logger) executeWithCaller(level Level, loggerName, messageKey string, ctx context.Context, explicitCaller string, params ...any) {
	if !l.IsEnabledCtx(ctx, loggerName, level) {
		return
	}
	props := l.getProperties(loggerName, core.GetLocale(ctx))
	pattern := ""
	if props != nil {
		if val, exists := props[messageKey]; exists {
			pattern = val
		}
	}

	if pattern == "" {
		pattern = "/" + messageKey + "/"
		if len(params) > 0 {
			pattern += " %+#v"
		}
	}

	if len(params) > 0 {
		pattern = fmt.Sprintf(pattern, params...)
	}
	l.emitRecord(level, loggerName, messageKey, ctx, explicitCaller, pattern)
}

func resolveCallerPC() uintptr {
	var pcs [16]uintptr
	n := runtime.Callers(2, pcs[:])
	if n == 0 {
		return 0
	}
	frames := runtime.CallersFrames(pcs[:n])
	for {
		frame, more := frames.Next()
		if frame.Function != "" && !strings.HasPrefix(frame.Function, "valluvapp/logging.") {
			return frame.PC
		}
		if !more {
			break
		}
	}
	return pcs[0]
}

func (l *Logger) emitRecord(level Level, loggerName, messageKey string, ctx context.Context, explicitCaller, message string) {
	slogLevel := slog.Level(level)
	var pc uintptr
	if explicitCaller == "" && cfg.CodeForensics {
		pc = resolveCallerPC()
	}

	record := slog.NewRecord(time.Now(), slogLevel, message, pc)
	attrs := []slog.Attr{
		slog.String("loggerName", loggerName),
		slog.String("key", shortenMessageKey(messageKey)),
	}
	if explicitCaller != "" && cfg.CodeForensics {
		attrs = append(attrs, slog.String("caller", explicitCaller))
	}
	record.AddAttrs(attrs...)

	_ = l.slogger.Handler().Handle(ctx, record)
}

func (l *Logger) execute(level Level, loggerName, messageKey string, ctx context.Context, params ...any) {
	l.executeWithCaller(level, loggerName, messageKey, ctx, "", params...)
}
