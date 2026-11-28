package runner

import (
	"embed"
	_ "valluvapp/common"
	"valluvapp/core"
	"valluvapp/logging"
)

var logger *logging.Logger

//go:embed resources
var embeddedResources embed.FS

func init() {
	core.RegisterErrors(errorDefinitions)
	logger = logging.NewLogger()
	logger.RegisterLoggerFS(MODULE_NAME, embeddedResources)
}
