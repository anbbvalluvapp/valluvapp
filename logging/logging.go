package logging

import (
	"context"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
	"valluvapp/core"

	_ "github.com/go-sql-driver/mysql" // Registers mysql driver
	_ "github.com/jackc/pgx/v5/stdlib" // Registers pgx driver for database/sql
)

const NAMESPACE = "atlogging"

type Level int

// Map custom levels safely around standard slog boundaries
// slog.LevelDebug is -4, slog.LevelInfo is 0.
const (
	LevelVerbose Level = -8
	LevelDebug   Level = -6
	LevelDetail  Level = -4
	LevelInfo    Level = 0
	LevelWarning Level = 4
	LevelError   Level = 8
	LevelPerf    Level = 10
	LevelFatal   Level = 12
)

type DBConfig struct {
	ConnectionString   string `json:"connection_string"`
	ConnectionUser     string `json:"username"`
	ConnectionPassword string `json:"password"`
}

type FileConfig struct {
	Directory      string `json:"directory"`
	MaxSizeMB      int    `json:"max_size_mb"`
	MaxBackups     int    `json:"max_backups"`
	MaxAgeDays     int    `json:"max_age_days"`
	Compress       bool   `json:"compress"`
	TimeFormat     string `json:"time_format"`
	FieldSeparator string `json:"field_separator"`
}

type ConfigSchema struct {
	IncludeStd            bool              `json:"include_std"`
	DBConfig              *DBConfig         `json:"dbconfig"`
	FileConfig            *FileConfig       `json:"fileconfig"`
	Levels                map[string]string `json:"levels"`
	ShortenPrefixLength   int               `json:"shorten_prefix_length"`
	CodeForensics         bool              `json:"code_forensics"`
	TimeFormat            string            `json:"time_format"`
	FieldSeparator        string            `json:"field_separator"`
	ReloadIntervalMinutes int               `json:"reload_interval_minutes"`
}

type Logger struct {
	sharedState *sharedState
	slogger     *slog.Logger
}

// Custom internal Handler engine implementing exactly your previous output configuration signatures
type customSlogHandler struct {
	stdout            io.Writer
	stderr            io.Writer
	asyncapp          *asyncAppender
	fileMessageFormat string
	messageFormat     string
}

var (
	ss       *sharedState
	lssOnce  sync.Once
	initOnce sync.Once
	cfg      ConfigSchema
	asyncapp *asyncAppender
)

func ResolveLevel(param any) (any, error) {
	if strVal, ok := param.(string); ok {
		cleanStr := strings.ToUpper(strings.TrimSpace(strVal))
		if lvl, found := stringToLevel[cleanStr]; found {
			return lvl, nil
		}
		return nil, core.AsErr(ErrUnknownLogLevelString, fmt.Sprintf("unknown log level string: %q", strVal), nil)
	}

	if lvlVal, ok := param.(Level); ok {
		if str, found := levelToString[lvlVal]; found {
			return str, nil
		}
		return nil, core.AsErr(ErrUnknownLogLevelType, fmt.Sprintf("unknown log level type: %d", lvlVal), nil)
	}

	if intVal, ok := param.(int); ok {
		if str, found := levelToString[Level(intVal)]; found {
			return str, nil
		}
		return nil, core.AsErr(ErrUnknownLogLevelInt, fmt.Sprintf("unknown log level integer: %d", intVal), nil)
	}

	return nil, core.AsErr(ErrUnsupportedLevelParam, fmt.Sprintf("unsupported type %T: must be string, int, or Level", param), nil)
}

func ParseLevel(lvlStr string) (Level, error) {
	if val, err := ResolveLevel(lvlStr); err != nil {
		return LevelInfo, err
	} else {
		return val.(Level), err
	}
}

func (l *Logger) RegisterLoggerFS(loggerName string, sys fs.FS) {
	core.RegisterItem(asLoggingName(loggerName), sys)
}

// RegisterLoggerProperties registers custom message resource properties into the core registry
// under the atlogging:<loggerName> namespace for the default locale ("").
// It strictly prevents overwriting any built-in core module namespaces that register an embedded filesystem.
func (l *Logger) RegisterLoggerProperties(loggerName string, props map[string]string) error {
	return l.RegisterLoggerPropertiesForLocale(loggerName, "", props)
}

