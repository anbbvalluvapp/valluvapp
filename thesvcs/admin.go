package thesvcs

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"
	"valluvapp/common"
	"valluvapp/core"
	"valluvapp/modules"
	modbatch "valluvapp/modules/batch"
	modcore "valluvapp/modules/core"

	"github.com/gin-gonic/gin"
)

const adminCookieName = "admin_token"

// businessBlockedCoreTokens are core entities blocked on ALL methods (GET/POST/DELETE)
// on the business plane (/api/:mnemonic/s/core/*). Tenant administration happens on
// /api/:mnemonic/admin/s/core/* via startadmin.
var businessBlockedCoreTokens = map[string]bool{
	"u": true, "user": true, "users": true, "assigned_user": true, "manager": true,
	"r": true, "role": true, "roles": true,
	"ura": true, "userroleassignment": true, "user_role_assignment": true, "roleassignment": true, "role_assignments": true,
	"sg": true, "scopegroup": true, "scope_group": true,
	"up": true, "userpassword": true, "user_password": true, "passwords": true,
}

var userGroupCoreTokens = map[string]bool{
	"ug": true, "g": true, "group": true, "usergroup": true, "user_group": true, "assigned_group": true,
}

var libraryBlockedCoreTypes = map[string]bool{
	"userpassword": true, "up": true, "passwords": true,
	"role": true, "roles": true, "r": true,
	"userroleassignment": true, "roleassignment": true, "roleassignments": true, "ura": true,
	"scopegroup": true, "sg": true,
	"tenant": true, "t": true,
}

var librarySafeUserFields = map[string]bool{
	"id": true, "userid": true, "user_id": true,
	"firstname": true, "first_name": true,
	"lastname": true, "last_name": true,
	"email": true, "active": true, "since": true, "till": true,
}

func normalizeCoreEntityToken(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	if idx := strings.LastIndex(s, "."); idx >= 0 {
		s = s[idx+1:]
	}
	return strings.ReplaceAll(s, "_", "")
}

func isUserGroupReadOnlyPath(cleanPath string) bool {
	parts := strings.Split(strings.Trim(cleanPath, "/"), "/")
	if len(parts) == 0 || len(parts) > 2 {
		return false
	}
	return userGroupCoreTokens[strings.ToLower(parts[0])]
}

// checkBusinessCorePath enforces business-plane isolation on /api/:mnemonic/s/core/* across
// every path segment (not only parts[0]).
// - Blocks ALL methods on User, UserPassword, Role, UserRoleAssignment, ScopeGroup.
// - Blocks all mutations (POST/DELETE) on UserGroup; allows read-only GET /ug or GET /ug/:id (depth capped at 1).
// - Blocks GET /library/<blocked-or-user>/...; POST /library is validated separately via validateBusinessCoreLibrarySpec.
func checkBusinessCorePath(method, cleanPath string) (allowed bool, errMsg string) {
	parts := strings.Split(strings.Trim(cleanPath, "/"), "/")
	if len(parts) == 0 || parts[0] == "" {
		return true, ""
	}
	first := strings.ToLower(parts[0])
	if first == "library" {
		if method == http.MethodGet && len(parts) >= 2 {
			target := strings.ToLower(parts[1])
			if businessBlockedCoreTokens[target] || libraryBlockedCoreTypes[normalizeCoreEntityToken(target)] {
				return false, "Identity and RBAC entities are restricted to the admin console"
			}
		}
		return true, ""
	}

	for i, seg := range parts {
		tok := strings.ToLower(strings.TrimSpace(seg))
		if tok == "" || strings.ContainsAny(tok, "=<>!") {
			continue
		}
		if businessBlockedCoreTokens[tok] {
			return false, "Identity and RBAC entities are restricted to the admin console"
		}
		if userGroupCoreTokens[tok] {
			if method != http.MethodGet || i > 0 || len(parts) > 2 {
				return false, "UserGroup mutations and nested traversals are restricted to the admin console"
			}
		}
	}
	return true, ""
}

var userImpliedCoreAliases = map[string]bool{
	"user": true, "users": true, "u": true,
	"assigneduser": true, "manager": true,
}

func isSafeUserFieldName(raw string) bool {
	return librarySafeUserFields[strings.ToLower(strings.TrimSpace(raw))]
}

// validateBusinessCoreLibrarySpec recursively validates POST /api/:mnemonic/s/core/library
// specs on the business plane to prevent bypassing path guards via /library queries.
func validateBusinessCoreLibrarySpec(body []byte) (allowed bool, errMsg string) {
	if len(body) == 0 {
		return true, ""
	}
	var spec map[string]any
	if err := json.Unmarshal(body, &spec); err != nil {
		return true, "" // Let downstream pipeline return 400 on malformed JSON
	}
	userAliases := make(map[string]bool)
	if ok, msg := validateBusinessLibraryNode(spec, "", userAliases); !ok {
		return false, msg
	}
	if len(userAliases) > 0 {
		if ok, msg := validateUserAliasReferences(spec, userAliases); !ok {
			return false, msg
		}
	}
	return true, ""
}

