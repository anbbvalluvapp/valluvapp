package thesvcs

import (
	"fmt"
	"net/http"
	"time"
	"valluvapp/common"
	"valluvapp/core"
	"valluvapp/modules"

	"github.com/gin-gonic/gin"
)

func initializeContextMiddleware(c *gin.Context) {
	mnemonic := c.Param(core.MNEMONIC)
	if ctx, cerr := modules.InitializeContextForTenant(c.Request.Context(), mnemonic, time.Now()); cerr != nil {
		c.JSON(core.ResolveHttpStatus(cerr.Code()), asErrorH(cerr.Error()))
		c.Abort()
	} else {
		if cfg, ok := core.GetTenantConfig(ctx); ok && mnemonic == cfg.Mnemonic {
			ctx = core.WithTenantMnemonic(ctx, cfg.Mnemonic)
			ctx = core.WithLocale(ctx, cfg.DefaultLocale)
			c.Request = c.Request.WithContext(ctx)
		} else {
			c.JSON(http.StatusInternalServerError, asErrorH("Context Initialization"))
			c.Abort()
		}
	}
}

func validateIdentityMiddleware(c *gin.Context) {
	// Extract Locale from "Accept-Language" or "X-Locale".
	locale := c.GetHeader("X-Locale")
	if locale == "" {
		locale = c.GetHeader("Accept-Language")
		if len(locale) > 2 {
			locale = locale[:2] // Simplified: take the first two chars (e.g., "en" from "en-US")
		}
	}

	// Extract identity from the auth_token cookie
	tokenStr, err := c.Cookie("auth_token")
	if err != nil || tokenStr == "" {
		c.JSON(http.StatusUnauthorized, asErrorH("Authentication required"))
		c.Abort()
		return
	}

	claims, err := common.ValidateToken(c.Request.Context(), tokenStr)
	mnemonicParam := c.Param(core.MNEMONIC)
	if err != nil || claims == nil {

		if mnemonicParam != "" {
			c.SetCookie("auth_token", "", -1, "/api/"+mnemonicParam, "", true, true)
		}
		c.JSON(http.StatusUnauthorized, asErrorH("Session expired or invalid"))
		c.Abort()
		return
	}

	if claims.Mnemonic == "" || claims.Mnemonic != mnemonicParam || claims.UserId == "" {
		c.JSON(http.StatusUnauthorized, asErrorH("Authorization details missing/incorrect"))
		c.Abort()
		return
	}

	if _, ok := core.GetTenantConfig(c.Request.Context()); !ok {
		c.JSON(http.StatusInternalServerError, asErrorH(core.AsErr(common.ErrInvalidTenant, fmt.Sprintf("%s config missing", claims.Mnemonic)).Error()))
		c.Abort()
		return
	}
	c.Set(core.MNEMONIC, claims.Mnemonic)
	c.Set("userId", claims.UserId)
	c.Set("claims", claims)

	c.Request = c.Request.WithContext(core.WithIdentity(c.Request.Context(), claims.Mnemonic, claims.UserId, locale))
	c.Next()
}

func setupPersistenceMiddleware(c *gin.Context) {
	mnemonic := c.Param(core.MNEMONIC)
	if mnemonic == "" || c.GetString(core.MNEMONIC) != mnemonic {
		c.JSON(http.StatusBadRequest, asErrorH(core.MNEMONIC))
		c.Abort()
	} else {
		c.Next()
	}
}