// RegisterLoggerPropertiesForLocale registers custom message resource properties into the core registry
// under the atlogging:<loggerName>[:<locale>] namespace, matching the approach used by RegisterLoggerFS.
// It strictly prevents overwriting any built-in core module namespaces that register an embedded filesystem.
func (l *Logger) RegisterLoggerPropertiesForLocale(loggerName, locale string, props map[string]string) error {
	if loggerName == "" || len(props) == 0 {
		return nil
	}
	rootNs := strings.Split(loggerName, ".")[0]
	// 1. Defense-in-depth: Reject attempts to overwrite core modules with embedded filesystems
	if _, isCore := l.GetLoggerFS(rootNs); isCore {
		return core.AsErr(core.ErrNameRegistered, fmt.Sprintf("cannot override core module namespace %q", loggerName))
	}

	merged := mergeUniversalDefaults(props)
	qName := asLoggingName(loggerName)
	if locale != "" {
		qName = fmt.Sprintf("%s:%s", qName, locale)
	}

	// 2. Register in core item registry (fail silently if already registered)
	_ = core.RegisterItem(qName, merged)

	l.sharedState.mu.Lock()
	defer l.sharedState.mu.Unlock()
	key := fmt.Sprintf("%s:%s", loggerName, locale)
	l.sharedState.fileCache[key] = merged
	return nil
}

// GetLoggerProperties retrieves custom message properties registered in the core registry under atlogging:<loggerName>.
func (l *Logger) GetLoggerProperties(loggerName string) (map[string]string, bool) {
	return l.GetLoggerPropertiesForLocale(loggerName, "")
}

// GetLoggerPropertiesForLocale retrieves custom message properties registered in the core registry under atlogging:<loggerName>[:<locale>].
func (l *Logger) GetLoggerPropertiesForLocale(loggerName, locale string) (map[string]string, bool) {
	qName := asLoggingName(loggerName)
	if locale != "" {
		qName = fmt.Sprintf("%s:%s", qName, locale)
	}
	item, found, cerr := core.GetItemForName[map[string]string](qName)
	if !found || cerr != nil {
		return nil, false
	}
	return *item, found
}

func (l *Logger) RegisterCustomProperties(namespace string, props map[string]string) {
	_ = l.RegisterLoggerProperties(namespace, props)
}

func (l *Logger) GetLoggerFS(loggerName string) (fs.FS, bool) {
	item, found, cerr := core.GetItemForName[fs.FS](asLoggingName(loggerName))
	if !found || cerr != nil {
		return nil, false
	}
	return *item, found
}

func (h *customSlogHandler) Enabled(_ context.Context, _ slog.Level) bool {
	return true // Checked already upstream via dynamic package layout layers `getEffectiveLevel`
}

func (h *customSlogHandler) Handle(ctx context.Context, r slog.Record) error {
	var lvlStr string
	customLvl := Level(r.Level)
	if name, identified := levelToString[customLvl]; identified {
		lvlStr = name
	} else {
		lvlStr = "____"
	}

	// 1. Extract call site location directly from record source info
	callerStr := "__"
	if r.PC != 0 {
		fs := runtime.CallersFrames([]uintptr{r.PC})
		f, _ := fs.Next()
		if f.File != "" {
			callerStr = fmt.Sprintf("%s/%s:%d", filepath.Base(filepath.Dir(f.File)), filepath.Base(f.File), f.Line)
		}
	}

	// 2. Extract structured attributes directly from the Record
	var loggerName, shortKey string
	r.Attrs(func(a slog.Attr) bool {
		switch a.Key {
		case "loggerName":
			loggerName = a.Value.String()
		case "key":
			shortKey = a.Value.String()
		case "caller":
			if val := a.Value.String(); val != "" {
				callerStr = val
			}
		}
		return true // Continue iteration
	})

	// 3. Construct formatted string using cleanly extracted Record properties
	tenant, _ := core.GetTenantMnemonic(ctx)
	formatted := fmt.Sprintf("[%s] [%s] [%-4s] [%s] [%s] [%s] ! %s\n",
		r.Time.Format(time.RFC3339),
		tenant,
		shortenedLevel[lvlStr],
		callerStr,
		loggerName,
		shortKey,
		r.Message, // Unadulterated log message/pattern
	)
	rawBytes := []byte(formatted)

	if r.Level >= slog.LevelError {
		if h.stderr != nil {
			_, _ = h.stderr.Write(rawBytes)
		}
	} else {
		if h.stdout != nil {
			_, _ = h.stdout.Write(rawBytes)
		}
	}
	if h != nil && h.asyncapp != nil {
		h.asyncapp.submit(LogEvent{
			Timestamp:  r.Time,
			Tenant:     tenant,
			Level:      lvlStr,
			Caller:     callerStr,
			LoggerName: loggerName,
			Key:        shortKey,
			Message:    r.Message,
			RawBytes:   rawBytes,
		})
	}
	return nil
}