func validateSafeUserWhere(raw any, selfAlias string) (bool, string) {
	switch w := raw.(type) {
	case map[string]any:
		if fieldRaw, hasField := w["field"]; hasField {
			fs, ok := fieldRaw.(string)
			fs = strings.TrimSpace(fs)
			if !ok || fs == "" {
				return false, "Invalid where field in business-plane User lookup"
			}
			col := fs
			if strings.Contains(fs, ".") {
				parts := strings.SplitN(fs, ".", 2)
				if selfAlias != "" && !strings.EqualFold(strings.TrimSpace(parts[0]), selfAlias) {
					return false, fmt.Sprintf("Cross-entity where field %q is not permitted in business-plane User lookups", fs)
				}
				col = parts[1]
			}
			if !isSafeUserFieldName(col) {
				return false, fmt.Sprintf("Where field %q is not permitted in business-plane User lookups", fs)
			}
		}
		for k, v := range w {
			lk := strings.ToLower(k)
			if lk == "and" || lk == "or" {
				if okSub, msg := validateSafeUserWhere(v, selfAlias); !okSub {
					return false, msg
				}
			}
		}
	case []any:
		for _, item := range w {
			if okSub, msg := validateSafeUserWhere(item, selfAlias); !okSub {
				return false, msg
			}
		}
	}
	return true, ""
}

// validateUserAliasReferences guards parent where clauses (e.g. "AssignedUser.Secret")
// and top-level sort terms against probing non-safe User columns.
func validateUserAliasReferences(spec map[string]any, userAliases map[string]bool) (bool, string) {
	if rawSort, ok := spec["sort"].(string); ok && strings.TrimSpace(rawSort) != "" {
		for _, term := range strings.Split(rawSort, ",") {
			t := strings.TrimSpace(term)
			t = strings.TrimLeft(t, "+-")
			if fields := strings.Fields(t); len(fields) > 0 {
				t = fields[0]
			}
			if t == "" {
				continue
			}
			if strings.Contains(t, ".") {
				parts := strings.SplitN(t, ".", 2)
				if userAliases[strings.ToLower(strings.TrimSpace(parts[0]))] && !isSafeUserFieldName(parts[1]) {
					return false, fmt.Sprintf("Sort field %q is not permitted in business-plane User lookups", t)
				}
			} else if userAliases["root"] && !isSafeUserFieldName(t) {
				return false, fmt.Sprintf("Sort field %q is not permitted in business-plane User lookups", t)
			}
		}
	}

	var walkWhere func(v any) (bool, string)
	walkWhere = func(v any) (bool, string) {
		switch node := v.(type) {
		case map[string]any:
			if fs, ok := node["field"].(string); ok && strings.Contains(fs, ".") {
				parts := strings.SplitN(strings.TrimSpace(fs), ".", 2)
				if userAliases[strings.ToLower(strings.TrimSpace(parts[0]))] && !isSafeUserFieldName(parts[1]) {
					return false, fmt.Sprintf("Where field %q is not permitted in business-plane User lookups", fs)
				}
			}
			for k, child := range node {
				if strings.EqualFold(k, "subquery") {
					continue
				}
				if okChild, msg := walkWhere(child); !okChild {
					return false, msg
				}
			}
		case []any:
			for _, item := range node {
				if okChild, msg := walkWhere(item); !okChild {
					return false, msg
				}
			}
		}
		return true, ""
	}
	return walkWhere(spec)
}

