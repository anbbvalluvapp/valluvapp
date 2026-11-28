package modbase

import (
	"context"
	"embed"
	"valluvapp/core"
	"valluvapp/logging"
	"valluvapp/shared"
)

const MODULE_NAME = "base"

//go:embed resources
var embeddedResources embed.FS
var logger *logging.Logger

func init() {
	core.RegisterErrors(errorDefinitions)
	logger = logging.NewLogger()
	logger.RegisterLoggerFS(MODULE_NAME, embeddedResources)

	shared.RegisterCommonInterceptor(NewContextBindingInterceptor())
	shared.RegisterHostLogSink(func(ctx context.Context, entry shared.DelegatedLogEntry) {
		ns := entry.Namespace
		if ns == "" {
			ns = MODULE_NAME
		}
		key := entry.Key
		if key == "" {
			key = "print.message"
		}
		var lvl logging.Level
		switch entry.Level {
		case shared.LogVerbose:
			lvl = logging.LevelVerbose
		case shared.LogDebug:
			lvl = logging.LevelDebug
		case shared.LogDetail:
			lvl = logging.LevelDetail
		case shared.LogWarning:
			lvl = logging.LevelWarning
		case shared.LogError:
			lvl = logging.LevelError
		case shared.LogPerf:
			lvl = logging.LevelPerf
		case shared.LogFatal:
			lvl = logging.LevelFatal
		default:
			lvl = logging.LevelInfo
		}
		if ns == MODULE_NAME && !logger.IsEnabledCtx(ctx, ns, lvl) {
			return
		}
		logger.LogFormattedWithCaller(lvl, ns, key, ctx, entry.Caller, entry.Message)
	})
}
