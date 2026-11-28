package thesvcs

import (
	"context"
	"embed"
	"valluvapp/common"
	"valluvapp/core"
	"valluvapp/logging"
)

//go:embed resources
var embeddedResources embed.FS

// Global single logger instance (optional package variable)
var logger *logging.Logger

func init() {
	core.RegisterErrors(errorDefinitions)
	logger = logging.NewLogger()
	logger.RegisterLoggerFS(MODULE_NAME, embeddedResources)
	if logger.IsEnabled(MODULE_NAME, logging.LevelDebug) {
		logger.Debug(common.MODULE_NAME, "module.inited", context.Background(), MODULE_NAME)
	}
}
