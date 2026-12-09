package thesvcs

import (
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"time"
	"valluvapp/common"
	"valluvapp/core"
	"valluvapp/dmodelcore"
	"valluvapp/dmodels/coremodel"
	"valluvapp/modules"
	"valluvapp/persistence"
	"valluvapp/shared"

	"github.com/gin-gonic/gin"
)

func clearSelfCookie(c *gin.Context, mnemonic string) {
	setScopedCookie(c, selfCookieName, "", -1, "/api/"+mnemonic+"/sc")
}

func createSelfGinEngine(c common.GinConfig) (*gin.Engine, string) {
	r := common.CreateGin(c.Mode, "theselfsvcs", c.Recover, logger)
	r.HandleMethodNotAllowed = true

	r.GET("/health", func(c *gin.Context) {
		c.String(http.StatusOK, "OK")
	})

	scRoot := "/api/:mnemonic/sc"
	pub := r.Group(scRoot)
	pub.Use(initializeContextMiddleware)
	pub.GET("/info", handleSelfInfo)
	pub.POST("/register", rateLimitMiddleware(RateTierAuth), handleSelfRegister)
	pub.POST("/login", rateLimitMiddleware(RateTierAuth), handleSelfLogin)
	pub.POST("/change-password", rateLimitMiddleware(RateTierAuth), handleSelfChangePassword)
	pub.POST("/logout", handleSelfLogout)

	authg := r.Group(scRoot)
	authg.Use(initializeContextMiddleware, validateSelfIdentityMiddleware, rateLimitMiddleware(RateTierAPI), setupPersistenceMiddleware)
	authg.GET("/me", handleSelfMe)
	authg.POST("/preferences", handleSelfPreferences)
	authg.GET("/lookups", handleSelfLookups)
	authg.GET("/records/:entity", handleSelfListRecords)
	authg.GET("/records/:entity/:id", handleSelfGetRecord)
	authg.GET("/sr", handleSelfListSR)
	authg.GET("/sr/:id", handleSelfGetSR)
	authg.POST("/sr", handleSelfCreateSR)
	authg.POST("/sr/:id/notes", handleSelfCreateSRNote)
	authg.POST("/sr/:id/attachments", handleSelfUploadSRAttachment)
	authg.GET("/att/:attId/content", handleSelfDownloadAttachment)

	authg.GET("/conversations", handleSelfConversations)
	authg.GET("/conversations/:id", handleSelfConversations)
	authg.POST("/conversations/:id", handleSelfConversations)
	authg.DELETE("/conversations/:id", handleSelfConversations)

	lrg := r.Group(scRoot + "/lr")
	lrg.Use(initializeContextMiddleware, validateSelfIdentityMiddleware, rateLimitMiddleware(RateTierLongRunning), setupPersistenceMiddleware, longRunningTimeoutMiddleware())
	lrg.POST("/chat", handleSelfChat)

	return r, c.Port
}

func requireSelfCareEnabled(c *gin.Context) (core.TenantConfig, coremodel.Tenant, bool) {
	ctx := c.Request.Context()
	cfg, cfgOk := core.GetTenantConfig(ctx)
	tenant, tOk := core.GetValue(ctx, coremodel.TenantKey)
	if !cfgOk || !tOk || !tenant.Active {
		c.JSON(http.StatusNotFound, asErrorH("Tenant not found or inactive"))
		return core.TenantConfig{}, coremodel.Tenant{}, false
	}
	if cfg.SelfCare == nil || !cfg.SelfCare.IsEnabled() {
		c.JSON(http.StatusNotFound, asErrorH("Self-care portal is not enabled for this tenant"))
		return core.TenantConfig{}, coremodel.Tenant{}, false
	}
	return cfg, tenant, true
}

func handleSelfInfo(c *gin.Context) {
	cfg, tenant, ok := requireSelfCareEnabled(c)
	if !ok {
		return
	}
	sc := cfg.SelfCare
	c.JSON(http.StatusOK, gin.H{
		"mnemonic":            tenant.Mnemonic,
		"name":                tenant.Name,
		"brandName":           tenant.BrandName,
		"defaultLocale":       cfg.DefaultLocale,
		"selfRegisterEnabled": sc.SelfRegisterEnabled,
		"chatEnabled":         sc.IsChatEnabled(),
		"chatAllowSRCreate":   sc.IsChatSRCreateAllowed(),
		"rootModule":          strings.ToLower(strings.TrimSpace(sc.RootModule)),
		"rootEntity":          strings.TrimSpace(sc.RootEntity),
		"matchFields":         sc.MatchFields,
	})
}

