package thesvcs

import (
	"context"
	"valluvapp/common"
	"valluvapp/core"

	"github.com/gin-gonic/gin"
)

// RunSelfGinEngine starts the isolated Customer Self-Care HTTP/TLS server (startself).
func RunSelfGinEngine(ctx context.Context, cfg core.TenantConfig, ginConfig common.GinConfig) error {
	return runPlaneEngine(ctx, ginConfig, "self-main", "Self-Care Services", createSelfGinEngine)
}

// CreateSelfEngine constructs the isolated Gin engine for /api/:mnemonic/sc/*.
func CreateSelfEngine(ctx context.Context, ginConfig common.GinConfig, cfg core.TenantConfig) (context.Context, *gin.Engine, string) {
	return createPlaneEngine(ctx, ginConfig, "self-main", createSelfGinEngine)
}
