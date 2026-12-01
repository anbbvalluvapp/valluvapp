package thesvcs

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"valluvapp/common"
	"valluvapp/core"
	"valluvapp/dmodels/coremodel"
	"valluvapp/logging"
	"valluvapp/modules"
	modbase "valluvapp/modules/base"
	modcore "valluvapp/modules/core"
	"valluvapp/persistence"
	"valluvapp/shared"

	"github.com/gin-gonic/gin"
)

var loadedModules = make(map[string]modules.DomainModule)

func asConfigName(mnemonic string) string {
	return core.PrefixString("attenantcfg", mnemonic)
}

func asErrorH(err string) gin.H {
	return gin.H{"error": err}
}

var ALLOWED_MODULES = core.GetDefaultAllowedModules()

func isModuleAllowedForTenant(c *gin.Context, moduleName string) bool {
	if core.IsDefaultAllowedModule(moduleName) {
		return true
	}
	if cfg, ok := core.GetTenantConfig(c.Request.Context()); ok {
		for _, m := range cfg.Modules {
			if strings.EqualFold(m.Name, moduleName) {
				return true
			}
		}
	}
	return false
}

func isSecureRequest(c *gin.Context) bool {
	if c == nil || c.Request == nil {
		return false
	}
	return c.Request.TLS != nil || strings.EqualFold(strings.TrimSpace(c.GetHeader("X-Forwarded-Proto")), "https")
}

func setScopedCookie(c *gin.Context, name, value string, maxAge int, path string) {
	c.SetSameSite(http.SameSiteLaxMode)
	c.SetCookie(name, value, maxAge, path, "", isSecureRequest(c), true)
}

// renewSessionIfEligible inspects claims and reissues the auth_token cookie and X-Session-TTL header
// if remaining time is <= 5 minutes. Called right before response transmission.
func renewSessionIfEligible(c *gin.Context) {
	claimsVal, exists := c.Get("claims")
	if !exists {
		return
	}
	claims, ok := claimsVal.(*common.Claims)
	if !ok || claims == nil || claims.ExpiresAt == nil {
		return
	}

	remaining := time.Until(claims.ExpiresAt.Time)
	if remaining > 0 && remaining <= 5*time.Minute {
		realm := claims.Realm
		if realm == "" {
			realm = core.REALM_APP
		}
		cookieName := "auth_token"
		cookiePath := "/api/" + claims.Mnemonic
		if realm == core.REALM_ADMIN {
			cookieName = adminCookieName
			cookiePath = "/api/" + claims.Mnemonic + "/admin"
		} else if claims.Mnemonic == "" {
			cookiePath = "/"
		}
		if newToken, err := common.GenerateTokenWithRealm(c.Request.Context(), claims.UserId, claims.UserName, 15*time.Minute, claims.SessionId, claims.AuthProvider, realm); err == nil {
			setScopedCookie(c, cookieName, newToken, 900, cookiePath)
			c.Header("X-Session-TTL", "900")
			c.Header("Access-Control-Expose-Headers", "X-Session-TTL")
		}
	}
}

func handleModuleInfo(c *gin.Context) {
	renewSessionIfEligible(c)
	moduleName := c.Param("module")
	if !isModuleAllowedForTenant(c, moduleName) {
		c.JSON(http.StatusNotFound, asErrorH(moduleName))
		return
	}

	registryMu.RLock()
	localMod, exists := loadedModules[moduleName]
	registryMu.RUnlock()

	if !exists {
		c.JSON(http.StatusNotFound, asErrorH(moduleName))
		return
	}

	mnemonic := c.Param(core.MNEMONIC)
	c.JSON(http.StatusOK, gin.H{
		"module":                 moduleName,
		"description":            localMod.GetDescription(),
		"entities":               localMod.GetEntitiesMap(),
		"pathConfigs":            localMod.GetPathConfigs(),
		"longRunningPaths":       localMod.GetLongRunningPaths(),
		"serviceRoot":            fmt.Sprintf("/api/%s/s/%s", mnemonic, moduleName),
		"longRunningServiceRoot": fmt.Sprintf("/api/%s/lr/s/%s", mnemonic, moduleName),
	})
}