func handleSelfRegister(c *gin.Context) {
	cfg, tenant, ok := requireSelfCareEnabled(c)
	if !ok {
		return
	}
	sc := cfg.SelfCare
	if !sc.SelfRegisterEnabled {
		c.JSON(http.StatusForbidden, asErrorH("Self-registration is disabled for this tenant"))
		return
	}

	var req struct {
		LoginId      string         `json:"loginId"`
		FirstName    string         `json:"firstName"`
		LastName     string         `json:"lastName"`
		Email        string         `json:"email"`
		Phone        string         `json:"phone"`
		Password     string         `json:"password"`
		Verification map[string]any `json:"verification"`
	}
	if err := c.BindJSON(&req); err != nil {
		c.JSON(http.StatusUnprocessableEntity, asErrorH("Invalid registration payload"))
		return
	}

	loginID := strings.TrimSpace(req.LoginId)
	firstName := strings.TrimSpace(req.FirstName)
	lastName := strings.TrimSpace(req.LastName)
	email := strings.TrimSpace(req.Email)
	if loginID == "" || firstName == "" || lastName == "" || email == "" {
		c.JSON(http.StatusBadRequest, asErrorH("loginId, firstName, lastName, and email are required"))
		return
	}
	if core.IsTenantAdminUser(loginID, tenant.Mnemonic) || strings.HasPrefix(strings.ToLower(loginID), "sys") {
		c.JSON(http.StatusBadRequest, asErrorH("Reserved loginId cannot be used"))
		return
	}
	if len(req.Password) < common.MinPasswordLength {
		c.JSON(http.StatusBadRequest, asErrorH(fmt.Sprintf("Password must be at least %d characters long", common.MinPasswordLength)))
		return
	}
	if len(sc.MatchFields) == 0 {
		c.JSON(http.StatusBadRequest, asErrorH("Self-registration match fields are not configured"))
		return
	}

	ctx := c.Request.Context()
	rootModName := strings.ToLower(strings.TrimSpace(sc.RootModule))
	rootEntName := strings.TrimSpace(sc.RootEntity)
	rootMod, cerr := modules.GetModule(rootModName)
	if cerr != nil || rootMod == nil || rootMod.GetSchema() == nil {
		c.JSON(http.StatusInternalServerError, asErrorH("Domain module unavailable"))
		return
	}
	rootTbl, found := rootMod.GetSchema().GetTableForName(rootEntName)
	if !found || rootTbl == nil {
		c.JSON(http.StatusInternalServerError, asErrorH("Root entity schema unavailable"))
		return
	}

	whereList := []any{
		map[string]any{shared.QueryKeyOp: string(shared.OpEq), shared.QueryKeyField: core.TENANT_ID_ATTR_NAME, shared.QueryKeyValue: tenant.Id},
	}
	if modules.HasActiveColumn(rootTbl) {
		whereList = append(whereList, map[string]any{shared.QueryKeyOp: string(shared.OpEq), shared.QueryKeyField: core.ACTIVE_ATTR_NAME, shared.QueryKeyValue: true})
	}
	for _, mf := range sc.MatchFields {
		mf = strings.TrimSpace(mf)
		if mf == "" {
			continue
		}
		var rawVal any
		for vk, vv := range req.Verification {
			if strings.EqualFold(vk, mf) {
				rawVal = vv
				break
			}
		}
		strVal := strings.TrimSpace(fmt.Sprint(rawVal))
		if rawVal == nil || strVal == "" || strVal == "<nil>" {
			c.JSON(http.StatusBadRequest, asErrorH(fmt.Sprintf("Verification field %s is required", mf)))
			return
		}
		col, colFound := rootTbl.GetColumn(mf, "")
		if !colFound {
			col, colFound = rootTbl.GetColumn("", core.ToSnakeCase(mf))
		}
		if !colFound {
			c.JSON(http.StatusInternalServerError, asErrorH("Configured verification field not found on root entity"))
			return
		}
		if col.GoType == dmodelcore.TIME_TYPE || col.GoType == dmodelcore.POINTER_TIME_TYPE {
			if parsed, perr := time.Parse(time.DateOnly, strVal); perr == nil {
				rawVal = core.ToDate(parsed)
			} else if parsedTS, rerr := time.Parse(time.RFC3339, strVal); rerr == nil {
				rawVal = core.ToDate(parsedTS)
			}
		} else {
			rawVal = strVal
		}
		whereList = append(whereList, map[string]any{shared.QueryKeyOp: string(shared.OpEq), shared.QueryKeyField: col.FieldName, shared.QueryKeyValue: rawVal})
	}

	dbCtx, derr := persistence.GetDatabase(ctx)
	if derr != nil || dbCtx == nil || dbCtx.DB == nil || dbCtx.Engine == nil {
		c.JSON(http.StatusInternalServerError, asErrorH("Database unavailable"))
		return
	}

	matchSpec := map[string]any{
		shared.QueryKeyRoot: map[string]any{
			shared.QueryKeyType:       rootTbl.TypeName,
			shared.QueryKeyProjection: []string{core.ID_ATTR_NAME},
			shared.QueryKeyWhere:      map[string]any{shared.QueryKeyAnd: whereList},
		},
	}
	qSQL, qArgs, berr := dbCtx.Engine.BuildSearchWindowQuery(rootMod.GetSchema(), shared.QueryKeyRoot, matchSpec, core.ID_ATTR_NAME, 2, 0)
	if berr != nil {
		c.JSON(http.StatusBadRequest, asErrorH("Unable to verify customer details"))
		return
	}
	rows, qerr := dbCtx.DB.QueryContext(ctx, qSQL, qArgs...)
	if qerr != nil {
		c.JSON(http.StatusInternalServerError, asErrorH("Failed verifying customer details"))
		return
	}
	var matchedIDs []uint64
	for rows.Next() {
		var rid uint64
		if rows.Scan(&rid) == nil && rid > 0 {
			matchedIDs = append(matchedIDs, rid)
		}
	}
	rows.Close()

	if len(matchedIDs) != 1 {
		c.JSON(http.StatusBadRequest, asErrorH("Unable to verify customer details"))
		return
	}
	rootID := matchedIDs[0]

	coreMod, cmErr := modules.GetCoreModule()
	if cmErr != nil || coreMod == nil {
		c.JSON(http.StatusInternalServerError, asErrorH("Core module unavailable"))
		return
	}

	// Enforce 1-to-1 root binding unless AllowMultiplePerRoot is enabled
	if !sc.AllowMultiplePerRoot {
		checkSpec := map[string]any{
			shared.QueryKeyRoot: map[string]any{
				shared.QueryKeyType:       "SelfCareUser",
				shared.QueryKeyProjection: []string{core.ID_ATTR_NAME},
				shared.QueryKeyWhere: map[string]any{
					shared.QueryKeyAnd: []any{
						map[string]any{shared.QueryKeyOp: string(shared.OpEq), shared.QueryKeyField: core.TENANT_ID_ATTR_NAME, shared.QueryKeyValue: tenant.Id},
						map[string]any{shared.QueryKeyOp: string(shared.OpEq), shared.QueryKeyField: core.ACTIVE_ATTR_NAME, shared.QueryKeyValue: true},
						map[string]any{shared.QueryKeyOp: string(shared.OpEq), shared.QueryKeyField: "RootModule", shared.QueryKeyValue: rootModName},
						map[string]any{shared.QueryKeyOp: string(shared.OpEq), shared.QueryKeyField: "RootEntity", shared.QueryKeyValue: rootTbl.TypeName},
						map[string]any{shared.QueryKeyOp: string(shared.OpEq), shared.QueryKeyField: "RootEntityId", shared.QueryKeyValue: rootID},
					},
				},
			},
		}
		chkSQL, chkArgs, cberr := dbCtx.Engine.BuildSearchWindowQuery(coreMod.GetSchema(), shared.QueryKeyRoot, checkSpec, core.ID_ATTR_NAME, 1, 0)
		if cberr == nil {
			var existingID uint64
			if dbCtx.DB.QueryRowContext(ctx, chkSQL, chkArgs...).Scan(&existingID) == nil && existingID > 0 {
				c.JSON(http.StatusConflict, asErrorH("An account is already registered for this customer record"))
				return
			}
		}
	}

	pwdHash, herr := common.HashPassword(req.Password)
	if herr != nil {
		c.JSON(http.StatusInternalServerError, asErrorH("Failed to process password"))
		return
	}

	regCtx := core.WithAuthChannel(core.WithUserId(ctx, loginID), core.ChannelInternal)
	today := core.ToDate(time.Now().UTC())
	scuPayload := map[string]any{
		"LoginId":      loginID,
		"FirstName":    firstName,
		"LastName":     lastName,
		"Email":        email,
		"Phone":        strings.TrimSpace(req.Phone),
		"RootModule":   rootModName,
		"RootEntity":   rootTbl.TypeName,
		"RootEntityId": rootID,
		"VerifiedVia":  "SELF_REG_MATCH",
		"Since":        today.Format(time.DateOnly),
		"Passwords": []map[string]any{
			{
				"PasswordHash": pwdHash,
				"Since":        today.Format(time.DateOnly),
			},
		},
	}
	bodyBytes, _ := json.Marshal(scuPayload)
	resp := coreMod.Execute(regCtx, &modules.Request{
		Path:   "/scu",
		Method: http.MethodPost,
		Body:   bodyBytes,
	})
	if resp == nil || resp.Error != nil {
		status := http.StatusBadRequest
		msg := "Registration failed"
		if resp != nil && resp.Error != nil {
			if resp.StatusCode > 0 {
				status = resp.StatusCode
			}
			msg = resp.Error.Error()
		}
		c.JSON(status, asErrorH(msg))
		return
	}

	c.JSON(http.StatusCreated, gin.H{
		"status":     "ok",
		"loginId":    loginID,
		"rootModule": rootModName,
		"rootEntity": rootTbl.TypeName,
		"rootId":     rootID,
	})
}

