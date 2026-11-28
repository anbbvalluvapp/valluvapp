package thesvcs

import (
	"context"
	"valluvapp/common"
	"valluvapp/core"
	"valluvapp/modules"

	"fmt"
	"net/http/httputil"

	"sync"

	"github.com/gin-gonic/gin"
)

const MODULE_NAME = "thesvcs"

var (
	proxies    = make(map[string]*httputil.ReverseProxy)
	locals     = make(map[string]modules.DomainModule)
	registryMu sync.RWMutex
)

func RegisterConfig(config core.TenantConfig) {
	core.RegisterItem(asConfigName(config.Mnemonic), config)
}

func DeregisterConfig(name string) {
	core.DeregisterItem(asConfigName(name))
}

func RunGinEngine(ctx context.Context, cfg core.TenantConfig, ginConfig common.GinConfig) error {
	ctx, ginEngine, port := CreateEngine(ctx, ginConfig, cfg)
	logger.Info(common.MODULE_NAME, "print.message", ctx, fmt.Sprintf("Services listening on :%s...", port))
	return runServerGracefully(ctx, ginEngine, port)
}

func CreateEngine(ctx context.Context, ginConfig common.GinConfig, cfg core.TenantConfig) (context.Context, *gin.Engine, string) {
	ctx = core.WithLocale(ctx, ginConfig.DefaultLocale)
	logger.Info(common.MODULE_NAME, "entry.log", ctx, "main")

	ginEngine, port := createGinEngine(ginConfig)
	displayRoutes(ctx, ginEngine)
	return ctx, ginEngine, port
}