func (h *customSlogHandler) WithAttrs(_ []slog.Attr) slog.Handler { return h }
func (h *customSlogHandler) WithGroup(_ string) slog.Handler      { return h }

func (l *Logger) IsEnabledCtx(ctx context.Context, ns string, level Level) bool {
	tenant, _ := core.GetTenantMnemonic(ctx)
	if l.sharedState.showLogsOnStartup {
		return l.getEffectiveLevel(tenant, ns) <= level
	}
	if l.sharedState.isErrorAndAbove {
		return l.getEffectiveLevel(tenant, ns) > LevelError
	}
	return l.getEffectiveLevel(tenant, ns) <= level
}

func (l *Logger) IsEnabled(ns string, level Level) bool {
	return l.IsEnabledCtx(context.Background(), ns, level)
}

func (l *Logger) IsDetailEnabled(ns string) bool {
	return l.IsEnabled(ns, LevelDetail)
}

func (l *Logger) IsDetailEnabledCtx(ctx context.Context, ns string) bool {
	return l.IsEnabledCtx(ctx, ns, LevelDetail)
}

func (l *Logger) IsDebugEnabled(ns string) bool {
	return l.IsEnabled(ns, LevelDebug)
}

func (l *Logger) IsDebugEnabledCtx(ctx context.Context, ns string) bool {
	return l.IsEnabledCtx(ctx, ns, LevelDebug)
}

func (l *Logger) IsInfoEnabled(ns string) bool {
	return l.IsEnabled(ns, LevelInfo)
}

func (l *Logger) IsInfoEnabledCtx(ctx context.Context, ns string) bool {
	return l.IsEnabledCtx(ctx, ns, LevelInfo)
}

func (l *Logger) IsVerboseEnabled(ns string) bool {
	return l.IsEnabled(ns, LevelVerbose)
}

func (l *Logger) IsVerboseEnabledCtx(ctx context.Context, ns string) bool {
	return l.IsEnabledCtx(ctx, ns, LevelVerbose)
}

func (l *Logger) Perf(ns, key string, ctx context.Context, params ...any) {
	l.execute(LevelPerf, ns, key, ctx, params...)
}

func (l *Logger) Fatal(ns, key string, ctx context.Context, params ...any) {
	l.execute(LevelFatal, ns, key, ctx, params...)
}

func (l *Logger) Error(ns, key string, ctx context.Context, params ...any) {
	l.execute(LevelError, ns, key, ctx, params...)
}

func (l *Logger) Warning(ns, key string, ctx context.Context, params ...any) {
	l.execute(LevelWarning, ns, key, ctx, params...)
}

func (l *Logger) Info(ns, key string, ctx context.Context, params ...any) {
	l.execute(LevelInfo, ns, key, ctx, params...)
}

func (l *Logger) Detail(ns, key string, ctx context.Context, params ...any) {
	l.execute(LevelDetail, ns, key, ctx, params...)
}

func (l *Logger) Debug(ns, key string, ctx context.Context, params ...any) {
	l.execute(LevelDebug, ns, key, ctx, params...)
}

func (l *Logger) Verbose(ns, key string, ctx context.Context, params ...any) {
	l.execute(LevelVerbose, ns, key, ctx, params...)
}

func (l *Logger) LogWithCaller(level Level, ns, key string, ctx context.Context, caller string, params ...any) {
	l.executeWithCaller(level, ns, key, ctx, caller, params...)
}

// LogFormattedWithCaller emits an already-formatted log message directly to the logging channels
// without performing server-side property lookups or level filtering.
func (l *Logger) LogFormattedWithCaller(level Level, ns, key string, ctx context.Context, caller, formattedMessage string) {
	l.emitRecord(level, ns, key, ctx, caller, formattedMessage)
}

func NewLogger() *Logger {
	l := &Logger{
		sharedState: getLoggerSharedState(),
	}
	l.initHandler(cfg)
	return l
}

func (l *Logger) SetLogOnlyErrorsAndAbove(value bool) {
	l.sharedState.mu.Lock()
	defer l.sharedState.mu.Unlock()
	l.sharedState.isErrorAndAbove = value
}

func (l *Logger) GetLogOnlyErrorsAndAbove() bool {
	return l.sharedState.showLogsOnStartup
}
