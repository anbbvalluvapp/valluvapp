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
	validateTokenForRealm(c, "auth_token", "/api/"+c.Param(core.MNEMONIC), core.REALM_APP)
}

func validateAdminIdentityMiddleware(c *gin.Context) {
	validateTokenForRealm(c, adminCookieName, "/api/"+c.Param(core.MNEMONIC)+"/admin", core.REALM_ADMIN)
}

func validateTokenForRealm(c *gin.Context, cookieName, cookiePath, expectedRealm string) {
	// Extract Locale from "Accept-Language" or "X-Locale".
	locale := c.GetHeader("X-Locale")
	if locale == "" {
		locale = c.GetHeader("Accept-Language")
		if len(locale) > 2 {
			locale = locale[:2] // Simplified: take the first two chars (e.g., "en" from "en-US")
		}
	}

	tokenStr, err := c.Cookie(cookieName)
	if err != nil || tokenStr == "" {
		c.JSON(http.StatusUnauthorized, asErrorH("Authentication required"))
		c.Abort()
		return
	}

	claims, err := common.ValidateToken(c.Request.Context(), tokenStr)
	mnemonicParam := c.Param(core.MNEMONIC)
	if err != nil || claims == nil {
		if mnemonicParam != "" {
			setScopedCookie(c, cookieName, "", -1, cookiePath)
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

	effectiveRealm := claims.Realm
	if effectiveRealm == "" {
		effectiveRealm = core.REALM_APP
	}
	if effectiveRealm != expectedRealm {
		c.JSON(http.StatusForbidden, asErrorH("Token realm is not permitted for this service"))
		c.Abort()
		return
	}
	isAdmin := core.IsTenantAdminUser(claims.UserId, claims.Mnemonic)
	if expectedRealm == core.REALM_ADMIN && !isAdmin {
		c.JSON(http.StatusForbidden, asErrorH("Administrator access required"))
		c.Abort()
		return
	}
	if expectedRealm == core.REALM_APP && isAdmin {
		c.JSON(http.StatusForbidden, asErrorH("Tenant administrator must use /:mnemonic/theadmin/"))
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
