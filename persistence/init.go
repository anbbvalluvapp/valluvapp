package persistence

import (
	"embed"
	"valluvapp/core"
	"valluvapp/logging"
)

//go:embed resources
var embeddedResources embed.FS
var logger *logging.Logger

func init() {
	core.RegisterErrors(errorDefinitions)
	logger = logging.NewLogger()
	logger.RegisterLoggerFS(MODULE_NAME, embeddedResources)
}