func handleSelfLogin(c *gin.Context) {
	cfg, tenant, ok := requireSelfCareEnabled(c)
	if !ok {
		return
	}
	var creds struct {
		Mnemonic string `json:"mnemonic"`
		LoginId  string `json:"loginId"`
		Password string `json:"password"`
	}
	if err := c.BindJSON(&creds); err != nil {
		c.JSON(http.StatusUnprocessableEntity, asErrorH(err.Error()))
		return
	}
	if creds.Mnemonic != "" && !strings.EqualFold(creds.Mnemonic, tenant.Mnemonic) {
		c.JSON(http.StatusBadRequest, asErrorH(core.MNEMONIC))
		return
	}
	loginID := strings.TrimSpace(creds.LoginId)
	if loginID == "" || creds.Password == "" {
		c.JSON(http.StatusBadRequest, asErrorH("loginId and password are required"))
		return
	}
	if core.IsTenantAdminUser(loginID, tenant.Mnemonic) {
		c.JSON(http.StatusForbidden, asErrorH("Tenant administrator cannot sign in to self-care portal"))
		return
	}

	ctx := c.Request.Context()
	scu, verr := modules.ValidateSelfCareCredentials(ctx, tenant.Mnemonic, loginID, creds.Password)
	if verr != nil {
		if verr.Code() == common.ErrPasswordExpired {
			writePasswordExpired(c)
			return
		}
		c.Status(http.StatusUnauthorized)
		return
	}

	if !strings.EqualFold(scu.RootModule, cfg.SelfCare.RootModule) || !strings.EqualFold(scu.RootEntity, cfg.SelfCare.RootEntity) || scu.RootEntityId == 0 {
		c.JSON(http.StatusForbidden, asErrorH("Self-care account root binding mismatch"))
		return
	}

	displayName := strings.TrimSpace(scu.FirstName + " " + scu.LastName)
	if displayName == "" {
		displayName = scu.LoginId
	}

	scope := core.SelfCareScope{
		SelfUserID: scu.Id,
		LoginID:    scu.LoginId,
		RootModule: scu.RootModule,
		RootEntity: scu.RootEntity,
		RootID:     scu.RootEntityId,
		RootLabel:  displayName,
		Config:     *cfg.SelfCare,
	}
	graph, gerr := modules.ResolveSelfCareGraph(ctx, scope)
	if gerr != nil {
		c.JSON(http.StatusForbidden, asErrorH("Customer record is unavailable or inactive"))
		return
	}

	sessionID := fmt.Sprintf("sc_%s_%d", scu.LoginId, time.Now().UTC().UnixNano())
	token, terr := common.GenerateSelfCareToken(ctx, scu.Id, scu.LoginId, displayName, sessionTTL, sessionID, scu.RootModule, scu.RootEntity, scu.RootEntityId)
	if terr != nil {
		c.JSON(http.StatusInternalServerError, asErrorH("Failed to issue session token"))
		return
	}

	issueSessionCookie(c, selfCookieName, "/api/"+tenant.Mnemonic+"/sc", token)

	summaryCtx := core.WithAuthChannel(core.WithSelfCareScope(ctx, scope), core.ChannelSelfCare)
	rootSummary := buildSelfRootSummary(summaryCtx, graph)
	c.JSON(http.StatusOK, gin.H{
		"user": gin.H{
			"id":          scu.Id,
			"loginId":     scu.LoginId,
			"firstName":   scu.FirstName,
			"lastName":    scu.LastName,
			"displayName": displayName,
			"email":       scu.Email,
			"phone":       scu.Phone,
			"rootModule":  scu.RootModule,
			"rootEntity":  scu.RootEntity,
			"rootId":      scu.RootEntityId,
			"preferences": scu.Preferences,
		},
		"rootSummary":    rootSummary,
		"loginSessionId": sessionID,
		"ttl":            sessionTTLSeconds,
	})
}

