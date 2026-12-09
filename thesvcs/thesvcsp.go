package thesvcs

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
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

var registryMu sync.RWMutex

func isModuleAllowedForTenant(c *gin.Context, moduleName string) bool {
	if cfg, ok := core.GetTenantConfig(c.Request.Context()); ok {
		return cfg.HasModule(moduleName)
	}
	return core.IsDefaultAllowedModule(moduleName)
}

func isSecureRequest(c *gin.Context) bool {
	if c == nil || c.Request == nil {
		return false
	}
	if c.Request.TLS != nil {
		return true
	}
	if !common.IsTrustedProxyAddr(c.Request.RemoteAddr) {
		return false
	}
	return strings.EqualFold(strings.TrimSpace(c.GetHeader("X-Forwarded-Proto")), "https")
}

func setScopedCookie(c *gin.Context, name, value string, maxAge int, path string) {
	c.SetSameSite(http.SameSiteLaxMode)
	c.SetCookie(name, value, maxAge, path, "", isSecureRequest(c), true)
}

// renewSessionIfEligible inspects claims and reissues the auth_token cookie and X-Session-TTL header
// if remaining time is <= 5 minutes. Called right before response transmission.
func renewSessionIfEligible(c *gin.Context) {
	claimsVal, exists := c.Get(ginKeyClaims)
	if !exists {
		return
	}
	claims, ok := claimsVal.(*common.Claims)
	if !ok || claims == nil || claims.ExpiresAt == nil {
		return
	}

	remaining := time.Until(claims.ExpiresAt.Time)
	if remaining > 0 && remaining <= sessionRenewWindow {
		realm := claims.Realm
		if realm == "" {
			realm = core.REALM_APP
		}
		cookieName := authCookieName
		cookiePath := "/api/" + claims.Mnemonic
		var newToken string
		var err core.Err
		switch realm {
		case core.REALM_ADMIN:
			cookieName = adminCookieName
			cookiePath = "/api/" + claims.Mnemonic + "/admin"
			newToken, err = common.GenerateTokenWithRealm(c.Request.Context(), claims.UserId, claims.UserName, sessionTTL, claims.SessionId, claims.AuthProvider, realm)
		case core.REALM_SELF:
			cookieName = selfCookieName
			cookiePath = "/api/" + claims.Mnemonic + "/sc"
			newToken, err = common.GenerateSelfCareToken(c.Request.Context(), claims.SelfUserId, claims.UserId, claims.UserName, sessionTTL, claims.SessionId, claims.RootModule, claims.RootEntity, claims.RootId)
		default:
			if claims.Mnemonic == "" {
				cookiePath = "/"
			}
			newToken, err = common.GenerateTokenWithRealm(c.Request.Context(), claims.UserId, claims.UserName, sessionTTL, claims.SessionId, claims.AuthProvider, realm)
		}
		if err == nil {
			issueSessionCookie(c, cookieName, cookiePath, newToken)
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

	// Guard against modules with nil schemas instead of panicking.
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

const (
	maxRequestBodyBytes    int64 = 10 << 20 // 10 MiB
	maxAttachmentBodyBytes int64 = 50 << 20 // 50 MiB
)

func readBoundedBody(c *gin.Context, maxBytes int64) ([]byte, int, string) {
	if c == nil || c.Request == nil || c.Request.Body == nil {
		return nil, 0, ""
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxBytes)
	body, err := io.ReadAll(c.Request.Body)
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			return nil, http.StatusRequestEntityTooLarge, "Request body exceeds maximum allowed size"
		}
		return nil, http.StatusBadRequest, "Failed to read request body"
	}
	return body, 0, ""
}

func processCRUD(path string, c *gin.Context, localMod modules.DomainModule) bool {
	req := modules.Request{
		Path:   path,
		Method: c.Request.Method,
	}

	// STRICT BOUNDARY: Only read payloads for structural mutations (POST)
	if req.Method == http.MethodPost && c.Request.Body != nil {
		body, status, msg := readBoundedBody(c, maxRequestBodyBytes)
		if msg != "" {
			c.JSON(status, asErrorH(msg))
			return true
		}
		req.Body = body
	}

	req.Params = make(map[string][]string)
	for k, v := range c.Request.URL.Query() {
		req.Params[k] = v
	}

	req.HydrateDepth = persistence.HYDRATION_GRAPH_DEPTH
	if v, ok := req.Params[shared.ParamDepth]; ok && len(v) > 0 {
		if depth, err := strconv.Atoi(v[0]); err == nil && depth >= 0 && depth <= persistence.HYDRATION_GRAPH_DEPTH {
			req.HydrateDepth = depth
		}
	}

	req.IncludeDeleted = false
	if v, ok := req.Params[shared.ParamIncludeDeleted]; ok && len(v) > 0 {
		if parsed, err := strconv.ParseBool(v[0]); err == nil {
			req.IncludeDeleted = parsed
		}
	}

	ctx := c.Request.Context()
	if claimsVal, exists := c.Get(ginKeyClaims); exists {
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
	rbacMode := core.RBAC_MODE_ENFORCE
	selfCareEnabled := false
	if cfg, cok := core.GetTenantConfig(ctx); cok {
		authMode = cfg.GetAuthMode()
		rbacMode = cfg.GetRBACMode()
		selfCareEnabled = cfg.SelfCare != nil && cfg.SelfCare.IsEnabled()
	}
	c.JSON(http.StatusOK, gin.H{
		"Id":              tenant.Id,
		"Mnemonic":        tenant.Mnemonic,
		"Name":            tenant.Name,
		"BrandName":       tenant.BrandName,
		"Active":          tenant.Active,
		"Since":           tenant.Since,
		"Till":            tenant.Till,
		"AuthMode":        authMode,
		"RBACMode":        rbacMode,
		"SelfCareEnabled": selfCareEnabled,
		"LimitPerFetch":   core.ResolveLimitPerFetch(ctx),
		"PageSize":        core.ResolvePageSize(ctx),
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
	resp := coreMod.Execute(core.WithAuthChannel(ctx, core.ChannelInternal), &modules.Request{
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
	prefs := mergePreferenceUpdates(u.Preferences, map[string]*string{
		"mainTheme": body.MainTheme,
		"olapTheme": body.OlapTheme,
		"locale":    body.Locale,
	})

	payload, err := json.Marshal(map[string]any{
		"Id":          u.Id,
		"Preferences": prefs,
	})
	if err != nil {
		c.JSON(http.StatusInternalServerError, asErrorH(err.Error()))
		return
	}
	saveResp := coreMod.Execute(core.WithAuthChannel(ctx, core.ChannelInternal), &modules.Request{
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
	authzAction := modules.ActionRead
	if c.Request.Method == http.MethodPost {
		authzAction = modules.ActionUpdate
	}
	if aerr := modules.Authorize(ctx, modcore.MODULE_NAME, "Attachment", authzAction); aerr != nil {
		c.JSON(http.StatusForbidden, asErrorH(aerr.Error()))
		return true
	}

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

		contents, status, msg := readBoundedBody(c, maxAttachmentBodyBytes)
		if msg != "" {
			c.JSON(status, asErrorH(msg))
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

	renewSessionIfEligible(c)
	writeAttachmentDownload(c, att, contents, action == "download")
	return true
}

func handleCRUD(c *gin.Context) {
	if rejectDisallowedCRUDMethod(c) {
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
			// Cap restricted read-only core entity hydration (e.g. UserGroup max_depth=1) so nested sensitive relations never hydrate
			if c.Request.Method == http.MethodGet {
				if maxDepth := getBusinessCoreMaxDepth(cleanPath); maxDepth > 0 {
					q := c.Request.URL.Query()
					d, derr := strconv.Atoi(q.Get(shared.ParamDepth))
					if derr != nil || d < 0 || d > maxDepth {
						q.Set(shared.ParamDepth, strconv.Itoa(maxDepth))
						c.Request.URL.RawQuery = q.Encode()
					}
				}
			}
			// Inspect POST /library spec body so admin-only entities cannot be queried via /library
			if c.Request.Method == http.MethodPost && (cleanPath == shared.PathLibrary || strings.HasPrefix(cleanPath, shared.PathLibrary+"/")) && c.Request.Body != nil {
				bodyBytes, status, msg := readBoundedBody(c, maxRequestBodyBytes)
				if msg != "" {
					c.JSON(status, asErrorH(msg))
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
			writePasswordExpired(c)
			return
		}
		c.Status(http.StatusUnauthorized)
		return
	}

	loginSessionID := fmt.Sprintf("%s_%d", strings.TrimSpace(string(user.UserID)), time.Now().UTC().UnixNano())
	token, _ := common.GenerateToken(c.Request.Context(), string(user.UserID), user.Username, sessionTTL, loginSessionID)

	// Set the token in a tenant-scoped HttpOnly cookie (900 seconds = 15 minutes)

	issueSessionCookie(c, authCookieName, "/api/"+creds.Mnemonic, token)
	c.Set(core.MNEMONIC, creds.Mnemonic)
	c.Set(ginKeyUserID, creds.UserId)

	tenantModules, moduleLongRunningPaths := collectTenantModulesAndLRPaths(c)

	c.JSON(http.StatusOK, gin.H{
		"user":             user,
		"loginSessionId":   loginSessionID,
		"modules":          tenantModules,
		"longRunningPaths": moduleLongRunningPaths,
		"ttl":              sessionTTLSeconds,
		"routes": gin.H{
			"service":            "/api/:mnemonic/s/:module",
			"longRunningService": "/api/:mnemonic/lr/s/:module",
			"info":               "/api/:mnemonic/i/:module",
		},
	})
}

func clearAuthCookie(c *gin.Context, mnemonic string) {
	setScopedCookie(c, authCookieName, "", -1, "/api/"+mnemonic)
}

func handleChangePassword(c *gin.Context) {
	handleRealmPasswordChange(c, realmPasswordChangeOpts{
		preCheck: func(c *gin.Context, mnemonic, userID string) bool {
			if core.IsTenantAdminUser(userID, mnemonic) {
				c.JSON(http.StatusForbidden, asErrorH("Tenant administrator password must be changed via /:mnemonic/theadmin/"))
				return false
			}
			if cfg, ok := core.GetTenantConfig(c.Request.Context()); ok && cfg.GetAuthMode() == core.AUTH_MODE_OIDC {
				c.JSON(http.StatusForbidden, asErrorH("Local password changes are disabled for SSO tenants"))
				return false
			}
			return true
		},
		changeFn:    modules.ChangePassword,
		clearCookie: clearAuthCookie,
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

	r.GET(apiRouteRoot+"/info", initializeContextMiddleware, validateIdentityMiddleware, rateLimitMiddleware(RateTierAPI), handleTenantInfo)

	prefsg := r.Group(apiRouteRoot + "/preferences")
	prefsg.Use(initializeContextMiddleware, validateIdentityMiddleware, rateLimitMiddleware(RateTierAPI), setupPersistenceMiddleware)
	prefsg.GET("", handleGetUserPreferences)
	prefsg.POST("", handleUpdateUserPreferences)

	credsg := r.Group(apiRouteRoot + "/creds")
	credsg.Use(initializeContextMiddleware, rateLimitMiddleware(RateTierAuth))
	credsg.POST("", handleAuthentication)
	credsg.POST("/change-password", handleChangePassword)

	authg := r.Group(apiRouteRoot + "/auth")
	authg.Use(initializeContextMiddleware)
	authg.GET("/config", handleAuthConfig)
	authg.GET("/oidc/login", rateLimitMiddleware(RateTierAuth), handleOIDCLogin)
	authg.GET("/oidc/callback", rateLimitMiddleware(RateTierAuth), handleOIDCCallback)
	authg.GET("/session", validateIdentityMiddleware, handleAuthSession)
	authg.POST("/logout", handleAuthLogout)

	svcg := r.Group(apiRouteRoot + "/s")
	svcg.Use(initializeContextMiddleware, validateIdentityMiddleware, rateLimitMiddleware(RateTierAPI), setupPersistenceMiddleware)
	svcg.GET("/:module/*path", handleCRUD)
	svcg.POST("/:module/*path", handleCRUD)
	svcg.DELETE("/:module/*path", handleCRUD)

	// Long-running services group (bounded extended write deadline [60s-300s] configurable per tenant)
	lrsvcg := r.Group(apiRouteRoot + "/lr/s")
	lrsvcg.Use(initializeContextMiddleware, validateIdentityMiddleware, rateLimitMiddleware(RateTierLongRunning), setupPersistenceMiddleware, longRunningTimeoutMiddleware())
	lrsvcg.GET("/:module/*path", handleCRUD)
	lrsvcg.POST("/:module/*path", handleCRUD)
	lrsvcg.DELETE("/:module/*path", handleCRUD)

	infog := r.Group(apiRouteRoot + "/i")
	infog.Use(initializeContextMiddleware, validateIdentityMiddleware, rateLimitMiddleware(RateTierAPI))
	infog.GET("", handleTenantModules)
	infog.GET("/:module", handleModuleInfo)
	infog.GET("/:module/:entity", handleEntityInfo)
	infog.GET("/:module/tools", handleToolsInfo)

	return r, c.Port
}

func runServerGracefully(ctx context.Context, handler http.Handler, port string) error {
	tlsOpts, err := BuildServerTLSConfig()
	if err != nil {
		return err
	}

	effectiveHandler := handler
	if tlsOpts.Enabled {
		effectiveHandler = wrapTLSDebugHandler(handler)
	}

	srv := &http.Server{
		Addr:              ":" + port,
		Handler:           effectiveHandler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
	if tlsOpts.Enabled {
		srv.TLSConfig = tlsOpts.Config
		logger.Info(MODULE_NAME, "tls.enabled", ctx, port, tlsOpts.PQCStrict, tlsOpts.MTLSEnabled)
	}

	errChan := make(chan error, 1)
	go func() {
		var serveErr error
		if tlsOpts.Enabled {
			serveErr = srv.ListenAndServeTLS(tlsOpts.CertFile, tlsOpts.KeyFile)
		} else {
			serveErr = srv.ListenAndServe()
		}
		if serveErr != nil && serveErr != http.ErrServerClosed {
			errChan <- serveErr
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