func handleEntityInfo(c *gin.Context) {
	renewSessionIfEligible(c)
	moduleName := c.Param("module")
	entityName := c.Param("entity")
	if !isModuleAllowedForTenant(c, moduleName) {
		c.JSON(http.StatusNotFound, asErrorH(moduleName))
		return
	}

	registryMu.RLock()
	localMod, exists := loadedModules[moduleName]
	registryMu.RUnlock()

	if !exists {
		c.JSON(http.StatusNotFound, asErrorH(moduleName))
		return
	}

	// Schema-less modules (e.g., olapagent) have no OLTP schema; return 404 instead of panicking.
	schema := localMod.GetSchema()
	if schema == nil {
		c.JSON(http.StatusNotFound, asErrorH(entityName))
		return
	}
	table, found := schema.GetTableForName(strings.ToLower(entityName))
	if !found {
		c.JSON(http.StatusNotFound, asErrorH(entityName))
		return
	}

	asjson, err := json.Marshal(table)
	if err != nil {
		c.JSON(http.StatusInternalServerError, asErrorH(err.Error()))
	} else {
		c.JSON(http.StatusOK, asjson)
	}
}

func handleToolsInfo(c *gin.Context) {
	renewSessionIfEligible(c)
	moduleName := c.Param("module")
	if !isModuleAllowedForTenant(c, moduleName) {
		c.JSON(http.StatusNotFound, asErrorH(moduleName))
		return
	}
	registryMu.RLock()
	m, exists := loadedModules[moduleName]
	registryMu.RUnlock()
	if !exists || m == nil {
		c.JSON(http.StatusNotFound, asErrorH(moduleName))
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"description":      m.GetDescription(),
		"toolPathTemplate": "/api/:tenant/:module/t/:toolName",
	})
}

func processCRUD(path string, c *gin.Context, localMod modules.DomainModule) bool {
	req := modules.Request{
		Path:   path,
		Method: c.Request.Method,
	}

	var err error
	// STRICT BOUNDARY: Only read payloads for structural mutations (POST)
	if req.Method == http.MethodPost && c.Request.Body != nil {
		req.Body, err = io.ReadAll(c.Request.Body)
		if err != nil {
			c.JSON(http.StatusUnprocessableEntity, asErrorH(err.Error()))
			return true
		}
	}

	req.Params = make(map[string][]string)
	for k, v := range c.Request.URL.Query() {
		req.Params[k] = v
	}

	req.HydrateDepth = persistence.HYDRATION_GRAPH_DEPTH
	if v, ok := req.Params["depth"]; ok && len(v) > 0 {
		if depth, err := strconv.Atoi(v[0]); err == nil && depth >= 0 && depth <= persistence.HYDRATION_GRAPH_DEPTH {
			req.HydrateDepth = depth
		}
	}

	req.IncludeDeleted = false
	if v, ok := req.Params["includeDeleted"]; ok && len(v) > 0 {
		if parsed, err := strconv.ParseBool(v[0]); err == nil {
			req.IncludeDeleted = parsed
		}
	}

	ctx := c.Request.Context()
	if claimsVal, exists := c.Get("claims"); exists {
		if claims, ok := claimsVal.(*common.Claims); ok && claims != nil && claims.SessionId != "" {
			ctx = modbase.WithUsageCorrelationID(ctx, claims.SessionId)
		}
	}
	if logger.IsEnabled(MODULE_NAME, logging.LevelDebug) {
		logger.Debug(MODULE_NAME, "service.request", ctx, req.Path, req.Method, req.Params, string(req.Body))
	}

	isStream := strings.Contains(c.GetHeader("Accept"), "application/x-ndjson")
	var streamMu sync.Mutex
	streamStarted := false
	writeStreamLine := func(event map[string]any) {
		raw, err := json.Marshal(event)
		if err != nil {
			return
		}
		streamMu.Lock()
		defer streamMu.Unlock()
		if !streamStarted {
			streamStarted = true
			renewSessionIfEligible(c)
			c.Header("Content-Type", "application/x-ndjson; charset=utf-8")
			c.Header("Cache-Control", "no-cache")
			c.Header("X-Accel-Buffering", "no")
			c.Status(http.StatusOK)
		}
		_, _ = c.Writer.Write(append(raw, '\n'))
		c.Writer.Flush()
	}
	if isStream {
		ctx = modules.WithStreamFunc(ctx, writeStreamLine)
	}

	resp := localMod.Execute(ctx, &req)
	if isStream {
		if resp.Error != nil {
			writeStreamLine(map[string]any{"type": "error", "error": resp.Error.Error()})
			return true
		}
		finalEvt := map[string]any{"type": "final"}
		if resp.Payload != nil {
			if rawBytes, ok := resp.Payload.([]byte); ok {
				_ = json.Unmarshal(rawBytes, &finalEvt)
			} else if m, ok := resp.Payload.(map[string]any); ok {
				for k, v := range m {
					finalEvt[k] = v
				}
			} else if rawBytes, err := json.Marshal(resp.Payload); err == nil {
				_ = json.Unmarshal(rawBytes, &finalEvt)
			}
		}
		finalEvt["type"] = "final"
		writeStreamLine(finalEvt)
		return false
	}

	renewSessionIfEligible(c)
	if resp.Error != nil {
		status := resp.StatusCode
		if status == 0 {
			status = http.StatusInternalServerError
		}
		c.JSON(status, asErrorH(resp.Error.Error()))
		return true
	}

	for k, v := range resp.Headers {
		c.Header(k, v)
	}
	if ifNoneMatch := c.GetHeader("If-None-Match"); ifNoneMatch != "" && resp.Headers != nil && resp.Headers["ETag"] == ifNoneMatch {
		c.Status(http.StatusNotModified)
		return false
	}
	if resp.Payload != nil {
		if rawBytes, ok := resp.Payload.([]byte); ok {
			c.Data(resp.StatusCode, "application/json", rawBytes)
		} else {
			c.JSON(resp.StatusCode, resp.Payload)
		}
	} else {
		c.Status(resp.StatusCode)
	}
	return false
}