func handleSelfChangePassword(c *gin.Context) {
	if _, _, ok := requireSelfCareEnabled(c); !ok {
		return
	}
	handleRealmPasswordChange(c, realmPasswordChangeOpts{
		useLoginID:  true,
		changeFn:    modules.ChangeSelfCarePassword,
		clearCookie: clearSelfCookie,
	})
}

func handleSelfLogout(c *gin.Context) {
	clearSelfCookie(c, c.Param(core.MNEMONIC))
	c.JSON(http.StatusOK, gin.H{"status": "ok"})
}

func resolveSelfGraphFromContext(c *gin.Context) (core.SelfCareScope, *modules.SelfCareGraph, bool) {
	ctx := c.Request.Context()
	scope, ok := core.GetSelfCareScope(ctx)
	if !ok {
		c.JSON(http.StatusUnauthorized, asErrorH("Self-care scope missing"))
		return core.SelfCareScope{}, nil, false
	}
	graph, gerr := modules.ResolveSelfCareGraph(ctx, scope)
	if gerr != nil {
		c.JSON(http.StatusForbidden, asErrorH("Customer record unavailable"))
		return scope, nil, false
	}
	return scope, graph, true
}

func handleSelfMe(c *gin.Context) {
	renewSessionIfEligible(c)
	scope, graph, ok := resolveSelfGraphFromContext(c)
	if !ok {
		return
	}
	ctx := c.Request.Context()
	scu, uerr := modules.FetchSelfCareUserByID(ctx, scope.SelfUserID)
	if uerr != nil || scu == nil {
		c.JSON(http.StatusUnauthorized, asErrorH("Self-care user unavailable"))
		return
	}

	summaryCtx := core.WithAuthChannel(core.WithSelfCareScope(ctx, scope), core.ChannelSelfCare)
	rootSummary := buildSelfRootSummary(summaryCtx, graph)
	displayName := strings.TrimSpace(scu.FirstName + " " + scu.LastName)
	if displayName == "" {
		displayName = scu.LoginId
	}

	// Build dynamic navigation sections (Tier 1 owned collections + Tier 2 read-only references)
	type navItem struct {
		Entity   string `json:"entity"`
		Module   string `json:"module"`
		Tier     string `json:"tier"`
		Count    int    `json:"count"`
		I18nKey  string `json:"i18nKey"`
		Truncated bool  `json:"truncated,omitempty"`
	}
	var navItems []navItem
	for _, ent := range graph.Topology.Tier1Order {
		if ent == graph.Topology.RootEntity {
			continue
		}
		tbl := graph.Topology.Tier1Tables[ent]
		if tbl == nil {
			continue
		}
		navItems = append(navItems, navItem{
			Entity:    tbl.TypeName,
			Module:    graph.Topology.RootModule,
			Tier:      "tier1",
			Count:     len(graph.Tier1List[ent]),
			I18nKey:   fmt.Sprintf("%s.%s._label", graph.Topology.RootModule, tbl.TypeName),
			Truncated: graph.Tier1Truncated[ent],
		})
	}
	for _, ent := range graph.Topology.Tier2Order {
		tbl := graph.Topology.Tier2Tables[ent]
		if tbl == nil {
			continue
		}
		cnt := len(graph.Tier2List[ent])
		if cnt == 0 {
			continue
		}
		navItems = append(navItems, navItem{
			Entity:  tbl.TypeName,
			Module:  graph.Topology.RootModule,
			Tier:    "tier2",
			Count:   cnt,
			I18nKey: fmt.Sprintf("%s.%s._label", graph.Topology.RootModule, tbl.TypeName),
		})
	}

	// Build selectable targets for SR "Related To" dropdown (Root + non-truncated Tier 1 items)
	type selectableItem struct {
		EntityType string `json:"entityType"`
		EntityId   uint64 `json:"entityId"`
		Label      string `json:"label"`
		I18nKey    string `json:"i18nKey"`
	}
	var selectables []selectableItem
	rootLabel := fmt.Sprintf("%s #%d", graph.Topology.RootEntity, scope.RootID)
	if rootSummary != nil {
		if dl, ok := rootSummary["_displayLabel"].(string); ok && dl != "" {
			rootLabel = dl
		}
	}
	selectables = append(selectables, selectableItem{
		EntityType: graph.Topology.RootEntity,
		EntityId:   scope.RootID,
		Label:      rootLabel,
		I18nKey:    fmt.Sprintf("%s.%s._label", graph.Topology.RootModule, graph.Topology.RootEntity),
	})

	dbCtx, _ := persistence.GetDatabase(ctx)
	for _, ent := range graph.Topology.Tier1Order {
		if ent == graph.Topology.RootEntity || graph.Tier1Truncated[ent] {
			continue
		}
		ids := graph.Tier1List[ent]
		if len(ids) == 0 || len(ids) > 100 {
			continue
		}
		tbl := graph.Topology.Tier1Tables[ent]
		if tbl == nil || dbCtx == nil {
			continue
		}
		proj := []string{core.ID_ATTR_NAME}
		for _, df := range tbl.DisplayFields {
			if _, ok := tbl.GetColumn(df, ""); ok {
				proj = append(proj, df)
			}
		}
		if len(proj) == 1 {
			for _, c := range tbl.Columns {
				if !c.IsPK && !c.IsFK && c.GoType != nil && c.GoType.Kind() == reflect.String && !isSelfSystemTextColumn(&c) {
					proj = append(proj, c.FieldName)
					if len(proj) >= 4 {
						break
					}
				}
			}
		}
		selWhere := []any{
			map[string]any{shared.QueryKeyOp: string(shared.OpEq), shared.QueryKeyField: core.TENANT_ID_ATTR_NAME, shared.QueryKeyValue: graph.TenantID},
			map[string]any{shared.QueryKeyOp: string(shared.OpIn), shared.QueryKeyField: core.ID_ATTR_NAME, shared.QueryKeyValue: ids},
		}
		if modules.HasActiveColumn(tbl) {
			selWhere = append(selWhere, map[string]any{shared.QueryKeyOp: string(shared.OpEq), shared.QueryKeyField: core.ACTIVE_ATTR_NAME, shared.QueryKeyValue: true})
		}
		spec := map[string]any{
			shared.QueryKeyRoot: map[string]any{
				shared.QueryKeyType:       tbl.TypeName,
				shared.QueryKeyProjection: proj,
				shared.QueryKeyWhere:      map[string]any{shared.QueryKeyAnd: selWhere},
			},
		}
		rows, _, _, qerr := queryScopedProjectionRows(ctx, dbCtx, graph.Topology.Schema, spec, "-"+core.ID_ATTR_NAME, 1, 100)
		if qerr == nil {
			for _, r := range rows {
				rid := core.Extract[uint64](r[core.ID_ATTR_NAME])
				if rid > 0 {
					selectables = append(selectables, selectableItem{
						EntityType: tbl.TypeName,
						EntityId:   rid,
						Label:      formatEntityDisplayLabel(tbl, r, rid),
						I18nKey:    fmt.Sprintf("%s.%s._label", graph.Topology.RootModule, tbl.TypeName),
					})
				}
			}
		}
	}

	// Count open SRs visible to customer
	openSRCount := 0
	if srs, err := fetchCustomerServiceRequests(ctx, graph); err == nil {
		for _, sr := range srs {
			st := strings.ToUpper(strings.TrimSpace(sr.Status))
			if st != "RESOLVED" && st != "CLOSED" && st != "CANCELLED" {
				openSRCount++
			}
		}
	}

	c.JSON(http.StatusOK, gin.H{
		"user": gin.H{
			"id":          scu.Id,
			"loginId":     scu.LoginId,
			"firstName":   scu.FirstName,
			"lastName":    scu.LastName,
			"displayName": displayName,
			"email":       scu.Email,
			"phone":       scu.Phone,
			"verifiedVia": scu.VerifiedVia,
			"preferences": scu.Preferences,
		},
		"root": gin.H{
			"module":  scope.RootModule,
			"entity":  scope.RootEntity,
			"id":      scope.RootID,
			"label":   rootLabel,
			"i18nKey": fmt.Sprintf("%s.%s._label", scope.RootModule, scope.RootEntity),
			"summary": rootSummary,
		},
		"navigation":  navItems,
		"selectables": selectables,
		"openSrCount": openSRCount,
		"chat": gin.H{
			"enabled":       scope.Config.IsChatEnabled(),
			"allowSrCreate": scope.Config.IsChatSRCreateAllowed(),
		},
	})
}

