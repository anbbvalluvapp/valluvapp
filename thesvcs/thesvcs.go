package thesvcs

import (
	"context"
	"valluvapp/common"
	"valluvapp/core"

	"github.com/gin-gonic/gin"
)

const MODULE_NAME = "thesvcs"

var ALLOWED_MODULES = core.GetDefaultAllowedModules()

func RegisterConfig(config core.TenantConfig) {
	core.RegisterItem(asConfigName(config.Mnemonic), config)
}

func DeregisterConfig(name string) {
	core.DeregisterItem(asConfigName(name))
}

func RunGinEngine(ctx context.Context, cfg core.TenantConfig, ginConfig common.GinConfig) error {
	return runPlaneEngine(ctx, ginConfig, "main", "Services", createGinEngine)
}

func CreateEngine(ctx context.Context, ginConfig common.GinConfig, cfg core.TenantConfig) (context.Context, *gin.Engine, string) {
	return createPlaneEngine(ctx, ginConfig, "main", createGinEngine)
}