func getTenantLimitPerFetch(ctx context.Context) int {
	if cfg, ok := core.GetTenantConfig(ctx); ok && cfg.LimitPerFetch > 0 {
		return cfg.LimitPerFetch
	}
	return 200
}

func getTenantDefaultPageSize(ctx context.Context) int {
	if cfg, ok := core.GetTenantConfig(ctx); ok && cfg.PageSize > 0 {
		return cfg.PageSize
	}
	return 20
}

// handleTenantInfo returns only safe leaf attributes of the tenant (excluding Config and Meta)
// for frontend status, branding, and validity checks.
func handleTenantInfo(c *gin.Context) {
	ctx := c.Request.Context()
	tenant, ok := core.GetValue(ctx, coremodel.TenantKey)
	if !ok {
		c.JSON(http.StatusNotFound, asErrorH("Tenant not found"))
		return
	}
	authMode := core.AUTH_MODE_LOCAL
	if cfg, cok := core.GetTenantConfig(ctx); cok {
		authMode = cfg.GetAuthMode()
	}
	c.JSON(http.StatusOK, gin.H{
		"Id":            tenant.Id,
		"Mnemonic":      tenant.Mnemonic,
		"Name":          tenant.Name,
		"BrandName":     tenant.BrandName,
		"Active":        tenant.Active,
		"Since":         tenant.Since,
		"Till":          tenant.Till,
		"AuthMode":      authMode,
		"LimitPerFetch": getTenantLimitPerFetch(ctx),
		"PageSize":      getTenantDefaultPageSize(ctx),
	})
}