func handleSelfPreferences(c *gin.Context) {
	renewSessionIfEligible(c)
	scope, _, ok := resolveSelfGraphFromContext(c)
	if !ok {
		return
	}
	var body struct {
		Theme     *string `json:"theme"`
		MainTheme *string `json:"mainTheme"`
		Locale    *string `json:"locale"`
	}
	if err := c.BindJSON(&body); err != nil {
		c.JSON(http.StatusUnprocessableEntity, asErrorH(err.Error()))
		return
	}

	ctx := c.Request.Context()
	scu, uerr := modules.FetchSelfCareUserByID(ctx, scope.SelfUserID)
	if uerr != nil || scu == nil {
		c.JSON(http.StatusNotFound, asErrorH("Self-care user not found"))
		return
	}
	prefs := mergePreferenceUpdates(scu.Preferences, map[string]*string{
		"theme":  body.Theme,
		"locale": body.Locale,
	})
	if body.MainTheme != nil && strings.TrimSpace(*body.MainTheme) != "" {
		prefs["theme"] = strings.TrimSpace(*body.MainTheme)
	}

	coreMod, cerr := modules.GetCoreModule()
	if cerr != nil {
		c.JSON(http.StatusInternalServerError, asErrorH("Core module unavailable"))
		return
	}
	payload, _ := json.Marshal(map[string]any{
		"Id":          scu.Id,
		"Preferences": prefs,
	})
	resp := coreMod.Execute(ctx, &modules.Request{
		Path:   fmt.Sprintf("scu/%d", scu.Id),
		Method: http.MethodPost,
		Body:   payload,
	})
	if resp == nil || resp.Error != nil {
		c.JSON(http.StatusInternalServerError, asErrorH("Failed to save preferences"))
		return
	}
	c.JSON(http.StatusOK, gin.H{"preferences": prefs})
}