func validateBusinessLibraryNode(node map[string]any, alias string, userAliases map[string]bool) (bool, string) {
	if node == nil {
		return true, ""
	}
	rawType, _ := node["type"].(string)
	normType := normalizeCoreEntityToken(rawType)
	if normType != "" && libraryBlockedCoreTypes[normType] {
		return false, fmt.Sprintf("Entity %q is restricted to the admin console", rawType)
	}
	isUserNode := normType == "user" || normType == "users" || normType == "u" ||
		(normType == "" && alias != "" && userImpliedCoreAliases[normalizeCoreEntityToken(alias)])
	if isUserNode {
		if alias != "" {
			userAliases[strings.ToLower(alias)] = true
		}
		// Require explicit safe projection on business-plane User lookups, restrict where fields, and forbid child joins
		if joins, hasJoins := node["joins"].(map[string]any); hasJoins && len(joins) > 0 {
			return false, "Joining relations from User is restricted to the admin console"
		}
		projRaw, hasProj := node["projection"]
		if !hasProj {
			projRaw, hasProj = node["fields"]
		}
		projList, isList := projRaw.([]any)
		if !hasProj || !isList || len(projList) == 0 {
			return false, "Business-plane User lookups require an explicit safe projection"
		}
		for _, f := range projList {
			fs, ok := f.(string)
			if !ok || !isSafeUserFieldName(fs) {
				return false, fmt.Sprintf("Field %v is not permitted in business-plane User lookups", f)
			}
		}
		if whereRaw, hasWhere := node["where"]; hasWhere && whereRaw != nil {
			if okWhere, msg := validateSafeUserWhere(whereRaw, alias); !okWhere {
				return false, msg
			}
		}
	}

	for k, v := range node {
		lk := strings.ToLower(k)
		switch val := v.(type) {
		case map[string]any:
			if lk == "joins" {
				for jAlias, jv := range val {
					if libraryBlockedCoreTypes[normalizeCoreEntityToken(jAlias)] {
						return false, fmt.Sprintf("Join %q is restricted to the admin console", jAlias)
					}
					if jm, ok := jv.(map[string]any); ok {
						if okNode, msg := validateBusinessLibraryNode(jm, jAlias, userAliases); !okNode {
							return false, msg
						}
					}
				}
			} else if lk == "subquery" {
				subAliases := make(map[string]bool)
				if okNode, msg := validateBusinessLibraryNode(val, "", subAliases); !okNode {
					return false, msg
				}
				if len(subAliases) > 0 {
					if okRef, msg := validateUserAliasReferences(val, subAliases); !okRef {
						return false, msg
					}
				}
			} else {
				childAlias := ""
				if alias == "" && lk != "where" {
					childAlias = k
				}
				if okNode, msg := validateBusinessLibraryNode(val, childAlias, userAliases); !okNode {
					return false, msg
				}
			}
		case []any:
			for _, item := range val {
				if im, ok := item.(map[string]any); ok {
					if okNode, msg := validateBusinessLibraryNode(im, "", userAliases); !okNode {
						return false, msg
					}
				}
			}
		}
	}
	return true, ""
}

func clearAdminCookie(c *gin.Context, mnemonic string) {
	setScopedCookie(c, adminCookieName, "", -1, "/api/"+mnemonic+"/admin")
}

func RunAdminGinEngine(ctx context.Context, cfg core.TenantConfig, ginConfig common.GinConfig) error {
	ctx, ginEngine, port := CreateAdminEngine(ctx, ginConfig, cfg)
	logger.Info(common.MODULE_NAME, "print.message", ctx, fmt.Sprintf("Admin Services listening on :%s...", port))
	return runServerGracefully(ctx, ginEngine, port)
}

func CreateAdminEngine(ctx context.Context, ginConfig common.GinConfig, cfg core.TenantConfig) (context.Context, *gin.Engine, string) {
	ctx = core.WithLocale(ctx, ginConfig.DefaultLocale)
	logger.Info(common.MODULE_NAME, "entry.log", ctx, "admin-main")

	ginEngine, port := createAdminGinEngine(ginConfig)
	displayRoutes(ctx, ginEngine)
	return ctx, ginEngine, port
}

func handleAdminAuthentication(c *gin.Context) {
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
	if creds.Mnemonic != "" && mnemonic != creds.Mnemonic {
		c.JSON(http.StatusBadRequest, asErrorH(core.MNEMONIC))
		return
	}
	if !core.IsTenantAdminUser(creds.UserId, mnemonic) {
		c.JSON(http.StatusForbidden, asErrorH("Only the tenant administrator account may sign in to the admin console"))
		return
	}

	user, err := modules.ValidateCredentials(c.Request.Context(), mnemonic, creds.UserId, creds.Password)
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

	loginSessionID := fmt.Sprintf("adm_%s_%d", strings.TrimSpace(user.UserID), time.Now().UTC().UnixNano())
	token, terr := common.GenerateTokenWithRealm(c.Request.Context(), user.UserID, user.Username, 15*time.Minute, loginSessionID, core.AUTH_MODE_LOCAL, core.REALM_ADMIN)
	if terr != nil {
		c.JSON(http.StatusInternalServerError, asErrorH("Failed to issue admin token"))
		return
	}

	setScopedCookie(c, adminCookieName, token, 900, "/api/"+mnemonic+"/admin")
	c.Header("X-Session-TTL", "900")
	c.Header("Access-Control-Expose-Headers", "X-Session-TTL")

	c.JSON(http.StatusOK, gin.H{
		"user":           user,
		"loginSessionId": loginSessionID,
		"ttl":            900,
	})
}

