package modules

import (
	"embed"
	"valluvapp/logging"
)

var logger *logging.Logger

//go:embed resources
var embeddedResources embed.FS

func init() {
	logger = logging.NewLogger()
	logger.RegisterLoggerFS(MODULE_NAME, embeddedResources)
}
