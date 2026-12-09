package thesvcs

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"
	"valluvapp/common"
	"valluvapp/core"
	"valluvapp/dmodelcore"
	"valluvapp/modules"
	modbatch "valluvapp/modules/batch"
	modcore "valluvapp/modules/core"
	"valluvapp/shared"

	"github.com/gin-gonic/gin"
)

func resolveCoreTable(token string) *dmodelcore.Table {
	coreMod, err := modules.GetCoreModule()
	if err != nil || coreMod == nil {
		return nil
	}
	return coreMod.ResolveEntityTable(token)
}

func getBusinessCoreMaxDepth(cleanPath string) int {
	parts := strings.Split(strings.Trim(cleanPath, "/"), "/")
	if len(parts) == 0 || len(parts) > 2 {
		return 0
	}
	tbl := resolveCoreTable(parts[0])
	return tbl.GetMaxAppDepth()
}

// checkBusinessCorePath enforces business-plane isolation on /api/:mnemonic/s/core/* across
// every path segment using entity HasAccessControl metadata.
func checkBusinessCorePath(method, cleanPath string) (allowed bool, errMsg string) {
	parts := strings.Split(strings.Trim(cleanPath, "/"), "/")
	if len(parts) == 0 || parts[0] == "" {
		return true, ""
	}
	first := strings.ToLower(parts[0])
	if first == shared.PathLibrary {
		if method == http.MethodGet && len(parts) >= 2 {
			tbl := resolveCoreTable(parts[1])
			if tbl != nil && (tbl.GetAppAccess() == shared.AccessNone || tbl.GetLibraryAccess() == shared.AccessNone || tbl.GetLibraryAccess() == shared.AccessSafeFields) {
				return false, "Identity and RBAC entities are restricted to the admin console"
			}
		}
		return true, ""
	}

	for i, seg := range parts {
		if i%2 != 0 {
			continue
		}
		tbl := resolveCoreTable(seg)
		if tbl == nil {
			continue
		}
		switch tbl.GetAppAccess() {
		case shared.AccessNone:
			return false, "Identity and RBAC entities are restricted to the admin console"
		case shared.AccessRead:
			if tbl.GetMaxAppDepth() > 0 && (method != http.MethodGet || i > 0 || len(parts) > 2) {
				return false, fmt.Sprintf("%s mutations and nested traversals are restricted to the admin console", tbl.TypeName)
			}
		}
	}
	return true, ""
}

// validateBusinessCoreLibrarySpec recursively validates POST /api/:mnemonic/s/core/library
// specs on the business plane using entity HasAccessControl metadata.
func validateBusinessCoreLibrarySpec(body []byte) (allowed bool, errMsg string) {
	if len(body) == 0 {
		return true, ""
	}
	var spec map[string]any
	if err := json.Unmarshal(body, &spec); err != nil {
		return true, "" // Let downstream pipeline return 400 on malformed JSON
	}
	safeAliases := make(map[string]*dmodelcore.Table)
	if ok, msg := validateBusinessLibraryNode(spec, "", safeAliases); !ok {
		return false, msg
	}
	if len(safeAliases) > 0 {
		if ok, msg := validateRestrictedAliasReferences(spec, safeAliases); !ok {
			return false, msg
		}
	}
	return true, ""
}

func validateSafeFieldsWhere(raw any, selfAlias string, tbl *dmodelcore.Table) (bool, string) {
	switch w := raw.(type) {
	case map[string]any:
		if fieldRaw, hasField := w[shared.QueryKeyField]; hasField {
			fs, ok := fieldRaw.(string)
			fs = strings.TrimSpace(fs)
			if !ok || fs == "" {
				return false, fmt.Sprintf("Invalid where field in business-plane %s lookup", tbl.TypeName)
			}
			col := fs
			if strings.Contains(fs, ".") {
				parts := strings.SplitN(fs, ".", 2)
				if selfAlias != "" && !strings.EqualFold(strings.TrimSpace(parts[0]), selfAlias) {
					return false, fmt.Sprintf("Cross-entity where field %q is not permitted in business-plane %s lookups", fs, tbl.TypeName)
				}
				col = parts[1]
			}
			if !tbl.IsSafeLibraryField(col) {
				return false, fmt.Sprintf("Where field %q is not permitted in business-plane %s lookups", fs, tbl.TypeName)
			}
		}
		for k, v := range w {
			lk := strings.ToLower(k)
			if lk == shared.QueryKeyAnd || lk == shared.QueryKeyOr {
				if okSub, msg := validateSafeFieldsWhere(v, selfAlias, tbl); !okSub {
					return false, msg
				}
			}
		}
	case []any:
		for _, item := range w {
			if okSub, msg := validateSafeFieldsWhere(item, selfAlias, tbl); !okSub {
				return false, msg
			}
		}
	}
	return true, ""
}

