package thesvcs

import (
	"context"
	"valluvapp/common"
	"valluvapp/core"

	"github.com/gin-gonic/gin"
)

// CheckBusinessCorePath exposes business-plane core path isolation validation for vapp_test.
func CheckBusinessCorePath(method, cleanPath string) (bool, string) {
	return checkBusinessCorePath(method, cleanPath)
}

// ValidateBusinessCoreLibrarySpec exposes business-plane /library spec validation for vapp_test.
func ValidateBusinessCoreLibrarySpec(body []byte) (bool, string) {
	return validateBusinessCoreLibrarySpec(body)
}

// RunAdminGinEngine starts the isolated tenant administration HTTP/TLS server (startadmin).
func RunAdminGinEngine(ctx context.Context, cfg core.TenantConfig, ginConfig common.GinConfig) error {
	return runPlaneEngine(ctx, ginConfig, "admin-main", "Admin Services", createAdminGinEngine)
}

// CreateAdminEngine constructs the isolated Gin engine for /api/:mnemonic/admin/*.
func CreateAdminEngine(ctx context.Context, ginConfig common.GinConfig, cfg core.TenantConfig) (context.Context, *gin.Engine, string) {
	return createPlaneEngine(ctx, ginConfig, "admin-main", createAdminGinEngine)
}