func handleSelfLookups(c *gin.Context) {
	renewSessionIfEligible(c)
	if _, _, ok := resolveSelfGraphFromContext(c); !ok {
		return
	}
	ctx := c.Request.Context()
	coreMod, cerr := modules.GetCoreModule()
	if cerr != nil {
		c.JSON(http.StatusInternalServerError, asErrorH("Core module unavailable"))
		return
	}
	catResp := coreMod.Execute(ctx, &modules.Request{
		Path: "cat", Method: http.MethodGet, Params: map[string][]string{shared.ParamDepth: {"1"}, shared.ParamPageSize: {"200"}}, HydrateDepth: 1,
	})
	var cats []*coremodel.Category
	if catResp != nil && catResp.StatusCode == http.StatusOK && catResp.Payload != nil {
		cats, _, _ = modules.Extract[coremodel.Category](catResp.Payload)
	}

	refResp := coreMod.Execute(ctx, &modules.Request{
		Path: "ref", Method: http.MethodGet, Params: map[string][]string{shared.ParamPageSize: {"200"}},
	})
	var refs []*coremodel.ReferenceData
	if refResp != nil && refResp.StatusCode == http.StatusOK && refResp.Payload != nil {
		refs, _, _ = modules.Extract[coremodel.ReferenceData](refResp.Payload)
	}

	c.JSON(http.StatusOK, gin.H{
		"categories":    cats,
		"referenceData": refs,
	})
}