// validateRestrictedAliasReferences guards parent where clauses (e.g. "AssignedUser.Secret")
// and top-level sort terms against probing non-safe columns on safe_fields entities.
func validateRestrictedAliasReferences(spec map[string]any, safeAliases map[string]*dmodelcore.Table) (bool, string) {
	if rawSort, ok := spec[shared.QueryKeySort].(string); ok && strings.TrimSpace(rawSort) != "" {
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
				if tbl, exists := safeAliases[strings.ToLower(strings.TrimSpace(parts[0]))]; exists && !tbl.IsSafeLibraryField(parts[1]) {
					return false, fmt.Sprintf("Sort field %q is not permitted in business-plane %s lookups", t, tbl.TypeName)
				}
			} else if tbl, exists := safeAliases[shared.QueryKeyRoot]; exists && !tbl.IsSafeLibraryField(t) {
				return false, fmt.Sprintf("Sort field %q is not permitted in business-plane %s lookups", t, tbl.TypeName)
			}
		}
	}

	var walkWhere func(v any) (bool, string)
	walkWhere = func(v any) (bool, string) {
		switch node := v.(type) {
		case map[string]any:
			if fs, ok := node[shared.QueryKeyField].(string); ok && strings.Contains(fs, ".") {
				parts := strings.SplitN(strings.TrimSpace(fs), ".", 2)
				if tbl, exists := safeAliases[strings.ToLower(strings.TrimSpace(parts[0]))]; exists && !tbl.IsSafeLibraryField(parts[1]) {
					return false, fmt.Sprintf("Where field %q is not permitted in business-plane %s lookups", fs, tbl.TypeName)
				}
			}
			for k, child := range node {
				if strings.EqualFold(k, shared.QueryKeySubquery) {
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

func validateBusinessLibraryNode(node map[string]any, alias string, safeAliases map[string]*dmodelcore.Table) (bool, string) {
	if node == nil {
		return true, ""
	}
	rawType, _ := node[shared.QueryKeyType].(string)
	lookupToken := strings.TrimSpace(rawType)
	if lookupToken == "" && alias != "" {
		lookupToken = alias
	}
	tbl := resolveCoreTable(lookupToken)
	if tbl != nil {
		switch tbl.GetLibraryAccess() {
		case shared.AccessNone:
			label := rawType
			if label == "" {
				label = alias
			}
			return false, fmt.Sprintf("Entity %q is restricted to the admin console", label)
		case shared.AccessSafeFields:
			if alias != "" {
				safeAliases[strings.ToLower(alias)] = tbl
			}
			if joins, hasJoins := node[shared.QueryKeyJoins].(map[string]any); hasJoins && len(joins) > 0 {
				return false, fmt.Sprintf("Joining relations from %s is restricted to the admin console", tbl.TypeName)
			}
			projRaw, hasProj := node[shared.QueryKeyProjection]
			if !hasProj {
				projRaw, hasProj = node[shared.QueryKeyFields]
			}
			projList, isList := projRaw.([]any)
			if !hasProj || !isList || len(projList) == 0 {
				return false, fmt.Sprintf("Business-plane %s lookups require an explicit safe projection", tbl.TypeName)
			}
			for _, f := range projList {
				fs, ok := f.(string)
				if !ok || !tbl.IsSafeLibraryField(fs) {
					return false, fmt.Sprintf("Field %v is not permitted in business-plane %s lookups", f, tbl.TypeName)
				}
			}
			if whereRaw, hasWhere := node[shared.QueryKeyWhere]; hasWhere && whereRaw != nil {
				if okWhere, msg := validateSafeFieldsWhere(whereRaw, alias, tbl); !okWhere {
					return false, msg
				}
			}
		}
	}

	for k, v := range node {
		lk := strings.ToLower(k)
		switch val := v.(type) {
		case map[string]any:
			if lk == shared.QueryKeyJoins {
				for jAlias, jv := range val {
					if jTbl := resolveCoreTable(jAlias); jTbl != nil && jTbl.GetLibraryAccess() == shared.AccessNone {
						return false, fmt.Sprintf("Join %q is restricted to the admin console", jAlias)
					}
					if jm, ok := jv.(map[string]any); ok {
						if okNode, msg := validateBusinessLibraryNode(jm, jAlias, safeAliases); !okNode {
							return false, msg
						}
					}
				}
			} else if lk == shared.QueryKeySubquery {
				subAliases := make(map[string]*dmodelcore.Table)
				if okNode, msg := validateBusinessLibraryNode(val, "", subAliases); !okNode {
					return false, msg
				}
				if len(subAliases) > 0 {
					if okRef, msg := validateRestrictedAliasReferences(val, subAliases); !okRef {
						return false, msg
					}
				}
			} else {
				childAlias := ""
				if alias == "" && lk != shared.QueryKeyWhere && lk != shared.QueryKeyAnd && lk != shared.QueryKeyOr {
					childAlias = k
				}
				if okNode, msg := validateBusinessLibraryNode(val, childAlias, safeAliases); !okNode {
					return false, msg
				}
			}
		case []any:
			for _, item := range val {
				if im, ok := item.(map[string]any); ok {
					if okNode, msg := validateBusinessLibraryNode(im, "", safeAliases); !okNode {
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
			writePasswordExpired(c)
			return
		}
		c.Status(http.StatusUnauthorized)
		return
	}

	loginSessionID := fmt.Sprintf("adm_%s_%d", strings.TrimSpace(user.UserID), time.Now().UTC().UnixNano())
	token, terr := common.GenerateTokenWithRealm(c.Request.Context(), user.UserID, user.Username, sessionTTL, loginSessionID, core.AUTH_MODE_LOCAL, core.REALM_ADMIN)
	if terr != nil {
		c.JSON(http.StatusInternalServerError, asErrorH("Failed to issue admin token"))
		return
	}

	issueSessionCookie(c, adminCookieName, "/api/"+mnemonic+"/admin", token)

	c.JSON(http.StatusOK, gin.H{
		"user":           user,
		"loginSessionId": loginSessionID,
		"ttl":            sessionTTLSeconds,
	})
}

func handleAdminChangePassword(c *gin.Context) {
	handleRealmPasswordChange(c, realmPasswordChangeOpts{
		preCheck: func(c *gin.Context, mnemonic, userID string) bool {
			if !core.IsTenantAdminUser(userID, mnemonic) {
				c.JSON(http.StatusForbidden, asErrorH("Only the tenant administrator password can be changed here"))
				return false
			}
			return true
		},
		changeFn:    modules.ChangePassword,
		clearCookie: clearAdminCookie,
	})
}

func handleAdminLogout(c *gin.Context) {
	clearAdminCookie(c, c.Param(core.MNEMONIC))
	c.JSON(http.StatusOK, gin.H{"status": "ok"})
}

func handleAdminSetPassword(c *gin.Context) {
	var req struct {
		TargetType  string `json:"targetType"`
		ID          uint64 `json:"id"`
		NewPassword string `json:"newPassword"`
		Since       string `json:"since,omitempty"`
		Till        string `json:"till,omitempty"`
	}
	if err := c.BindJSON(&req); err != nil {
		c.JSON(http.StatusUnprocessableEntity, asErrorH(err.Error()))
		return
	}
	if req.ID == 0 || strings.TrimSpace(req.NewPassword) == "" {
		c.JSON(http.StatusBadRequest, asErrorH("targetType, id, and newPassword are required"))
		return
	}
	if len(req.NewPassword) < common.MinPasswordLength {
		c.JSON(http.StatusBadRequest, asErrorH(fmt.Sprintf("New password must be at least %d characters long", common.MinPasswordLength)))
		return
	}

	validTill, cerr := modules.AdminSetAccountPassword(
		c.Request.Context(),
		modules.AccountKind(req.TargetType),
		req.ID,
		req.NewPassword,
		req.Since,
		req.Till,
	)
	if cerr != nil {
		writeCoreErr(c, cerr, http.StatusBadRequest)
		return
	}

	renewSessionIfEligible(c)
	c.JSON(http.StatusOK, gin.H{
		"status":    "ok",
		"validTill": validTill.Format(time.DateOnly),
	})
}

func findCaseInsensitiveKey(m map[string]any, target string) (string, any, bool) {
	for k, v := range m {
		if strings.EqualFold(k, target) {
			return k, v, true
		}
	}
	return "", nil, false
}

func hashInlinePasswordObject(pwdMap map[string]any) (mutated bool, status int, msg string) {
	pwdKey, rawPwd, ok := findCaseInsensitiveKey(pwdMap, "Password")
	if !ok {
		return false, 0, ""
	}
	plaintext, isStr := rawPwd.(string)
	if !isStr || strings.TrimSpace(plaintext) == "" {
		return false, http.StatusBadRequest, "Password cannot be blank"
	}
	if len(plaintext) < common.MinPasswordLength {
		return false, http.StatusBadRequest, fmt.Sprintf("Password must be at least %d characters long", common.MinPasswordLength)
	}
	hashed, err := common.HashPassword(plaintext)
	if err != nil {
		return false, http.StatusInternalServerError, "Failed to process password"
	}
	delete(pwdMap, pwdKey)
	for _, oldKey := range []string{"PasswordHash", "passwordHash", "password_hash"} {
		if k, _, exists := findCaseInsensitiveKey(pwdMap, oldKey); exists {
			delete(pwdMap, k)
		}
	}
	pwdMap["PasswordHash"] = hashed
	return true, 0, ""
}

// hashInitialUserPasswords hashes inline Passwords[].Password fields when creating User or
// SelfCareUser records in the admin console; password resets use POST /admin/set-password.
func hashInitialUserPasswords(c *gin.Context, cleanPath string) bool {
	parts := strings.Split(strings.Trim(cleanPath, "/"), "/")
	if len(parts) == 0 || parts[0] == "" || c.Request.Body == nil {
		return false
	}
	targetTbl := resolveCoreTable(parts[len(parts)-1])
	if targetTbl == nil || (targetTbl.TypeName != "User" && targetTbl.TypeName != "SelfCareUser") {
		return false
	}

	bodyBytes, status, msg := readBoundedBody(c, maxRequestBodyBytes)
	if msg != "" {
		c.JSON(status, asErrorH(msg))
		return true
	}

	var parsed any
	if err := json.Unmarshal(bodyBytes, &parsed); err != nil {
		c.Request.Body = io.NopCloser(bytes.NewReader(bodyBytes))
		return false
	}

	mutated := false
	transformUser := func(uMap map[string]any) bool {
		_, rawPwds, hasPwds := findCaseInsensitiveKey(uMap, "Passwords")
		pwdList, ok := rawPwds.([]any)
		if !hasPwds || !ok {
			return true
		}
		for _, item := range pwdList {
			if pMap, ok := item.(map[string]any); ok {
				m, st, emsg := hashInlinePasswordObject(pMap)
				if emsg != "" {
					c.JSON(st, asErrorH(emsg))
					return false
				}
				if m {
					mutated = true
				}
			}
		}
		return true
	}

	switch v := parsed.(type) {
	case map[string]any:
		if !transformUser(v) {
			return true
		}
	case []any:
		for _, elem := range v {
			if uMap, ok := elem.(map[string]any); ok && !transformUser(uMap) {
				return true
			}
		}
	}

	if mutated {
		if newBytes, err := json.Marshal(parsed); err == nil {
			c.Request.Body = io.NopCloser(bytes.NewReader(newBytes))
			return false
		}
	}
	c.Request.Body = io.NopCloser(bytes.NewReader(bodyBytes))
	return false
}

func handleAdminCoreCRUD(c *gin.Context) {
	if rejectDisallowedCRUDMethod(c) {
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
	if c.Request.Method == http.MethodPost {
		if hashInitialUserPasswords(c, cleanPath) {
			return
		}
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
	if c.Request.Method != http.MethodGet && !(c.Request.Method == http.MethodPost && (cleanPath == shared.PathLibrary || strings.HasPrefix(cleanPath, shared.PathLibrary+"/"))) {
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
	credsg.Use(initializeContextMiddleware, rateLimitMiddleware(RateTierAuth))
	credsg.POST("", handleAdminAuthentication)
	credsg.POST("/change-password", handleAdminChangePassword)

	r.POST(adminRoot+"/logout", initializeContextMiddleware, handleAdminLogout)
	r.GET(adminRoot+"/info", initializeContextMiddleware, validateAdminIdentityMiddleware, rateLimitMiddleware(RateTierAPI), handleTenantInfo)
	r.POST(adminRoot+"/set-password", initializeContextMiddleware, validateAdminIdentityMiddleware, rateLimitMiddleware(RateTierAPI), setupPersistenceMiddleware, handleAdminSetPassword)

	svcg := r.Group(adminRoot + "/s/core")
	svcg.Use(initializeContextMiddleware, validateAdminIdentityMiddleware, rateLimitMiddleware(RateTierAPI), setupPersistenceMiddleware)
	svcg.GET("/*path", handleAdminCoreCRUD)
	svcg.POST("/*path", handleAdminCoreCRUD)
	svcg.DELETE("/*path", handleAdminCoreCRUD)

	batchg := r.Group(adminRoot + "/s/batch")
	batchg.Use(initializeContextMiddleware, validateAdminIdentityMiddleware, rateLimitMiddleware(RateTierAPI), setupPersistenceMiddleware)
	batchg.GET("/*path", handleAdminBatchRead)
	batchg.POST("/*path", handleAdminBatchRead)

	infog := r.Group(adminRoot + "/i")
	infog.Use(initializeContextMiddleware, validateAdminIdentityMiddleware, rateLimitMiddleware(RateTierAPI))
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
	infog.GET("/entities", handleAdminEntities)

	return r, c.Port
}

func handleAdminEntities(c *gin.Context) {
	renewSessionIfEligible(c)
	ctx := c.Request.Context()
	rbacMode := core.RBAC_MODE_ENFORCE
	var modNames []string
	seenMod := make(map[string]bool)
	addMod := func(name string) {
		n := strings.ToLower(strings.TrimSpace(name))
		if n != "" && !seenMod[n] {
			seenMod[n] = true
			modNames = append(modNames, n)
		}
	}
	if cfg, ok := core.GetTenantConfig(ctx); ok {
		rbacMode = cfg.GetRBACMode()
		for _, m := range cfg.Modules {
			addMod(m.Name)
		}
	}
	addMod(modcore.MODULE_NAME)
	sort.Strings(modNames)

	type moduleEntities struct {
		Name     string   `json:"name"`
		Entities []string `json:"entities"`
	}
	var out []moduleEntities
	for _, mName := range modNames {
		mod, cerr := modules.GetModule(mName)
		if cerr != nil || mod == nil || mod.GetSchema() == nil {
			continue
		}
		var entities []string
		seenEnt := make(map[string]bool)
		for _, tbl := range mod.GetSchema().GetTables() {
			if tbl == nil || tbl.TypeName == "" {
				continue
			}
			if strings.EqualFold(mName, modcore.MODULE_NAME) && !tbl.IsGrantable() {
				continue
			}
			if !seenEnt[tbl.TypeName] {
				seenEnt[tbl.TypeName] = true
				entities = append(entities, tbl.TypeName)
			}
		}
		sort.Strings(entities)
		if len(entities) > 0 {
			out = append(out, moduleEntities{Name: mName, Entities: entities})
		}
	}

	c.JSON(http.StatusOK, gin.H{
		"rbac_mode": rbacMode,
		"modules":   out,
	})
}