func loadAuthenticatedUserRecord(ctx context.Context) (modules.DomainModule, *coremodel.User, error) {
	userId, ok := core.GetUserId(ctx)
	if !ok || strings.TrimSpace(userId) == "" {
		return nil, nil, fmt.Errorf("authenticated user ID missing")
	}
	coreMod, cerr := modules.GetModule(modcore.MODULE_NAME)
	if cerr != nil || coreMod == nil {
		return nil, nil, fmt.Errorf("core module unavailable")
	}
	resp := coreMod.Execute(ctx, &modules.Request{
		Path:   "u/UserId=" + strings.TrimSpace(userId),
		Method: http.MethodGet,
	})
	if resp == nil || resp.Error != nil || resp.StatusCode != http.StatusOK || resp.Payload == nil {
		return nil, nil, fmt.Errorf("user not found")
	}
	users, _, uerr := modules.Extract[coremodel.User](resp.Payload)
	if uerr != nil || len(users) == 0 || users[0] == nil {
		return nil, nil, fmt.Errorf("user not found")
	}
	return coreMod, users[0], nil
}

func handleGetUserPreferences(c *gin.Context) {
	renewSessionIfEligible(c)
	_, u, err := loadAuthenticatedUserRecord(c.Request.Context())
	if err != nil {
		c.JSON(http.StatusNotFound, asErrorH(err.Error()))
		return
	}
	prefs := map[string]any{}
	for k, v := range u.Preferences {
		prefs[k] = v
	}
	c.JSON(http.StatusOK, gin.H{"preferences": prefs})
}

func handleUpdateUserPreferences(c *gin.Context) {
	var body struct {
		MainTheme *string `json:"mainTheme"`
		OlapTheme *string `json:"olapTheme"`
		Locale    *string `json:"locale"`
	}
	if err := c.BindJSON(&body); err != nil {
		c.JSON(http.StatusUnprocessableEntity, asErrorH(err.Error()))
		return
	}
	ctx := c.Request.Context()
	coreMod, u, err := loadAuthenticatedUserRecord(ctx)
	if err != nil {
		c.JSON(http.StatusNotFound, asErrorH(err.Error()))
		return
	}
	prefs := map[string]any{}
	for k, v := range u.Preferences {
		prefs[k] = v
	}
	if body.MainTheme != nil {
		if v := strings.TrimSpace(*body.MainTheme); v != "" {
			prefs["mainTheme"] = v
		}
	}
	if body.OlapTheme != nil {
		if v := strings.TrimSpace(*body.OlapTheme); v != "" {
			prefs["olapTheme"] = v
		}
	}
	if body.Locale != nil {
		if v := strings.TrimSpace(*body.Locale); v != "" {
			prefs["locale"] = v
		}
	}

	payload, err := json.Marshal(map[string]any{
		"Id":          u.Id,
		"Preferences": prefs,
	})
	if err != nil {
		c.JSON(http.StatusInternalServerError, asErrorH(err.Error()))
		return
	}
	saveResp := coreMod.Execute(ctx, &modules.Request{
		Path:   fmt.Sprintf("u/%d", u.Id),
		Method: http.MethodPost,
		Body:   payload,
	})
	if saveResp == nil || saveResp.Error != nil {
		msg := "failed to save preferences"
		if saveResp != nil && saveResp.Error != nil {
			msg = saveResp.Error.Error()
		}
		c.JSON(http.StatusInternalServerError, asErrorH(msg))
		return
	}
	renewSessionIfEligible(c)
	c.JSON(http.StatusOK, gin.H{"preferences": prefs})
}