func handleAdminChangePassword(c *gin.Context) {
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
	if !core.IsTenantAdminUser(req.UserId, mnemonic) {
		c.JSON(http.StatusForbidden, asErrorH("Only the tenant administrator password can be changed here"))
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

	clearAdminCookie(c, mnemonic)
	c.JSON(http.StatusOK, gin.H{
		"status":    "ok",
		"validTill": validTill.Format(time.DateOnly),
	})
}

func handleAdminLogout(c *gin.Context) {
	clearAdminCookie(c, c.Param(core.MNEMONIC))
	c.JSON(http.StatusOK, gin.H{"status": "ok"})
}

func handleAdminCoreCRUD(c *gin.Context) {
	if c.Request.Method == http.MethodPatch || c.Request.Method == http.MethodPut {
		c.AbortWithStatus(http.StatusMethodNotAllowed)
		return
	}
	path := c.Param("path")
	if strings.TrimSpace(path) == "" {
		c.JSON(http.StatusBadRequest, asErrorH("Empty path"))
		return
	}
	if c.Request.Method == http.MethodGet || c.Request.Method == http.MethodPost {
		if handleAttachmentContent(c, path) {
			return
		}
	}
	mod, cerr := modules.GetModule(modcore.MODULE_NAME)
	if cerr != nil {
		c.JSON(http.StatusInternalServerError, asErrorH(cerr.Error()))
		return
	}
	cleanPath := strings.Trim(strings.ToLower(path), "/")
	if mod.IsTenant(cleanPath) && c.Request.Method != http.MethodGet {
		c.JSON(http.StatusMethodNotAllowed, asErrorH("Direct HTTP mutations on tenant entity are not permitted"))
		return
	}
	processCRUD(path, c, mod)
}

func handleAdminBatchRead(c *gin.Context) {
	path := c.Param("path")
	cleanPath := strings.Trim(strings.ToLower(path), "/")
	if cleanPath == "" {
		c.JSON(http.StatusBadRequest, asErrorH("Empty path"))
		return
	}
	if c.Request.Method != http.MethodGet && !(c.Request.Method == http.MethodPost && (cleanPath == "library" || strings.HasPrefix(cleanPath, "library/"))) {
		c.JSON(http.StatusMethodNotAllowed, asErrorH("Batch runs are read-only in the admin console"))
		return
	}
	mod, cerr := modules.GetModule(modbatch.MODULE_NAME)
	if cerr != nil {
		c.JSON(http.StatusInternalServerError, asErrorH(cerr.Error()))
		return
	}
	processCRUD(path, c, mod)
}

func createAdminGinEngine(c common.GinConfig) (*gin.Engine, string) {
	r := common.CreateGin(c.Mode, "theadminsvcs", c.Recover, logger)
	r.HandleMethodNotAllowed = true

	r.GET("/health", func(c *gin.Context) {
		c.String(http.StatusOK, "OK")
	})

	adminRoot := "/api/:mnemonic/admin"

	credsg := r.Group(adminRoot + "/creds")
	credsg.Use(initializeContextMiddleware)
	credsg.POST("", handleAdminAuthentication)
	credsg.POST("/change-password", handleAdminChangePassword)

	r.POST(adminRoot+"/logout", initializeContextMiddleware, handleAdminLogout)
	r.GET(adminRoot+"/info", initializeContextMiddleware, validateAdminIdentityMiddleware, handleTenantInfo)

	svcg := r.Group(adminRoot + "/s/core")
	svcg.Use(initializeContextMiddleware, validateAdminIdentityMiddleware, setupPersistenceMiddleware)
	svcg.GET("/*path", handleAdminCoreCRUD)
	svcg.POST("/*path", handleAdminCoreCRUD)
	svcg.DELETE("/*path", handleAdminCoreCRUD)

	batchg := r.Group(adminRoot + "/s/batch")
	batchg.Use(initializeContextMiddleware, validateAdminIdentityMiddleware, setupPersistenceMiddleware)
	batchg.GET("/*path", handleAdminBatchRead)
	batchg.POST("/*path", handleAdminBatchRead)

	infog := r.Group(adminRoot + "/i")
	infog.Use(initializeContextMiddleware, validateAdminIdentityMiddleware)
	infog.GET("/core", func(c *gin.Context) {
		c.Params = append(c.Params, gin.Param{Key: "module", Value: modcore.MODULE_NAME})
		handleModuleInfo(c)
	})
	infog.GET("/core/:entity", func(c *gin.Context) {
		c.Params = append(c.Params, gin.Param{Key: "module", Value: modcore.MODULE_NAME})
		handleEntityInfo(c)
	})
	infog.GET("/batch", func(c *gin.Context) {
		c.Params = append(c.Params, gin.Param{Key: "module", Value: modbatch.MODULE_NAME})
		handleModuleInfo(c)
	})
	infog.GET("/batch/:entity", func(c *gin.Context) {
		c.Params = append(c.Params, gin.Param{Key: "module", Value: modbatch.MODULE_NAME})
		handleEntityInfo(c)
	})

	return r, c.Port
}