func handleAttachmentContent(c *gin.Context, path string) bool {
	cleanPath := strings.Trim(path, "/")
	parts := strings.Split(cleanPath, "/")
	if len(parts) < 3 {
		return false
	}
	root := strings.ToLower(parts[0])
	if root != "attachment" && root != "att" {
		return false
	}
	action := strings.ToLower(parts[2])
	if action != "content" && action != "download" {
		return false
	}

	attID, err := strconv.ParseUint(parts[1], 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, asErrorH("invalid attachment ID"))
		return true
	}

	ctx := c.Request.Context()

	mod, cerr := modules.GetModule(modcore.MODULE_NAME)
	if cerr != nil {
		c.JSON(http.StatusInternalServerError, asErrorH(cerr.Error()))
		return true
	}
	coreMod, ok := mod.(*modcore.CoreModule)
	if !ok {
		c.JSON(http.StatusInternalServerError, asErrorH("core module unavailable"))
		return true
	}

	// Handle POST: direct binary content upload delegated to coremodule
	if c.Request.Method == http.MethodPost {
		if action != "content" {
			c.JSON(http.StatusBadRequest, asErrorH("content upload only allowed on /content"))
			return true
		}
		if c.Request.Body == nil {
			c.JSON(http.StatusBadRequest, asErrorH("empty payload"))
			return true
		}

		contents, err := io.ReadAll(io.LimitReader(c.Request.Body, 50<<20))
		if err != nil {
			c.JSON(http.StatusBadRequest, asErrorH("failed to read content body: "+err.Error()))
			return true
		}

		size, err := coreMod.SaveAttachmentContent(ctx, attID, contents)
		if err != nil {
			if strings.Contains(err.Error(), "not found") {
				c.JSON(http.StatusNotFound, asErrorH(err.Error()))
			} else {
				c.JSON(http.StatusInternalServerError, asErrorH(err.Error()))
			}
			return true
		}

		renewSessionIfEligible(c)
		c.JSON(http.StatusOK, gin.H{"status": "ok", "size": size, "attachment_id": attID})
		return true
	}

	// Handle GET: fetch metadata and contents delegated to coremodule
	att, contents, err := coreMod.GetAttachmentContent(ctx, attID)
	if err != nil {
		if strings.Contains(err.Error(), "not found") {
			c.JSON(http.StatusNotFound, asErrorH(err.Error()))
		} else {
			c.JSON(http.StatusInternalServerError, asErrorH(err.Error()))
		}
		return true
	}

	disposition := "inline"
	if action == "download" || c.Query("download") == "true" {
		disposition = "attachment"
	}

	c.Header("Content-Disposition", fmt.Sprintf("%s; filename=%q", disposition, att.Name))
	c.Header("Content-Type", att.MimeType)
	c.Header("Content-Length", strconv.Itoa(len(contents)))
	c.Header("Cache-Control", "private, max-age=86400")
	renewSessionIfEligible(c)
	c.Data(http.StatusOK, att.MimeType, contents)
	return true
}

func handleCRUD(c *gin.Context) {
	if c.Request.Method == http.MethodPatch || c.Request.Method == http.MethodPut {
		c.AbortWithStatus(http.StatusMethodNotAllowed)
		return
	}
	moduleName := c.Param("module")
	path := c.Param("path")
	if strings.TrimSpace(path) == "" {
		c.JSON(http.StatusBadRequest, asErrorH("Empty path"))
		return
	}

	if strings.EqualFold(moduleName, "core") && (c.Request.Method == http.MethodGet || c.Request.Method == http.MethodPost) {
		if handleAttachmentContent(c, path) {
			return
		}
	}

	if isModuleAllowedForTenant(c, moduleName) {
		mod, cerr := modules.GetModule(moduleName)
		if cerr != nil {
			c.JSON(http.StatusInternalServerError, asErrorH(cerr.Error()))
			return
		}
		cleanPath := strings.Trim(strings.ToLower(path), "/")
		if mod.IsTenant(cleanPath) && c.Request.Method != http.MethodGet {
			c.JSON(http.StatusMethodNotAllowed, asErrorH("Direct HTTP mutations on tenant entity are not permitted"))
			return
		}
		if strings.EqualFold(moduleName, "core") {
			if ok, errMsg := checkBusinessCorePath(c.Request.Method, cleanPath); !ok {
				c.JSON(http.StatusForbidden, asErrorH(errMsg))
				return
			}
			// Cap UserGroup read-only hydration at depth=1 so User.Passwords (depth=2) never hydrates
			if c.Request.Method == http.MethodGet && isUserGroupReadOnlyPath(cleanPath) {
				q := c.Request.URL.Query()
				d, derr := strconv.Atoi(q.Get("depth"))
				if derr != nil || d < 0 || d > 1 {
					q.Set("depth", "1")
					c.Request.URL.RawQuery = q.Encode()
				}
			}
			// Inspect POST /library spec body so admin-only entities cannot be queried via /library
			if c.Request.Method == http.MethodPost && (cleanPath == "library" || strings.HasPrefix(cleanPath, "library/")) && c.Request.Body != nil {
				bodyBytes, err := io.ReadAll(c.Request.Body)
				if err != nil {
					c.JSON(http.StatusUnprocessableEntity, asErrorH(err.Error()))
					return
				}
				c.Request.Body = io.NopCloser(bytes.NewReader(bodyBytes))
				if ok, errMsg := validateBusinessCoreLibrarySpec(bodyBytes); !ok {
					c.JSON(http.StatusForbidden, asErrorH(errMsg))
					return
				}
			}
		}
		processCRUD(path, c, mod)
		return
	}
	c.JSON(http.StatusBadRequest, asErrorH(moduleName))
}

func collectTenantModulesAndLRPaths(c *gin.Context) ([]string, map[string][]string) {
	var tenantModules []string
	seen := make(map[string]bool)
	if cfg, ok := core.GetTenantConfig(c.Request.Context()); ok {
		for _, m := range cfg.Modules {
			name := strings.TrimSpace(m.Name)
			if name == "" || core.IsDefaultAllowedModule(name) || seen[name] {
				continue
			}
			seen[name] = true
			tenantModules = append(tenantModules, name)
		}
	}

	moduleLongRunningPaths := make(map[string][]string)
	registryMu.RLock()
	for _, mName := range append(slices.Clone(tenantModules), ALLOWED_MODULES...) {
		if mod, exists := loadedModules[mName]; exists && mod != nil {
			if lrPaths := mod.GetLongRunningPaths(); len(lrPaths) > 0 {
				moduleLongRunningPaths[mName] = lrPaths
			}
		}
	}
	registryMu.RUnlock()
	return tenantModules, moduleLongRunningPaths
}

func handleAuthentication(c *gin.Context) {
	mnemonic := c.Param(core.MNEMONIC)
	var creds struct {
		Mnemonic string `json:"mnemonic"`
		UserId   string `json:"userId"`
		Password string `json:"password"`
	}
	if err := c.BindJSON(&creds); err != nil {
		c.JSON(http.StatusUnprocessableEntity, asErrorH(err.Error()))
		return
	}
	if mnemonic != creds.Mnemonic {
		c.JSON(http.StatusBadRequest, asErrorH(core.MNEMONIC))
		return
	}
	if core.IsTenantAdminUser(creds.UserId, creds.Mnemonic) {
		c.JSON(http.StatusForbidden, asErrorH("Tenant administrator must sign in via /:mnemonic/theadmin/"))
		return
	}
	if cfg, ok := core.GetTenantConfig(c.Request.Context()); ok && cfg.GetAuthMode() == core.AUTH_MODE_OIDC {
		c.JSON(http.StatusForbidden, asErrorH("Local password login is disabled for this tenant. Please sign in with SSO."))
		return
	}

	user, err := modules.ValidateCredentials(c.Request.Context(), creds.Mnemonic, creds.UserId, creds.Password)
	if err != nil {
		if err.Code() == common.ErrPasswordExpired {
			c.JSON(http.StatusForbidden, gin.H{
				"error": "Password has expired. Please change your password.",
				"code":  "PASSWORD_EXPIRED",
			})
			return
		}
		c.Status(http.StatusUnauthorized)
		return
	}

	loginSessionID := fmt.Sprintf("%s_%d", strings.TrimSpace(string(user.UserID)), time.Now().UTC().UnixNano())
	token, _ := common.GenerateToken(c.Request.Context(), string(user.UserID), user.Username, 15*time.Minute, loginSessionID)

	// Set the token in a tenant-scoped HttpOnly cookie (900 seconds = 15 minutes)

	setScopedCookie(c, "auth_token", token, 900, "/api/"+creds.Mnemonic)
	c.Header("X-Session-TTL", "900")
	c.Header("Access-Control-Expose-Headers", "X-Session-TTL")
	c.Set(core.MNEMONIC, creds.Mnemonic)
	c.Set("userId", creds.UserId)

	tenantModules, moduleLongRunningPaths := collectTenantModulesAndLRPaths(c)

	c.JSON(http.StatusOK, gin.H{
		"user":             user,
		"loginSessionId":   loginSessionID,
		"modules":          tenantModules,
		"longRunningPaths": moduleLongRunningPaths,
		"ttl":              900,
		"routes": gin.H{
			"service":            "/api/:mnemonic/s/:module",
			"longRunningService": "/api/:mnemonic/lr/s/:module",
			"info":               "/api/:mnemonic/i/:module",
		},
	})
}

func clearAuthCookie(c *gin.Context, mnemonic string) {
	setScopedCookie(c, "auth_token", "", -1, "/api/"+mnemonic)
}

func handleChangePassword(c *gin.Context) {
	mnemonic := c.Param(core.MNEMONIC)
	var req struct {
		Mnemonic        string `json:"mnemonic"`
		UserId          string `json:"userId"`
		CurrentPassword string `json:"currentPassword"`
		NewPassword     string `json:"newPassword"`
	}
	if err := c.BindJSON(&req); err != nil {
		c.JSON(http.StatusUnprocessableEntity, asErrorH(err.Error()))
		return
	}
	if req.Mnemonic != "" && mnemonic != req.Mnemonic {
		c.JSON(http.StatusBadRequest, asErrorH(core.MNEMONIC))
		return
	}
	if core.IsTenantAdminUser(req.UserId, mnemonic) {
		c.JSON(http.StatusForbidden, asErrorH("Tenant administrator password must be changed via /:mnemonic/theadmin/"))
		return
	}
	if cfg, ok := core.GetTenantConfig(c.Request.Context()); ok && cfg.GetAuthMode() == core.AUTH_MODE_OIDC {
		c.JSON(http.StatusForbidden, asErrorH("Local password changes are disabled for SSO tenants"))
		return
	}

	validTill, cerr := modules.ChangePassword(c.Request.Context(), mnemonic, req.UserId, req.CurrentPassword, req.NewPassword)
	if cerr != nil {
		status, msg := cerr.ForHttp()
		if status == 0 {
			status = http.StatusBadRequest
		}
		if strings.TrimSpace(msg) == "" {
			msg = cerr.Error()
		}
		c.JSON(status, asErrorH(msg))
		return
	}

	// Revoke active session cookie so user must re-authenticate with the new password
	clearAuthCookie(c, mnemonic)
	c.JSON(http.StatusOK, gin.H{
		"status":    "ok",
		"validTill": validTill.Format(time.DateOnly),
	})
}

func handleTenantModules(c *gin.Context) {
	renewSessionIfEligible(c)
	tenantModules, moduleLongRunningPaths := collectTenantModulesAndLRPaths(c)

	c.JSON(http.StatusOK, gin.H{
		"mnemonic":         c.Param(core.MNEMONIC),
		"modules":          tenantModules,
		"longRunningPaths": moduleLongRunningPaths,
		"routes": gin.H{
			"service":            "/api/:mnemonic/s/:module",
			"longRunningService": "/api/:mnemonic/lr/s/:module",
			"info":               "/api/:mnemonic/i/:module",
		},
	})
}

// resolveLongRunningTimeout dynamically determines the write deadline duration for long-running routes.
// It loads LongRunningTimeoutSeconds from core.TenantConfig if configured (defaulting to 300 seconds),
// strictly enforcing a floor of 60 seconds and a ceiling of 300 seconds.
func resolveLongRunningTimeout(ctx context.Context) time.Duration {
	timeoutSec := 300
	if cfg, ok := core.GetTenantConfig(ctx); ok && cfg.LongRunningTimeoutSeconds > 0 {
		timeoutSec = cfg.LongRunningTimeoutSeconds
	}
	if timeoutSec < 60 {
		timeoutSec = 60
	} else if timeoutSec > 300 {
		timeoutSec = 300
	}
	return time.Duration(timeoutSec) * time.Second
}

func longRunningTimeoutMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		timeout := resolveLongRunningTimeout(c.Request.Context())
		rc := http.NewResponseController(c.Writer)
		_ = rc.SetWriteDeadline(time.Now().Add(timeout))
		c.Next()
	}
}

func displayRoutes(ctx context.Context, r *gin.Engine) {
	if logger.IsEnabled(MODULE_NAME, logging.LevelDebug) {
		for _, route := range r.Routes() {
			logger.Debug(MODULE_NAME, "service.route", ctx, route.Method, route.Path)
		}
	}
}

func createGinEngine(c common.GinConfig) (*gin.Engine, string) {
	r := common.CreateGin(c.Mode, "thesvcs", c.Recover, logger)
	//start hydrate_depth_crud_fixes
	r.HandleMethodNotAllowed = true
	//end hydrate_depth_crud_fixes
	// Unauthenticated health check endpoint for Docker container readiness and orchestration
	r.GET("/health", func(c *gin.Context) {
		c.String(http.StatusOK, "OK")
	})

	apiRouteRoot := "/api/:mnemonic"

	r.GET(apiRouteRoot+"/info", initializeContextMiddleware, validateIdentityMiddleware, handleTenantInfo)

	prefsg := r.Group(apiRouteRoot + "/preferences")
	prefsg.Use(initializeContextMiddleware, validateIdentityMiddleware, setupPersistenceMiddleware)
	prefsg.GET("", handleGetUserPreferences)
	prefsg.POST("", handleUpdateUserPreferences)

	credsg := r.Group(apiRouteRoot + "/creds")
	credsg.Use(initializeContextMiddleware)
	credsg.POST("", handleAuthentication)
	credsg.POST("/change-password", handleChangePassword)

	authg := r.Group(apiRouteRoot + "/auth")
	authg.Use(initializeContextMiddleware)
	authg.GET("/config", handleAuthConfig)
	authg.GET("/oidc/login", handleOIDCLogin)
	authg.GET("/oidc/callback", handleOIDCCallback)
	authg.GET("/session", validateIdentityMiddleware, handleAuthSession)
	authg.POST("/logout", handleAuthLogout)

	svcg := r.Group(apiRouteRoot + "/s")
	svcg.Use(initializeContextMiddleware, validateIdentityMiddleware, setupPersistenceMiddleware)
	svcg.GET("/:module/*path", handleCRUD)
	svcg.POST("/:module/*path", handleCRUD)
	svcg.DELETE("/:module/*path", handleCRUD)

	// Long-running services group (bounded extended write deadline [60s-300s] configurable per tenant)
	lrsvcg := r.Group(apiRouteRoot + "/lr/s")
	lrsvcg.Use(initializeContextMiddleware, validateIdentityMiddleware, setupPersistenceMiddleware, longRunningTimeoutMiddleware())
	lrsvcg.GET("/:module/*path", handleCRUD)
	lrsvcg.POST("/:module/*path", handleCRUD)
	lrsvcg.DELETE("/:module/*path", handleCRUD)

	infog := r.Group(apiRouteRoot + "/i")
	infog.Use(initializeContextMiddleware, validateIdentityMiddleware)
	infog.GET("", handleTenantModules)
	infog.GET("/:module", handleModuleInfo)
	infog.GET("/:module/:entity", handleEntityInfo)
	infog.GET("/:module/tools", handleToolsInfo)

	for _, route := range r.Routes() {
		fmt.Printf("%v => %v\n", route, route.Handler)
	}

	return r, c.Port
}

func runServerGracefully(ctx context.Context, handler http.Handler, port string) error {
	srv := &http.Server{
		Addr:              ":" + port,
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	errChan := make(chan error, 1)
	go func() {
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			errChan <- err
		}
		close(errChan)
	}()

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)

	select {
	case err := <-errChan:
		return err
	case sig := <-stop:
		logger.Info(MODULE_NAME, "print.message", ctx, fmt.Sprintf("Shutdown signal received: %v. Initiating graceful shutdown...", sig))
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		err := srv.Shutdown(shutdownCtx)
		shared.ShutdownTenantHooks()
		return err
	}
}
